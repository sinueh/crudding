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
	"unicode"

	"github.com/sinueh/crudding/internal/command"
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

// withLF é f com \n no lugar de \r\n, se todas as linhas terminam com \r\n.
func withLF(f *file) *file {
	if f == nil || !isCRLF(f.Content) {
		return f
	}
	return &file{bytes.ReplaceAll(f.Content, []byte("\r\n"), []byte("\n")), f.Exec}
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
	// renamed são os arquivos que o template renomeou, do caminho antigo para o
	// novo (ver renames): o registro do projeto vai junto (renamePaths).
	renamed map[string]string
}

// Conflict é um trecho que mudou nos dois lados, de jeitos diferentes.
type Conflict struct {
	Path string `json:"path"`
	// Project e Template são o trecho em cada lado; vazios num binário.
	Project   string `json:"project"`
	Template  string `json:"template"`
	Binary    bool   `json:"binary,omitempty"`
	Migration bool   `json:"-"`
}

// mergeTrees leva ao projeto em root as mudanças de base para theirs, arquivo por
// arquivo, sem gravar nada. O que só o projeto mudou fica como está; nos conflitos
// vale theirs, e quem chama decide se aceita. dropped são os arquivos de comandos
// que o projeto removeu: se não estão lá, não voltam. extraLockfiles soma ou
// sobrescreve os lockfiles configurados na stack do projeto.
func mergeTrees(root *os.Root, base, theirs tree, dropped []string, extraLockfiles map[string]string) (merge, error) {
	locks := lockfiles
	if len(extraLockfiles) > 0 {
		locks = maps.Clone(lockfiles)
		maps.Copy(locks, extraLockfiles)
	}
	var result merge
	warn := func(format string, args ...any) {
		result.warnings = append(result.warnings, fmt.Sprintf(format, args...))
	}
	renamed, err := renames(root, base, theirs, dropped)
	if err != nil {
		return merge{}, err
	}
	result.renamed = renamed
	from := map[string]string{} // o caminho novo -> o antigo
	for old, rel := range renamed {
		from[rel] = old
	}
	paths := slices.AppendSeq(slices.Collect(maps.Keys(base)), maps.Keys(theirs))
	slices.Sort(paths)
	for _, rel := range slices.Compact(paths) {
		before, after := base[rel], theirs[rel]
		if before.equal(after) {
			continue
		}
		original, err := readFile(root, rel)
		if err != nil {
			return merge{}, err
		}
		ours := original
		if to, ok := renamed[rel]; ok { // vai, com as mudanças do projeto, para o novo
			warn("%s: o template o renomeou para %s; o que o projeto mudou nele foi junto", rel, to)
			result.changes = append(result.changes, change{rel, original, nil})
			continue
		}
		if old, ok := from[rel]; ok {
			before = base[old]
			if ours, err = readFile(root, old); err != nil {
				return merge{}, err
			}
		}
		// O fim das linhas (\r\n no Windows, com core.autocrlf) não é uma mudança.
		// O merge é feito com \n, e o resultado fica com o do projeto, ou com o do
		// template, se ele trocou o dele ou se o projeto não tem o arquivo.
		crlf := isCRLF(ours.content())
		if ours == nil || before != nil && after != nil && isCRLF(before.Content) != isCRLF(after.Content) {
			crlf = isCRLF(after.content())
		}
		ours, before, after = withLF(ours), withLF(before), withLF(after)
		if ours == nil && before == nil && slices.Contains(dropped, rel) {
			continue // o template o criou para um comando que o projeto removeu
		}
		merged := after
		switch {
		case ours.equal(before):
		case ours.equal(after):
			if ours.equal(original) {
				continue
			}
		case ours == nil:
			if after != nil && !slices.Contains(dropped, rel) {
				warn("%s: mudou no template, mas foi apagado do projeto; continua apagado", rel)
			}
			continue
		case after == nil:
			if added := addedLines(before, ours); added != "" {
				warn("%s: saiu do template, mas foi alterado no projeto; não foi apagado. O projeto acrescentou nele: %s; se o template passou isso para outro arquivo, leve para lá", rel, added)
			} else {
				warn("%s: saiu do template, mas foi alterado no projeto; não foi apagado", rel)
			}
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
			case locks[path.Base(rel)] != "":
				merged.Content = ours.Content
				warn("%s: mudou no projeto e no template; ficou o do projeto. Gere-o de novo: %s", rel, locks[path.Base(rel)])
			case isBinary(ours.Content) || isBinary(before.Content) || isBinary(after.Content):
				result.conflicts = append(result.conflicts, Conflict{Path: rel, Binary: true})
			case path.Ext(rel) == ".json" && mergeJSON(rel, before, ours, merged, &result):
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
				if created && len(text.conflicts) > 0 {
					warn("%s: não tinha versão em comum entre o projeto e o template; com --force, fica inteiro o do template", rel)
				}
				if text.joined {
					warn("%s: o projeto e o template acrescentaram linhas no mesmo ponto; ficaram as dos dois, confira a ordem", rel)
				}
				if path.Base(rel) == "go.mod" {
					merged.Content = repairGoMod(merged.Content)
				}
			}
		}
		if crlf && merged != nil && !isBinary(merged.Content) {
			merged = &file{bytes.ReplaceAll(merged.Content, []byte("\n"), []byte("\r\n")), merged.Exec}
		}
		if merged.equal(original) {
			continue
		}
		result.changes = append(result.changes, change{rel, original, merged})
	}
	return result, nil
}

// renames são os arquivos que o template renomeou e o projeto mudou: o que saiu
// de base e se parece (ver similarity) com um que entrou em theirs e o projeto
// não tem. Vão do caminho antigo para o novo.
func renames(root *os.Root, base, theirs tree, dropped []string) (map[string]string, error) {
	common := boilerplate(base, theirs)
	var gone, added []string
	for rel, before := range base {
		if before != nil && theirs[rel] == nil && !slices.Contains(dropped, rel) && !isBinary(before.Content) {
			gone = append(gone, rel)
		}
	}
	for rel, after := range theirs {
		if after != nil && base[rel] == nil && !isBinary(after.Content) {
			added = append(added, rel)
		}
	}
	slices.Sort(gone)
	slices.Sort(added)
	renamed := map[string]string{}
	taken := map[string]bool{}
	for _, old := range gone {
		ours, err := readFile(root, old)
		if err != nil {
			return nil, err
		}
		if ours == nil || ours.equal(base[old]) { // sem mudanças, apagar e criar dá no mesmo
			continue
		}
		best, score := "", 0.5
		for _, rel := range added {
			if taken[rel] {
				continue
			}
			if current := similarity(base[old].Content, theirs[rel].Content, common); current > score {
				exists, err := readFile(root, rel)
				if err != nil {
					return nil, err
				}
				if exists == nil {
					best, score = rel, current
				}
			}
		}
		if best != "" {
			renamed[old], taken[best] = best, true
		}
	}
	return renamed, nil
}

// boilerplate são as linhas que aparecem em mais de dois arquivos de base e
// theirs (package, imports): não dizem que um arquivo é outro renomeado.
func boilerplate(base, theirs tree) map[string]bool {
	files := map[string]map[string]bool{} // a linha -> os arquivos com ela
	for _, side := range []tree{base, theirs} {
		for rel, f := range side {
			if f == nil || isBinary(f.Content) || strings.HasPrefix(rel, manifest.CommandsDir+"/") {
				continue
			}
			for _, line := range lines(string(f.Content)) {
				if files[line] == nil {
					files[line] = map[string]bool{}
				}
				files[line][rel] = true
			}
		}
	}
	common := map[string]bool{}
	for line, paths := range files {
		if len(paths) > 2 {
			common[line] = true
		}
	}
	return common
}

// similarity é a fração das linhas que a e b têm em comum, de 0 a 1, contando só
// as que têm letras ou números e não estão em common.
func similarity(a, b []byte, boilerplate map[string]bool) float64 {
	significant := func(content []byte) []string {
		return slices.DeleteFunc(lines(string(content)), func(line string) bool {
			return boilerplate[line] || !strings.ContainsFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
		})
	}
	count := map[string]int{}
	left, right := significant(a), significant(b)
	for _, line := range left {
		count[line]++
	}
	common := 0
	for _, line := range right {
		if count[line] > 0 {
			count[line]--
			common++
		}
	}
	if len(left)+len(right) == 0 {
		return 0
	}
	return 2 * float64(common) / float64(len(left)+len(right))
}

// addedLines são as linhas que ours acrescentou a before, para um aviso; vazio
// se não acrescentou nenhuma.
func addedLines(before, ours *file) string {
	const shown = 3
	base, current := lines(string(before.content())), lines(string(ours.Content))
	if isBinary(ours.Content) || isBinary(before.content()) || len(base)*len(current) > maxDiff {
		return ""
	}
	var added []string
	for _, op := range diffLinesBy(base, current, func(a, b string) bool { return a == b }) {
		if line := strings.TrimSpace(op.line); op.kind == '+' && line != "" {
			added = append(added, line)
		}
	}
	if len(added) > shown {
		return fmt.Sprintf("%s e mais %d", strings.Join(added[:shown], "; "), len(added)-shown)
	}
	return strings.Join(added, "; ")
}

// mergeJSON junta um JSON chave por chave, em merged (ver command.MergeJSON).
// Diz se conseguiu: um dos lados pode não ser um objeto JSON (ex.: comentários),
// e aí o merge é o de texto.
func mergeJSON(rel string, before, ours, merged *file, result *merge) bool {
	content, conflicts, err := command.MergeJSON(before.Content, ours.Content, merged.Content)
	if err != nil {
		return false
	}
	merged.Content = content
	side := func(key, value string) string {
		if value == "" {
			return key + ": (saiu)\n"
		}
		return key + ": " + value + "\n"
	}
	for _, conflict := range conflicts {
		result.conflicts = append(result.conflicts, Conflict{Path: rel, Project: side(conflict.Path, conflict.Ours), Template: side(conflict.Path, conflict.Theirs)})
	}
	return true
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
	"go.sum":             "go mod tidy",
	"package-lock.json":  "npm install",
	"yarn.lock":          "yarn install",
	"pnpm-lock.yaml":     "pnpm install",
	"bun.lock":           "bun install",
	"bun.lockb":          "bun install",
	"poetry.lock":        "poetry lock",
	"uv.lock":            "uv lock",
	"Pipfile.lock":       "pipenv lock",
	"pdm.lock":           "pdm lock",
	"composer.lock":      "composer update --lock",
	"Cargo.lock":         "cargo generate-lockfile",
	"Gemfile.lock":       "bundle lock",
	"mix.lock":           "mix deps.get",
	"gradle.lockfile":    "./gradlew dependencies --write-locks",
	"packages.lock.json": "dotnet restore",
	"pubspec.lock":       "dart pub get",
	"Package.resolved":   "swift package resolve",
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
	// Criado dos dois lados, sem original: se um só acrescentou linhas ao outro (o
	// projeto que manteve, com uma linha a mais, um arquivo que o template apagou e
	// trouxe de volta), fica o maior, sem conflito.
	if created {
		switch {
		case onlyInserts(string(theirs), string(ours)):
			return textMerge{merged: ours}, nil
		case onlyInserts(string(ours), string(theirs)):
			return textMerge{merged: theirs}, nil
		}
	}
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
	// diff3, não zdiff3: o zdiff3 tira do trecho as linhas que os dois lados
	// mudaram igual, e o hunk.force deixaria de ver o que ours acrescentou nelas.
	out, conflict, err := run("--diff3")
	if err != nil || !conflict {
		return textMerge{merged: out, joined: err == nil && addedTogether(base, ours, theirs)}, err
	}
	result := resolveConflicts(out, created)
	// Com conflitos, o aviso de linhas juntadas os contradiria.
	result.joined = len(result.conflicts) == 0 && (result.joined || addedTogether(base, ours, theirs))
	// O git põe a quebra de linha que falta antes das marcas de conflito: sem ela
	// nos dois lados, o resultado também fica sem.
	if len(ours) > 0 && len(theirs) > 0 && !bytes.HasSuffix(ours, []byte("\n")) && !bytes.HasSuffix(theirs, []byte("\n")) {
		result.merged = bytes.TrimSuffix(result.merged, []byte("\n"))
	}
	return result, nil
}

// addedTogether diz se os dois lados acrescentaram linhas no mesmo ponto de
// base, ou em pontos separados só por linhas em branco: podem ser a mesma coisa
// duas vezes (ex.: uma rota /health), e o git junta sem conflito quando as
// linhas em branco o deixam alinhar cada lado num ponto.
func addedTogether(base, ours, theirs []byte) bool {
	original := lines(string(base))
	mine, their := lines(string(ours)), lines(string(theirs))
	if len(original)*max(len(mine), len(their)) > maxDiff {
		return false
	}
	grows := func(e edit) bool { return len(e.lines) > e.end-e.start }
	blank := func(from, to int) bool {
		return !slices.ContainsFunc(original[from:to], func(line string) bool { return strings.TrimSpace(line) != "" })
	}
	for _, a := range edits(original, mine) {
		if !grows(a) {
			continue
		}
		for _, b := range edits(original, their) {
			if !grows(b) {
				continue
			}
			lo, hi := a.end, b.start
			if b.end <= a.start {
				lo, hi = b.end, a.start
			} else if a.end > b.start {
				continue // mexem nas mesmas linhas: é o resolve que decide
			}
			if blank(lo, hi) {
				return true
			}
		}
	}
	return false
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
//     as duas mudanças. Idem se um lado fez a mesma mudança que o outro e também
//     acrescentou linhas.
//   - Se os dois só acrescentaram linhas no mesmo ponto, ficam as dos dois, as de
//     theirs primeiro. Antes de um marker do crudding são as linhas de comandos
//     diferentes (rotas, imports); fora de um, é joined.
//   - Senão, é um conflito, e o texto é o de theirs mais as linhas que ours só
//     acrescentou (ver force).
func (h hunk) resolve(next string) (string, outcome) {
	switch {
	case h.base == "" && (h.ours == "" || h.theirs == ""):
		return h.theirs + h.ours, resolved
	case h.base == "":
		return h.theirs + h.ours, joined
	}
	// Um lado fez a mesma mudança do outro e acrescentou linhas, em qualquer ponto.
	// Se o outro tem menos linhas que o original, ele apagou alguma, e as a mais
	// podem ser ela mudada: é um conflito.
	for _, sides := range [][2]string{{h.ours, h.theirs}, {h.theirs, h.ours}} {
		if longer, shorter := sides[0], sides[1]; shorter != "" && strings.HasSuffix(shorter, "\n") &&
			strings.Count(shorter, "\n") >= strings.Count(h.base, "\n") && onlyInserts(shorter, longer) {
			return longer, resolved
		}
	}
	if text, ok := h.appendAroundModified(); ok {
		return text, resolved
	}
	if text, ok := h.interleave(); ok {
		return text, resolved
	}
	if text, ok := h.separate(); ok {
		return text, resolved
	}
	return h.force(), conflicted
}

// appendAroundModified resolve o caso em que um lado manteve base inteiro e só
// acrescentou linhas antes ou depois dele, enquanto o outro lado alterou base
// mantendo o mesmo recuo na borda encostada nas linhas novas.
func (h hunk) appendAroundModified() (string, bool) {
	if !strings.HasSuffix(h.base, "\n") {
		return "", false
	}
	for _, sides := range [][2]string{{h.ours, h.theirs}, {h.theirs, h.ours}} {
		added, other := sides[0], sides[1]
		if extra, ok := strings.CutPrefix(added, h.base); ok && !strings.HasPrefix(other, h.base) && sameEdgeIndent(h.base, other, false) {
			return other + extra, true
		}
		if extra, ok := strings.CutSuffix(added, h.base); ok && strings.HasSuffix(extra, "\n") && !strings.HasSuffix(other, h.base) && sameEdgeIndent(h.base, other, true) {
			return extra + other, true
		}
	}
	return "", false
}

// edit é uma troca das linhas base[start:end] por lines; start == end é uma
// inserção.
type edit struct {
	start, end int
	lines      []string
}

// edits são as trocas que levam base até side.
func edits(base, side []string) []edit {
	var list []edit
	i := 0
	var current *edit
	for _, op := range diffLinesBy(base, side, func(a, b string) bool { return a == b }) {
		if op.kind == ' ' {
			current = nil
			i++
			continue
		}
		if current == nil {
			list = append(list, edit{start: i, end: i})
			current = &list[len(list)-1]
		}
		if op.kind == '-' {
			i++
			current.end = i
		} else {
			current.lines = append(current.lines, op.line)
		}
	}
	return list
}

// overlaps diz se a e b mexem nas mesmas linhas de base, ou inserem no mesmo
// ponto ou no meio das linhas que o outro trocou.
func (a edit) overlaps(b edit) bool {
	switch {
	case a.start == a.end && b.start == b.end:
		return a.start == b.start
	case a.start == a.end:
		return b.start < a.start && a.start < b.end
	case b.start == b.end:
		return a.start < b.start && b.start < a.end
	}
	return a.start < b.end && b.start < a.end
}

// separate junta um trecho em que os dois lados mudaram linhas diferentes,
// mesmo que vizinhas (ex.: o template trocou a linha 1, e o projeto, a 2): o git
// trata as vizinhas como um conflito, mas só é conflito mudar as mesmas linhas.
// Uma mudança igual nos dois lados conta uma vez.
func (h hunk) separate() (string, bool) {
	base := lines(h.base)
	ours, theirs := lines(h.ours), lines(h.theirs)
	if len(base)*max(len(ours), len(theirs)) > maxDiff {
		return "", false
	}
	var all []edit
	theirEdits := edits(base, theirs)
	for _, mine := range edits(base, ours) {
		same := false
		for _, their := range theirEdits {
			if mine.start == their.start && mine.end == their.end && slices.Equal(mine.lines, their.lines) {
				same = true
			} else if mine.overlaps(their) {
				return "", false
			}
		}
		if !same {
			all = append(all, mine)
		}
	}
	all = append(all, theirEdits...)
	// Na mesma posição, a inserção vem antes da troca das linhas que seguem.
	slices.SortStableFunc(all, func(a, b edit) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return (a.end - a.start) - (b.end - b.start)
	})
	var result []string
	at := 0
	for _, change := range all {
		result = append(result, base[at:change.start]...)
		result = append(result, change.lines...)
		at = max(at, change.end)
	}
	result = append(result, base[at:]...)
	return strings.Join(result, ""), true
}

// onlyInserts diz se longer é shorter com linhas a mais, em qualquer ponto.
func onlyInserts(shorter, longer string) bool {
	a, b := lines(shorter), lines(longer)
	if len(a) > len(b) || len(a)*len(b) > maxDiff {
		return false
	}
	return !slices.ContainsFunc(diffLinesBy(a, b, func(a, b string) bool { return a == b }), func(op diffOp) bool { return op.kind == '-' })
}

// interleave junta um trecho em que um lado só inseriu linhas e o outro trocou
// as originais uma por uma mantendo o mesmo recuo (ex.: o projeto pôs um pacote
// entre dois que o template subiu de versão): cada linha inserida vai para o
// mesmo lugar no trecho trocado. A vírgula que o lado que inseriu pôs numa linha
// original (o item que deixou de ser o último de uma lista) vai para a linha trocada.
func (h hunk) interleave() (string, bool) {
	base := lines(h.base)
	for _, sides := range [][2]string{{h.ours, h.theirs}, {h.theirs, h.ours}} {
		inserted, replaced := lines(sides[0]), lines(sides[1])
		if len(replaced) != len(base) || len(base)*len(inserted) > maxDiff || !sameLineIndents(base, replaced) {
			continue
		}
		var result []string
		i, j, ok := 0, 0, true // i em base e replaced, j em inserted
		for _, op := range diffLinesBy(base, inserted, sameLine) {
			switch op.kind {
			case '-':
				ok = false
				i++
			case ' ':
				line := replaced[i]
				if hasComma(inserted[j]) && !hasComma(base[i]) && !hasComma(line) {
					line = withComma(line)
				}
				result = append(result, line)
				i, j = i+1, j+1
			default:
				result = append(result, op.line)
				j++
			}
		}
		if !ok {
			continue
		}
		return strings.Join(result, ""), true
	}
	return "", false
}

// maxDiff limita o tamanho dos trechos que o force compara linha a linha.
const maxDiff = 1 << 22

// force é o trecho de theirs mais as linhas que ours acrescentou sem trocar
// nenhuma do original. Numa troca de n linhas por mais de n, as que sobram contam
// como acrescentadas (ver extraChunks). Cada uma vai para junto da linha original
// ou substituída vizinha, se theirs a tem (acompanhando eventual mudança de
// indentação da âncora); senão, para o começo ou o fim. Uma linha que só mudou
// nos espaços (colunas realinhadas) ou ganhou ou perdeu a vírgula do fim (o item
// que deixou de ser o último de uma lista) não conta como trocada.
func (h hunk) force() string {
	base, ours := lines(h.base), lines(h.ours)
	if len(base)*len(ours) > maxDiff {
		return h.theirs
	}
	result := lines(h.theirs)
	fromUnit, toUnit := indentUnit(ours), indentUnit(result)
	ops := diffLinesBy(base, ours, sameCode)
	var previous string     // a última linha original mantida por ours
	var previousOurs string // ela como está em ours
	cursor := 0             // onde já chegamos em result
	j := 0                  // a posição em ours
	for start := 0; start < len(ops); {
		if ops[start].kind == ' ' {
			if idx := findCodeLine(result, cursor, ops[start].line); idx >= 0 {
				cursor = idx
			}
			previous, previousOurs = ops[start].line, ours[j]
			start, j = start+1, j+1
			continue
		}
		end := start
		var removed, added []string
		for ; end < len(ops) && ops[end].kind != ' '; end++ {
			if ops[end].kind == '-' {
				removed = append(removed, ops[end].line)
			} else {
				added = append(added, ops[end].line)
				j++
			}
		}
		nextKept, nextOurs := "", ""
		if end < len(ops) {
			nextKept, nextOurs = ops[end].line, ours[j]
		}
		for _, chunk := range extraChunks(removed, added) {
			before := previousOurs // a linha de ours antes das acrescentadas
			if chunk.first > 0 {
				before = added[chunk.first-1]
			}
			at, inserted := placeExtraChunk(result, cursor, chunk, previous, previousOurs, nextKept, nextOurs, fromUnit, toUnit, end == len(ops))
			result = slices.Insert(result, at, inserted...)
			commaBefore(result, at+len(inserted)-1)
			commaAfter(result, at-1, hasComma(before))
			cursor = at + len(inserted)
		}
		start = end
	}
	return strings.Join(result, "")
}

// placeExtraChunk escolhe onde encaixar chunk em result a partir de cursor e
// devolve as linhas de chunk com a indentação ajustada à âncora encontrada.
func placeExtraChunk(result []string, cursor int, chunk extraChunk, previous, previousOurs, nextKept, nextOurs, fromUnit, toUnit string, atEnd bool) (int, []string) {
	if chunk.beforeKey != "" {
		if idx := findLineKey(result, cursor, chunk.beforeKey); idx >= 0 {
			return idx, reindentExtraLines(chunk.lines, chunk.beforeLine, result[idx], fromUnit, toUnit)
		}
	}
	if chunk.afterKey != "" {
		if idx := findLineKey(result, cursor, chunk.afterKey); idx >= 0 {
			return idx + 1, reindentExtraLines(chunk.lines, chunk.afterLine, result[idx], fromUnit, toUnit)
		}
	}
	if nextKept != "" {
		if idx := findCodeLine(result, cursor, nextKept); idx >= 0 {
			return idx, reindentExtraLines(chunk.lines, nextOurs, result[idx], fromUnit, toUnit)
		}
	}
	if previous != "" {
		if idx := findCodeLine(result, cursor, previous); idx >= 0 {
			return idx + 1, reindentExtraLines(chunk.lines, previousOurs, result[idx], fromUnit, toUnit)
		}
	}
	at := 0
	switch {
	case chunk.beforeKey != "":
		at = cursor
	case atEnd:
		at = len(result)
	}
	peer := previousOurs
	if peer == "" {
		peer = nextOurs
	}
	if first, ok := edgeNonBlankLine(chunk.lines, true); ok && peer != "" && lineIndent(first) == lineIndent(peer) {
		if neighbor, ok := nearestNonBlankLine(result, at); ok {
			return at, reindentExtraLines(chunk.lines, peer, neighbor, fromUnit, toUnit)
		}
	}
	return at, slices.Clone(chunk.lines)
}

func findFrom(list []string, from int, match func(string) bool) int {
	if from >= 0 && from < len(list) {
		if idx := slices.IndexFunc(list[from:], match); idx >= 0 {
			return from + idx
		}
	}
	return slices.IndexFunc(list, match)
}

func findCodeLine(list []string, from int, target string) int {
	return findFrom(list, from, func(item string) bool { return sameCode(item, target) })
}

func findLineKey(list []string, from int, key string) int {
	if key == "" {
		return -1
	}
	return findFrom(list, from, func(item string) bool { return lineKey(item) == key })
}

// lineIndent devolve os espaços ou tabs do começo de line.
func lineIndent(line string) string {
	trimmed := strings.TrimLeft(line, " \t")
	return line[:len(line)-len(trimmed)]
}

// sameLineIndents diz se as linhas correspondentes de a e b mantêm o mesmo
// recuo, ignorando linhas em branco.
func sameLineIndents(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimSpace(a[i]) != "" && strings.TrimSpace(b[i]) != "" && lineIndent(a[i]) != lineIndent(b[i]) {
			return false
		}
	}
	return true
}

// sameEdgeIndent diz se a primeira (first=true) ou última (first=false) linha
// não vazia de a e b tem o mesmo recuo.
func sameEdgeIndent(a, b string, first bool) bool {
	lineA, okA := edgeNonBlankLine(lines(a), first)
	lineB, okB := edgeNonBlankLine(lines(b), first)
	if !okA || !okB {
		return (!okA && !okB) || (okA && lineIndent(lineA) == "")
	}
	return lineIndent(lineA) == lineIndent(lineB)
}

func edgeNonBlankLine(list []string, first bool) (string, bool) {
	if first {
		for _, line := range list {
			if strings.TrimSpace(line) != "" {
				return line, true
			}
		}
		return "", false
	}
	for i := len(list) - 1; i >= 0; i-- {
		if strings.TrimSpace(list[i]) != "" {
			return list[i], true
		}
	}
	return "", false
}

func nearestNonBlankLine(list []string, at int) (string, bool) {
	if line, ok := edgeNonBlankLine(list[min(max(at, 0), len(list)):], true); ok {
		return line, true
	}
	return edgeNonBlankLine(list[:min(max(at, 0), len(list))], false)
}

// indentUnit estima a unidade de indentação (tab ou menor quantidade de espaços
// de um nível) usada em list.
func indentUnit(list []string) string {
	minSpaces := 0
	for _, line := range list {
		if strings.TrimSpace(line) == "" {
			continue
		}
		ind := lineIndent(line)
		if ind == "" {
			continue
		}
		if strings.HasPrefix(ind, "\t") {
			return "\t"
		}
		if !strings.Contains(ind, "\t") && (minSpaces == 0 || len(ind) < minSpaces) {
			minSpaces = len(ind)
		}
	}
	if minSpaces > 0 {
		return strings.Repeat(" ", minSpaces)
	}
	return ""
}

// reindentExtraLines ajusta o recuo de chunk quando a linha âncora mudou de
// indentação entre ours (sourceAnchor) e theirs (targetAnchor), convertendo
// também os níveis relativos internos quando a unidade de indentação mudou
// (ex.: 4 espaços -> tabs ou 4 -> 2 espaços).
func reindentExtraLines(chunk []string, sourceAnchor, targetAnchor, fromUnit, toUnit string) []string {
	cloned := slices.Clone(chunk)
	if strings.TrimSpace(sourceAnchor) == "" || strings.TrimSpace(targetAnchor) == "" {
		return cloned
	}
	fromIndent, toIndent := lineIndent(sourceAnchor), lineIndent(targetAnchor)
	if fromIndent == toIndent {
		return cloned
	}
	convertExtra := func(extra string) string {
		if extra == "" || fromUnit == "" || toUnit == "" || fromUnit == toUnit {
			return extra
		}
		if len(extra)%len(fromUnit) == 0 {
			levels := len(extra) / len(fromUnit)
			if strings.Repeat(fromUnit, levels) == extra {
				return strings.Repeat(toUnit, levels)
			}
		}
		return extra
	}
	for i, line := range cloned {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, fromIndent) {
			rest := line[len(fromIndent):]
			extra := lineIndent(rest)
			cloned[i] = toIndent + convertExtra(extra) + rest[len(extra):]
		} else if fromUnit != "" && toUnit != "" && fromUnit != toUnit {
			ind := lineIndent(line)
			cloned[i] = convertExtra(ind) + line[len(ind):]
		}
	}
	return cloned
}

type extraChunk struct {
	lines      []string
	first      int
	afterKey   string // chave da linha substituída que veio antes em added
	afterLine  string
	beforeKey  string // chave da linha substituída que veio depois em added
	beforeLine string
}

// extraChunks agrupa as linhas seguidas de added que não trocam nenhuma de
// removed, anotando as chaves das linhas substituídas vizinhas para posicioná-las
// no ponto certo de theirs (ex.: uma variável nova antes de outra modificada não
// vai parar depois do return).
func extraChunks(removed, added []string) []extraChunk {
	matchedKey := make([]string, len(added))
	replaced := make([]bool, len(added))
	pending := 0
	for _, line := range removed {
		key := lineKey(line)
		at := -1
		for index, other := range added {
			if !replaced[index] && key != "" && lineKey(other) == key {
				at = index
				break
			}
		}
		if at >= 0 {
			replaced[at] = true
			matchedKey[at] = key
		} else {
			pending++
		}
	}
	for index := range added {
		if !replaced[index] && pending > 0 {
			replaced[index] = true
			pending--
		}
	}
	var chunks []extraChunk
	lastKey, lastLine := "", ""
	for index := 0; index < len(added); {
		if replaced[index] {
			if matchedKey[index] != "" {
				lastKey, lastLine = matchedKey[index], added[index]
			}
			index++
			continue
		}
		chunk := extraChunk{first: index, afterKey: lastKey, afterLine: lastLine}
		for ; index < len(added) && !replaced[index]; index++ {
			chunk.lines = append(chunk.lines, added[index])
		}
		for next := index; next < len(added); next++ {
			if matchedKey[next] != "" {
				chunk.beforeKey, chunk.beforeLine = matchedKey[next], added[next]
				break
			}
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

// lineKey identifica o alvo de uma linha (o campo de um model, a chave de um
// objeto ou "const nome" / "func Nome" / "def nome"), ignorando comentários e
// modificadores, para não confundir duas declarações diferentes que começam pela
// mesma palavra-chave.
func lineKey(line string) string {
	code, _ := splitLineComment(line)
	words := strings.Fields(code)
	for len(words) > 1 && isDeclModifier(words[0]) {
		words = words[1:]
	}
	if len(words) == 0 {
		return ""
	}
	clean := func(token string) string {
		for _, sep := range []string{"(", "[", "{", "<", ":", "=", ",", ";"} {
			if head, _, ok := strings.Cut(token, sep); ok && head != "" {
				token = head
			}
		}
		return strings.Trim(token, " \t:;,.=()[]{}")
	}
	head := clean(words[0])
	if !isDeclKeyword(head) {
		return callTargetKey(code, words[0], head)
	}
	if len(words) < 2 {
		return head
	}
	rest := words[1:]
	// Receptor de método em Go: func (s *Service) Create(...)
	if head == "func" && strings.HasPrefix(rest[0], "(") {
		for len(rest) > 0 && !strings.Contains(rest[0], ")") {
			rest = rest[1:]
		}
		if len(rest) > 1 {
			rest = rest[1:]
		}
	}
	if len(rest) > 0 {
		if ident := clean(rest[0]); ident != "" {
			return head + " " + ident
		}
	}
	return head
}

// callTargetKey acrescenta o primeiro argumento à chave de uma chamada ou
// decorator (ex.: @app.get("/health") vs @app.get("/metrics"), api.GET("/a") vs
// api.GET("/b")), para não confundir rotas ou middlewares diferentes no --force.
func callTargetKey(code, firstWord, head string) string {
	if !strings.Contains(firstWord, "(") {
		return head
	}
	_, args, ok := strings.Cut(code, "(")
	if !ok {
		return head
	}
	args = strings.TrimSpace(args)
	for _, sep := range []string{",", ")", "(", "{"} {
		if before, _, found := strings.Cut(args, sep); found {
			args = before
		}
	}
	arg := strings.ReplaceAll(strings.TrimSpace(args), "'", "\"")
	if arg == "" {
		return head
	}
	return head + "(" + arg
}

func isDeclModifier(word string) bool {
	switch word {
	case "export", "default", "async", "public", "private", "protected", "readonly", "static", "final", "abstract", "override":
		return true
	}
	return false
}

func isDeclKeyword(word string) bool {
	switch word {
	case "const", "let", "var", "func", "function", "def", "class", "type", "interface", "struct", "enum", "import", "from":
		return true
	}
	return false
}

// splitLineComment separa a parte de código de line do comentário inline final
// (// ou # fora de aspas) mais espaços e quebra de linha.
func splitLineComment(line string) (code, tail string) {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if ch == '\\' && quote != '`' {
				escaped = true
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'', '`':
			quote = ch
		case '/':
			if i+1 < len(line) && line[i+1] == '/' {
				trimmed := strings.TrimRight(line[:i], " \t")
				return trimmed, line[len(trimmed):]
			}
		case '#':
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				trimmed := strings.TrimRight(line[:i], " \t")
				return trimmed, line[len(trimmed):]
			}
		}
	}
	trimmed := strings.TrimRight(line, " \t\r\n")
	return trimmed, line[len(trimmed):]
}

// nextCodeLine devolve a próxima linha com código a partir de start, pulando
// linhas em branco ou só de comentário.
func nextCodeLine(lines []string, start, step int) string {
	for i := start; i >= 0 && i < len(lines); i += step {
		code, _ := splitLineComment(lines[i])
		if trimmed := strings.TrimSpace(code); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// commaBefore põe a vírgula do fim em lines[at] se ela ficou no meio de uma lista
// separada por vírgulas: a linha anterior tem, e a seguinte é outro item.
func commaBefore(lines []string, at int) {
	if at < 1 || at+1 >= len(lines) {
		return
	}
	before, next := nextCodeLine(lines, at-1, -1), nextCodeLine(lines, at+1, 1)
	code, _ := splitLineComment(lines[at])
	line := strings.TrimSpace(code)
	if !strings.HasSuffix(before, ",") || line == "" || strings.HasSuffix(line, ",") || next == "" || strings.ContainsRune("]})", rune(next[0])) {
		return
	}
	lines[at] = withComma(lines[at])
}

// commaAfter põe a vírgula do fim em lines[at], a linha antes de um trecho
// inserido, se em ours ela tinha (comma): era o último item de uma lista e
// deixou de ser.
func commaAfter(lines []string, at int, comma bool) {
	if !comma || at < 0 || at+1 >= len(lines) {
		return
	}
	code, _ := splitLineComment(lines[at])
	line := strings.TrimSpace(code)
	next := nextCodeLine(lines, at+1, 1)
	if line == "" || hasComma(lines[at]) || strings.ContainsRune("[({", rune(line[len(line)-1])) || next == "" || strings.ContainsRune("]})", rune(next[0])) {
		return
	}
	lines[at] = withComma(lines[at])
}

// hasComma diz se a parte de código de line termina com vírgula.
func hasComma(line string) bool {
	code, _ := splitLineComment(line)
	return strings.HasSuffix(code, ",")
}

// withComma é line com a vírgula no fim do código, antes de qualquer comentário
// inline e da quebra de linha.
func withComma(line string) string {
	code, tail := splitLineComment(line)
	return code + "," + tail
}

// lines separa text em linhas, cada uma com o \n.
func lines(text string) []string {
	return slices.Collect(strings.Lines(text))
}

// sameCode diz se a e b são a mesma linha, sem contar a vírgula do fim do código
// nem os espaços (ex.: colunas realinhadas por um formatador).
func sameCode(a, b string) bool {
	normalize := func(line string) string {
		code, tail := splitLineComment(line)
		return strings.Join(strings.Fields(strings.TrimSuffix(code, ",")+tail), " ")
	}
	return a == b || normalize(a) == normalize(b)
}

// sameLine diz se a e b são a mesma linha, sem contar a vírgula do fim do código.
func sameLine(a, b string) bool {
	trim := func(line string) string {
		code, tail := splitLineComment(line)
		return strings.TrimSuffix(code, ",") + strings.TrimRight(tail, " \t\r\n")
	}
	return a == b || trim(a) == trim(b)
}

type diffOp struct {
	kind byte // ' ' mantida, '-' saiu, '+' entrou
	line string
}

// diffLines são as operações que levam a até b, pela maior subsequência comum,
// sem contar a vírgula do fim (ver sameLine).
func diffLines(a, b []string) []diffOp { return diffLinesBy(a, b, sameLine) }

// diffLinesBy é o diffLines com outra comparação de linhas.
func diffLinesBy(a, b []string, same func(a, b string) bool) []diffOp {
	// common[i][j] é o tamanho da maior subsequência comum de a[i:] e b[j:].
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if same(a[i], b[j]) {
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
		case i < len(a) && j < len(b) && same(a[i], b[j]):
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
// Os comandos que só o projeto executou continuam, depois dos do template; um
// comando que os dois lados acrescentaram com argumentos diferentes ou que
// colide por once/conflicts (incompatible) é conflito.
func mergeManifest(base, ours, theirs manifest.Manifest, incompatible map[string]string) (manifest.Manifest, []Conflict, []string) {
	var conflicts []Conflict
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
	merged.Packs = maps.Clone(ours.Packs)

	// Só os comandos que alguém digitou: os outros vêm com eles. Os de replay não
	// são do template.
	find := func(m manifest.Manifest, key string) *manifest.Run {
		if index := m.Find(key); index >= 0 && m.Commands[index].Line != "" && !m.Commands[index].Replayed {
			return &m.Commands[index]
		}
		return nil
	}
	merged.Commands = nil
	changed := func(key string) {
		warnings = append(warnings, fmt.Sprintf("%s: %s mudou no projeto e no template; ficou o do projeto", manifest.FileName, key))
	}
	for _, run := range theirs.Commands {
		if run.Line == "" || run.Replayed {
			continue
		}
		before, current := find(base, run.Key()), find(ours, run.Key())
		switch {
		case current == nil && before != nil: // o projeto removeu
			continue
		case current == nil, before != nil && sameRun(*before, *current):
		case sameRun(*current, run):
		case before == nil: // os dois lados acrescentaram o comando, de jeitos diferentes
			conflicts = append(conflicts, Conflict{Path: manifest.FileName, Project: current.Line + "\n", Template: run.Line + "\n"})
		case sameRun(*before, run):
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
		if theirsKey, ok := incompatible[run.Line]; ok {
			conflicts = append(conflicts, Conflict{Path: manifest.FileName, Project: run.Line + "\n", Template: theirsCommandLine(theirs, theirsKey) + "\n"})
			continue
		}
		if before := find(base, run.Key()); before != nil {
			if sameRun(*before, run) && !theirs.Has(run.Key()) { // saiu do template
				continue
			}
			if !sameRun(*before, run) {
				changed(run.Key())
			}
		}
		merged.Commands = append(merged.Commands, run)
	}
	merged.Commands = inProjectOrder(merged.Commands, ours, theirs)
	mergeRecords(&merged, base, ours, theirs)
	return merged, conflicts, warnings
}

// theirsCommandLine devolve a linha digitada no template para key (ou a do
// comando pai que a executou por use).
func theirsCommandLine(theirs manifest.Manifest, key string) string {
	if idx := theirs.Find(key); idx >= 0 && theirs.Commands[idx].Line != "" {
		return theirs.Commands[idx].Line
	}
	for _, run := range theirs.Commands {
		if run.Line != "" && !run.Replayed && slices.Contains(run.Uses, key) {
			return run.Line
		}
	}
	return key
}

// inProjectOrder põe runs na ordem em que o projeto ours os executou, para o
// project.crud não mudar à toa. Um que só o template theirs tem vai logo depois
// do que vem antes dele no template.
func inProjectOrder(runs []manifest.Run, ours, theirs manifest.Manifest) []manifest.Run {
	typed := func(m manifest.Manifest) []string {
		var keys []string
		for _, run := range m.Commands {
			if run.Line != "" {
				keys = append(keys, run.Key())
			}
		}
		return keys
	}
	type position struct{ at, after int }
	positions := map[string]position{}
	own := typed(ours)
	anchor, next := -1, 1
	for _, key := range typed(theirs) {
		if at := slices.Index(own, key); at >= 0 {
			anchor = at
			continue
		}
		positions[key] = position{anchor, next}
		next++
	}
	for at, key := range own {
		positions[key] = position{at, 0}
	}
	return slices.SortedStableFunc(slices.Values(runs), func(a, b manifest.Run) int {
		x, y := positions[a.Key()], positions[b.Key()]
		if x.at != y.at {
			return x.at - y.at
		}
		return x.after - y.after
	})
}

// renamePaths troca, nos registros dos comandos e no layout de m, os caminhos
// que o update renomeou: o que o projeto inseriu num arquivo que mudou de nome
// continua sendo dele, e o remove o acha.
func renamePaths(m *manifest.Manifest, renamed map[string]string) {
	if len(renamed) == 0 {
		return
	}
	rename := func(rel string) string {
		if to, ok := renamed[rel]; ok {
			return to
		}
		return rel
	}
	list := func(items []string) []string {
		items = slices.Clone(items)
		for index := range items {
			items[index] = rename(items[index])
		}
		return items
	}
	for index := range m.Commands {
		run := &m.Commands[index]
		run.Files, run.Kept, run.Merged = list(run.Files), list(run.Kept), list(run.Merged)
		run.Shared, run.Inserts, run.Merges = slices.Clone(run.Shared), slices.Clone(run.Inserts), slices.Clone(run.Merges)
		for index := range run.Shared {
			run.Shared[index].Path = rename(run.Shared[index].Path)
		}
		for index := range run.Inserts {
			run.Inserts[index].Path = rename(run.Inserts[index].Path)
		}
		for index := range run.Merges {
			run.Merges[index].Path = rename(run.Merges[index].Path)
		}
	}
	layout := maps.Clone(m.Layout)
	for key, value := range layout {
		layout[key] = rename(value)
	}
	m.Layout = layout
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
			rows := own.Rows()
			if !other.Lost {
				rows = mergeList(find(base, key).Rows(), rows, other.Rows())
			}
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

// repairGoMod garante que um go.mod após merge/--force não fique com linhas de
// dependência ou ")" órfãos fora de um bloco require (...) (ex.: depois que
// "go mod tidy" agrupou diretivas "require" num bloco). Se o go.mod já estiver
// válido, devolve content sem alterações.
func repairGoMod(content []byte) []byte {
	eol := "\n"
	if isCRLF(content) {
		eol = "\r\n"
	}
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	trailing := strings.HasSuffix(text, "\n")
	rawLines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")

	isDirective := func(trimmed string) bool {
		for _, kw := range []string{"module ", "go ", "toolchain ", "require ", "require(", "replace ", "replace(", "exclude ", "exclude(", "retract ", "retract(", "godebug ", "godebug(", "tool ", "tool("} {
			if strings.HasPrefix(trimmed, kw) {
				return true
			}
		}
		return false
	}
	isOrphanDep := func(trimmed string) bool {
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || trimmed == ")" || isDirective(trimmed) {
			return false
		}
		fields := strings.Fields(trimmed)
		return len(fields) >= 2 && strings.Contains(fields[0], ".") && strings.HasPrefix(fields[1], "v")
	}

	var out []string
	inBlock := false
	changed := false
	for i := 0; i < len(rawLines); i++ {
		line := rawLines[i]
		trimmed := strings.TrimSpace(line)
		if inBlock {
			out = append(out, line)
			if trimmed == ")" {
				inBlock = false
			}
			continue
		}
		if strings.HasSuffix(trimmed, "(") && isDirective(trimmed) {
			inBlock = true
			out = append(out, line)
			continue
		}
		if trimmed == ")" {
			changed = true // parêntese fechando órfão sem bloco aberto
			continue
		}
		if isOrphanDep(trimmed) {
			changed = true
			out = append(out, "require (")
			for i < len(rawLines) {
				cur := strings.TrimSpace(rawLines[i])
				if cur == ")" {
					break
				}
				if cur != "" && !strings.HasPrefix(cur, "//") && !isOrphanDep(cur) {
					i--
					break
				}
				out = append(out, rawLines[i])
				i++
			}
			out = append(out, ")")
			continue
		}
		out = append(out, line)
	}
	if !changed {
		return content
	}
	res := strings.Join(out, eol)
	if trailing && len(out) > 0 {
		res += eol
	}
	return []byte(res)
}
