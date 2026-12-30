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

type slotLine struct {
	text   string
	unique bool
}

// expandSlots substitui cada linha que contém apenas um sentinel de slot pelas
// linhas entregues pelos comandos ativos, preservando a indentação da linha do
// {{slot "..."}}. Slots vazios removem a linha sem deixar espaço sobrando.
func expandSlots(content []byte, slots map[string][]slotLine) []byte {
	lines := strings.Split(string(content), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, slotPrefix) || !strings.HasSuffix(trimmed, slotSuffix) {
			out = append(out, line)
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(trimmed, slotPrefix), slotSuffix)
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		for _, item := range slots[name] {
			if item.unique && patch.HasLine(content, item.text) {
				continue
			}
			if item.text == "" {
				out = append(out, "")
			} else {
				out = append(out, indent+item.text)
			}
		}
	}
	return []byte(strings.Join(out, "\n"))
}

type slottedTarget struct {
	rel      string
	rendered []byte
}

// syncSlots re-renderiza os arquivos criados a partir de templates que usam
// {{slot "..."}} com as entregas atuais de todos os comandos ativos.
func (s *session) syncSlots() error {
	if s.replay || s.catalog == nil {
		return nil
	}
	slotLines := map[string][]slotLine{}
	var targets []slottedTarget
	targetIndex := map[string]int{}

	for _, run := range s.m.Commands {
		if run.Err != nil || run.Lost {
			continue
		}
		recipe, err := s.catalog.Load(s.m.Language, run.Command)
		if err != nil {
			continue
		}
		values := runValues(recipe, run)
		if completed, err := recipe.complete(values, s.m); err == nil {
			values = completed
		}
		scope, err := s.scope(recipe, values)
		if err != nil {
			return fmt.Errorf("%s: %w", run.Key(), err)
		}

		// 1. Coleta as entregas de slots deste comando.
		for _, name := range sortedKeys(recipe.Slots) {
			slot := recipe.Slots[name]
			label := fmt.Sprintf("%s: slots[%q]", run.Key(), name)
			ok, err := scope.when(label, slot.When)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			lines, err := scope.lines(label, slot.From, slot.Lines)
			if err != nil {
				return err
			}
			for _, line := range lines {
				if slot.Unique {
					if strings.TrimSpace(line) == "" || slices.ContainsFunc(slotLines[name], func(other slotLine) bool { return patch.SameLine(other.text, line) }) {
						continue
					}
				}
				slotLines[name] = append(slotLines[name], slotLine{text: line, unique: slot.Unique})
			}
		}

		// 2. Coleta os arquivos cujos templates usam {{slot "..."}}.
		for index, file := range recipe.Files {
			if file.Raw {
				continue
			}
			label := fmt.Sprintf("%s: files[%d]", run.Key(), index)
			ok, err := scope.when(label, file.When)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			found, err := collectSlottedFiles(scope, label, file)
			if err != nil {
				return err
			}
			for _, item := range found {
				if pos, exists := targetIndex[item.rel]; exists {
					targets[pos] = item
				} else {
					targetIndex[item.rel] = len(targets)
					targets = append(targets, item)
				}
			}
		}
	}

	if len(targets) == 0 {
		return nil
	}

	var p patch.Patch
	for _, target := range targets {
		abs := filepath.Join(s.root, filepath.FromSlash(target.rel))
		current, err := os.ReadFile(abs)
		if err != nil {
			continue // arquivo removido ou não presente em disco
		}
		expanded := expandSlots(target.rendered, slotLines)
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
		return []slottedTarget{{rel: to, rendered: rendered}}, nil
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
			out = append(out, slottedTarget{rel: rel, rendered: content})
		}
		return nil
	})
	return out, err
}
