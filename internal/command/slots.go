package command

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/patch"
)

const (
	slotPrefix = "\x00CRUDDING_SLOT:"
	slotSuffix = "\x00"
)

func slotSentinel(name string) string {
	return slotPrefix + strings.TrimSpace(name) + slotSuffix
}

func hasSlotSentinel(content []byte) bool {
	return bytes.Contains(content, []byte(slotPrefix))
}

func parseSlotSentinel(line string) (indent, name string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, slotPrefix) || !strings.HasSuffix(trimmed, slotSuffix) {
		return "", "", false
	}
	indent = line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	name = strings.TrimSuffix(strings.TrimPrefix(trimmed, slotPrefix), slotSuffix)
	return indent, name, true
}

func slotNamesIn(content []byte) []string {
	var names []string
	for _, line := range strings.Split(string(content), "\n") {
		if _, name, ok := parseSlotSentinel(line); ok {
			appendNew(&names, name)
		}
	}
	return names
}

type slotContribution struct {
	runIndex int
	lines    []string
	unique   bool
}

type slottedTarget struct {
	rel      string
	rendered []byte
	existing bool
	shared   bool
}

// expandSlots substitui cada linha que contém apenas um sentinel de slot pelas
// linhas entregues pelos comandos ativos, preservando a indentação da linha do
// {{slot "..."}}. Slots vazios removem a linha sem deixar espaço sobrando.
// Também devolve as marcas (manifest.Insert) de cada comando por índice.
func expandSlots(rel string, content []byte, contribs map[string][]slotContribution) ([]byte, map[int][]manifest.Insert) {
	lines := strings.Split(string(content), "\n")
	out := make([]string, 0, len(lines))
	marks := map[int][]manifest.Insert{}
	for _, line := range lines {
		indent, name, ok := parseSlotSentinel(line)
		if !ok {
			out = append(out, line)
			continue
		}
		var emittedUnique []string
		for _, item := range contribs[name] {
			if item.unique {
				var claimed []string
				for _, text := range item.lines {
					if strings.TrimSpace(text) == "" || patch.HasLine(content, text) {
						continue
					}
					if !slices.ContainsFunc(claimed, func(other string) bool { return patch.SameLine(other, text) }) {
						claimed = append(claimed, text)
					}
					if !slices.ContainsFunc(emittedUnique, func(other string) bool { return patch.SameLine(other, text) }) {
						emittedUnique = append(emittedUnique, text)
						out = append(out, indent+text)
					}
				}
				if len(claimed) > 0 && item.runIndex >= 0 {
					marks[item.runIndex] = append(marks[item.runIndex], manifest.NewInserts(rel, claimed, true)...)
				}
				continue
			}
			if len(item.lines) == 0 {
				continue
			}
			for _, text := range item.lines {
				if text == "" {
					out = append(out, "")
				} else {
					out = append(out, indent+text)
				}
			}
			if item.runIndex >= 0 {
				marks[item.runIndex] = append(marks[item.runIndex], manifest.NewInserts(rel, item.lines, false)...)
			}
		}
	}
	return []byte(strings.Join(out, "\n")), marks
}

func (s *session) markSlotTouched(name string) {
	if s.touchedSlots == nil {
		s.touchedSlots = map[string]bool{}
	}
	s.touchedSlots[name] = true
}

func (s *session) markTargetTouched(rel string) {
	if s.touchedTargets == nil {
		s.touchedTargets = map[string]bool{}
	}
	s.touchedTargets[rel] = true
}

func (s *session) markAddedRun(key string) {
	if s.addedRuns == nil {
		s.addedRuns = map[string]bool{}
	}
	s.addedRuns[key] = true
}

// collectRunSlotsAndTargets coleta as entregas de slots e os arquivos com
// {{slot "..."}} de todas as execuções ativas em s.m.Commands.
func (s *session) collectRunSlotsAndTargets() (map[string][]slotContribution, []slottedTarget, error) {
	contribs := map[string][]slotContribution{}
	var targets []slottedTarget
	targetIndex := map[string]int{}

	addTarget := func(item slottedTarget) {
		if pos, exists := targetIndex[item.rel]; exists {
			// Um template fallback (shared: true, ex.: de um pacote) não substitui o
			// template explícito do projeto (base ou existing).
			if item.shared && !targets[pos].shared {
				return
			}
			targets[pos] = item
		} else {
			targetIndex[item.rel] = len(targets)
			targets = append(targets, item)
		}
	}
	for _, extra := range s.extraSlotTargets {
		addTarget(extra)
	}

	for runIdx, run := range s.m.Commands {
		if run.Err != nil || run.Lost {
			continue
		}
		recipe, err := s.catalog.Load(s.m.Language, run.Command)
		if err != nil {
			continue
		}
		values := runValues(recipe, run)
		if completed, err := recipe.complete(values, s.m, s.catalog); err == nil {
			values = completed
		}
		scope, err := s.scope(recipe, values)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", run.Key(), err)
		}

		for _, name := range sortedKeys(recipe.Slots) {
			slot := recipe.Slots[name]
			label := fmt.Sprintf("%s: slots[%q]", run.Key(), name)
			ok, err := scope.when(label, slot.When)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				continue
			}
			lines, err := scope.lines(label, slot.From, slot.Lines)
			if err != nil {
				return nil, nil, err
			}
			if len(lines) == 0 {
				continue
			}
			contribs[name] = append(contribs[name], slotContribution{
				runIndex: runIdx,
				lines:    lines,
				unique:   slot.Unique,
			})
		}

		for index, file := range recipe.Files {
			if file.Raw {
				continue
			}
			label := fmt.Sprintf("%s: files[%d]", run.Key(), index)
			ok, err := scope.when(label, file.When)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				continue
			}
			found, err := collectSlottedFiles(scope, label, file)
			if err != nil {
				return nil, nil, err
			}
			for _, item := range found {
				addTarget(item)
			}
		}
	}
	return contribs, targets, nil
}

// activeSlottedPaths devolve o conjunto de caminhos gerenciados por templates
// com {{slot "..."}} (ativos ou em extraSlotTargets).
func (s *session) activeSlottedPaths() map[string]bool {
	paths := map[string]bool{}
	if s.catalog == nil {
		cat, err := OpenCatalog(s.root)
		if err != nil {
			return paths
		}
		defer cat.Close()
		s.catalog = cat
		defer func() { s.catalog = nil }()
	}
	_, targets, err := s.collectRunSlotsAndTargets()
	if err != nil {
		return paths
	}
	for _, t := range targets {
		paths[t.rel] = true
	}
	return paths
}

// collectRemovedExistingTargets captura os templates com Existing: true das
// execuções que vão sair em targets, para re-renderizar o arquivo sem os slots
// delas caso nenhuma outra execução ativa continue dona do template. Also marca
// os slots e alvos afetados.
func (s *session) collectRemovedExistingTargets(removing []string) {
	if s.catalog == nil {
		return
	}
	for _, run := range s.m.Commands {
		if !slices.Contains(removing, run.Key()) {
			continue
		}
		for _, ins := range run.Inserts {
			s.markTargetTouched(ins.Path)
		}
		if run.Err != nil || run.Lost {
			continue
		}
		recipe, err := s.catalog.Load(s.m.Language, run.Command)
		if err != nil {
			continue
		}
		values := runValues(recipe, run)
		if completed, err := recipe.complete(values, s.m, s.catalog); err == nil {
			values = completed
		}
		scope, err := s.scope(recipe, values)
		if err != nil {
			continue
		}
		for _, name := range sortedKeys(recipe.Slots) {
			slot := recipe.Slots[name]
			if ok, err := scope.when("slots", slot.When); err == nil && ok {
				s.markSlotTouched(name)
			}
		}
		for index, file := range recipe.Files {
			if file.Raw || !file.Existing {
				continue
			}
			label := fmt.Sprintf("%s: files[%d]", run.Key(), index)
			if ok, err := scope.when(label, file.When); err != nil || !ok {
				continue
			}
			found, err := collectSlottedFiles(scope, label, file)
			if err != nil {
				continue
			}
			for _, item := range found {
				s.markTargetTouched(item.rel)
				s.extraSlotTargets = append(s.extraSlotTargets, item)
			}
		}
	}
}

// syncSlots re-renderiza os arquivos criados a partir de templates que usam
// {{slot "..."}} com as entregas atuais de todos os comandos ativos.
func (s *session) syncSlots() error {
	if s.replay {
		return nil
	}
	if s.catalog == nil {
		cat, err := OpenCatalog(s.root)
		if err != nil {
			return err
		}
		defer cat.Close()
		s.catalog = cat
		defer func() { s.catalog = nil }()
	}

	contribs, targets, err := s.collectRunSlotsAndTargets()
	if err != nil {
		return err
	}

	definedSlots := map[string]bool{}
	for _, target := range targets {
		for _, name := range slotNamesIn(target.rendered) {
			definedSlots[name] = true
		}
	}
	if !s.isRemove {
		for _, name := range sortedKeys(s.touchedSlots) {
			if len(contribs[name]) > 0 && !definedSlots[name] {
				return fmt.Errorf("slot %q não encontrado em nenhum template ativo", name)
			}
		}
	}

	if len(targets) == 0 {
		return nil
	}

	var p patch.Patch
	for _, target := range targets {
		shouldSync := s.touchedTargets[target.rel]
		if !shouldSync {
			for _, name := range slotNamesIn(target.rendered) {
				if s.touchedSlots[name] {
					shouldSync = true
					break
				}
			}
		}
		if !shouldSync {
			continue
		}

		abs := filepath.Join(s.root, filepath.FromSlash(target.rel))
		current, readErr := os.ReadFile(abs)
		if readErr != nil {
			if os.IsNotExist(readErr) && !s.isRemove {
				return fmt.Errorf("%s não existe; crie o arquivo ou acerte o layout no project.crud", target.rel)
			}
			continue
		}

		// Se uma execução anterior (não adicionada nesta sessão) teve sua receita
		// alterada no disco sem update, preserva as linhas exatas que o lock dela
		// registrou no arquivo atual.
		adjusted := adjustLockedContribs(target.rel, current, contribs, s.m.Commands, s.addedRuns)

		// Se alguma execução restante está com a receita ilegível (run.Err != nil),
		// preserva também as linhas marcadas por ela em target.rel.
		adjusted = preserveUnreadableRunLines(target.rel, target.rendered, current, adjusted, s.m.Commands)

		expanded, marks := expandSlots(target.rel, target.rendered, adjusted)
		for runIdx, insList := range marks {
			if runIdx >= 0 && runIdx < len(s.m.Commands) && s.addedRuns[s.m.Commands[runIdx].Key()] {
				s.m.Commands[runIdx].Inserts = slices.DeleteFunc(s.m.Commands[runIdx].Inserts, func(ins manifest.Insert) bool {
					return ins.Path == target.rel
				})
				s.m.Commands[runIdx].Inserts = append(s.m.Commands[runIdx].Inserts, insList...)
			}
		}

		if s.m.Language == "go" && strings.HasSuffix(target.rel, ".go") {
			expanded = formatGo(expanded)
		}
		if bytes.Equal(current, expanded) {
			continue
		}
		next := expanded
		p.Rewrites = append(p.Rewrites, patch.Rewrite{
			Path: target.rel,
			Edit: func([]byte) ([]byte, error) { return next, nil },
		})
	}
	if len(p.Rewrites) == 0 {
		return nil
	}
	applied, err := patch.Apply(s.root, p, &s.journal)
	if err != nil {
		return err
	}
	s.result.add(applied)
	return nil
}

// adjustLockedContribs mantém, para execuções antigas que já têm marcas no lock,
// as linhas reais do arquivo caso a receita tenha mudado no disco fora de um update.
func adjustLockedContribs(rel string, current []byte, contribs map[string][]slotContribution, runs []manifest.Run, addedRuns map[string]bool) map[string][]slotContribution {
	if len(current) == 0 {
		return contribs
	}
	out := make(map[string][]slotContribution, len(contribs))
	for name, list := range contribs {
		copied := slices.Clone(list)
		for i, item := range copied {
			if item.unique || item.runIndex < 0 || item.runIndex >= len(runs) {
				continue
			}
			run := runs[item.runIndex]
			if addedRuns[run.Key()] {
				continue
			}
			var locked []manifest.Insert
			for _, ins := range run.Inserts {
				if !ins.Each && ins.Path == rel {
					locked = append(locked, ins)
				}
			}
			if len(locked) != 1 {
				continue
			}
			if len(item.lines) == locked[0].Count && patch.Mark(item.lines...) == locked[0].Mark {
				continue
			}
			if diskLines, at := patch.FindMarked(current, locked[0].Count, locked[0].Mark); at >= 0 {
				_, dedented := dedent(diskLines)
				copied[i].lines = dedented
			}
		}
		out[name] = copied
	}
	return out
}

// preserveUnreadableRunLines preserva linhas de execuções restantes cuja receita
// sumiu ou falhou (run.Err != nil), encaixando-as no último slot do template.
func preserveUnreadableRunLines(rel string, rendered, current []byte, contribs map[string][]slotContribution, runs []manifest.Run) map[string][]slotContribution {
	slots := slotNamesIn(rendered)
	if len(slots) == 0 || len(current) == 0 {
		return contribs
	}
	lastSlot := slots[len(slots)-1]
	firstSlot := slots[0]
	var extraFirst, extraLast []slotContribution
	for _, run := range runs {
		if run.Err == nil {
			continue
		}
		for _, ins := range run.Inserts {
			if ins.Path != rel {
				continue
			}
			diskLines, at := patch.FindMarked(current, ins.Count, ins.Mark)
			if at < 0 {
				continue
			}
			_, dedented := dedent(diskLines)
			if ins.Each {
				extraFirst = append(extraFirst, slotContribution{runIndex: -1, lines: dedented, unique: true})
			} else {
				extraLast = append(extraLast, slotContribution{runIndex: -1, lines: dedented})
			}
		}
	}
	if len(extraFirst)+len(extraLast) == 0 {
		return contribs
	}
	out := make(map[string][]slotContribution, len(contribs)+2)
	for k, v := range contribs {
		out[k] = slices.Clone(v)
	}
	if len(extraFirst) > 0 {
		out[firstSlot] = append(out[firstSlot], extraFirst...)
	}
	if len(extraLast) > 0 {
		out[lastSlot] = append(out[lastSlot], extraLast...)
	}
	return out
}

// populateReplaySlotMarks calcula em memória (sem tocar no disco) as marcas de
// slots para execuções reconstruídas sem lock durante command.Load.
func (s *session) populateReplaySlotMarks(fromLock map[string]bool) {
	if s.catalog == nil {
		return
	}
	contribs, targets, err := s.collectRunSlotsAndTargets()
	if err != nil {
		return
	}
	for _, target := range targets {
		_, marks := expandSlots(target.rel, target.rendered, contribs)
		for runIdx, insList := range marks {
			if runIdx < 0 || runIdx >= len(s.m.Commands) {
				continue
			}
			key := s.m.Commands[runIdx].Key()
			if fromLock[key] {
				continue
			}
			s.m.Commands[runIdx].Inserts = append(s.m.Commands[runIdx].Inserts, insList...)
		}
	}
}

// slottedTemplateFor devolve o conteúdo renderizado (ainda com os sentinels de
// slot) do template ativo que gera rel, se houver.
func (s *session) slottedTemplateFor(rel string) ([]byte, bool) {
	if s.catalog == nil {
		cat, err := OpenCatalog(s.root)
		if err != nil {
			return nil, false
		}
		defer cat.Close()
		s.catalog = cat
		defer func() { s.catalog = nil }()
	}
	_, targets, err := s.collectRunSlotsAndTargets()
	if err != nil {
		return nil, false
	}
	for _, t := range targets {
		if t.rel == rel {
			return t.rendered, true
		}
	}
	return nil, false
}

func runValues(recipe Recipe, run manifest.Run) map[string]string {
	values := map[string]string{}
	for k, v := range run.Args {
		values[k] = v
	}
	if nameArg, ok := recipe.NameArg(); ok && run.Name != "" {
		values[nameArg.Name] = run.Name
	}
	return values
}

func collectSlottedFiles(scope *scope, label string, file File) ([]slottedTarget, error) {
	from, err := scope.render(label+".from", file.From)
	if err != nil {
		return nil, err
	}
	if !fs.ValidPath(from) {
		return nil, nil
	}
	info, err := fs.Stat(scope.recipe.templates, from)
	if err != nil {
		return nil, nil
	}
	if !info.IsDir() {
		raw, err := scope.raw(from)
		if err != nil || !bytes.Contains(raw, []byte("slot")) {
			return nil, nil
		}
		to, err := scope.path(label+".to", file.To)
		if err != nil {
			return nil, err
		}
		rendered, err := scope.file(from)
		if err != nil {
			return nil, err
		}
		if !hasSlotSentinel(rendered) {
			return nil, nil
		}
		return []slottedTarget{{rel: to, rendered: rendered, existing: file.Existing, shared: file.Shared}}, nil
	}

	to, err := scope.render(label+".to", file.To)
	if err != nil {
		return nil, err
	}
	var out []slottedTarget
	err = fs.WalkDir(scope.recipe.templates, from, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !entry.Type().IsRegular() {
			return err
		}
		rel, rendered := strings.CutSuffix(path.Join(to, strings.TrimPrefix(name, from)), ".tmpl")
		if !rendered {
			return nil
		}
		raw, err := scope.raw(name)
		if err != nil || !bytes.Contains(raw, []byte("slot")) {
			return nil
		}
		if err := checkPath(rel); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		content, err := scope.file(name)
		if err != nil {
			return err
		}
		if hasSlotSentinel(content) {
			out = append(out, slottedTarget{rel: rel, rendered: content, existing: file.Existing, shared: file.Shared})
		}
		return nil
	})
	return out, err
}
