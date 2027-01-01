package template

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/patch"
	"github.com/sinueh/crudding/internal/project"
	"github.com/sinueh/crudding/internal/remote"
)

// LatestVersion pede a versão mais nova (ver remote.Repo.Latest).
const LatestVersion = "latest"

// UpdateOptions diz o que o UpdateProject deve fazer.
type UpdateOptions struct {
	// Version é a tag, branch ou commit de destino; vazio é LatestVersion.
	Version string
	// From é a versão em que o projeto está, se o project.crud não disser ou
	// estiver errado.
	From string
	// Template é o nome de um template baixado com pull, pelo mesmo motivo.
	Template string
	// Pack é o nome de um pacote de comandos (crudding commands pull) a atualizar
	// no lugar do template principal.
	Pack   string
	DryRun bool
	// Force aceita o lado do template nos conflitos; sem ele, um conflito impede o
	// update (ver ErrConflicts).
	Force bool
}

// ErrConflicts diz que o projeto e o template mudaram os mesmos trechos e, sem
// Force, nada foi gravado. O ProjectUpdate que vem junto traz os trechos.
var ErrConflicts = errors.New("há trechos que mudaram nos dois lados")

// ProjectUpdate é o que um update ou rollback mudou (ou mudaria) no projeto.
type ProjectUpdate struct {
	command.Result
	Template string
	// Pack é preenchido quando o update (ou rollback) é de um pacote de comandos.
	Pack     string
	From, To string // versões, para mostrar
	// UpToDate diz que não havia o que fazer.
	UpToDate bool
	// Conflicts são os trechos que os dois lados mudaram. Com Force, vale o do
	// template.
	Conflicts []Conflict
}

// snapshot é o que um update mudou, guardado em manifest.UpdatesDir.
type snapshot struct {
	// Pack é o nome do pacote de comandos, quando o update foi de um pacote.
	Pack string `json:"pack,omitempty"`
	// From é nil se o project.crud não dizia o template (ou o pacote).
	From    *manifest.Template `json:"from,omitempty"`
	To      manifest.Template  `json:"to"`
	Changes []change           `json:"changes"`
	// Before e After são o project.crud e os registros dos comandos, inteiros.
	Before manifest.Files `json:"before"`
	After  manifest.Files `json:"after"`
}

const snapshotIgnore = manifest.UpdatesDir + "/.gitignore"

// versionOf é o registro, no project.crud, do template name baixado de origin. O
// project.crud vai para o git: a URL fica sem senha.
func versionOf(name string, origin remote.Remote) *manifest.Template {
	return &manifest.Template{Name: name, URL: origin.Public(), Path: origin.Path, Ref: origin.Ref, Commit: origin.Commit}
}

// originOf devolve de onde baixar o template do projeto m e o registro atual
// dele. name, se não for vazio, é o template a usar no lugar do registrado.
func originOf(m manifest.Manifest, name string) (remote.Remote, manifest.Template, error) {
	dir, err := Dir()
	if err != nil {
		return remote.Remote{}, manifest.Template{}, err
	}
	remotes, err := remote.Store{Dir: dir}.Remotes()
	if err != nil {
		return remote.Remote{}, manifest.Template{}, err
	}
	current := manifest.Template{}
	if m.Template != nil {
		current = *m.Template
	}
	if name != "" {
		origin, ok := remotes[name]
		if !ok {
			return remote.Remote{}, manifest.Template{}, fmt.Errorf("o template %q não foi baixado de um repositório git, e só esses têm versões; baixe-o com: crudding template pull <url> %s", name, name)
		}
		current.Name, current.URL, current.Path = name, origin.Public(), origin.Path
		return origin, current, nil
	}
	if m.Template == nil {
		if len(m.Packs) > 0 {
			packs := slices.Sorted(maps.Keys(m.Packs))
			return remote.Remote{}, manifest.Template{}, fmt.Errorf("o project.crud não diz de qual template este projeto veio; para pacotes registrados (%s), use --pack <pacote>, ou informe o template: crudding update --template <template> --from <versão>", strings.Join(packs, ", "))
		}
		return remote.Remote{}, manifest.Template{}, errors.New("o project.crud não diz de qual template este projeto veio; informe o template, baixado com crudding template pull, e a versão em que o projeto está: crudding update --template <template> --from <versão>")
	}
	origin := remote.Remote{URL: current.URL, Path: current.Path}
	if saved, ok := remotes[current.Name]; ok && saved.Public() == current.URL {
		origin.URL = saved.URL // pode ter as credenciais
	}
	return origin, current, nil
}

// ListedVersion é uma versão na lista do Versions.
type ListedVersion struct {
	Name    string `json:"name"`
	Commit  string `json:"commit"`
	Current bool   `json:"current"`
	Latest  bool   `json:"latest"`
}

// Versions lista as versões do template do projeto em root, da mais nova para a
// mais antiga. A atual e a mais nova estão sempre na lista, mesmo sem tag.
func Versions(root, name string) (manifest.Template, []ListedVersion, error) {
	m, err := manifest.Read(root)
	if err != nil {
		return manifest.Template{}, nil, err
	}
	origin, current, err := originOf(m, name)
	if err != nil {
		return manifest.Template{}, nil, err
	}
	return listRepoVersions(origin, current)
}

func listRepoVersions(origin remote.Remote, current manifest.Template) (manifest.Template, []ListedVersion, error) {
	repo, err := remote.Open(origin)
	if err != nil {
		return manifest.Template{}, nil, err
	}
	defer repo.Close()
	latest, err := repo.Latest(current.Ref)
	if err != nil {
		return manifest.Template{}, nil, err
	}
	tags, err := repo.Tags()
	if err != nil {
		return manifest.Template{}, nil, err
	}
	for _, version := range []remote.Version{{Name: current.Ref, Commit: current.Commit}, latest} {
		if version.Commit != "" && !slices.ContainsFunc(tags, func(tag remote.Version) bool { return tag.Commit == version.Commit }) {
			tags = append([]remote.Version{version}, tags...)
		}
	}
	list := []ListedVersion{}
	for _, tag := range tags {
		list = append(list, ListedVersion{tag.Name, tag.Commit, tag.Commit == current.Commit, tag.Commit == latest.Commit})
	}
	return current, list, nil
}

// UpdateProject leva o projeto em root para outra versão do template dele (ou de
// um pacote de comandos, com options.Pack), mais nova ou mais antiga: gera o
// projeto nas duas versões e aplica a diferença, mantendo o que o projeto mudou.
// É tudo ou nada, e o RollbackProject desfaz.
func UpdateProject(root string, options UpdateOptions) (ProjectUpdate, error) {
	if options.Pack != "" && options.Template != "" {
		return ProjectUpdate{}, errors.New("não use --template e --pack juntos")
	}
	if options.Pack != "" {
		return updatePack(root, options)
	}
	saved, err := manifest.Load(root)
	if err != nil {
		return ProjectUpdate{}, err
	}
	raw, err := manifest.Read(root)
	if err != nil {
		return ProjectUpdate{}, err
	}
	origin, current, err := originOf(raw, options.Template)
	if err != nil {
		return ProjectUpdate{}, err
	}
	from := options.From
	if from == "" {
		if from = current.Commit; from == "" {
			return ProjectUpdate{}, errors.New("informe com --from a versão do template em que o projeto está; veja as versões com: crudding update list --template " + options.Template)
		}
	}
	repo, err := remote.Open(origin)
	if err != nil {
		return ProjectUpdate{}, err
	}
	defer repo.Close()
	base, err := repo.Resolve(from)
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
		target, err = repo.Latest(current.Ref)
	} else {
		target, err = repo.Resolve(options.Version)
	}
	if err != nil {
		return ProjectUpdate{}, err
	}

	next := current
	next.Ref, next.Commit = target.Name, target.Commit
	update := ProjectUpdate{Template: current.Name, From: current.Version(), To: next.Version()}
	if raw.Template != nil && *raw.Template == current && (current.Commit == next.Commit || isLatest && repo.Contains(current.Commit, next.Commit)) {
		update.UpToDate, update.To = true, update.From
		return update, nil
	}

	packDirs, cleanupPacks, err := checkoutProjectPacks(raw, "")
	if err != nil {
		return ProjectUpdate{}, err
	}
	defer cleanupPacks()
	var m manifest.Manifest
	if len(packDirs) > 0 {
		cat, err := command.OpenCatalogWithPacks(root, packDirs)
		if err != nil {
			return ProjectUpdate{}, err
		}
		m, err = command.LoadWithCatalog(root, cat)
		cat.Close()
		if err != nil {
			return ProjectUpdate{}, err
		}
	} else {
		m, err = command.Load(root)
		if err != nil {
			return ProjectUpdate{}, err
		}
	}

	baseTree, baseManifest, theirsTree, theirsManifest, incompatible, outdated, err := generateBothWithPacks(repo, base.Commit, target.Commit, current.Name, m, readTargetHistory(root, target.Commit, m), packDirs, packDirs)
	if err != nil {
		return ProjectUpdate{}, err
	}
	migDir := migrationsDirFor(root, m)
	alignedBase, alignedTheirs := alignMigrations(root, migDir, baseTree, theirsTree)
	renamePaths(&baseManifest, alignedBase)
	renamePaths(&theirsManifest, alignedTheirs)
	changes, err := mergeProject(root, baseTree, theirsTree, baseManifest, m, theirsManifest)
	if err != nil {
		return ProjectUpdate{}, err
	}
	changes.warnings = append(changes.warnings, outdated...)
	keepMigrations(migDir, &changes)
	renames := renumberMigrations(root, migDir, &changes)
	merged, manifestConflicts, warnings := mergeManifest(baseManifest, m, theirsManifest, incompatible)
	preserveSharedInserts(&changes, m, theirsManifest, merged)
	if warn := warnDialectSwitch(root, migDir, m, merged); warn != "" {
		warnings = append(warnings, warn)
	}
	merged.Template = &next
	renamePaths(&merged, changes.renamed)
	renamePaths(&merged, renames)
	renamePaths(&merged, staleRenames(baseTree, theirsTree, merged))
	encoded, err := manifest.Encode(merged)
	if err != nil {
		return ProjectUpdate{}, err
	}
	changes.conflicts = append(changes.conflicts, manifestConflicts...)
	changes.warnings = append(append(changes.warnings, warnings...), droppedRecipes(changes.changes, merged)...)
	p, err := saveSnapshot(root, snapshot{From: m.Template, To: next, Changes: changes.changes, Before: saved, After: encoded})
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

// RollbackProject desfaz o último update feito nesta cópia do projeto. O que foi
// mudado depois dele fica, como num merge; nos trechos que o update também tinha
// mudado, force aceita o de antes do update e, sem ele, o erro é ErrConflicts.
func RollbackProject(root string, dryRun, force bool) (ProjectUpdate, error) {
	current, err := manifest.Load(root)
	if err != nil {
		return ProjectUpdate{}, err
	}
	m, err := command.Load(root)
	if err != nil {
		return ProjectUpdate{}, err
	}
	names, err := snapshots(root)
	if err != nil {
		return ProjectUpdate{}, err
	}
	if len(names) == 0 {
		return ProjectUpdate{}, errors.New("nenhum update para desfazer nesta cópia do projeto; para ir a outra versão do template: crudding update <versão>")
	}
	last := names[len(names)-1]
	saved, err := readSnapshot(root, last)
	if err != nil {
		return ProjectUpdate{}, err
	}
	if saved.Pack != "" {
		recorded, ok := m.Packs[saved.Pack]
		if !ok {
			return ProjectUpdate{}, fmt.Errorf("o último update guardado foi do pacote %s (%s), mas esse pacote não está mais registrado no project.crud (os comandos dele foram removidos); não há como desfazê-lo por rollback", saved.Pack, saved.To.Version())
		}
		if recorded != saved.To {
			return ProjectUpdate{}, fmt.Errorf("o último update guardado levou o pacote %s para %s, mas ele está em %s (o git trocou os arquivos?); para ir a outra versão: crudding update --pack %s <versão>", saved.Pack, saved.To.Version(), recorded.Version(), saved.Pack)
		}
	} else if m.Template == nil || *m.Template != saved.To {
		now := "outra"
		if m.Template != nil {
			now = m.Template.Version()
		}
		return ProjectUpdate{}, fmt.Errorf("o último update guardado levou o projeto para %s, mas ele está em %s (o git trocou os arquivos?); para ir a outra versão: crudding update <versão>", saved.To.Version(), now)
	}

	update := ProjectUpdate{Template: saved.To.Name, Pack: saved.Pack, From: saved.To.Version(), To: "antes do update"}
	if saved.From != nil {
		update.To = saved.From.Version()
	}
	base, theirs := tree{}, tree{}
	for _, item := range saved.Changes {
		base[item.Path], theirs[item.Path] = item.After, item.Before
	}
	decode := func(files manifest.Files) (manifest.Manifest, error) {
		m, err := manifest.Decode(files)
		if err != nil {
			return m, err
		}
		return command.Resolve(root, m)
	}
	baseManifest, err := decode(saved.After)
	if err != nil {
		return ProjectUpdate{}, fmt.Errorf("%s/%s: %w", manifest.UpdatesDir, last, err)
	}
	theirsManifest, err := decode(saved.Before)
	if err != nil {
		return ProjectUpdate{}, fmt.Errorf("%s/%s: %w", manifest.UpdatesDir, last, err)
	}
	changes, err := mergeProject(root, base, theirs, baseManifest, m, theirsManifest)
	if err != nil {
		return ProjectUpdate{}, err
	}
	migDir := migrationsDirFor(root, m)
	for _, item := range changes.changes {
		if !isMigrationIn(migDir, item.Path) || item.After != nil || strings.HasSuffix(item.Path, ".down.sql") {
			continue
		}
		if strings.HasSuffix(item.Path, ".up.sql") {
			down := strings.TrimSuffix(item.Path, ".up.sql") + ".down.sql"
			changes.warnings = append(changes.warnings, fmt.Sprintf("%s: o rollback apaga esta migração, que o update trouxe; se o banco já a aplicou, desfaça-a antes com %s", item.Path, down))
			continue
		}
		down := strings.TrimSuffix(item.Path, ".sql") + ".down.sql"
		if _, hasDown := base[down]; hasDown {
			changes.warnings = append(changes.warnings, fmt.Sprintf("%s: o rollback apaga esta migração, que o update trouxe; se o banco já a aplicou, desfaça-a antes com %s", item.Path, down))
		} else {
			changes.warnings = append(changes.warnings, fmt.Sprintf("%s: o rollback apaga esta migração, que o update trouxe; se o banco já a aplicou, desfaça-a antes no banco", item.Path))
		}
	}
	restored := saved.Before // byte a byte, se nada mudou depois do update
	if !current.Equal(saved.After) {
		merged, manifestConflicts, warnings := mergeManifest(baseManifest, m, theirsManifest, nil)
		if saved.Pack != "" {
			if merged.Packs == nil {
				merged.Packs = map[string]manifest.Template{}
			}
			if saved.From != nil {
				merged.Packs[saved.Pack] = *saved.From
			} else {
				delete(merged.Packs, saved.Pack)
			}
		} else {
			merged.Template = saved.From
		}
		if merged.Stack() != m.Stack() {
			for _, run := range m.Commands {
				if run.Line != "" && !baseManifest.Has(run.Key()) {
					changes.warnings = append(changes.warnings, fmt.Sprintf("%s: foi adicionado depois do update (%s), mas o rollback voltou para %s; confira o código ou refaça com crudding remove/add", run.Key(), m.Stack(), merged.Stack()))
				}
			}
		}
		if broken := rollbackBrokenRequires(m, merged); len(broken) > 0 {
			if !dryRun && !force {
				first := broken[0]
				return ProjectUpdate{}, fmt.Errorf("não dá para desfazer o update porque %s precisa de %q, que sairia no rollback; remova antes com: crudding remove %s (ou use crudding update <versão> para fazer downgrade)", first.owner, first.required, first.owner)
			}
			for _, dep := range broken {
				changes.warnings = append(changes.warnings, fmt.Sprintf("%s: precisa de %q, que saiu no rollback; confira o código ou remova com crudding remove %s", dep.owner, dep.required, dep.owner))
			}
		}
		renamePaths(&merged, changes.renamed)
		if restored, err = manifest.Encode(merged); err != nil {
			return ProjectUpdate{}, err
		}
		changes.conflicts = append(changes.conflicts, manifestConflicts...)
		changes.warnings = append(changes.warnings, warnings...)
	}
	changes.changes = append(changes.changes, manifestChanges(current, restored)...)
	update.describe(changes)
	if dryRun {
		return update, nil
	}
	if len(update.Conflicts) > 0 && !force {
		return update, ErrConflicts
	}
	p := patch.Patch{Deletes: []string{manifest.UpdatesDir + "/" + last}}
	if len(names) == 1 {
		p.Deletes = append(p.Deletes, snapshotIgnore)
	}
	return update, applyChanges(root, changes.changes, p)
}

// targetSnapshotHistory guarda os comandos que o projeto tinha quando esteve em
// targetCommit num update anterior: ao voltar para essa versão (downgrade),
// comandos que o projeto já tinha removido lá continuam removidos.
type targetSnapshotHistory struct {
	visited bool
	had     map[string]bool
}

func readTargetHistory(root, targetCommit string, ours manifest.Manifest) targetSnapshotHistory {
	names, err := snapshots(root)
	if err != nil || targetCommit == "" {
		return targetSnapshotHistory{}
	}
	had := map[string]bool{}
	visited := false
	for _, name := range names {
		saved, err := readSnapshot(root, name)
		if err != nil || saved.From == nil || saved.From.Commit != targetCommit {
			continue
		}
		before, err := manifest.Decode(saved.Before)
		if err != nil {
			continue
		}
		for _, run := range slices.Concat(before.Commands, ours.Commands) {
			had[run.Key()] = true
		}
		for key := range before.Lock {
			had[key] = true
		}
		visited = true
	}
	return targetSnapshotHistory{visited: visited, had: had}
}

// replayPlan controla quais remoções e adições do projeto ours são refeitas numa
// versão do template.
type replayPlan struct {
	allow     *replayTried // nil em base (permite todas); em theirs restringe ao que base tentou
	history   targetSnapshotHistory
	skipRem   map[string]bool
	skipAdd   map[string]bool
	keepLines map[string]bool // comandos do template base mantidos em theirs porque um comando de ours depende deles
	reapply   map[string]bool // nomes de comando do pacote a remover do template e reaplicar em base/theirs
}

type replayTried struct {
	removed map[string]bool
	added   map[string]bool
}

type replayFailures struct {
	removed map[string]error
	added   map[string]error
}

func (f replayFailures) empty() bool {
	return len(f.removed) == 0 && len(f.added) == 0
}

func (p replayPlan) allowsRemove(key string) bool {
	if p.allow == nil {
		return true
	}
	return p.allow.removed[key] || (p.history.visited && !p.history.had[key])
}

func (p replayPlan) allowsAdd(line string) bool {
	return p.allow == nil || p.allow.added[line] || p.keepLines[line]
}

// generateBoth gera o projeto nas versões base e theirs do template, cada uma
// com os comandos que o projeto ours executou por conta própria (ver generate):
// os que ele digitou e o template não tinha em base. Um comando que falha por
// receita antiga fica de fora das duas, e o código dele, como está (outdated);
// um que colide por once/conflicts com um comando novo do template (incompatible)
// continua em base e vira conflito no project.crud.
func generateBoth(repo *remote.Repo, base, theirs, templateName string, ours manifest.Manifest, history targetSnapshotHistory) (baseTree tree, baseManifest manifest.Manifest, theirsTree tree, theirsManifest manifest.Manifest, incompatible map[string]string, outdated []string, err error) {
	return generateBothWithPacks(repo, base, theirs, templateName, ours, history, nil, nil)
}

func generateBothWithPacks(repo *remote.Repo, base, theirs, templateName string, ours manifest.Manifest, history targetSnapshotHistory, basePacks, theirsPacks map[string]string) (baseTree tree, baseManifest manifest.Manifest, theirsTree tree, theirsManifest manifest.Manifest, incompatible map[string]string, outdated []string, err error) {
	return generateBothWithPacksAndReapply(repo, base, theirs, templateName, ours, history, basePacks, theirsPacks, nil)
}

func generateBothWithPacksAndReapply(repo *remote.Repo, base, theirs, templateName string, ours manifest.Manifest, history targetSnapshotHistory, basePacks, theirsPacks map[string]string, reapply map[string]bool) (baseTree tree, baseManifest manifest.Manifest, theirsTree tree, theirsManifest manifest.Manifest, incompatible map[string]string, outdated []string, err error) {
	skipRem, skipBaseAdd, skipTheirsAdd := map[string]bool{}, map[string]bool{}, map[string]bool{}
	keepLines, keepFailed := map[string]bool{}, map[string]bool{}
	keptNotices := map[string]bool{}
	incompatible = map[string]string{}
	for {
		var baseFailed, theirsFailed replayFailures
		var own replayTried
		var baseName string
		var customLayout map[string]string
		basePlan := replayPlan{skipRem: skipRem, skipAdd: skipBaseAdd, reapply: reapply}
		if baseTree, baseManifest, baseName, customLayout, own, baseFailed, err = generateWithPacks(repo, base, templateName, ours, basePlan, basePacks, nil); err != nil {
			return
		}
		theirsPlan := replayPlan{allow: &own, history: history, skipRem: skipRem, skipAdd: skipTheirsAdd, keepLines: keepLines, reapply: reapply}
		if theirsTree, theirsManifest, _, _, _, theirsFailed, err = generateWithPacks(repo, theirs, templateName, ours, theirsPlan, theirsPacks, customLayout, baseName); err != nil {
			return
		}
		if baseFailed.empty() && theirsFailed.empty() {
			return
		}
		for line, failure := range theirsFailed.added {
			if keepLines[line] {
				delete(keepLines, line)
				keepFailed[line] = true
				continue
			}
			_, failedInBase := baseFailed.added[line]
			if !failedInBase {
				if theirsKey, ok := conflictingTemplateCommand(failure, theirsManifest); ok {
					incompatible[line] = theirsKey
					skipTheirsAdd[line] = true
					continue
				}
				if dep, ok := removedTemplateDependency(failure, baseManifest, ours, theirsManifest); ok && !keepFailed[dep.Line] {
					if !keepLines[dep.Line] {
						keepLines[dep.Line] = true
						notice := fmt.Sprintf("%s: saiu do template, mas foi mantido no projeto porque %s depende dele", dep.Key(), line)
						if !keptNotices[notice] {
							keptNotices[notice] = true
							outdated = append(outdated, notice)
						}
					}
					continue
				}
				outdated = append(outdated, fmt.Sprintf("%s: não roda na versão nova do template (%v); o código dele ficou como estava", line, failure))
			}
			skipBaseAdd[line], skipTheirsAdd[line] = true, true
		}
		for line := range baseFailed.added {
			skipBaseAdd[line], skipTheirsAdd[line] = true, true
		}
		for key := range theirsFailed.removed {
			skipRem[key] = true
		}
		for key := range baseFailed.removed {
			skipRem[key] = true
		}
		slices.Sort(outdated)
	}
}

// removedTemplateDependency verifica se failure ocorreu porque um comando que
// existia no template base (e em ours) saiu em theirs, devolvendo o comando
// raiz correspondente para mantê-lo no projeto.
func removedTemplateDependency(failure error, base, ours, theirs manifest.Manifest) (manifest.Run, bool) {
	var missing *command.MissingRequirementError
	if !errors.As(failure, &missing) || theirs.Has(missing.Required) {
		return manifest.Run{}, false
	}
	root := rootTemplateCommand(base, missing.Required)
	if root.Line == "" || !ours.Has(root.Key()) || theirs.Has(root.Key()) {
		return manifest.Run{}, false
	}
	return root, true
}

func rootTemplateCommand(m manifest.Manifest, key string) manifest.Run {
	if idx := m.Find(key); idx >= 0 && m.Commands[idx].Line != "" && !m.Commands[idx].Replayed {
		return m.Commands[idx]
	}
	for _, run := range m.Commands {
		if !run.Replayed && slices.Contains(run.Uses, key) {
			if run.Line != "" {
				return run
			}
			if parent := rootTemplateCommand(m, run.Key()); parent.Line != "" {
				return parent
			}
		}
	}
	return manifest.Run{}
}

func conflictingTemplateCommand(failure error, theirs manifest.Manifest) (string, bool) {
	var incompat *command.IncompatibleCommandError
	if !errors.As(failure, &incompat) {
		return "", false
	}
	idx := theirs.Find(incompat.ExistingKey)
	if idx < 0 || theirs.Commands[idx].Replayed {
		return "", false
	}
	return incompat.ExistingKey, true
}

// generate cria, numa pasta temporária, o projeto como ele nasceria de commit: o
// mesmo caminho do Pull e do Use, com as duas trocas de nome. Depois refaz nele
// as remoções e adições que o projeto ours executou sobre o template, conforme
// plan: assim, o código que elas geraram também vai para a versão nova. As
// migrações delas ficam de fora, porque já podem ter sido aplicadas. Devolve o
// nome de origem no commit, as ações tentadas e as que falharam.
func generateWithPacks(repo *remote.Repo, commit, templateName string, ours manifest.Manifest, plan replayPlan, packOverrides, customLayout map[string]string, extraFrom ...string) (tree, manifest.Manifest, string, map[string]string, replayTried, replayFailures, error) {
	files, m, sourceName, computedLayout, tried, failed, err := generateAt(repo, commit, templateName, ours, plan, packOverrides, customLayout, extraFrom...)
	if err != nil {
		return nil, manifest.Manifest{}, "", nil, replayTried{}, replayFailures{}, fmt.Errorf("template no commit %.8s: %w", commit, err)
	}
	return files, m, sourceName, computedLayout, tried, failed, nil
}

func generateAt(repo *remote.Repo, commit, templateName string, ours manifest.Manifest, plan replayPlan, packOverrides, customLayout map[string]string, extraFrom ...string) (tree, manifest.Manifest, string, map[string]string, replayTried, replayFailures, error) {
	source, err := repo.Checkout(commit)
	if err != nil {
		return nil, manifest.Manifest{}, "", nil, replayTried{}, replayFailures{}, err
	}
	sourceName := readProjectName(source)
	tmp, err := os.MkdirTemp("", "crudding-update-*")
	if err != nil {
		return nil, manifest.Manifest{}, "", nil, replayTried{}, replayFailures{}, fmt.Errorf("criar pasta temporária: %w", err)
	}
	defer os.RemoveAll(tmp)
	saved, target := filepath.Join(tmp, "template"), filepath.Join(tmp, "projeto")
	// Vêm do project.crud e entram nos caminhos.
	for _, name := range []string{templateName, ours.Name} {
		if err := project.ValidateName(name); err != nil {
			return nil, manifest.Manifest{}, "", nil, replayTried{}, replayFailures{}, fmt.Errorf("%s: name %q: %w", manifest.FileName, name, err)
		}
	}
	if _, err := copyProject(source, saved, templateName, nil, extraFrom...); err != nil {
		return nil, manifest.Manifest{}, "", nil, replayTried{}, replayFailures{}, err
	}
	if _, err := copyProject(saved, target, ours.Name, nil); err != nil {
		return nil, manifest.Manifest{}, "", nil, replayTried{}, replayFailures{}, err
	}
	m, computedLayout, tried, failed, err := replayWithPacksAndLayout(target, ours, plan, packOverrides, customLayout)
	if err != nil {
		return nil, manifest.Manifest{}, "", nil, replayTried{}, replayFailures{}, err
	}
	// O que os comandos do projeto já guardam (migrações existentes) não muda:
	// fica de fora das duas versões, e o registro é o do projeto. Migrações novas
	// trazidas pela versão nova da receita entram normalmente.
	kept := preserveKeptMigrations(&m, ours)
	files, err := readTreeFiltered(target, kept)
	return files, m, sourceName, computedLayout, tried, failed, err
}

func readTreeFiltered(target string, skip map[string]bool) (tree, error) {
	files := tree{}
	err := filepath.WalkDir(target, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(target, name)
		if rel = filepath.ToSlash(rel); err != nil || isManifest(rel) || skip[rel] {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		content, err := os.ReadFile(name)
		files[rel] = &file{content, info.Mode().Perm()&0o100 != 0}
		return err
	})
	return files, err
}

// replayWithPacks desfaz em root os comandos do template que ours removeu e
// executa, cada uma sozinha, as linhas que ours digitou e root não tem (ver
// generate), devolvendo o manifesto de root com o que elas fizeram marcado.
func replayWithPacks(root string, ours manifest.Manifest, plan replayPlan, packOverrides map[string]string) (manifest.Manifest, replayTried, replayFailures, error) {
	m, _, tried, failed, err := replayWithPacksAndLayout(root, ours, plan, packOverrides, nil)
	return m, tried, failed, err
}

func replayWithPacksAndLayout(root string, ours manifest.Manifest, plan replayPlan, packOverrides, customLayout map[string]string) (manifest.Manifest, map[string]string, replayTried, replayFailures, error) {
	tried := replayTried{removed: map[string]bool{}, added: map[string]bool{}}
	failed := replayFailures{removed: map[string]error{}, added: map[string]error{}}
	m, err := replayRemovals(root, ours, plan, packOverrides, &tried, &failed)
	if err != nil {
		return manifest.Manifest{}, nil, replayTried{}, replayFailures{}, err
	}
	templateLayout := maps.Clone(m.Layout)
	if customLayout == nil && len(ours.Layout) > 0 {
		customLayout = map[string]string{}
		for key, value := range ours.Layout {
			if value != "" && value != templateLayout[key] {
				customLayout[key] = value
			}
		}
	}
	if len(customLayout) > 0 {
		if m.Layout == nil {
			m.Layout = map[string]string{}
		}
		maps.Copy(m.Layout, customLayout)
		if err := manifest.Write(root, m); err != nil {
			return manifest.Manifest{}, nil, replayTried{}, replayFailures{}, err
		}
	}
	m, err = replayAdditions(root, m, ours, plan, packOverrides, &tried, &failed)
	if err != nil {
		return manifest.Manifest{}, nil, replayTried{}, replayFailures{}, err
	}
	// Restaura o layout original do template no manifesto retornado para que o
	// mergeManifest continue enxergando base vs ours vs theirs corretamente.
	m.Layout = templateLayout
	return m, customLayout, tried, failed, nil
}

func replayRemovals(root string, ours manifest.Manifest, plan replayPlan, packOverrides map[string]string, tried *replayTried, failed *replayFailures) (manifest.Manifest, error) {
	catalog, err := command.OpenCatalogWithPacks(root, packOverrides)
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer catalog.Close()
	m, err := command.LoadWithCatalog(root, catalog)
	if err != nil {
		return manifest.Manifest{}, err
	}
	for index := len(m.Commands) - 1; index >= 0; index-- {
		run := m.Commands[index]
		key := run.Key()
		shouldReapply := run.Line != "" && plan.reapply[run.Command] && ours.Has(key)
		if !shouldReapply && (ours.Has(key) || !plan.allowsRemove(key)) {
			continue
		}
		if !shouldReapply {
			tried.removed[key] = true
			if plan.skipRem[key] {
				continue
			}
		}
		current, loadErr := command.LoadWithCatalog(root, catalog)
		if loadErr == nil && !current.Has(key) {
			continue
		}
		if _, removeErr := command.RemoveWithCatalog(root, catalog, run.Command, run.Name); removeErr != nil && !shouldReapply {
			failed.removed[key] = removeErr
		}
	}
	return command.LoadWithCatalog(root, catalog)
}

func replayAdditions(root string, m, ours manifest.Manifest, plan replayPlan, packOverrides map[string]string, tried *replayTried, failed *replayFailures) (manifest.Manifest, error) {
	own := map[string]bool{}
	for _, run := range m.Commands {
		own[run.Key()] = true
	}
	var steps []string
	for _, run := range ours.Commands {
		if run.Line == "" || own[run.Key()] || !plan.allowsAdd(run.Line) {
			continue
		}
		tried.added[run.Line] = true
		if !plan.skipAdd[run.Line] {
			steps = append(steps, run.Line)
		}
	}
	if len(steps) == 0 {
		return m, nil
	}
	catalog, err := command.OpenCatalogWithPacks(root, packOverrides)
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer catalog.Close()
	for _, line := range steps {
		tokens, err := manifest.SplitLine(line)
		if err == nil {
			_, err = command.Add(root, catalog, []command.Step{{Command: tokens[0], Args: tokens[1:]}})
		}
		if err != nil {
			failed.added[line] = err
		}
	}
	if m, err = command.LoadWithCatalog(root, catalog); err != nil {
		return manifest.Manifest{}, err
	}
	for index := range m.Commands {
		m.Commands[index].Replayed = !own[m.Commands[index].Key()]
	}
	return m, nil
}

func mergeProject(root string, base, theirs tree, baseManifest, ours, theirsManifest manifest.Manifest) (merge, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return merge{}, err
	}
	defer dir.Close()
	var extraLocks map[string]string
	if stack, ok := command.StackFor(root, ours.Language); ok {
		extraLocks = stack.Lockfiles
	}
	return mergeTrees(dir, base, theirs, droppedFiles(baseManifest, ours, theirsManifest), extraLocks)
}

// staleRenames são os caminhos que o registro de m ainda cita, mas que saíram do
// template no lugar de um arquivo parecido (ver similarity) que entrou e que
// ninguém registra. É o template que renomeou o arquivo à mão (git mv) sem que o
// lock dele acompanhasse: sem isso, o remove do comando deixaria o arquivo novo.
func staleRenames(base, theirs tree, m manifest.Manifest) map[string]string {
	cited := map[string]bool{}
	for _, run := range m.Commands {
		for _, rel := range slices.Concat(run.Files, run.Kept, run.Merged) {
			cited[rel] = true
		}
		for _, shared := range run.Shared {
			cited[shared.Path] = true
		}
		for _, insert := range run.Inserts {
			cited[insert.Path] = true
		}
		for _, merge := range run.Merges {
			cited[merge.Path] = true
		}
	}
	for _, value := range m.Layout {
		if value != "" && !strings.Contains(value, "{{") {
			cited[value] = true
		}
	}
	var gone, added []string
	for rel := range cited {
		if base[rel] != nil && theirs[rel] == nil && !isBinary(base[rel].Content) {
			gone = append(gone, rel)
		}
	}
	for rel, after := range theirs {
		if after != nil && base[rel] == nil && !cited[rel] && !isBinary(after.Content) {
			added = append(added, rel)
		}
	}
	slices.Sort(gone)
	slices.Sort(added)
	common := boilerplate(base, theirs)
	renamed := map[string]string{}
	taken := map[string]bool{}
	for _, old := range gone {
		best, score := "", 0.5
		for _, rel := range added {
			if current := similarity(base[old].Content, theirs[rel].Content, common); !taken[rel] && current > score {
				best, score = rel, current
			}
		}
		if best != "" {
			renamed[old], taken[best] = best, true
		}
	}
	return renamed
}

// parseMigrationNumber extrai prefixo ("", "V"), dígitos e o restante do nome
// ("_create_genre.up.sql" ou "__create_genre.sql").
func parseMigrationNumber(baseName string) (prefix string, n int, digits, rest string, ok bool) {
	raw, after, found := strings.Cut(baseName, "_")
	if !found {
		return "", 0, "", "", false
	}
	if cut, hasV := strings.CutPrefix(raw, "V"); hasV {
		prefix, raw = "V", cut
	}
	num, err := strconv.Atoi(raw)
	if err != nil {
		return "", 0, "", "", false
	}
	return prefix, num, raw, "_" + after, true
}

// migrationName é o nome de uma migração sem o número: "_create_genre.up.sql".
func migrationName(migDir, rel string) (string, bool) {
	if !isMigrationIn(migDir, rel) {
		return "", false
	}
	_, _, _, rest, ok := parseMigrationNumber(path.Base(rel))
	return rest, ok
}

// alignMigrations dá às migrações das duas versões do template o caminho que elas
// têm no projeto: um update anterior pode tê-las renumerado (renumberMigrations),
// ou a versão nova do template pode ter deslocado o número de uma migração ao
// remover outra anterior. Sem alinhar por lado, a migração deslocada pareceria
// removida e recriada (duplicada). Devolve os caminhos trocados em base e theirs.
func alignMigrations(root, migDir string, base, theirs tree) (map[string]string, map[string]string) {
	entries, _ := os.ReadDir(filepath.Join(root, filepath.FromSlash(migDir)))
	project := map[string][]string{} // o nome sem o número -> os caminhos
	for _, entry := range entries {
		rel := path.Join(migDir, entry.Name())
		if name, ok := migrationName(migDir, rel); ok && !entry.IsDir() {
			project[name] = append(project[name], rel)
		}
	}
	has := func(rel string) bool {
		_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		return err == nil
	}
	alignSide := func(side tree) map[string]string {
		aligned := map[string]string{}
		for rel := range side {
			name, ok := migrationName(migDir, rel)
			if !ok || has(rel) || len(project[name]) != 1 {
				continue
			}
			if to := project[name][0]; side[to] == nil {
				aligned[rel] = to
			}
		}
		for from, to := range aligned {
			side[to] = side[from]
			delete(side, from)
		}
		return aligned
	}
	alignedBase := alignSide(base)
	alignedTheirs := alignSide(theirs)

	// Se o projeto não tem o arquivo no disco (ex.: apagou após remover o CRUD),
	// ainda alinha theirs com base quando o mesmo nome só mudou de número.
	baseByName := map[string][]string{}
	for rel := range base {
		if name, ok := migrationName(migDir, rel); ok {
			baseByName[name] = append(baseByName[name], rel)
		}
	}
	extraTheirs := map[string]string{}
	for rel := range theirs {
		name, ok := migrationName(migDir, rel)
		if !ok || base[rel] != nil || len(baseByName[name]) != 1 {
			continue
		}
		if to := baseByName[name][0]; theirs[to] == nil {
			extraTheirs[rel] = to
		}
	}
	for from, to := range extraTheirs {
		theirs[to] = theirs[from]
		delete(theirs, from)
		alignedTheirs[from] = to
	}
	return alignedBase, alignedTheirs
}

// preserveSharedInserts mantém linhas avulsas (Each: true, como imports Go
// compartilhados por várias cópias de um comando) quando o template removeu a
// receita/exemplo, mas um comando que continua no projeto ainda é dono da linha.
func preserveSharedInserts(result *merge, ours, theirs, merged manifest.Manifest) {
	kept := map[string]bool{}
	for _, run := range merged.Commands {
		kept[run.Key()] = true
	}
	needed := map[string][]manifest.Insert{}
	for _, run := range ours.Commands {
		if !kept[run.Key()] || theirs.Has(run.Key()) {
			continue
		}
		for _, ins := range run.Inserts {
			if ins.Each {
				needed[ins.Path] = append(needed[ins.Path], ins)
			}
		}
	}
	if len(needed) == 0 {
		return
	}
	for index := range result.changes {
		item := &result.changes[index]
		inserts := needed[item.Path]
		if len(inserts) == 0 || item.Before == nil || item.After == nil {
			continue
		}
		after := item.After.Content
		changed := false
		for _, ins := range inserts {
			if _, at := patch.FindMarked(after, ins.Count, ins.Mark); at >= 0 {
				continue
			}
			beforeLines, at := patch.FindMarked(item.Before.Content, ins.Count, ins.Mark)
			if at < 0 {
				continue
			}
			after = restoreLines(item.Before.Content, after, beforeLines, at)
			changed = true
		}
		if changed {
			item.After = &file{Content: after, Exec: item.After.Exec}
		}
	}
}

// restoreLines recoloca block (que estava na linha at de before) em after, junto
// à linha vizinha mais próxima de before que ainda existe em after.
func restoreLines(before, after []byte, block []string, at int) []byte {
	eol := "\n"
	if isCRLF(after) {
		eol = "\r\n"
	}
	norm := func(raw []byte) ([]string, bool) {
		s := strings.ReplaceAll(string(raw), "\r\n", "\n")
		trailing := strings.HasSuffix(s, "\n")
		s = strings.TrimSuffix(s, "\n")
		if s == "" {
			return nil, trailing
		}
		return strings.Split(s, "\n"), trailing
	}
	beforeLines, _ := norm(before)
	afterLines, trailing := norm(after)
	insertAt := len(afterLines)
	found := false
	for i := at - 1; i >= 0; i-- {
		if strings.TrimSpace(beforeLines[i]) == "" {
			continue
		}
		if idx := slices.Index(afterLines, beforeLines[i]); idx >= 0 {
			insertAt = idx + 1
			found = true
			break
		}
	}
	if !found {
		for i := at + len(block); i < len(beforeLines); i++ {
			if strings.TrimSpace(beforeLines[i]) == "" {
				continue
			}
			if idx := slices.Index(afterLines, beforeLines[i]); idx >= 0 {
				insertAt = idx
				break
			}
		}
	}
	cleaned := make([]string, len(block))
	for i, line := range block {
		cleaned[i] = strings.TrimSuffix(line, "\r")
	}
	afterLines = slices.Insert(afterLines, insertAt, cleaned...)
	out := strings.Join(afterLines, eol)
	if trailing || len(afterLines) > 0 {
		out += eol
	}
	return []byte(out)
}

// migrationsDir é a pasta padrão das migrações, como na receita migration.
const migrationsDir = command.DefaultMigrationsDir

// IsMigration diz se rel é um arquivo na pasta padrão de migrações.
func IsMigration(rel string) bool { return isMigrationIn(migrationsDir, rel) }

func isMigrationIn(migDir, rel string) bool { return path.Dir(rel) == migDir }

func migrationsDirFor(root string, m manifest.Manifest) string {
	catalog, err := command.OpenInstalledCatalog(root)
	if err != nil {
		return command.MigrationsDirFor(nil, m)
	}
	defer catalog.Close()
	return command.MigrationsDirFor(catalog, m)
}

// keepMigrations tira do update as mudanças nas migrações que o projeto já tem:
// ela pode já ter sido aplicada, e trocá-la deixaria os bancos que a aplicaram
// diferentes dos novos, e apagá-la (numa versão mais antiga do template), o banco
// com uma tabela sem migração. Como no remove, ela fica, com um aviso. Se os dois
// lados a mudaram (o template passou a executar um comando do projeto, com outros
// campos), continua sendo um conflito: o código do comando iria para o do
// template, e a tabela não; mesmo com --force a migração fica a do projeto. As que
// o template cria entram.
func keepMigrations(migDir string, result *merge) {
	kept := map[string]bool{}
	renamedFrom := map[string]string{}
	for old, rel := range result.renamed {
		if isMigrationIn(migDir, old) || isMigrationIn(migDir, rel) {
			kept[old], kept[rel] = true, true // renomeada, seria aplicada de novo
			renamedFrom[rel] = old
		}
	}
	conflicting := map[string]bool{}
	for index := range result.conflicts {
		if old, ok := renamedFrom[result.conflicts[index].Path]; ok {
			result.conflicts[index].Path = old
		}
		if isMigrationIn(migDir, result.conflicts[index].Path) {
			result.conflicts[index].Migration = true
		}
		conflicting[result.conflicts[index].Path] = true
	}
	result.changes = slices.DeleteFunc(result.changes, func(item change) bool {
		if !isMigrationIn(migDir, item.Path) || item.Before == nil && !kept[item.Path] {
			return false
		}
		kept[item.Path] = true
		switch {
		case item.Before == nil:
			if old, ok := renamedFrom[item.Path]; ok && conflicting[old] {
				result.warnings = append(result.warnings, fmt.Sprintf("%s: mudou no projeto e no template; é uma migração e, mesmo com --force, fica a do projeto, porque o banco pode já tê-la aplicado. O código do comando vai para o do template: crie uma migração nova com o que ele mudou na tabela", old))
			}
		case item.After == nil:
			if _, wasRenamed := result.renamed[item.Path]; !wasRenamed {
				result.warnings = append(result.warnings, fmt.Sprintf("%s: saiu do template, mas é uma migração e ficou: o banco pode já tê-la aplicado. Se não aplicou, apague-a à mão", item.Path))
			}
		case conflicting[item.Path]:
			result.warnings = append(result.warnings, fmt.Sprintf("%s: mudou no projeto e no template; é uma migração e, mesmo com --force, fica a do projeto, porque o banco pode já tê-la aplicado. O código do comando vai para o do template: crie uma migração nova com o que ele mudou na tabela", item.Path))
		default:
			result.warnings = append(result.warnings, fmt.Sprintf("%s: mudou no template, mas é uma migração que o projeto já tem e não foi trocada: o banco pode já tê-la aplicado. Para levar a mudança, crie uma migração nova", item.Path))
		}
		return true
	})
	// Os avisos do merge dessas migrações (linhas juntadas) não valem mais.
	result.warnings = slices.DeleteFunc(result.warnings, func(warning string) bool {
		rel, _, _ := strings.Cut(warning, ": ")
		return kept[rel] && !strings.Contains(warning, "é uma migração")
	})
	for old, rel := range result.renamed {
		if kept[old] {
			delete(result.renamed, old)
			result.warnings = append(result.warnings, fmt.Sprintf("%s: o template a renomeou para %s, mas é uma migração e ficou com o nome antigo: com outro, ela seria aplicada de novo", old, rel))
		}
	}
}

// renumberMigrations dá às migrações que o update cria números depois das que o
// projeto já tem, se alguma delas não vier depois: duas com o mesmo número, ou uma
// nova antes da última aplicada, quebram a ferramenta de migração. Devolve os
// caminhos trocados.
func renumberMigrations(root, migDir string, result *merge) map[string]string {
	// A outra metade (up ou down) de uma que o projeto tem fica com o número dela.
	paired := func(rel string) bool {
		other := strings.TrimSuffix(rel, ".up.sql") + ".down.sql"
		if strings.HasSuffix(rel, ".down.sql") {
			other = strings.TrimSuffix(rel, ".down.sql") + ".up.sql"
		}
		_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(other)))
		return other != rel && err == nil
	}
	isNew := func(item change) bool {
		return item.Before == nil && item.After != nil && isMigrationIn(migDir, item.Path) && !paired(item.Path)
	}
	entries, _ := os.ReadDir(filepath.Join(root, filepath.FromSlash(migDir)))
	last := 0
	for _, entry := range entries {
		if _, n, _, _, ok := parseMigrationNumber(entry.Name()); ok {
			last = max(last, n)
		}
	}
	var numbers []int
	for _, item := range result.changes {
		if _, n, _, _, ok := parseMigrationNumber(path.Base(item.Path)); ok && isNew(item) {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	numbers = slices.Compact(numbers)
	if len(numbers) == 0 || numbers[0] > last {
		return nil
	}
	renames := map[string]string{}
	warned := map[int]bool{}
	for index, item := range result.changes {
		prefix, n, digits, rest, ok := parseMigrationNumber(path.Base(item.Path))
		if !ok || !isNew(item) {
			continue
		}
		name := fmt.Sprintf("%s%0*d%s", prefix, len(digits), last+1+slices.Index(numbers, n), rest)
		renames[item.Path] = path.Join(migDir, name)
		result.changes[index].Path = renames[item.Path]
		if !warned[n] {
			warned[n] = true
			migration, _, _ := strings.Cut(name, ".")
			result.warnings = append(result.warnings, fmt.Sprintf("%s/%s: veio do template com o número %s%s, que não vem depois das migrações do projeto; foi renumerada", migDir, migration, prefix, digits))
		}
	}
	slices.SortFunc(result.changes, func(a, b change) int { return strings.Compare(a.Path, b.Path) })
	return renames
}

// droppedRecipes avisa das receitas que o update apaga, mas que o projeto m
// executou.
func droppedRecipes(changes []change, m manifest.Manifest) []string {
	var warnings []string
	for _, item := range changes {
		dir, name := path.Split(item.Path)
		command, ok := strings.CutSuffix(name, ".crud")
		if item.After != nil || !ok || !strings.HasPrefix(dir, manifest.CommandsDir+"/") {
			continue
		}
		if slices.ContainsFunc(m.Commands, func(run manifest.Run) bool { return run.Command == command }) {
			warnings = append(warnings, fmt.Sprintf("%s: saiu do template, mas o projeto executou %s; o que ele criou continua e sai com crudding remove", item.Path, command))
		}
	}
	return warnings
}

type brokenDep struct {
	owner, required string
}

// rollbackBrokenRequires encontra comandos que continuam em merged (tipicamente
// adicionados após o update) mas dependem (requires) de algo que existia em m e
// sairia no rollback.
func rollbackBrokenRequires(m, merged manifest.Manifest) []brokenDep {
	ownerOf := func(key string) string {
		var find func(k string) string
		find = func(k string) string {
			for _, run := range m.Commands {
				if slices.Contains(run.Uses, k) {
					return find(run.Key())
				}
			}
			return k
		}
		return find(key)
	}
	var broken []brokenDep
	for _, run := range merged.Commands {
		idx := m.Find(run.Key())
		if idx < 0 {
			continue
		}
		for _, req := range m.Commands[idx].Requires {
			if m.Has(req) && !merged.Has(req) {
				dep := brokenDep{owner: ownerOf(run.Key()), required: req}
				if !slices.Contains(broken, dep) {
					broken = append(broken, dep)
				}
			}
		}
	}
	return broken
}

// warnDialectSwitch avisa quando o update trocou o banco SQL do projeto (ex.:
// mysql -> postgres), pois migrações já existentes continuam no dialeto antigo.
func warnDialectSwitch(root, migDir string, before, after manifest.Manifest) string {
	dbOf := func(m manifest.Manifest) string {
		for _, run := range m.Commands {
			if run.Command == "db" && run.Name != "" {
				return run.Name
			}
		}
		return ""
	}
	oldDB, newDB := dbOf(before), dbOf(after)
	if oldDB == "" || newDB == "" || oldDB == newDB {
		return ""
	}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(migDir)))
	if err != nil {
		return ""
	}
	hasSQL := slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return !e.IsDir() && strings.HasSuffix(e.Name(), ".sql")
	})
	if !hasSQL {
		return ""
	}
	return fmt.Sprintf("o banco mudou de %s para %s, mas as migrações existentes em %s/ continuam no dialeto %s e não foram alteradas; ajuste-as à mão se necessário", oldDB, newDB, migDir, oldDB)
}

// isManifest diz se rel guarda o manifesto, que é juntado à parte.
func isManifest(rel string) bool {
	return rel == manifest.FileName || rel == manifest.LockFile || rel == manifest.RunsDir || strings.HasPrefix(rel, manifest.RunsDir+"/")
}

// manifestChanges são as mudanças nos arquivos do manifesto.
func manifestChanges(before, after manifest.Files) []change {
	var changes []change
	paths := slices.AppendSeq(slices.Collect(maps.Keys(before)), maps.Keys(after))
	slices.Sort(paths)
	for _, rel := range slices.Compact(paths) {
		item := change{Path: rel}
		if content, ok := before[rel]; ok {
			item.Before = &file{Content: content}
		}
		if content, ok := after[rel]; ok {
			item.After = &file{Content: content}
		}
		if !item.Before.equal(item.After) {
			changes = append(changes, item)
		}
	}
	return changes
}

// describe resume as mudanças para o usuário, sem o lock.
func (u *ProjectUpdate) describe(changes merge) {
	for _, item := range changes.changes {
		switch {
		case isManifest(item.Path) && item.Path != manifest.FileName:
		case item.Before == nil:
			u.Created = append(u.Created, item.Path)
		case item.After == nil:
			u.Removed = append(u.Removed, item.Path)
		case !item.Before.equal(item.After):
			u.Modified = append(u.Modified, item.Path)
		}
	}
	u.Conflicts, u.Warnings = changes.conflicts, changes.warnings
}

// applyChanges grava as mudanças e p de uma vez; em qualquer erro, desfaz tudo.
func applyChanges(root string, changes []change, p patch.Patch) error {
	// O que sai vai primeiro: uma pasta pode dar lugar a um arquivo e vice-versa.
	removed := patch.Patch{Deletes: p.Deletes}
	p.Deletes = nil
	for _, item := range changes {
		switch {
		case item.After == nil:
			removed.Deletes = append(removed.Deletes, item.Path)
		case item.Before == nil:
			p.Files = append(p.Files, patch.File{Path: item.Path, Content: item.After.Content, Exec: item.After.Exec})
		default:
			rewrite := patch.Rewrite{Path: item.Path, Edit: func([]byte) ([]byte, error) { return item.After.Content, nil }}
			if item.After.Exec != item.Before.Exec {
				if rewrite.Mode = 0o644; item.After.Exec {
					rewrite.Mode = 0o755
				}
			}
			p.Rewrites = append(p.Rewrites, rewrite)
		}
	}
	var journal patch.Journal
	_, err := patch.Apply(root, removed, &journal)
	if err == nil {
		_, err = patch.Apply(root, p, &journal)
	}
	if err == nil {
		return nil
	}
	if rollbackErr := journal.Rollback(); rollbackErr != nil {
		err = errors.Join(err, fmt.Errorf("desfazer alterações: %w", rollbackErr))
	}
	return err
}

// snapshots lista os updates guardados no projeto, do mais antigo ao mais novo.
func snapshots(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(manifest.UpdatesDir)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("listar os updates: %w", err)
	}
	var names []string
	for _, entry := range entries { // em ordem alfabética
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// saveSnapshot devolve o patch que guarda saved no projeto.
func saveSnapshot(root string, saved snapshot) (patch.Patch, error) {
	names, err := snapshots(root)
	if err != nil {
		return patch.Patch{}, err
	}
	number := 0
	if len(names) > 0 {
		if _, err := fmt.Sscanf(names[len(names)-1], "%d.json", &number); err != nil {
			return patch.Patch{}, fmt.Errorf("nome inesperado em %s: %s", manifest.UpdatesDir, names[len(names)-1])
		}
	}
	content, err := json.Marshal(saved)
	if err != nil {
		return patch.Patch{}, err
	}
	p := patch.Patch{Files: []patch.File{{Path: fmt.Sprintf("%s/%04d.json", manifest.UpdatesDir, number+1), Content: content}}}
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(snapshotIgnore))); errors.Is(err, fs.ErrNotExist) {
		p.Files = append(p.Files, patch.File{Path: snapshotIgnore, Content: []byte("*\n")})
	}
	return p, nil
}

// readSnapshot lê um update guardado. O arquivo pode ter vindo com o projeto de
// outra pessoa: os caminhos são conferidos.
func readSnapshot(root, name string) (snapshot, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return snapshot{}, err
	}
	defer dir.Close()
	content, err := dir.ReadFile(filepath.FromSlash(manifest.UpdatesDir + "/" + name))
	if err != nil {
		return snapshot{}, fmt.Errorf("ler o update guardado: %w", err)
	}
	var saved snapshot
	if err := json.Unmarshal(content, &saved); err != nil {
		return snapshot{}, fmt.Errorf("%s/%s inválido: %w", manifest.UpdatesDir, name, err)
	}
	for _, item := range saved.Changes {
		if !fs.ValidPath(item.Path) || item.Path == "." || !filepath.IsLocal(filepath.FromSlash(item.Path)) ||
			isManifest(item.Path) || item.Path == manifest.UpdatesDir || strings.HasPrefix(item.Path, manifest.UpdatesDir+"/") {
			return snapshot{}, fmt.Errorf("%s/%s tem um caminho inválido: %q", manifest.UpdatesDir, name, item.Path)
		}
	}
	return saved, nil
}
