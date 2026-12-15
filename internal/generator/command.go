package generator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/sinueh/crudding/internal/generator/common"
	"github.com/sinueh/crudding/internal/manifest"
)

// CommandsDir é a pasta dos comandos do projeto (ver manifest.CommandsDir).
const CommandsDir = manifest.CommandsDir

// CommandExt é a extensão das receitas em CommandsDir.
const CommandExt = ".crud"

const (
	// ArgName é o argumento que identifica a execução (ex.: o nome do worker):
	// snake_case, obrigatório, e nos templates expõe .Snake, .Kebab, .Pascal e
	// .Camel. No máximo um por comando.
	ArgName = "name"
	// ArgString é um texto livre de uma linha (o padrão).
	ArgString = "string"
)

var (
	commandNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	argNamePattern     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	snakePattern       = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
)

// ProjectCommand é uma receita de .crudding/commands/<Name>.crud: descreve
// como "crudding add <Name>" altera o projeto, no mesmo formato do
// database.crud.tmpl do "add db" (files, inserts, append, merge), mais os
// argumentos da linha de comando.
type ProjectCommand struct {
	Name    string       `json:"-"`
	Summary string       `json:"summary"`
	Args    []CommandArg `json:"args"`
	// Once impede rodar o comando de novo enquanto houver uma execução
	// registrada no project.crud (ex.: "add cors").
	Once    bool            `json:"once"`
	Files   []commandFile   `json:"files"`
	Inserts []commandInsert `json:"inserts"`
	Append  []commandEdit   `json:"append"`
	Merge   []commandMerge  `json:"merge"`
	// Next são comandos sugeridos ao fim (ex.: "go mod tidy").
	Next []string `json:"next"`
}

// CommandArg é um argumento de um comando do projeto, passado na linha de
// comando como posicional (na ordem declarada) ou como <name>:<valor>.
type CommandArg struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Help     string   `json:"help"`
	Default  string   `json:"default"`
	Required bool     `json:"required"`
	Choices  []string `json:"choices"`
}

// commandFile cria to a partir do template from (relativo à pasta do
// comando). Com raw, from é copiado sem passar pelo text/template.
type commandFile struct {
	From string `json:"from"`
	To   string `json:"to"`
	Raw  bool   `json:"raw"`
}

// commandInsert coloca lines (ou as linhas do template from) logo antes da
// linha marker de into; sem into, vai para o único arquivo do projeto com o
// marker. Com unique, as linhas que o arquivo já tem são puladas.
type commandInsert struct {
	Into   string   `json:"into"`
	Marker string   `json:"marker"`
	Lines  []string `json:"lines"`
	From   string   `json:"from"`
	Unique bool     `json:"unique"`
}

// commandEdit acrescenta ao fim de into as linhas que ele ainda não tem.
type commandEdit struct {
	Into  string   `json:"into"`
	Lines []string `json:"lines"`
	From  string   `json:"from"`
}

// commandMerge mescla value (ou o JSON do template from) no JSON de into.
type commandMerge struct {
	Into  string         `json:"into"`
	Value map[string]any `json:"value"`
	From  string         `json:"from"`
}

// NameValue é o valor de um argumento do tipo name nos templates: {{.name}}
// imprime o snake_case e {{.name.Pascal}}, a forma pedida.
type NameValue struct {
	Snake, Kebab, Pascal, Camel string
}

func (n NameValue) String() string { return n.Snake }

func newNameValue(snake string) NameValue {
	var pascal strings.Builder
	for _, part := range strings.Split(snake, "_") {
		if part != "" {
			pascal.WriteString(strings.ToUpper(part[:1]) + part[1:])
		}
	}
	value := NameValue{Snake: snake, Kebab: strings.ReplaceAll(snake, "_", "-"), Pascal: pascal.String()}
	if value.Pascal != "" {
		value.Camel = strings.ToLower(value.Pascal[:1]) + value.Pascal[1:]
	}
	return value
}

// CommandResult é o resultado de RunProjectCommand.
type CommandResult struct {
	common.Result
	// Next são os comandos sugeridos pela receita, já renderizados.
	Next []string
}

// ProjectCommandNames lista os comandos em .crudding/commands do projeto em
// root, em ordem alfabética (vazio se a pasta não existe).
func ProjectCommandNames(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(CommandsDir)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ler %s: %w", CommandsDir, err)
	}
	var names []string
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), CommandExt); ok && entry.Type().IsRegular() {
			names = append(names, name)
		}
	}
	return names, nil
}

// HasProjectCommand diz se o projeto em root tem a receita name.
func HasProjectCommand(root, name string) bool {
	info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(CommandsDir), name+CommandExt))
	return err == nil && info.Mode().IsRegular()
}

// LoadProjectCommand lê e valida .crudding/commands/<name>.crud do projeto em
// root. A leitura passa por um os.Root, então symlinks não saem do projeto.
func LoadProjectCommand(root, name string) (ProjectCommand, error) {
	if !commandNamePattern.MatchString(name) {
		return ProjectCommand{}, fmt.Errorf("nome de comando inválido %q: use letras minúsculas, números e hífens (ex.: worker, cron-job)", name)
	}
	projectRoot, err := os.OpenRoot(root)
	if err != nil {
		return ProjectCommand{}, fmt.Errorf("abrir projeto: %w", err)
	}
	defer projectRoot.Close()
	recipePath := path.Join(CommandsDir, name+CommandExt)
	content, err := projectRoot.ReadFile(recipePath)
	if errors.Is(err, fs.ErrNotExist) {
		return ProjectCommand{}, fmt.Errorf("o projeto não tem o comando %q (%s não existe)", name, recipePath)
	}
	if err != nil {
		return ProjectCommand{}, fmt.Errorf("ler %s: %w", recipePath, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var command ProjectCommand
	if err := decoder.Decode(&command); err != nil {
		return ProjectCommand{}, fmt.Errorf("%s inválido: %w", recipePath, err)
	}
	command.Name = name
	if err := command.validate(); err != nil {
		return ProjectCommand{}, fmt.Errorf("%s: %w", recipePath, err)
	}
	return command, nil
}

func (c *ProjectCommand) validate() error {
	if len(c.Files)+len(c.Inserts)+len(c.Append)+len(c.Merge) == 0 {
		return errors.New("a receita não faz nada: preencha files, inserts, append ou merge")
	}
	seen := map[string]bool{}
	hasName := false
	for index := range c.Args {
		arg := &c.Args[index]
		if !argNamePattern.MatchString(arg.Name) || arg.Name == "Project" {
			return fmt.Errorf("args[%d]: nome %q inválido: use letras, números e _ (e não Project, reservado para os dados do projeto)", index, arg.Name)
		}
		if seen[arg.Name] {
			return fmt.Errorf("args: %q aparece mais de uma vez", arg.Name)
		}
		seen[arg.Name] = true
		switch arg.Type {
		case "", ArgString:
			arg.Type = ArgString
		case ArgName:
			if hasName {
				return fmt.Errorf("args: só um argumento pode ser do tipo %q", ArgName)
			}
			hasName = true
			arg.Required = true
		default:
			return fmt.Errorf("args[%d]: tipo %q inválido (use %q ou %q)", index, arg.Type, ArgName, ArgString)
		}
		if arg.Default != "" && len(arg.Choices) > 0 && !slices.Contains(arg.Choices, arg.Default) {
			return fmt.Errorf("args[%d]: o default %q não está em choices", index, arg.Default)
		}
	}
	for index, file := range c.Files {
		if file.To == "" || !fs.ValidPath(file.From) || file.From == "." {
			return fmt.Errorf("files[%d]: preencha from (relativo a %s/%s) e to", index, CommandsDir, c.Name)
		}
	}
	for index, insert := range c.Inserts {
		if strings.TrimSpace(insert.Marker) == "" {
			return fmt.Errorf("inserts[%d]: preencha marker", index)
		}
		if err := oneSource(insert.From, insert.Lines != nil); err != nil {
			return fmt.Errorf("inserts[%d]: %w", index, err)
		}
	}
	for index, edit := range c.Append {
		if edit.Into == "" {
			return fmt.Errorf("append[%d]: preencha into", index)
		}
		if err := oneSource(edit.From, edit.Lines != nil); err != nil {
			return fmt.Errorf("append[%d]: %w", index, err)
		}
	}
	for index, merge := range c.Merge {
		if merge.Into == "" {
			return fmt.Errorf("merge[%d]: preencha into", index)
		}
		if err := oneSource(merge.From, merge.Value != nil); err != nil {
			return fmt.Errorf("merge[%d]: %w", index, err)
		}
	}
	return nil
}

func oneSource(from string, inline bool) error {
	if (from == "") == !inline {
		return errors.New("use from (um template da pasta do comando) ou o conteúdo direto, um dos dois")
	}
	if from != "" && (!fs.ValidPath(from) || from == ".") {
		return fmt.Errorf("from %q inválido: use um caminho relativo à pasta do comando, sem \"..\"", from)
	}
	return nil
}

// NameArg devolve o argumento do tipo name, se houver.
func (c ProjectCommand) NameArg() (CommandArg, bool) {
	index := slices.IndexFunc(c.Args, func(arg CommandArg) bool { return arg.Type == ArgName })
	if index < 0 {
		return CommandArg{}, false
	}
	return c.Args[index], true
}

// Bind lê os argumentos da linha de comando: <arg>:<valor> preenche o
// argumento pelo nome e os posicionais preenchem os que faltam, na ordem
// declarada. Aplica os defaults e valida tipos, choices e obrigatórios.
func (c ProjectCommand) Bind(tokens []string) (map[string]string, error) {
	values := map[string]string{}
	var positional []string
	for _, token := range tokens {
		key, value, ok := strings.Cut(token, ":")
		if ok && slices.ContainsFunc(c.Args, func(arg CommandArg) bool { return arg.Name == key }) {
			if _, dup := values[key]; dup {
				return nil, fmt.Errorf("argumento %s informado mais de uma vez", key)
			}
			values[key] = value
			continue
		}
		if ok && argNamePattern.MatchString(key) && !strings.Contains(value, "/") {
			return nil, fmt.Errorf("argumento desconhecido %q (o comando %s aceita: %s)", key, c.Name, c.argNames())
		}
		positional = append(positional, token)
	}
	for _, arg := range c.Args {
		if len(positional) == 0 {
			break
		}
		if _, ok := values[arg.Name]; !ok {
			values[arg.Name], positional = positional[0], positional[1:]
		}
	}
	if len(positional) > 0 {
		return nil, fmt.Errorf("argumentos inesperados: %s", strings.Join(positional, " "))
	}
	for _, arg := range c.Args {
		value, ok := values[arg.Name]
		if !ok || value == "" {
			if arg.Required && arg.Default == "" {
				return nil, fmt.Errorf("falta o argumento %s (%s)", arg.Name, c.argHelp(arg))
			}
			values[arg.Name] = arg.Default
			continue
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("argumento %s: o valor não pode ter quebras de linha", arg.Name)
		}
		if len(arg.Choices) > 0 && !slices.Contains(arg.Choices, value) {
			return nil, fmt.Errorf("argumento %s: valor %q inválido (use %s)", arg.Name, value, strings.Join(arg.Choices, ", "))
		}
		if arg.Type == ArgName && !snakePattern.MatchString(value) {
			return nil, fmt.Errorf("argumento %s: %q inválido: use snake_case com letras minúsculas, números e sublinhados, começando por letra", arg.Name, value)
		}
	}
	return values, nil
}

func (c ProjectCommand) argNames() string {
	names := make([]string, len(c.Args))
	for index, arg := range c.Args {
		names[index] = arg.Name
	}
	if len(names) == 0 {
		return "nenhum argumento"
	}
	return strings.Join(names, ", ")
}

func (c ProjectCommand) argHelp(arg CommandArg) string {
	if arg.Help != "" {
		return arg.Help
	}
	if arg.Type == ArgName {
		return "nome em snake_case"
	}
	return "texto"
}

// RunProjectCommand executa o comando com os valores de Bind: monta um
// common.Patch com a receita, aplica (validando tudo antes de gravar e
// desfazendo se a gravação falhar) e registra a execução no project.crud.
func RunProjectCommand(root string, m manifest.Manifest, command ProjectCommand, values map[string]string) (CommandResult, error) {
	m = current(root, m)
	runName := ""
	if arg, ok := command.NameArg(); ok {
		runName = values[arg.Name]
	}
	if command.Once && slices.ContainsFunc(m.Commands, func(run manifest.CommandRun) bool { return run.Command == command.Name }) {
		return CommandResult{}, fmt.Errorf("o comando %s só pode ser executado uma vez e já está registrado no %s (use crudding remove %s para desfazer)", command.Name, manifest.FileName, command.Name)
	}
	if m.FindCommandRun(command.Name, runName) >= 0 {
		return CommandResult{}, fmt.Errorf("%s já foi executado para %q (registrado no %s)", command.Name, runName, manifest.FileName)
	}

	data := commandData(m, command, values)
	projectRoot, err := os.OpenRoot(root)
	if err != nil {
		return CommandResult{}, fmt.Errorf("abrir projeto: %w", err)
	}
	defer projectRoot.Close()
	templates, err := fs.Sub(projectRoot.FS(), path.Join(CommandsDir, command.Name))
	if err != nil {
		return CommandResult{}, err
	}

	patch, run, err := command.patch(root, m, templates, data)
	if err != nil {
		return CommandResult{}, fmt.Errorf("comando %s: %w", command.Name, err)
	}
	run.Name = runName
	newDirs := missingDirectories(root, patch)

	result, err := common.Apply(root, templates, patch)
	if err != nil {
		return CommandResult{}, fmt.Errorf("comando %s: %w", command.Name, err)
	}

	run.Files = slices.Clone(result.Created)
	run.Directories = newDirs
	if len(command.Args) > 0 {
		run.Args = map[string]string{}
		for _, arg := range command.Args {
			if arg.Type != ArgName {
				run.Args[arg.Name] = values[arg.Name]
			}
		}
		if len(run.Args) == 0 {
			run.Args = nil
		}
	}
	updated := current(root, m)
	updated.Commands = append(updated.Commands, run)
	if err := common.RecordCreated(&updated, result.Created); err != nil {
		return CommandResult{}, err
	}
	if err := manifest.Write(root, updated); err != nil {
		return CommandResult{}, err
	}

	next := make([]string, 0, len(command.Next))
	for index, line := range command.Next {
		rendered, err := renderString(fmt.Sprintf("next[%d]", index), line, data)
		if err != nil {
			return CommandResult{}, err
		}
		next = append(next, rendered)
	}
	return CommandResult{Result: result, Next: next}, nil
}

// commandData monta os dados dos templates: os argumentos no nível de cima
// ({{.queue}}, {{.name.Pascal}}) e os dados do projeto em .Project.
func commandData(m manifest.Manifest, command ProjectCommand, values map[string]string) map[string]any {
	projectData := common.TemplateData(m.Config())
	for key, value := range m.Vars {
		if _, ok := projectData[key]; !ok {
			projectData[key] = value
		}
	}
	data := map[string]any{"Project": projectData}
	for _, arg := range command.Args {
		if arg.Type == ArgName {
			data[arg.Name] = newNameValue(values[arg.Name])
		} else {
			data[arg.Name] = values[arg.Name]
		}
	}
	return data
}

// patch traduz a receita num common.Patch e já devolve o que deve ir para o
// registro da execução (inserts em arquivos existentes e arquivos editados).
func (c ProjectCommand) patch(root string, m manifest.Manifest, templates fs.FS, data map[string]any) (common.Patch, manifest.CommandRun, error) {
	run := manifest.CommandRun{Command: c.Name}
	patch := common.Patch{Data: data}
	creates := map[string]bool{}

	for index, file := range c.Files {
		to, err := renderPath(fmt.Sprintf("files[%d].to", index), file.To, data)
		if err != nil {
			return patch, run, err
		}
		if creates[to] {
			return patch, run, fmt.Errorf("files: %s aparece mais de uma vez", to)
		}
		creates[to] = true
		if !file.Raw {
			patch.Files = append(patch.Files, common.File{TemplatePath: file.From, OutputPath: to})
			continue
		}
		content, err := fs.ReadFile(templates, file.From)
		if err != nil {
			return patch, run, fmt.Errorf("files[%d]: %w", index, err)
		}
		patch.Raw = append(patch.Raw, common.RawFile{OutputPath: to, Content: content})
	}

	for index, insert := range c.Inserts {
		label := fmt.Sprintf("inserts[%d]", index)
		into := insert.Into
		if into != "" {
			var err error
			if into, err = renderPath(label+".into", into, data); err != nil {
				return patch, run, err
			}
		} else {
			var err error
			if into, err = fileWithMarker(root, m.Files, strings.TrimSpace(insert.Marker)); err != nil {
				return patch, run, fmt.Errorf("%s: %w", label, err)
			}
		}
		lines, err := commandLines(label, templates, insert.From, insert.Lines, data)
		if err != nil {
			return patch, run, err
		}
		if insert.Unique {
			lines = withoutExisting(root, into, lines)
		}
		if len(lines) == 0 {
			continue
		}
		patch.Inserts = append(patch.Inserts, common.Insert{Path: into, Marker: strings.TrimSpace(insert.Marker), Lines: lines})
		if !creates[into] {
			run.Inserts = append(run.Inserts, manifest.InsertedLines{Path: into, Lines: lines})
		}
	}

	for index, edit := range c.Append {
		label := fmt.Sprintf("append[%d]", index)
		into, err := renderPath(label+".into", edit.Into, data)
		if err != nil {
			return patch, run, err
		}
		lines, err := commandLines(label, templates, edit.From, edit.Lines, data)
		if err != nil {
			return patch, run, err
		}
		before := len(patch.Rewrites)
		if err := addRewrite(&patch, root, into, func(content []byte) ([]byte, error) {
			return appendMissingLines(content, lines), nil
		}); err != nil {
			return patch, run, fmt.Errorf("%s: %w", label, err)
		}
		if len(patch.Rewrites) > before && !slices.Contains(run.Edited, into) {
			run.Edited = append(run.Edited, into)
		}
	}

	for index, merge := range c.Merge {
		label := fmt.Sprintf("merge[%d]", index)
		into, err := renderPath(label+".into", merge.Into, data)
		if err != nil {
			return patch, run, err
		}
		values := merge.Value
		if merge.From != "" {
			content, err := common.Render(templates, merge.From, data)
			if err != nil {
				return patch, run, err
			}
			if err := json.Unmarshal(content, &values); err != nil {
				return patch, run, fmt.Errorf("%s: decodificar %s: %w", label, merge.From, err)
			}
		} else {
			rendered, err := renderValue(label+".value", values, data)
			if err != nil {
				return patch, run, err
			}
			values = rendered.(map[string]any)
		}
		before := len(patch.Rewrites)
		if err := addRewrite(&patch, root, into, func(content []byte) ([]byte, error) {
			return mergeJSON(content, values)
		}); err != nil {
			return patch, run, fmt.Errorf("%s: %w", label, err)
		}
		if len(patch.Rewrites) > before && !slices.Contains(run.Edited, into) {
			run.Edited = append(run.Edited, into)
		}
	}
	return patch, run, nil
}

// commandLines devolve as linhas de um insert/append: o template from ou as
// linhas inline, cada uma renderizada.
func commandLines(label string, templates fs.FS, from string, inline []string, data map[string]any) ([]string, error) {
	if from != "" {
		return renderLines(templates, from, data)
	}
	lines := make([]string, 0, len(inline))
	for index, line := range inline {
		rendered, err := renderString(fmt.Sprintf("%s.lines[%d]", label, index), line, data)
		if err != nil {
			return nil, err
		}
		lines = append(lines, strings.Split(rendered, "\n")...)
	}
	return lines, nil
}

// renderPath renderiza um caminho do projeto e confere que ele fica dentro
// do projeto, fora do project.crud e da pasta dos comandos.
func renderPath(label, text string, data map[string]any) (string, error) {
	rel, err := renderString(label, text, data)
	if err != nil {
		return "", err
	}
	if !fs.ValidPath(rel) || rel == "." || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("%s: caminho %q inválido: use um caminho relativo dentro do projeto, sem \"..\"", label, rel)
	}
	if rel == manifest.FileName || rel == CommandsDir || strings.HasPrefix(rel, CommandsDir+"/") {
		return "", fmt.Errorf("%s: %s não pode ser alterado por um comando", label, rel)
	}
	return rel, nil
}

func renderString(label, text string, data map[string]any) (string, error) {
	if !strings.Contains(text, "{{") {
		return text, nil
	}
	funcs := template.FuncMap{"replace": strings.ReplaceAll}
	parsed, err := template.New(label).Option("missingkey=error").Funcs(funcs).Parse(text)
	if err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	var output strings.Builder
	if err := parsed.Execute(&output, data); err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	return output.String(), nil
}

// renderValue renderiza os textos de um valor JSON (objetos e listas são
// percorridos).
func renderValue(label string, value any, data map[string]any) (any, error) {
	switch typed := value.(type) {
	case string:
		return renderString(label, typed, data)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			rendered, err := renderValue(label+"."+key, item, data)
			if err != nil {
				return nil, err
			}
			out[key] = rendered
		}
		return out, nil
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			rendered, err := renderValue(fmt.Sprintf("%s[%d]", label, index), item, data)
			if err != nil {
				return nil, err
			}
			out[index] = rendered
		}
		return out, nil
	}
	return value, nil
}

// missingDirectories devolve as pastas dos arquivos novos do patch que ainda
// não existem, para o remove apagá-las se ficarem vazias.
func missingDirectories(root string, patch common.Patch) []string {
	var outputs []string
	for _, file := range patch.Files {
		outputs = append(outputs, file.OutputPath)
	}
	for _, file := range patch.Raw {
		outputs = append(outputs, file.OutputPath)
	}
	var dirs []string
	for _, output := range outputs {
		for dir := path.Dir(output); dir != "."; dir = path.Dir(dir) {
			if slices.Contains(dirs, dir) || exists(root, dir) {
				continue
			}
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	return dirs
}

// RemoveProjectCommand desfaz uma execução registrada de command: apaga os
// arquivos criados (e as pastas que ficarem vazias) e tira os blocos
// inseridos. Não precisa da receita, só do registro no project.crud. Com
// name vazio e uma única execução registrada, remove essa. Devolve avisos do
// que não pôde ser desfeito.
func RemoveProjectCommand(root string, m manifest.Manifest, command, name string) (common.RemoveResult, []string, error) {
	m = current(root, m)
	index := m.FindCommandRun(command, name)
	if index < 0 && name == "" {
		var names []string
		for _, run := range m.Commands {
			if run.Command == command {
				names = append(names, run.Name)
			}
		}
		switch len(names) {
		case 0:
		case 1:
			index = m.FindCommandRun(command, names[0])
		default:
			return common.RemoveResult{}, nil, fmt.Errorf("%s foi executado mais de uma vez; informe qual remover: %s", command, strings.Join(names, ", "))
		}
	}
	if index < 0 {
		target := command
		if name != "" {
			target += " " + name
		}
		return common.RemoveResult{}, nil, fmt.Errorf("nenhuma execução de %s registrada no %s", target, manifest.FileName)
	}
	run := m.Commands[index]

	var notes []string
	plan := common.RemovalPlan{Directories: run.Directories}
	for _, file := range run.Files {
		if checkErr := checkRecordedPath(file); checkErr != nil {
			return common.RemoveResult{}, nil, checkErr
		}
		plan.Files = append(plan.Files, file)
	}
	contents := map[string][]byte{}
	for _, insert := range run.Inserts {
		if checkErr := checkRecordedPath(insert.Path); checkErr != nil {
			return common.RemoveResult{}, nil, checkErr
		}
		content, ok := contents[insert.Path]
		if !ok {
			var err error
			if content, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(insert.Path))); err != nil {
				notes = append(notes, fmt.Sprintf("%s não pôde ser lido; as linhas inseridas por %s não foram removidas", insert.Path, command))
				continue
			}
		}
		changed, found := common.RemoveBlock(content, insert.Lines)
		if !found {
			notes = append(notes, fmt.Sprintf("%s: as linhas inseridas por %s mudaram ou já foram apagadas; confira à mão", insert.Path, command))
			continue
		}
		contents[insert.Path] = changed
		plan.Removals = append(plan.Removals, common.LineRemoval{Path: insert.Path, Lines: insert.Lines, Block: true})
	}
	for _, edited := range run.Edited {
		notes = append(notes, fmt.Sprintf("%s foi alterado por append/merge e não foi revertido (ex.: dependências); ajuste à mão se precisar", edited))
	}

	result, err := common.Remove(root, plan)
	if err != nil {
		return common.RemoveResult{}, nil, err
	}
	updated := current(root, m)
	if i := updated.FindCommandRun(run.Command, run.Name); i >= 0 {
		updated.Commands = slices.Delete(updated.Commands, i, i+1)
	}
	common.RecordRemoved(root, &updated, result.Removed)
	if err := manifest.Write(root, updated); err != nil {
		return common.RemoveResult{}, nil, err
	}
	return result, notes, nil
}

// checkRecordedPath recusa caminhos do registro que saiam do projeto (o
// project.crud pode ter sido editado à mão).
func checkRecordedPath(rel string) error {
	if !fs.ValidPath(rel) || rel == "." || rel == manifest.FileName || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return fmt.Errorf("caminho %q inválido no campo commands do %s", rel, manifest.FileName)
	}
	return nil
}
