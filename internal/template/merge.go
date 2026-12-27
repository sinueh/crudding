package template

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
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

func (f *file) content() []byte {
	if f == nil {
		return nil
	}
	return f.Content
}

// isCRLF diz se todas as linhas de content terminam com \r\n.
func isCRLF(content []byte) bool {
	lines := bytes.Count(content, []byte("\n"))
	return lines > 0 && bytes.Count(content, []byte("\r\n")) == lines && !isBinary(content)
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
	conflicts []Conflict
	warnings  []string
}

// Conflict é um trecho que mudou nos dois lados, de jeitos diferentes.
type Conflict struct {
	Path string `json:"path"`
	// Project e Template são o trecho em cada lado; vazios num binário.
	Project  string `json:"project"`
	Template string `json:"template"`
	Binary   bool   `json:"binary,omitempty"`
}

// mergeTrees leva ao projeto em root as mudanças de base para theirs, arquivo por
// arquivo, sem gravar nada. O que só o projeto mudou fica como está; nos conflitos
// vale theirs, e quem chama decide se aceita. dropped são os arquivos de comandos
// que o projeto removeu: se não estão lá, não voltam.
func mergeTrees(root *os.Root, base, theirs tree, dropped []string) (merge, error) {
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
		// O projeto com \r\n e o template sem (Windows, core.autocrlf): o fim das
		// linhas não é uma mudança do projeto. O merge é feito com \n, e o
		// resultado volta a ter \r\n.
		original, crlf := ours, ours != nil && isCRLF(ours.Content) && !isCRLF(before.content()) && !isCRLF(after.content())
		if crlf {
			ours = &file{bytes.ReplaceAll(ours.Content, []byte("\r\n"), []byte("\n")), ours.Exec}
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
			created := before == nil
			if created {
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
			case lockfiles[path.Base(rel)] != "":
				merged.Content = ours.Content
				warn("%s: mudou no projeto e no template; ficou o do projeto. Gere-o de novo: %s", rel, lockfiles[path.Base(rel)])
			case isBinary(ours.Content) || isBinary(before.Content) || isBinary(after.Content):
				result.conflicts = append(result.conflicts, Conflict{Path: rel, Binary: true})
			default:
				text, err := mergeText(before.Content, ours.Content, after.Content, created)
				if err != nil {
					return merge{}, fmt.Errorf("juntar %s: %w", rel, err)
				}
				merged.Content = text.merged
				for _, conflict := range text.conflicts {
					conflict.Path = rel
					result.conflicts = append(result.conflicts, conflict)
				}
				if text.joined {
					warn("%s: o projeto e o template acrescentaram linhas no mesmo ponto; ficaram as dos dois, confira a ordem", rel)
				}
			}
		}
		if crlf && merged != nil {
			merged = &file{bytes.ReplaceAll(merged.Content, []byte("\n"), []byte("\r\n")), merged.Exec}
		}
		if merged.equal(original) {
			continue
		}
		result.changes = append(result.changes, change{rel, original, merged})
	}
	return result, nil
}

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

// conflictMarker é o tamanho das marcas de conflito pedidas ao git: maior que o
// padrão, 7, para não ser confundido com o texto do arquivo (ex.: um título em rst).
const conflictMarker = 99

// lockfiles são os arquivos gerados por ferramentas a partir das dependências, e
// o comando que gera cada um. Não dá para juntar dois deles linha a linha.
var lockfiles = map[string]string{
	"go.sum":            "go mod tidy",
	"package-lock.json": "npm install",
	"yarn.lock":         "yarn install",
	"pnpm-lock.yaml":    "pnpm install",
	"bun.lock":          "bun install",
	"poetry.lock":       "poetry lock",
	"uv.lock":           "uv lock",
	"Pipfile.lock":      "pipenv lock",
}

// textMerge é o resultado do mergeText.
type textMerge struct {
	merged    []byte
	conflicts []Conflict
	// joined diz que os dois lados acrescentaram linhas no mesmo ponto, fora de um
	// marker, e ficaram as dos dois.
	joined bool
}

// mergeText faz o merge de três vias com o git, e resolve os trechos que os dois
// lados mudaram como diz o hunk.resolve. created diz que o arquivo foi criado dos
// dois lados: aí não há linhas acrescentadas a um original, e todo trecho que os
// dois mudaram é um conflito, em que fica o de theirs.
func mergeText(base, ours, theirs []byte, created bool) (textMerge, error) {
	dir, err := os.MkdirTemp("", "crudding-merge-*")
	if err != nil {
		return textMerge{}, fmt.Errorf("criar pasta temporária: %w", err)
	}
	defer os.RemoveAll(dir)
	for name, content := range map[string][]byte{"base": base, "ours": ours, "theirs": theirs} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			return textMerge{}, err
		}
	}
	run := func(style string) ([]byte, bool, error) {
		cmd := exec.Command("git", "merge-file", "-p", "-q", style, fmt.Sprintf("--marker-size=%d", conflictMarker), "ours", "base", "theirs")
		cmd.Dir = dir
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() < 128 { // o número de conflitos
			return out, true, nil
		}
		if err != nil {
			return nil, false, errors.Join(err, errors.New(strings.TrimSpace(stderr.String())))
		}
		return out, false, nil
	}
	out, conflict, err := run("--zdiff3")
	if err != nil { // git anterior ao 2.35
		out, conflict, err = run("--diff3")
	}
	if err != nil || !conflict {
		return textMerge{merged: out}, err
	}
	return resolveConflicts(out, created), nil
}

// hunk é um trecho que os dois lados mudaram.
type hunk struct{ ours, base, theirs string }

// resolveConflicts troca cada trecho entre as marcas de conflito do git pelo
// resultado do hunk.resolve.
func resolveConflicts(text []byte, created bool) textMerge {
	// Primeiro separa os trechos, porque o resolve precisa da linha seguinte.
	type segment struct {
		text string
		hunk *hunk
	}
	var segments []segment
	var side *string
	for line := range strings.Lines(string(text)) {
		last := len(segments) - 1
		switch {
		case strings.HasPrefix(line, strings.Repeat("<", conflictMarker)):
			segments = append(segments, segment{hunk: &hunk{}})
			side = &segments[last+1].hunk.ours
		case side != nil && strings.HasPrefix(line, strings.Repeat("|", conflictMarker)):
			side = &segments[last].hunk.base
		case side != nil && strings.HasPrefix(line, strings.Repeat("=", conflictMarker)):
			side = &segments[last].hunk.theirs
		case side != nil && strings.HasPrefix(line, strings.Repeat(">", conflictMarker)):
			side = nil
		case side != nil:
			*side += line
		case last < 0 || segments[last].hunk != nil:
			segments = append(segments, segment{text: line})
		default:
			segments[last].text += line
		}
	}
	var result textMerge
	var merged strings.Builder
	for index, item := range segments {
		if item.hunk == nil {
			merged.WriteString(item.text)
			continue
		}
		next := ""
		if index+1 < len(segments) {
			next, _, _ = strings.Cut(segments[index+1].text, "\n")
		}
		text, outcome := item.hunk.theirs, conflicted
		if !created {
			text, outcome = item.hunk.resolve(next)
		}
		merged.WriteString(text)
		switch outcome {
		case conflicted:
			result.conflicts = append(result.conflicts, Conflict{Project: item.hunk.ours, Template: item.hunk.theirs})
		case joined:
			result.joined = true
		}
	}
	result.merged = []byte(merged.String())
	return result
}

// outcome é o que o hunk.resolve fez com um trecho.
type outcome int

const (
	resolved   outcome = iota
	joined             // os dois lados acrescentaram linhas no mesmo ponto
	conflicted         // os dois mudaram as mesmas linhas
)

// resolve junta um trecho que os dois lados mudaram. next é a linha que vem
// depois dele.
//
//   - Se um lado manteve o trecho original inteiro e só acrescentou linhas antes
//     ou depois dele (ex.: um pacote novo ao lado de um que mudou de versão), ficam
//     as duas mudanças.
//   - Se os dois só acrescentaram linhas no mesmo ponto, ficam as dos dois, as de
//     theirs primeiro. Antes de um marker do crudding são as linhas de comandos
//     diferentes (rotas, imports); fora de um, é joined.
//   - Senão, é um conflito, e o texto é o de theirs mais as linhas que ours só
//     acrescentou (ver force).
func (h hunk) resolve(next string) (string, outcome) {
	switch {
	case h.base == "" && (h.ours == "" || h.theirs == ""):
		return h.theirs + h.ours, resolved
	case h.base == "" && strings.Contains(next, "crudding:"):
		return h.theirs + h.ours, resolved
	case h.base == "":
		return h.theirs + h.ours, joined
	}
	if strings.HasSuffix(h.base, "\n") {
		for _, sides := range [][2]string{{h.ours, h.theirs}, {h.theirs, h.ours}} {
			added, other := sides[0], sides[1]
			if extra, ok := strings.CutPrefix(added, h.base); ok && !strings.HasPrefix(other, h.base) {
				return other + extra, resolved
			}
			if extra, ok := strings.CutSuffix(added, h.base); ok && strings.HasSuffix(extra, "\n") && !strings.HasSuffix(other, h.base) {
				return extra + other, resolved
			}
		}
	}
	return h.force(), conflicted
}

// maxDiff limita o tamanho dos trechos que o force compara linha a linha.
const maxDiff = 1 << 22

// force é o trecho de theirs mais as linhas que ours acrescentou sem trocar
// nenhuma do original. Numa troca de n linhas por mais de n, as que sobram contam
// como acrescentadas. Cada uma vai para junto da linha original vizinha, se theirs
// a tem; senão, para o começo ou o fim.
func (h hunk) force() string {
	base, ours := lines(h.base), lines(h.ours)
	if len(base)*len(ours) > maxDiff {
		return h.theirs
	}
	result := lines(h.theirs)
	ops := diffLines(base, ours)
	var previous string // a última linha original mantida por ours
	for start := 0; start < len(ops); {
		if ops[start].kind == ' ' {
			previous = ops[start].line
			start++
			continue
		}
		end, removed := start, 0
		var added []string
		for ; end < len(ops) && ops[end].kind != ' '; end++ {
			if ops[end].kind == '-' {
				removed++
			} else {
				added = append(added, ops[end].line)
			}
		}
		if extra := added[min(removed, len(added)):]; len(extra) > 0 {
			switch {
			case end < len(ops) && slices.Contains(result, ops[end].line):
				at := slices.Index(result, ops[end].line)
				result = slices.Insert(result, at, extra...)
			case previous != "" && slices.Contains(result, previous):
				at := slices.Index(result, previous)
				result = slices.Insert(result, at+1, extra...)
			case end == len(ops):
				result = append(result, extra...)
			default:
				result = slices.Insert(result, 0, extra...)
			}
		}
		start = end
	}
	return strings.Join(result, "")
}

// lines separa text em linhas, cada uma com o \n.
func lines(text string) []string {
	return slices.Collect(strings.Lines(text))
}

type diffOp struct {
	kind byte // ' ' mantida, '-' saiu, '+' entrou
	line string
}

// diffLines são as operações que levam a até b, pela maior subsequência comum.
func diffLines(a, b []string) []diffOp {
	// common[i][j] é o tamanho da maior subsequência comum de a[i:] e b[j:].
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			ops = append(ops, diffOp{' ', a[i]})
			i, j = i+1, j+1
		case j < len(b) && (i == len(a) || common[i][j+1] >= common[i+1][j]):
			ops = append(ops, diffOp{'+', b[j]})
			j++
		default:
			ops = append(ops, diffOp{'-', a[i]})
			i++
		}
	}
	return ops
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
