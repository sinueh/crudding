package command

import (
	"bytes"
	"encoding/json"
	"errors"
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

// Example é algo que já existe no projeto e serve de molde para um comando novo:
// o comando cria cópias dele com outro nome.
type Example struct {
	Command string   // nome do comando a criar
	Name    string   // nome do exemplo, em snake_case
	Files   []string // arquivos do exemplo; precisam ter o nome dele no caminho
	// Register são os arquivos compartilhados (rotas, imports) com linhas que citam
	// o exemplo. O comando repete essas linhas com o nome novo.
	Register []string
}

// CreateFromExample grava em .crudding/commands a receita de example, cria os
// templates com slots para os arquivos de Register e registra o exemplo como
// uma execução do comando, para "crudding remove" também tirá-lo.
func CreateFromExample(root string, example Example) (Result, error) {
	m, err := Load(root)
	if err != nil {
		return Result{}, err
	}
	s := &session{root: root, m: m}
	return s.commit(func() error { return s.createFromExample(example, nil) })
}

// createFromExample faz o trabalho de CreateFromExample. others são cópias do
// exemplo que já estão no projeto e também viram execuções.
func (s *session) createFromExample(example Example, others []string) error {
	if !namePattern.MatchString(example.Command) {
		return fmt.Errorf("nome de comando inválido %q: use letras minúsculas, números e hífens", example.Command)
	}
	if !snakePattern.MatchString(example.Name) {
		return fmt.Errorf("nome do exemplo inválido %q: use snake_case (ex.: item_exemplo)", example.Name)
	}
	if len(example.Files) == 0 {
		return errors.New("informe os arquivos do exemplo")
	}
	for _, rel := range slices.Concat(example.Files, example.Register) {
		if err := checkPath(rel); err != nil {
			return err
		}
	}
	dir := path.Join(manifest.CommandsDir, example.Command)
	if s.exists(dir+Ext) || s.exists(dir) {
		return fmt.Errorf("o comando %s já existe em %s", example.Command, manifest.CommandsDir)
	}

	name := newNameValue(example.Name)
	names := []string{example.Name}
	for _, other := range others {
		appendNew(&names, other)
	}
	recipe := exampleRecipe{
		Summary: "cria uma cópia de " + example.Name + " com outro nome",
		Args:    []Arg{{Name: "name", Type: TypeName, Help: "nome em snake_case"}},
	}
	runs := make([]manifest.Run, len(names))
	for index := range names {
		runs[index] = manifest.Run{Command: example.Command, Name: names[index]}
	}

	var p patch.Patch
	molds := fmt.Sprintf(".crudding/%s/", example.Name)
	used := map[string]bool{}
	mod := goModule(s.root)
	modTemplate := toTemplate(mod, name)
	withGoMod := func(rel, text string) string {
		if !strings.HasSuffix(rel, ".go") {
			return text
		}
		if modTemplate != "" {
			text = strings.ReplaceAll(text, "\""+modTemplate+"/", "\"{{.Project.GoModule}}/")
		}
		if mod != "" {
			text = strings.ReplaceAll(text, "\""+mod+"/", "\"{{.Project.GoModule}}/")
		}
		return text
	}
	var goDirs []string
	for _, source := range example.Files {
		content, err := s.readRegular(source)
		if err != nil {
			return err
		}
		// Os moldes guardados em .crudding/<exemplo>/ espelham a árvore do projeto.
		target := strings.TrimPrefix(strings.TrimPrefix(source, molds), ".crudding/")
		if !mentions(target, name) {
			if target == source {
				return fmt.Errorf("%s não tem o nome do exemplo (%s) no caminho, então a cópia cairia em cima dele", source, example.Name)
			}
			target = path.Join(path.Dir(target), example.Name, path.Base(target))
		}
		if strings.HasSuffix(target, ".go") {
			if pkgDir := path.Dir(target); pkgDir != "." && !mentions(pkgDir, name) {
				appendNew(&goDirs, pkgDir)
			}
		}
		file := exampleFile{From: path.Base(target), To: toTemplate(target, name)}
		if used[file.From] {
			file.From = target
		}
		used[file.From] = true
		if isBinary(content) {
			file.Raw = true
		} else {
			content = []byte(withGoMod(target, toTemplate(string(content), name)))
			file.From += ".tmpl"
		}
		recipe.Files = append(recipe.Files, file)
		p.Files = append(p.Files, patch.File{Path: path.Join(dir, file.From), Content: content})
		if source != target {
			p.Deletes = append(p.Deletes, source) // agora o molde é o da receita
		}
		for index := range runs {
			if copied := renameExample(target, name, newNameValue(names[index])); s.exists(copied) {
				appendNew(&runs[index].Files, copied)
			}
		}
	}

	hasRegisteredLines := make([]bool, len(runs))
	slotBase := 0
	for _, target := range example.Register {
		content, err := s.readRegular(target)
		if err != nil {
			return err
		}
		backup := molds + target
		reference, _ := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(backup)))
		if reference != nil && !slices.Contains(p.Deletes, backup) {
			p.Deletes = append(p.Deletes, backup)
		}
		blocks := registerBlocks(string(content), string(reference), name, names)
		if len(blocks) > 0 && strings.HasSuffix(target, ".go") && len(goDirs) > 0 {
			blocks = withGoImports(blocks, string(content), string(reference), target, mod, goDirs, name)
		}
		isJSON := strings.EqualFold(path.Ext(target), ".json")
		if len(blocks) == 0 || isJSON {
			reason := "não tem linhas que citem " + example.Name
			if isJSON {
				reason = "é um arquivo JSON (use merge na receita)"
			}
			appendNew(&s.result.Warnings, fmt.Sprintf("%s %s: o comando %s não vai mexer nele", target, reason, example.Command))
			continue
		}

		baseRendered, hadBaseSlots := s.slottedTemplateFor(target)

		if recipe.Slots == nil {
			recipe.Slots = map[string]exampleSlot{}
		}
		uniqueToRemove := map[string]bool{}
		lines := strings.Split(string(content), "\n")
		numbered := len(example.Register) > 1 || len(blocks) > 1 || slotBase > 0
		for index, block := range slices.Backward(blocks) {
			slotName := example.Command
			if numbered {
				slotName = fmt.Sprintf("%s-%d", example.Command, slotBase+index+1)
			}
			lines = slices.Insert(lines, block.at, block.indent+slotSentinel(slotName))
			slot := exampleSlot{Unique: block.unique}
			for _, line := range block.lines {
				if block.unique {
					uniqueToRemove[strings.TrimSpace(line)] = true
				}
				slot.Lines = append(slot.Lines, withGoMod(target, toTemplate(line, name)))
			}
			recipe.Slots[slotName] = slot
			s.markSlotTouched(slotName)
			for runIdx := range runs {
				if mentions(string(content), newNameValue(names[runIdx])) {
					hasRegisteredLines[runIdx] = true
				}
			}
		}
		slotBase += len(blocks)

		filtered := make([]string, 0, len(lines))
		for _, line := range lines {
			if _, _, isSentinel := parseSlotSentinel(line); isSentinel {
				filtered = append(filtered, line)
				continue
			}
			if uniqueToRemove[strings.TrimSpace(line)] {
				continue
			}
			if slices.ContainsFunc(names, func(targetName string) bool { return mentions(line, newNameValue(targetName)) }) {
				continue
			}
			filtered = append(filtered, line)
		}
		if hadBaseSlots {
			filtered = reinjectBaseSentinels(baseRendered, filtered)
		}

		tmplLines := make([]string, len(filtered))
		for idx, line := range filtered {
			if indent, sname, isSentinel := parseSlotSentinel(line); isSentinel {
				tmplLines[idx] = fmt.Sprintf("%s{{slot %q}}", indent, sname)
				continue
			}
			escaped := strings.ReplaceAll(line, "{{", `{{"{{"}}`)
			tmplLines[idx] = withGoMod(target, escaped)
		}

		regFrom := path.Join("_register", target) + ".tmpl"
		recipe.Files = append(recipe.Files, exampleFile{From: regFrom, To: target, Existing: true})
		p.Files = append(p.Files, patch.File{Path: path.Join(dir, regFrom), Content: []byte(strings.Join(tmplLines, "\n"))})
		s.markTargetTouched(target)
	}

	var content bytes.Buffer
	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(recipe); err != nil {
		return err
	}
	if _, err := parseRecipe(example.Command, content.Bytes()); err != nil {
		return fmt.Errorf("receita gerada: %w", err)
	}
	p.Files = slices.Insert(p.Files, 0, patch.File{Path: dir + Ext, Content: content.Bytes()})
	applied, err := patch.Apply(s.root, p, &s.journal)
	if err != nil {
		return err
	}
	s.result.add(applied)
	for index, run := range runs {
		if len(run.Files) > 0 || hasRegisteredLines[index] {
			run.Line = manifest.LineOf(run)
			s.m.Commands = append(s.m.Commands, run)
			s.markAddedRun(run.Key())
		}
	}
	return nil
}

// reinjectBaseSentinels preserva os sentinels de {{slot "..."}} que já existiam
// no template base de um arquivo ao transformá-lo num template de --register.
func reinjectBaseSentinels(baseRendered []byte, filtered []string) []string {
	baseLines := strings.Split(string(baseRendered), "\n")
	var out []string
	bi, fi := 0, 0
	for bi < len(baseLines) && fi < len(filtered) {
		if _, _, ok := parseSlotSentinel(baseLines[bi]); ok {
			out = append(out, baseLines[bi])
			bi++
			continue
		}
		if _, _, ok := parseSlotSentinel(filtered[fi]); ok {
			out = append(out, filtered[fi])
			fi++
			continue
		}
		if patch.SameLine(baseLines[bi], filtered[fi]) {
			out = append(out, filtered[fi])
			bi++
			fi++
			continue
		}
		if slices.ContainsFunc(filtered[fi+1:], func(later string) bool {
			_, _, isSent := parseSlotSentinel(later)
			return !isSent && patch.SameLine(baseLines[bi], later)
		}) {
			out = append(out, filtered[fi])
			fi++
		} else {
			bi++
		}
	}
	for ; fi < len(filtered); fi++ {
		out = append(out, filtered[fi])
	}
	for ; bi < len(baseLines); bi++ {
		if _, _, ok := parseSlotSentinel(baseLines[bi]); ok {
			out = append(out, baseLines[bi])
		}
	}
	return out
}

// exampleRecipe é a parte da receita usada aqui, sem os campos vazios.
type exampleRecipe struct {
	Summary string                 `json:"summary"`
	Args    []Arg                  `json:"args"`
	Files   []exampleFile          `json:"files"`
	Slots   map[string]exampleSlot `json:"slots,omitempty"`
}

type exampleFile struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Raw      bool   `json:"raw,omitempty"`
	Existing bool   `json:"existing,omitempty"`
}

type exampleSlot struct {
	Unique bool     `json:"unique,omitempty"`
	Lines  []string `json:"lines"`
}

func (s *session) readRegular(rel string) ([]byte, error) {
	target := filepath.Join(s.root, filepath.FromSlash(rel))
	info, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s não existe", rel)
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s não é um arquivo comum", rel)
	}
	return os.ReadFile(target)
}

// nameForms são as formas em que um nome aparece no código, na ordem de
// preferência: num nome de uma palavra só, as três primeiras podem coincidir.
func nameForms(name NameValue) []string {
	return []string{name.Snake, name.Kebab, name.Pascal, name.Camel}
}

func mentions(text string, name NameValue) bool {
	return hasExampleForm(text, name)
}

func renameExample(text string, from, to NameValue) string {
	return replaceExampleForms(text, from, [4]string(nameForms(to)), false)
}

// toTemplate troca as formas de name pelas ações do text/template que as
// produzem. As chaves que já estão no texto são protegidas, inclusive a que
// encosta num nome ("${item}" viraria "${{{.name}}}", que não é um template).
func toTemplate(text string, name NameValue) string {
	return replaceExampleForms(text, name, [4]string{"{{.name}}", "{{.name.Kebab}}", "{{.name.Pascal}}", "{{.name.Camel}}"}, true)
}

type exampleForm struct {
	text  string
	to    string
	camel bool // true quando Snake == Camel e seguido de maiúscula vira Camel
}

func exampleFormsFor(name NameValue, to [4]string) []exampleForm {
	raw := nameForms(name)
	forms := make([]exampleForm, 0, 4)
	for i, form := range raw {
		if form == "" || slices.ContainsFunc(forms, func(other exampleForm) bool { return other.text == form }) {
			continue
		}
		forms = append(forms, exampleForm{
			text:  form,
			to:    to[i],
			camel: i == 0 && name.Snake == name.Camel,
		})
	}
	slices.SortStableFunc(forms, func(a, b exampleForm) int { return len(b.text) - len(a.text) })
	return forms
}

func isIdentByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
}

func isUpperASCII(b byte) bool { return b >= 'A' && b <= 'Z' }

func isLowerASCII(b byte) bool { return b >= 'a' && b <= 'z' }

// matchExampleForm verifica se alguma forma de name casa em text[at:] com
// fronteiras válidas de identificador (evitando trocar "ping" dentro de "typing"
// ou "mapping", mas preservando "run_ping", "userJob", "UserRepo" e "getUser").
func matchExampleForm(text string, at int, forms []exampleForm, camelTo string) (int, string, bool) {
	for _, f := range forms {
		end := at + len(f.text)
		if !strings.HasPrefix(text[at:], f.text) {
			continue
		}
		if at > 0 {
			prev := text[at-1]
			if isUpperASCII(f.text[0]) {
				if len(f.text) == 1 && isIdentByte(prev) {
					continue
				}
				if len(f.text) > 1 && !isLowerASCII(f.text[1]) && isIdentByte(prev) {
					continue
				}
			} else if isIdentByte(prev) {
				continue
			}
		}
		if end < len(text) {
			next := text[end]
			if isIdentByte(next) && !isUpperASCII(next) {
				// Permite sufixo plural simples "s" (ex.: listSampleTasks, "/api/sample-items")
				// quando o nome tem 3+ caracteres e o "s" termina a palavra ou precede maiúscula.
				pluralOK := len(f.text) >= 3 && next == 's' && (end+1 == len(text) || !isIdentByte(text[end+1]) || isUpperASCII(text[end+1]))
				if !pluralOK {
					continue
				}
			}
		}
		rep := f.to
		if f.camel && end < len(text) && isUpperASCII(text[end]) {
			rep = camelTo
		}
		return len(f.text), rep, true
	}
	return 0, "", false
}

func hasExampleForm(text string, name NameValue) bool {
	forms := exampleFormsFor(name, [4]string{"", "", "", ""})
	for at := 0; at < len(text); at++ {
		if _, _, ok := matchExampleForm(text, at, forms, ""); ok {
			return true
		}
	}
	return false
}

func replaceExampleForms(text string, name NameValue, to [4]string, escapeBraces bool) string {
	forms := exampleFormsFor(name, to)
	var out strings.Builder
	last := 0
	for at := 0; at < len(text); {
		if escapeBraces && strings.HasPrefix(text[at:], "{{") {
			out.WriteString(text[last:at])
			out.WriteString(`{{"{{"}}`)
			at += 2
			last = at
			continue
		}
		if escapeBraces && text[at] == '{' {
			if _, _, ok := matchExampleForm(text, at+1, forms, to[3]); ok {
				out.WriteString(text[last:at])
				out.WriteString(`{{"{"}}`)
				at++
				last = at
				continue
			}
		}
		if n, rep, ok := matchExampleForm(text, at, forms, to[3]); ok {
			out.WriteString(text[last:at])
			out.WriteString(rep)
			at += n
			last = at
			continue
		}
		at++
	}
	if last == 0 {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

// registerBlock são linhas seguidas de um arquivo que citam o exemplo, sem a
// indentação comum, e onde pôr o slot para as próximas cópias.
type registerBlock struct {
	lines  []string
	indent string
	at     int
	unique bool
}

// withGoImports acrescenta a blocks os imports Go das pastas goDirs em content
// (ou em reference, se o exemplo já tinha saído), como inserts unique (avulsas):
// assim o import continua enquanto houver uma cópia na pasta e sai quando a
// última é removida.
func withGoImports(blocks []registerBlock, content, reference, registerTarget, mod string, goDirs []string, name NameValue) []registerBlock {
	lines := strings.Split(content, "\n")
	old := strings.Split(reference, "\n")
	registerDir := path.Dir(registerTarget)
	matches := func(trimmed, pkgDir string) bool {
		if strings.HasPrefix(trimmed, "//") {
			return false
		}
		if mod != "" {
			return strings.Contains(trimmed, "\""+mod+"/"+pkgDir+"\"")
		}
		return strings.Contains(trimmed, "/"+pkgDir+"\"") || strings.Contains(trimmed, "\""+pkgDir+"\"")
	}
	for _, pkgDir := range goDirs {
		if pkgDir == registerDir {
			continue
		}
		found := false
		for index, line := range lines {
			if mentions(line, name) {
				continue
			}
			if matches(strings.TrimSpace(line), pkgDir) {
				indent, dedented := dedent([]string{line})
				blocks = append(blocks, registerBlock{lines: dedented, indent: indent, at: index + 1, unique: true})
				found = true
				break
			}
		}
		if !found && reference != "" {
			for refIndex, line := range old {
				if mentions(line, name) || !matches(strings.TrimSpace(line), pkgDir) {
					continue
				}
				at := 0
				for _, prev := range old[:refIndex] {
					if idx := slices.Index(lines[at:], prev); idx >= 0 && !mentions(prev, name) {
						at += idx + 1
					}
				}
				indent, dedented := dedent([]string{line})
				blocks = append(blocks, registerBlock{lines: dedented, indent: indent, at: at, unique: true})
				break
			}
		}
	}
	slices.SortStableFunc(blocks, func(a, b registerBlock) int { return a.at - b.at })
	return blocks
}

// registerBlocks acha os blocos do exemplo name em content. Se ele já foi tirado
// do projeto, usa as linhas de outra cópia (names) ou, sem nenhuma, as de
// reference, o arquivo como era com o exemplo.
func registerBlocks(content, reference string, name NameValue, names []string) []registerBlock {
	lines := strings.Split(content, "\n")
	cites := func(line, target string) bool {
		if !mentions(line, newNameValue(target)) {
			return false
		}
		// order_item também contém item: a linha é do nome mais longo.
		return !slices.ContainsFunc(names, func(other string) bool {
			return other != target && mentions(other, newNameValue(target)) && mentions(line, newNameValue(other))
		})
	}
	isCopy := func(line string) bool {
		return slices.ContainsFunc(names, func(target string) bool { return cites(line, target) })
	}
	find := func(lines []string, target string) []registerBlock {
		var blocks []registerBlock
		for start := 0; start < len(lines); start++ {
			end := start
			for end < len(lines) && cites(lines[end], target) {
				end++
			}
			if end == start {
				continue
			}
			block := registerBlock{at: end}
			for _, line := range lines[start:end] {
				block.lines = append(block.lines, renameExample(line, newNameValue(target), name))
			}
			block.indent, block.lines = dedent(block.lines)
			blocks = append(blocks, block)
			start = end - 1
		}
		return blocks
	}

	for _, target := range names {
		if blocks := find(lines, target); len(blocks) > 0 {
			for index := range blocks {
				for blocks[index].at < len(lines) && isCopy(lines[blocks[index].at]) {
					blocks[index].at++ // depois das outras cópias, para não separá-las
				}
			}
			return blocks
		}
	}
	old := strings.Split(reference, "\n")
	blocks := find(old, name.Snake)
	current, next := 0, 0
	for index := range blocks {
		// Entra depois da última linha anterior ao bloco que ainda existe no arquivo.
		for ; next < blocks[index].at; next++ {
			if found := slices.Index(lines[current:], old[next]); found >= 0 && !cites(old[next], name.Snake) {
				current += found + 1
			}
		}
		blocks[index].at = current
	}
	return blocks
}

// dedent tira a indentação comum das linhas.
func dedent(lines []string) (string, []string) {
	indent := lines[0][:len(lines[0])-len(strings.TrimLeft(lines[0], " \t"))]
	for _, line := range lines[1:] {
		for !strings.HasPrefix(line, indent) {
			indent = indent[:len(indent)-1]
		}
	}
	trimmed := make([]string, len(lines))
	for index, line := range lines {
		trimmed[index] = strings.TrimPrefix(line, indent)
	}
	return indent, trimmed
}

// isBinary usa a mesma heurística do git: um byte NUL no começo do arquivo.
func isBinary(content []byte) bool {
	return bytes.IndexByte(content[:min(len(content), 8000)], 0) >= 0
}
