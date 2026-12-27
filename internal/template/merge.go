package template

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/sinueh/crudding/internal/manifest"
)

// file é o conteúdo de um arquivo de uma das versões. nil é arquivo ausente.
type file struct {
	Content []byte `json:"content"`
	Exec    bool   `json:"exec,omitempty"`
}

func (f *file) equal(other *file) bool {
	if f == nil || other == nil {
		return f == other
	}
	return f.Exec == other.Exec && bytes.Equal(f.Content, other.Content)
}

type tree map[string]*file

// change é o que muda num arquivo do projeto.
type change struct {
	Path   string `json:"path"`
	Before *file  `json:"before"`
	After  *file  `json:"after"`
}

// merge é o resultado de levar ao projeto o que mudou entre duas versões.
type merge struct {
	changes   []change
	conflicts []string
	warnings  []string
}

// oursLabel marca o lado do projeto nos conflitos.
const oursLabel = "projeto"

// mergeTrees leva ao projeto em root as mudanças de base para theirs, arquivo por
// arquivo, sem gravar nada. O que só o projeto mudou fica como está. dropped são
// os arquivos de comandos que o projeto removeu: se não estão lá, não voltam.
func mergeTrees(root *os.Root, base, theirs tree, dropped []string, theirsLabel string) (merge, error) {
	var result merge
	warn := func(format string, args ...any) {
		result.warnings = append(result.warnings, fmt.Sprintf(format, args...))
	}
	paths := slices.AppendSeq(slices.Collect(maps.Keys(base)), maps.Keys(theirs))
	slices.Sort(paths)
	for _, rel := range slices.Compact(paths) {
		before, after := base[rel], theirs[rel]
		if before.equal(after) {
			continue
		}
		ours, err := readFile(root, rel)
		if err != nil {
			return merge{}, err
		}
		merged := after
		switch {
		case ours.equal(before):
		case ours.equal(after):
			continue
		case ours == nil:
			if after != nil && !slices.Contains(dropped, rel) {
				warn("%s: mudou no template, mas foi apagado do projeto; continua apagado", rel)
			}
			continue
		case after == nil:
			warn("%s: saiu do template, mas foi alterado no projeto; não foi apagado", rel)
			continue
		default:
			if before == nil {
				before = &file{Exec: ours.Exec} // criado dos dois lados
			}
			merged = &file{Content: after.Content, Exec: ours.Exec}
			if after.Exec != before.Exec {
				merged.Exec = after.Exec
			}
			switch {
			case bytes.Equal(ours.Content, before.Content), bytes.Equal(ours.Content, after.Content):
			case bytes.Equal(before.Content, after.Content):
				merged.Content = ours.Content
			case isBinary(ours.Content) || isBinary(before.Content) || isBinary(after.Content):
				merged.Content = ours.Content
				warn("%s: é binário e mudou no projeto e no template; ficou o do projeto", rel)
			case hasConflict(ours) && !hasConflict(before): // no rollback, before é o resultado do update
				return merge{}, fmt.Errorf("%s ainda tem conflitos do último update; resolva-os ou desfaça com: crudding update rollback", rel)
			default:
				var conflict bool
				if merged.Content, conflict, err = mergeText(before.Content, ours.Content, after.Content, theirsLabel); err != nil {
					return merge{}, fmt.Errorf("juntar %s: %w", rel, err)
				}
				if conflict {
					result.conflicts = append(result.conflicts, rel)
				}
			}
			if merged.equal(ours) {
				continue
			}
		}
		result.changes = append(result.changes, change{rel, ours, merged})
	}
	return result, nil
}

func hasConflict(f *file) bool { return bytes.Contains(f.Content, []byte("<<<<<<< "+oursLabel+"\n")) }

// readFile lê um arquivo do projeto; nil se ele não existe. Links para fora do
// projeto são recusados pelo os.Root.
func readFile(root *os.Root, rel string) (*file, error) {
	name := filepath.FromSlash(rel)
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ler %s: %w", rel, err)
	}
	if info.IsDir() {
		return nil, nil // o patch.Apply recusa se ela não ficar vazia
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s não é um arquivo comum no projeto, mas é no template; mova-o e tente de novo", rel)
	}
	content, err := root.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("ler %s: %w", rel, err)
	}
	return &file{content, info.Mode().Perm()&0o100 != 0}, nil
}

// mergeText faz o merge de três vias com o git. Onde os dois lados mudaram o
// mesmo trecho, ficam os dois, entre as marcas de conflito.
func mergeText(base, ours, theirs []byte, theirsLabel string) (merged []byte, conflict bool, err error) {
	dir, err := os.MkdirTemp("", "crudding-merge-*")
	if err != nil {
		return nil, false, fmt.Errorf("criar pasta temporária: %w", err)
	}
	defer os.RemoveAll(dir)
	for name, content := range map[string][]byte{"base": base, "ours": ours, "theirs": theirs} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			return nil, false, err
		}
	}
	cmd := exec.Command("git", "-c", "merge.conflictStyle=merge", "merge-file", "-p", "-q", "-L", oursLabel, "-L", "base", "-L", theirsLabel, "ours", "base", "theirs")
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	merged, err = cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() < 128 { // o número de conflitos
		return merged, true, nil
	}
	if err != nil {
		return nil, false, errors.Join(err, errors.New(strings.TrimSpace(stderr.String())))
	}
	return merged, false, nil
}

// mergeManifest leva ao project.crud do projeto as mudanças de base para theirs.
// Os comandos que só o projeto executou continuam, depois dos do template.
func mergeManifest(base, ours, theirs manifest.Manifest) (manifest.Manifest, []string) {
	var warnings []string
	pick := func(field, base, ours, theirs string) string {
		switch {
		case base == theirs, ours == theirs:
			return ours
		case ours == base:
			return theirs
		}
		warnings = append(warnings, fmt.Sprintf("%s: %s mudou no projeto e no template; ficou o do projeto (no template: %q)", manifest.FileName, field, theirs))
		return ours
	}
	merged := ours
	merged.Language = pick("language", base.Language, ours.Language, theirs.Language)
	merged.Runtime = pick("runtime", base.Runtime, ours.Runtime, theirs.Runtime)
	merged.Framework = pick("framework", base.Framework, ours.Framework, theirs.Framework)
	merged.Architecture = pick("architecture", base.Architecture, ours.Architecture, theirs.Architecture)

	merged.Layout = maps.Clone(ours.Layout)
	if merged.Layout == nil {
		merged.Layout = map[string]string{}
	}
	keys := slices.AppendSeq(slices.Collect(maps.Keys(base.Layout)), maps.Keys(theirs.Layout))
	slices.Sort(keys)
	for _, key := range slices.Compact(keys) {
		if value := pick("layout."+key, base.Layout[key], ours.Layout[key], theirs.Layout[key]); value != "" {
			merged.Layout[key] = value
		} else {
			delete(merged.Layout, key)
		}
	}

	merged.Ignore = mergeList(base.Ignore, ours.Ignore, theirs.Ignore)

	// Só os comandos que alguém digitou: os outros vêm com eles.
	find := func(m manifest.Manifest, key string) *manifest.Run {
		if index := m.Find(key); index >= 0 && m.Commands[index].Line != "" {
			return &m.Commands[index]
		}
		return nil
	}
	merged.Commands = nil
	changed := func(key string) {
		warnings = append(warnings, fmt.Sprintf("%s: %s mudou no projeto e no template; ficou o do projeto", manifest.FileName, key))
	}
	for _, run := range theirs.Commands {
		if run.Line == "" {
			continue
		}
		before, current := find(base, run.Key()), find(ours, run.Key())
		switch {
		case current == nil && before != nil: // o projeto removeu
			continue
		case current == nil, before != nil && sameRun(*before, *current):
		case sameRun(*current, run):
		case before != nil && sameRun(*before, run):
			run = *current
		default:
			changed(run.Key())
			run = *current
		}
		merged.Commands = append(merged.Commands, run)
	}
	for _, run := range ours.Commands {
		if run.Line == "" || find(theirs, run.Key()) != nil {
			continue
		}
		if before := find(base, run.Key()); before != nil {
			if sameRun(*before, run) { // saiu do template
				continue
			}
			changed(run.Key())
		}
		merged.Commands = append(merged.Commands, run)
	}
	mergeRecords(&merged, base, ours, theirs)
	return merged, warnings
}

// sameRun diz se os dois são o mesmo comando com os mesmos argumentos, mesmo que
// escritos de outro jeito.
func sameRun(a, b manifest.Run) bool {
	return a.Line == b.Line || a.Err == nil && b.Err == nil && a.Key() == b.Key() && maps.Equal(a.Args, b.Args)
}

// mergeList leva a ours o que entrou e saiu de base para theirs.
func mergeList(base, ours, theirs []string) []string {
	merged := slices.DeleteFunc(slices.Clone(ours), func(item string) bool {
		return slices.Contains(base, item) && !slices.Contains(theirs, item)
	})
	for _, item := range theirs {
		if !slices.Contains(base, item) && !slices.Contains(merged, item) {
			merged = append(merged, item)
		}
	}
	return merged
}

// mergeRecords junta o que cada comando de merged fez nos dois lados e acrescenta,
// antes dele, as peças que ele usou.
func mergeRecords(merged *manifest.Manifest, base, ours, theirs manifest.Manifest) {
	find := func(m manifest.Manifest, key string) manifest.Run {
		if index := m.Find(key); index >= 0 {
			return m.Commands[index]
		}
		return manifest.Run{Lost: true}
	}
	typed := merged.Commands
	merged.Commands = nil
	var add func(run manifest.Run)
	add = func(run manifest.Run) {
		key := run.Key()
		if merged.Has(key) {
			return
		}
		own, other := find(ours, key), find(theirs, key)
		if own.Lost && !other.Lost {
			own = other
		}
		if !own.Lost {
			rows := mergeList(find(base, key).Rows(), own.Rows(), other.Rows())
			run.Lost = run.SetRows(rows) != nil // não falha: as linhas saíram de Rows
		}
		merged.Commands = append(merged.Commands, run)
		index := len(merged.Commands) - 1
		for _, used := range run.Uses {
			piece := find(ours, used)
			if piece.Command == "" {
				piece = find(theirs, used)
			}
			// Uma que o usuário digitou entra pela linha dela.
			if piece.Command != "" && !slices.ContainsFunc(typed, func(run manifest.Run) bool { return run.Key() == used }) {
				piece.Line = ""
				add(piece)
			}
		}
		// Quem usa vem depois do que usou.
		merged.Commands = append(slices.Delete(merged.Commands, index, index+1), run)
	}
	for _, run := range typed {
		add(run)
	}
}

// droppedFiles são os arquivos dos comandos do template que o projeto removeu.
func droppedFiles(base, ours, theirs manifest.Manifest) []string {
	var files []string
	for _, run := range theirs.Commands {
		if base.Has(run.Key()) && !ours.Has(run.Key()) {
			files = append(files, run.Files...)
		}
	}
	return files
}
