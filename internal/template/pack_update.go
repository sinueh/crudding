package template

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/patch"
	"github.com/sinueh/crudding/internal/remote"
)

// packOriginOf devolve de onde baixar o pacote de comandos name e o registro
// atual dele no projeto m.
func packOriginOf(m manifest.Manifest, name string) (remote.Remote, manifest.Template, error) {
	remotes, err := command.PackRemotes()
	if err != nil {
		return remote.Remote{}, manifest.Template{}, err
	}
	if recorded, ok := m.Packs[name]; ok {
		origin := remote.Remote{URL: recorded.URL, Path: recorded.Path}
		if saved, ok := remotes[name]; ok && saved.Public() == recorded.URL {
			origin.URL = saved.URL // pode ter as credenciais
		}
		return origin, recorded, nil
	}
	if saved, ok := remotes[name]; ok {
		current := manifest.Template{Name: name, URL: saved.Public(), Path: saved.Path}
		return saved, current, nil
	}
	return remote.Remote{}, manifest.Template{}, fmt.Errorf("o pacote %q não está registrado no %s nem baixado com crudding commands pull; baixe-o com: crudding commands pull <url> %s", name, manifest.FileName, name)
}

// PackVersions lista as versões do pacote de comandos name para o projeto em root.
func PackVersions(root, name string) (manifest.Template, []ListedVersion, error) {
	m, err := manifest.Read(root)
	if err != nil {
		return manifest.Template{}, nil, err
	}
	origin, current, err := packOriginOf(m, name)
	if err != nil {
		return manifest.Template{}, nil, err
	}
	return listRepoVersions(origin, current)
}

// updatePack leva o projeto em root para outra versão de um pacote de comandos
// (--pack), aplicando só a diferença das receitas do pacote entre as duas versões.
func updatePack(root string, options UpdateOptions) (ProjectUpdate, error) {
	saved, err := manifest.Load(root)
	if err != nil {
		return ProjectUpdate{}, err
	}
	raw, err := manifest.Read(root)
	if err != nil {
		return ProjectUpdate{}, err
	}
	origin, current, err := packOriginOf(raw, options.Pack)
	if err != nil {
		return ProjectUpdate{}, err
	}
	from := options.From
	if from == "" {
		if from = current.Commit; from == "" {
			return ProjectUpdate{}, errors.New("informe com --from a versão do pacote em que o projeto está; veja as versões com: crudding update list --pack " + options.Pack)
		}
	}
	packRepo, err := remote.Open(origin)
	if err != nil {
		return ProjectUpdate{}, err
	}
	defer packRepo.Close()
	base, err := packRepo.Resolve(from)
	if err != nil {
		if options.From == "" {
			err = fmt.Errorf("%w; informe com --from a versão mais próxima daquela em que o projeto está", err)
		}
		return ProjectUpdate{}, err
	}
	if options.From != "" || current.Commit == "" {
		current.Ref, current.Commit = base.Name, base.Commit
	}
	isLatest := options.Version == "" || options.Version == LatestVersion
	var target remote.Version
	if isLatest {
		target, err = packRepo.Latest(current.Ref)
	} else {
		target, err = packRepo.Resolve(options.Version)
	}
	if err != nil {
		return ProjectUpdate{}, err
	}

	next := current
	next.Ref, next.Commit = target.Name, target.Commit
	update := ProjectUpdate{Template: current.Name, Pack: current.Name, From: current.Version(), To: next.Version()}
	if recorded, ok := raw.Packs[current.Name]; ok && recorded == current && (current.Commit == next.Commit || isLatest && packRepo.Contains(current.Commit, next.Commit)) {
		update.UpToDate, update.To = true, update.From
		return update, nil
	}

	basePackDir, err := packRepo.Checkout(base.Commit)
	if err != nil {
		return ProjectUpdate{}, err
	}
	theirsPackDir, err := packRepo.Checkout(target.Commit)
	if err != nil {
		return ProjectUpdate{}, err
	}

	// Carrega outros pacotes registrados no projeto (além do pacote em update)
	// para que funcione mesmo sem cache local em CRUDDING_COMMANDS_DIR.
	otherPacks, cleanupPacks, err := checkoutProjectPacks(raw, current.Name)
	if err != nil {
		return ProjectUpdate{}, err
	}
	defer cleanupPacks()

	basePacks := maps.Clone(otherPacks)
	if basePacks == nil {
		basePacks = map[string]string{}
	}
	basePacks[current.Name] = basePackDir
	theirsPacks := maps.Clone(otherPacks)
	if theirsPacks == nil {
		theirsPacks = map[string]string{}
	}
	theirsPacks[current.Name] = theirsPackDir

	// Carrega o projeto com o pacote na versão base, para funcionar mesmo em
	// máquinas onde o pacote ainda não foi baixado com commands pull.
	baseCat, err := command.OpenCatalogWithPacks(root, basePacks)
	if err != nil {
		return ProjectUpdate{}, err
	}
	m, err := command.LoadWithCatalog(root, baseCat)
	baseCat.Close()
	if err != nil {
		return ProjectUpdate{}, err
	}

	baseTree, baseManifest, theirsTree, theirsManifest, incompatible, outdated, err := generatePackBoth(root, m, current.Name, basePacks, theirsPacks)
	if err != nil {
		return ProjectUpdate{}, err
	}
	alignedBase, alignedTheirs := alignMigrations(root, baseTree, theirsTree)
	renamePaths(&baseManifest, alignedBase)
	renamePaths(&theirsManifest, alignedTheirs)
	changes, err := mergeProject(root, baseTree, theirsTree, baseManifest, m, theirsManifest)
	if err != nil {
		return ProjectUpdate{}, err
	}
	changes.warnings = append(changes.warnings, outdated...)
	keepMigrations(&changes)
	renames := renumberMigrations(root, &changes)
	merged, manifestConflicts, warnings := mergeManifest(baseManifest, m, theirsManifest, incompatible)
	preserveSharedInserts(&changes, m, theirsManifest, merged)
	changes.conflicts = append(changes.conflicts, packMergeOverwriteConflicts(baseTree, theirsTree, baseManifest, theirsManifest, changes.conflicts)...)
	if merged.Packs == nil {
		merged.Packs = map[string]manifest.Template{}
	}
	merged.Packs[current.Name] = next
	renamePaths(&merged, changes.renamed)
	renamePaths(&merged, renames)
	renamePaths(&merged, staleRenames(baseTree, theirsTree, merged))
	encoded, err := manifest.Encode(merged)
	if err != nil {
		return ProjectUpdate{}, err
	}
	changes.conflicts = append(changes.conflicts, manifestConflicts...)
	changes.warnings = append(append(changes.warnings, warnings...), droppedRecipes(changes.changes, merged)...)

	var prev *manifest.Template
	if recorded, ok := raw.Packs[current.Name]; ok {
		copy := recorded
		prev = &copy
	}
	p, err := saveSnapshot(root, snapshot{Pack: current.Name, From: prev, To: next, Changes: changes.changes, Before: saved, After: encoded})
	if err != nil {
		return ProjectUpdate{}, err
	}
	changes.changes = append(changes.changes, manifestChanges(saved, encoded)...)
	update.describe(changes)
	if options.DryRun {
		return update, nil
	}
	if len(update.Conflicts) > 0 && !options.Force {
		return update, ErrConflicts
	}
	return update, applyChanges(root, changes.changes, p)
}

// checkoutProjectPacks devolve um mapa pacote -> pasta para os pacotes
// registrados em m.Packs (exceto skipPack). Reaproveita o cache local quando
// ele já está no mesmo commit; senão, faz checkout do commit registrado para
// funcionar em CI ou máquinas sem commands pull prévio.
func checkoutProjectPacks(m manifest.Manifest, skipPack string) (map[string]string, func(), error) {
	if len(m.Packs) == 0 {
		return nil, func() {}, nil
	}
	remotes, err := command.PackRemotes()
	if err != nil {
		return nil, func() {}, err
	}
	userDir, err := command.UserDir()
	if err != nil {
		return nil, func() {}, err
	}
	dirs := map[string]string{}
	var repos []*remote.Repo
	cleanup := func() {
		for _, r := range repos {
			r.Close()
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.Packs)) {
		if name == skipPack {
			continue
		}
		recorded := m.Packs[name]
		if saved, ok := remotes[name]; ok && recorded.Commit != "" && saved.Commit == recorded.Commit {
			localDir := filepath.Join(userDir, name)
			if info, err := os.Stat(localDir); err == nil && info.IsDir() {
				dirs[name] = localDir
				continue
			}
		}
		origin, _, err := packOriginOf(m, name)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		repo, err := remote.Open(origin)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		repos = append(repos, repo)
		ref := recorded.Commit
		if ref == "" {
			ref = recorded.Ref
		}
		if ref == "" {
			cleanup()
			return nil, func() {}, fmt.Errorf("o pacote %q no %s não informa commit nem ref", name, manifest.FileName)
		}
		resolved, err := repo.Resolve(ref)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		dir, err := repo.Checkout(resolved.Commit)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		dirs[name] = dir
	}
	return dirs, cleanup, nil
}

// generatePackBoth gera o projeto nas versões basePacks e theirsPacks do
// pacote packName. Se o projeto veio de um template, usa o template na versão
// atual (reaplicando também comandos do pacote que já vieram no template); se
// nasceu de "crudding new", recria a base com New; se nasceu de "crudding init",
// parte de uma cópia do projeto sem os comandos do pacote.
func generatePackBoth(root string, ours manifest.Manifest, packName string, basePacks, theirsPacks map[string]string) (baseTree tree, baseManifest manifest.Manifest, theirsTree tree, theirsManifest manifest.Manifest, incompatible map[string]string, outdated []string, err error) {
	if ours.Template != nil {
		packCmds, err := packCommandSet(root, ours, packName, basePacks)
		if err != nil {
			return nil, manifest.Manifest{}, nil, manifest.Manifest{}, nil, nil, err
		}
		origin, current, err := originOf(ours, "")
		if err != nil {
			return nil, manifest.Manifest{}, nil, manifest.Manifest{}, nil, nil, err
		}
		repo, err := remote.Open(origin)
		if err != nil {
			return nil, manifest.Manifest{}, nil, manifest.Manifest{}, nil, nil, err
		}
		defer repo.Close()
		return generateBothWithPacksAndReapply(repo, current.Commit, current.Commit, current.Name, ours, targetSnapshotHistory{}, basePacks, theirsPacks, packCmds)
	}
	if ours.Has(command.BaseCommand) {
		return generateNewBothWithPacks(root, ours, packName, basePacks, theirsPacks)
	}
	return generateInitBothWithPacks(root, ours, packName, basePacks, theirsPacks)
}

func packCommandSet(root string, ours manifest.Manifest, packName string, basePacks map[string]string) (map[string]bool, error) {
	baseCat, err := command.OpenCatalogWithPacks(root, basePacks)
	if err != nil {
		return nil, err
	}
	defer baseCat.Close()
	packCmds := map[string]bool{}
	for _, run := range ours.Commands {
		if run.Line == "" {
			continue
		}
		if src, ok := baseCat.SourceOf(ours.Language, run.Command); ok && src == packName {
			packCmds[run.Command] = true
		}
	}
	return packCmds, nil
}

func generateNewBothWithPacks(root string, ours manifest.Manifest, packName string, basePacks, theirsPacks map[string]string) (baseTree tree, baseManifest manifest.Manifest, theirsTree tree, theirsManifest manifest.Manifest, incompatible map[string]string, outdated []string, err error) {
	packCmds, err := packCommandSet(root, ours, packName, basePacks)
	if err != nil {
		return nil, manifest.Manifest{}, nil, manifest.Manifest{}, nil, nil, err
	}
	skipBaseAdd, skipTheirsAdd := map[string]bool{}, map[string]bool{}
	incompatible = map[string]string{}
	for {
		var baseFailed, theirsFailed replayFailures
		var own replayTried
		basePlan := replayPlan{skipAdd: skipBaseAdd}
		if baseTree, baseManifest, own, baseFailed, err = generateNewWithPacks(root, ours, packCmds, basePlan, basePacks, basePacks); err != nil {
			return
		}
		theirsPlan := replayPlan{allow: &own, skipAdd: skipTheirsAdd}
		if theirsTree, theirsManifest, _, theirsFailed, err = generateNewWithPacks(root, ours, packCmds, theirsPlan, basePacks, theirsPacks); err != nil {
			return
		}
		if baseFailed.empty() && theirsFailed.empty() {
			return
		}
		for line, failure := range theirsFailed.added {
			if _, failedInBase := baseFailed.added[line]; !failedInBase {
				outdated = append(outdated, fmt.Sprintf("%s: não roda na versão nova do pacote (%v); o código dele ficou como estava", line, failure))
			}
			skipBaseAdd[line], skipTheirsAdd[line] = true, true
		}
		for line := range baseFailed.added {
			skipBaseAdd[line], skipTheirsAdd[line] = true, true
		}
		slices.Sort(outdated)
	}
}

func generateNewWithPacks(root string, ours manifest.Manifest, packCmds map[string]bool, plan replayPlan, basePacks, packOverrides map[string]string) (tree, manifest.Manifest, replayTried, replayFailures, error) {
	tmp, err := os.MkdirTemp("", "crudding-pack-update-*")
	if err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, fmt.Errorf("criar pasta temporária: %w", err)
	}
	defer os.RemoveAll(tmp)
	target := filepath.Join(tmp, "projeto")
	catalog, err := command.OpenCatalogWithPacks("", packOverrides)
	if err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
	}
	defer catalog.Close()
	cfg := command.Config{
		Name:         ours.Name,
		Language:     ours.Language,
		Runtime:      ours.Runtime,
		Framework:    ours.Framework,
		Architecture: ours.Architecture,
	}
	if _, err := command.New(target, cfg, catalog, nil); err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
	}
	// Copia receitas locais do projeto (.crudding/commands), se existirem.
	projectCommands := filepath.Join(root, filepath.FromSlash(manifest.CommandsDir))
	if info, statErr := os.Stat(projectCommands); statErr == nil && info.IsDir() {
		if err := copyPlainProject(projectCommands, filepath.Join(target, filepath.FromSlash(manifest.CommandsDir))); err != nil {
			return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
		}
	}
	// Preserva o layout customizado do projeto antes de refazer os comandos.
	if len(ours.Layout) > 0 {
		m, err := command.LoadWithCatalog(target, catalog)
		if err != nil {
			return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
		}
		m.Layout = maps.Clone(ours.Layout)
		if err := manifest.Write(target, m); err != nil {
			return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
		}
	}
	// Copia arquivos criados à mão no projeto (ex.: infra/main.tf) nos quais os
	// comandos do pacote inserem código, já sem os trechos do pacote.
	if err := seedPackTargets(root, target, ours, packCmds, basePacks); err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
	}
	m, tried, failed, err := replayWithPacks(target, ours, plan, packOverrides)
	if err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
	}
	kept := preserveKeptMigrations(&m, ours)
	files, err := readTreeFiltered(target, kept)
	return files, m, tried, failed, err
}

func seedPackTargets(root, target string, ours manifest.Manifest, packCmds map[string]bool, basePacks map[string]string) error {
	var missing []string
	for _, run := range ours.Commands {
		if !packCmds[run.Command] {
			continue
		}
		addMissing := func(rel string) {
			if rel == "" || slices.Contains(missing, rel) {
				return
			}
			if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(rel))); err != nil {
				missing = append(missing, rel)
			}
		}
		for _, ins := range run.Inserts {
			addMissing(ins.Path)
		}
		for _, mrg := range run.Merges {
			addMissing(mrg.Path)
		}
		for _, sh := range run.Shared {
			addMissing(sh.Path)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	clean, err := os.MkdirTemp("", "crudding-pack-seed-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(clean)
	if err := copyPlainProject(root, clean); err != nil {
		return err
	}
	if err := stripPackFromCopy(clean, ours, packCmds, basePacks); err != nil {
		return err
	}
	for _, rel := range missing {
		src := filepath.Join(clean, filepath.FromSlash(rel))
		content, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		dst := filepath.Join(target, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, content, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func generateInitBothWithPacks(root string, ours manifest.Manifest, packName string, basePacks, theirsPacks map[string]string) (baseTree tree, baseManifest manifest.Manifest, theirsTree tree, theirsManifest manifest.Manifest, incompatible map[string]string, outdated []string, err error) {
	packCmds, err := packCommandSet(root, ours, packName, basePacks)
	if err != nil {
		return nil, manifest.Manifest{}, nil, manifest.Manifest{}, nil, nil, err
	}

	skipBaseAdd, skipTheirsAdd := map[string]bool{}, map[string]bool{}
	incompatible = map[string]string{}
	for {
		var baseFailed, theirsFailed replayFailures
		var own replayTried
		basePlan := replayPlan{skipAdd: skipBaseAdd}
		if baseTree, baseManifest, own, baseFailed, err = generateInitWithPacks(root, ours, packCmds, basePlan, basePacks, basePacks); err != nil {
			return
		}
		theirsPlan := replayPlan{allow: &own, skipAdd: skipTheirsAdd}
		if theirsTree, theirsManifest, _, theirsFailed, err = generateInitWithPacks(root, ours, packCmds, theirsPlan, basePacks, theirsPacks); err != nil {
			return
		}
		if baseFailed.empty() && theirsFailed.empty() {
			return
		}
		for line, failure := range theirsFailed.added {
			if _, failedInBase := baseFailed.added[line]; !failedInBase {
				outdated = append(outdated, fmt.Sprintf("%s: não roda na versão nova do pacote (%v); o código dele ficou como estava", line, failure))
			}
			skipBaseAdd[line], skipTheirsAdd[line] = true, true
		}
		for line := range baseFailed.added {
			skipBaseAdd[line], skipTheirsAdd[line] = true, true
		}
		slices.Sort(outdated)
	}
}

func generateInitWithPacks(root string, ours manifest.Manifest, packCmds map[string]bool, plan replayPlan, basePacks, packOverrides map[string]string) (tree, manifest.Manifest, replayTried, replayFailures, error) {
	tmp, err := os.MkdirTemp("", "crudding-pack-init-*")
	if err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, fmt.Errorf("criar pasta temporária: %w", err)
	}
	defer os.RemoveAll(tmp)
	target := filepath.Join(tmp, "projeto")
	if err := copyPlainProject(root, target); err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
	}
	// Desfaz os comandos do pacote (e eventuais dependentes em requires) na
	// cópia temporária, limpando também trechos/chaves editados pelo usuário
	// para que o replay em v1 e v2 produza um 3-way merge sem duplicações.
	if err := stripPackFromCopy(target, ours, packCmds, basePacks); err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
	}
	m, tried, failed, err := replayWithPacks(target, ours, plan, packOverrides)
	if err != nil {
		return nil, manifest.Manifest{}, replayTried{}, replayFailures{}, err
	}
	kept := preserveKeptMigrations(&m, ours)
	files, err := readTreeFiltered(target, kept)
	return files, m, tried, failed, err
}

// stripPackFromCopy remove os comandos de packCmds (e qualquer comando que
// dependa deles por requires) de copyDir, limpando na cópia temporária chaves
// JSON e blocos de inserts editados pelo usuário que command.Remove preserva.
func stripPackFromCopy(copyDir string, ours manifest.Manifest, packCmds map[string]bool, basePacks map[string]string) error {
	baseCat, err := command.OpenCatalogWithPacks(copyDir, basePacks)
	if err != nil {
		return err
	}
	defer baseCat.Close()

	// Inclui comandos que dependem transitivamente (requires) de algum comando
	// do pacote, para que RemoveWithCatalog consiga desfazer tudo em ordem
	// inversa e o replay reexecute ambos na versão alvo.
	stripKeys := map[string]bool{}
	for _, run := range ours.Commands {
		if packCmds[run.Command] {
			stripKeys[run.Key()] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, run := range ours.Commands {
			if stripKeys[run.Key()] {
				continue
			}
			for _, req := range run.Requires {
				if stripKeys[req] {
					stripKeys[run.Key()] = true
					changed = true
					break
				}
			}
		}
	}

	var removedRuns []manifest.Run
	for index := len(ours.Commands) - 1; index >= 0; index-- {
		run := ours.Commands[index]
		if run.Line == "" || !stripKeys[run.Key()] {
			continue
		}
		removedRuns = append(removedRuns, run)
		_, _ = command.RemoveWithCatalog(copyDir, baseCat, run.Command, run.Name)
	}

	// Na cópia temporária, remove à força chaves JSON de run.Merges cujo valor o
	// usuário alterou, evitando conflitos duplicados e lock corrompido no replay.
	for _, run := range removedRuns {
		for _, mrg := range run.Merges {
			targetPath := filepath.Join(copyDir, filepath.FromSlash(mrg.Path))
			content, err := os.ReadFile(targetPath)
			if err != nil {
				continue
			}
			cleaned, err := command.ForceUnmergeJSON(content, mrg.Value)
			if err == nil && !bytes.Equal(cleaned, content) {
				_ = os.WriteFile(targetPath, cleaned, 0o644)
			}
		}
	}

	// Também limpa na cópia temporária blocos de inserts editados pelo usuário
	// que command.Remove não encontrou pela marca original (evitando duplicação
	// de blocos ao reaplicar o pacote em v1 e v2).
	for _, run := range removedRuns {
		hasUnmatched := false
		for _, ins := range run.Inserts {
			if ins.Each || ins.Count <= 0 {
				continue
			}
			content, err := os.ReadFile(filepath.Join(copyDir, filepath.FromSlash(ins.Path)))
			if err != nil {
				continue
			}
			if _, at := patch.FindMarked(content, ins.Count, ins.Mark); at < 0 {
				hasUnmatched = true
				break
			}
		}
		if !hasUnmatched {
			continue
		}
		expected, err := command.ExpectedInserts(copyDir, baseCat, ours, run.Line)
		if err != nil {
			continue
		}
		for _, exp := range expected {
			if len(exp.Lines) == 0 {
				continue
			}
			targetPath := filepath.Join(copyDir, filepath.FromSlash(exp.Path))
			content, err := os.ReadFile(targetPath)
			if err != nil {
				continue
			}
			if cleaned, ok := removeSimilarBlock(content, exp.Marker, exp.Lines); ok {
				_ = os.WriteFile(targetPath, cleaned, 0o644)
			}
		}
	}
	return nil
}

// removeSimilarBlock encontra, antes de marker em content, uma janela contígua
// de linhas muito semelhante a expected (bloco inserido pelo pacote e editado
// pelo usuário) e a remove da cópia temporária.
func removeSimilarBlock(content []byte, marker string, expected []string) ([]byte, bool) {
	eol := "\n"
	if isCRLF(content) {
		eol = "\r\n"
	}
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	trailing := strings.HasSuffix(text, "\n")
	fileLines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	limit := len(fileLines)
	if marker != "" {
		for i, line := range fileLines {
			if strings.Contains(line, marker) {
				limit = i
				break
			}
		}
	}
	n := len(expected)
	if n == 0 || limit < n {
		return nil, false
	}
	norm := func(s string) string { return strings.TrimSpace(s) }
	bestAt, bestScore := -1, 0.5
	for start := 0; start <= limit-n; start++ {
		matches := 0
		for j := 0; j < n; j++ {
			if norm(fileLines[start+j]) == norm(expected[j]) {
				matches++
			}
		}
		score := float64(matches) / float64(n)
		// Para blocos curtos (2 linhas), exige pelo menos 1 linha igual; para maiores, > 0.5.
		if score > bestScore || (n == 2 && matches == 1 && bestAt < 0 && norm(fileLines[start]) == norm(expected[0])) {
			bestAt, bestScore = start, score
		}
	}
	if bestAt < 0 {
		return nil, false
	}
	remaining := slices.Delete(slices.Clone(fileLines), bestAt, bestAt+n)
	out := strings.Join(remaining, eol)
	if trailing && (len(remaining) > 0 || out != "") {
		out += eol
	}
	return []byte(out), true
}

func preserveKeptMigrations(m *manifest.Manifest, ours manifest.Manifest) map[string]bool {
	kept := map[string]bool{}
	for index := range m.Commands {
		run := &m.Commands[index]
		if !run.Replayed {
			continue
		}
		var ownKept []string
		if own := ours.Find(run.Key()); own >= 0 {
			ownKept = ours.Commands[own].Kept
		}
		hasOwn := func(rel string) bool {
			if slices.Contains(ownKept, rel) {
				return true
			}
			if name, ok := migrationName(rel); ok {
				return slices.ContainsFunc(ownKept, func(existing string) bool {
					other, ok := migrationName(existing)
					return ok && other == name
				})
			}
			return false
		}
		var fresh []string
		for _, rel := range run.Kept {
			if hasOwn(rel) {
				kept[rel] = true
			} else {
				fresh = append(fresh, rel)
			}
		}
		run.Kept = slices.Concat(slices.Clone(ownKept), fresh)
	}
	return kept
}

// packMergeOverwriteConflicts detecta chaves JSON que um comando do pacote na
// versão nova sobrescreveu (run.Merged) sobre valores já existentes no template
// ou no projeto (ex.: template v3 e pack v3 definindo a mesma dependência ou
// script em package.json com valores diferentes), reportando-as como conflito.
func packMergeOverwriteConflicts(baseTree, theirsTree tree, baseManifest, theirsManifest manifest.Manifest, existing []Conflict) []Conflict {
	overwrittenFiles := map[string]bool{}
	ownedByPack := map[string]map[string]bool{}
	for _, run := range theirsManifest.Commands {
		if !run.Replayed {
			continue
		}
		for _, rel := range run.Merged {
			overwrittenFiles[rel] = true
		}
		for _, m := range run.Merges {
			if ownedByPack[m.Path] == nil {
				ownedByPack[m.Path] = map[string]bool{}
			}
			collectJSONLeafPaths("", m.Value, ownedByPack[m.Path])
		}
	}
	for _, run := range baseManifest.Commands {
		if !run.Replayed {
			continue
		}
		for _, m := range run.Merges {
			if ownedByPack[m.Path] == nil {
				ownedByPack[m.Path] = map[string]bool{}
			}
			collectJSONLeafPaths("", m.Value, ownedByPack[m.Path])
		}
	}
	if len(overwrittenFiles) == 0 {
		return nil
	}
	var conflicts []Conflict
	for _, rel := range slices.Sorted(maps.Keys(overwrittenFiles)) {
		bFile, tFile := baseTree[rel], theirsTree[rel]
		if bFile == nil || tFile == nil {
			continue
		}
		var bObj, tObj map[string]any
		if json.Unmarshal(bFile.Content, &bObj) != nil || json.Unmarshal(tFile.Content, &tObj) != nil {
			continue
		}
		bLeaves, tLeaves := map[string]string{}, map[string]string{}
		collectJSONLeafValues("", bObj, bLeaves)
		collectJSONLeafValues("", tObj, tLeaves)
		for _, key := range slices.Sorted(maps.Keys(bLeaves)) {
			if ownedByPack[rel][key] {
				continue
			}
			tVal, ok := tLeaves[key]
			if !ok || tVal == bLeaves[key] {
				continue
			}
			c := Conflict{Path: rel, Project: key + ": " + bLeaves[key] + "\n", Template: key + ": " + tVal + "\n"}
			if !slices.Contains(existing, c) && !slices.Contains(conflicts, c) {
				conflicts = append(conflicts, c)
			}
		}
	}
	return conflicts
}

func collectJSONLeafPaths(prefix string, obj map[string]any, out map[string]bool) {
	for k, v := range obj {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok {
			collectJSONLeafPaths(p, sub, out)
		} else {
			out[p] = true
		}
	}
}

func collectJSONLeafValues(prefix string, obj map[string]any, out map[string]string) {
	for k, v := range obj {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok {
			collectJSONLeafValues(p, sub, out)
			continue
		}
		raw, err := json.Marshal(v)
		if err == nil {
			out[p] = string(raw)
		}
	}
}

func copyPlainProject(source, target string) error {
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, name)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == ".git" || strings.HasPrefix(rel+"/", manifest.UpdatesDir+"/") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		dest := filepath.Join(target, filepath.FromSlash(rel))
		if entry.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		content, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		return os.WriteFile(dest, content, 0o644|info.Mode().Perm()&0o111)
	})
}
