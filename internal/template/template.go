// Package template guarda projetos inteiros como modelo para outros: copia a
// pasta, trocando o nome do projeto. Não gera código; o que o projeto novo
// souber acrescentar vem dos comandos que estiverem em .crudding/commands.
package template

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/patch"
	"github.com/sinueh/crudding/internal/project"
	"github.com/sinueh/crudding/internal/remote"
)

// DirEnv troca a pasta dos templates (usado nos testes).
const DirEnv = "CRUDDING_TEMPLATES_DIR"

// Dir é a pasta dos templates: ~/.crudding/templates/<nome>/.
func Dir() (string, error) {
	if dir := os.Getenv(DirEnv); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("localizar a pasta do usuário: %w", err)
	}
	return filepath.Join(home, ".crudding", "templates"), nil
}

// Info descreve um template salvo.
type Info struct {
	Name     string
	Dir      string
	Stack    string
	Commands []string       // os comandos que os projetos dele terão
	Remote   *remote.Remote // de onde veio, se foi baixado
	Err      error          // por que não pode ser usado
}

// List devolve os templates salvos, em ordem alfabética.
func List() ([]Info, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("listar os templates: %w", err)
	}
	remotes, err := remote.Store{Dir: dir}.Remotes()
	if err != nil {
		return nil, err
	}
	var list []Info
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") { // oculta: versão antiga guardada pelo update
			continue
		}
		info := describe(filepath.Join(dir, entry.Name()))
		if origin, ok := remotes[entry.Name()]; ok {
			info.Remote = &origin
		}
		list = append(list, info)
	}
	return list, nil
}

func describe(dir string) Info {
	info := Info{Name: filepath.Base(dir), Dir: dir}
	target := filepath.Join(dir, manifest.FileName)
	m, err := manifest.Read(dir)
	if errors.Is(err, manifest.ErrOld) { // convertido ao ser usado
		var old manifest.V1
		old, err = manifest.ReadV1(target)
		m = manifest.Manifest{Language: old.Language, Runtime: old.Runtime, Framework: old.Framework, Architecture: old.Architecture}
	}
	info.Stack, info.Err = m.Stack(), err
	recipes, _ := filepath.Glob(filepath.Join(dir, filepath.FromSlash(manifest.CommandsDir), "*"+command.Ext))
	for _, recipe := range recipes {
		info.Commands = append(info.Commands, strings.TrimSuffix(filepath.Base(recipe), command.Ext))
	}
	return info
}

// find devolve a pasta do template name.
func find(name string) (string, error) {
	if err := project.ValidateName(name); err != nil {
		return "", fmt.Errorf("nome de template inválido %q: %w", name, err)
	}
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, name)
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return "", fmt.Errorf("template %q não encontrado; veja os salvos com: crudding template list", name)
	}
	return target, nil
}

// Save guarda o projeto de source como o template name, sem sobrescrever outro.
// Name vazio usa o nome da pasta.
func Save(source, name string) (Info, command.Result, error) {
	if name == "" {
		absolute, err := filepath.Abs(source)
		if err != nil {
			return Info{}, command.Result{}, fmt.Errorf("resolver %s: %w", source, err)
		}
		name = filepath.Base(absolute)
	}
	if err := project.ValidateName(name); err != nil {
		return Info{}, command.Result{}, fmt.Errorf("nome de template inválido %q: %w", name, err)
	}
	dir, err := Dir()
	if err != nil {
		return Info{}, command.Result{}, err
	}
	target := filepath.Join(dir, name)
	result, err := copyProject(source, target, name, nil)
	if err != nil {
		return Info{}, command.Result{}, err
	}
	return describe(target), result, nil
}

// Use cria em destination o projeto projectName a partir do template name e
// executa steps nele. Se algo falhar, apaga o que criou.
func Use(name, destination, projectName string, steps []command.Step) (result command.Result, err error) {
	source, err := find(name)
	if err != nil {
		return command.Result{}, err
	}
	if err := project.ValidateName(projectName); err != nil {
		return command.Result{}, err
	}
	dir, err := Dir()
	if err != nil {
		return command.Result{}, err
	}
	remotes, err := remote.Store{Dir: dir}.Remotes()
	if err != nil {
		return command.Result{}, err
	}
	var origin *manifest.Template
	if from, ok := remotes[name]; ok {
		origin = versionOf(name, from)
	}
	result, err = copyProject(source, destination, projectName, origin)
	if err != nil || len(steps) == 0 {
		return result, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(destination)
		}
	}()
	catalog, err := command.OpenCatalog(destination)
	if err != nil {
		return command.Result{}, err
	}
	defer catalog.Close()
	added, err := command.Add(destination, catalog, steps)
	if err != nil {
		return command.Result{}, err
	}
	added.Created = append(result.Created, added.Created...)
	added.Warnings = append(result.Warnings, added.Warnings...)
	added.Modified = nil // tudo é novo
	return added, nil
}

// store baixa templates de repositórios git. result recebe os avisos do Save.
func store(result *command.Result) (remote.Store, error) {
	dir, err := Dir()
	return remote.Store{Dir: dir, Kind: "template", Command: "crudding template", Install: func(source, target string) error {
		copied, err := copyProject(source, target, filepath.Base(target), nil)
		*result = copied
		return err
	}}, err
}

// Pull baixa o projeto de um repositório git e o guarda como o template name.
func Pull(origin remote.Remote, name string) (Info, command.Result, error) {
	var result command.Result
	from, err := store(&result)
	if err != nil {
		return Info{}, command.Result{}, err
	}
	name, origin, err = from.Pull(origin, name)
	if err != nil {
		return Info{}, command.Result{}, err
	}
	info := describe(filepath.Join(from.Dir, name))
	info.Remote = &origin
	return info, result, nil
}

// Update baixa de novo um template; false se ele já estava em dia.
func Update(name string) (Info, command.Result, bool, error) {
	var result command.Result
	from, err := store(&result)
	if err != nil {
		return Info{}, command.Result{}, false, err
	}
	origin, updated, err := from.Update(name)
	if err != nil {
		return Info{}, command.Result{}, false, err
	}
	info := describe(filepath.Join(from.Dir, name))
	info.Remote = &origin
	return info, result, updated, nil
}

// copyProject copia o projeto de source para target, que não pode existir, com o
// nome trocado para name nos caminhos e nos textos. Um project.crud da versão
// antiga é convertido na cópia; source nunca muda. origin é o template que o
// "crudding update" vai seguir no projeto; nil se não houver. extraFrom são
// nomes antigos do template que ainda podem aparecer nos arquivos.
func copyProject(source, target, name string, origin *manifest.Template, extraFrom ...string) (result command.Result, err error) {
	if source, err = filepath.Abs(source); err != nil {
		return result, fmt.Errorf("resolver %s: %w", source, err)
	}
	if target, err = filepath.Abs(target); err != nil {
		return result, fmt.Errorf("resolver %s: %w", target, err)
	}
	if info, err := os.Stat(source); err != nil || !info.IsDir() {
		return result, fmt.Errorf("a pasta %s não existe", source)
	}
	if rel, err := filepath.Rel(source, target); err == nil && filepath.IsLocal(rel) {
		return result, fmt.Errorf("o destino não pode ficar dentro de %s", source)
	}
	if _, err := os.Lstat(target); err == nil {
		return result, fmt.Errorf("%s já existe", target)
	}

	config, runs, old, err := readConfig(source)
	if err != nil {
		return result, err
	}
	from, _ := config["name"].(string)
	if from == "" {
		from = filepath.Base(source)
	}
	rename := renamer(from, name, extraFrom...)
	var ignored []string
	patterns, _ := config["ignore"].([]any)
	for _, pattern := range patterns {
		if text, ok := pattern.(string); ok {
			ignored = append(ignored, text)
		}
	}
	if lang, _ := config["language"].(string); lang != "" {
		if stack, ok := command.StackFor(source, lang); ok {
			ignored = append(ignored, stack.Ignore...)
		}
	}
	ignore, err := newIgnoreMatcher(append(ignored, alwaysIgnored...))
	if err != nil {
		return result, err
	}

	defer func() {
		if err != nil {
			_ = os.RemoveAll(target)
		}
	}()
	if err := os.MkdirAll(target, 0o755); err != nil {
		return result, fmt.Errorf("criar %s: %w", target, err)
	}
	files := os.DirFS(source)
	err = fs.WalkDir(files, ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil || rel == "." || rel == manifest.FileName {
			return err
		}
		if rel == manifest.LockFile || rel == manifest.RunsDir { // gravado no fim, com os nomes trocados
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if ignore.match(rel) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		inCommands := strings.HasPrefix(rel+"/", manifest.CommandsDir+"/")
		renamed := rel
		if !inCommands { // o nome de uma receita é o do comando
			renamed = rename.Replace(rel)
		}
		output := filepath.Join(target, filepath.FromSlash(renamed))
		if entry.IsDir() {
			return os.MkdirAll(output, 0o755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s não é um arquivo comum (links não são aceitos); ponha-o em \"ignore\" no %s", rel, manifest.FileName)
		}
		content, err := fs.ReadFile(files, rel)
		if err != nil {
			return err
		}
		if !isBinary(content) {
			if inCommands && strings.HasSuffix(rel, command.Ext) {
				content = renameRecipe(rename, content)
			} else if inCommands && strings.HasSuffix(rel, ".tmpl") {
				content = []byte(replaceOutsideTemplates(rename, string(content)))
			} else {
				content = []byte(rename.Replace(string(content)))
			}
		}
		// Como o git, só o bit de execução é preservado.
		out, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644|info.Mode().Perm()&0o111)
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("mais de um arquivo viraria %s", renamed)
		}
		if err != nil {
			return err
		}
		_, err = out.Write(content)
		return errors.Join(err, out.Close())
	})
	if err != nil {
		return result, fmt.Errorf("copiar %s: %w", source, err)
	}

	// A stack e as origens remotas não são trocadas: um template chamado "go" não
	// muda a linguagem nem a URL de um pacote.
	for key, value := range config {
		switch key {
		case "version", "language", "runtime", "framework", "architecture", "ignore", "template", "packs":
		case "layout":
			config[key] = renameTemplateValue(rename, value)
		case "commands":
			if old {
				config[key] = renameValue(rename, value)
			}
		default:
			config[key] = renameValue(rename, value)
		}
	}
	config["name"] = name
	if !old {
		config["version"] = manifest.Version
	}
	content, err := json.Marshal(config)
	if err != nil {
		return result, err
	}
	var m manifest.Manifest
	if old {
		saved := filepath.Join(target, manifest.FileName)
		if err := os.WriteFile(saved, content, 0o644); err != nil {
			return result, fmt.Errorf("gravar %s: %w", saved, err)
		}
		if result, err = command.Upgrade(target); err == nil {
			m, err = command.Load(target)
		}
	} else {
		m, err = manifest.Decode(manifest.Files{manifest.FileName: content})
		m.Commands = renameRuns(rename, source, m.Language, runs)
	}
	if err != nil {
		return result, err
	}
	if warn := warnReservedTemplateName(source, from, name, m); warn != "" {
		result.Warnings = append(result.Warnings, warn)
	}
	m.Template = origin // não o de que source veio
	if err = manifest.Write(target, m); err != nil {
		return result, err
	}
	// Numa cópia nova tudo foi criado, inclusive o que a conversão mudou.
	result = command.Result{Warnings: result.Warnings}
	err = fs.WalkDir(os.DirFS(target), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			result.Created = append(result.Created, rel)
		}
		return err
	})
	return result, err
}

// readConfig lê o project.crud de source, já no formato atual, para trocar o nome
// nos valores. runs é o que os comandos fizeram. old diz se é da versão 1, que vem
// como está no arquivo. Uma pasta sem project.crud também serve.
func readConfig(source string) (config map[string]any, runs []manifest.Run, old bool, err error) {
	var content []byte
	m, err := command.Load(source)
	switch {
	case err == nil:
		var files manifest.Files
		files, err = manifest.Encode(m)
		content, runs = files[manifest.FileName], m.Commands
	case errors.Is(err, manifest.ErrOld):
		old = true
		content, err = os.ReadFile(filepath.Join(source, manifest.FileName))
	case errors.Is(err, fs.ErrNotExist):
		return map[string]any{"name": filepath.Base(source)}, nil, false, nil
	}
	if err == nil {
		err = json.Unmarshal(content, &config)
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("ler o %s de %s: %w", manifest.FileName, source, err)
	}
	return config, runs, old, nil
}

// renameRuns troca o nome no que os comandos de source fizeram. Do código inserido
// só há a marca: ela é refeita com as linhas achadas em source, renomeadas. A de
// linhas que mudaram fica como está, e o remove avisa, como avisaria em source.
func renameRuns(rename *project.WordReplacer, source, language string, runs []manifest.Run) []manifest.Run {
	list := func(items []string) []string {
		renamed := slices.Clone(items)
		for index := range renamed {
			renamed[index] = rename.Replace(renamed[index])
		}
		return renamed
	}
	catalog, _ := command.OpenCatalog(source)
	if catalog != nil {
		defer catalog.Close()
	}
	recipeOf := func(cmd string) (command.Recipe, bool) {
		if catalog == nil || cmd == "" {
			return command.Recipe{}, false
		}
		recipe, err := catalog.Load(language, cmd)
		return recipe, err == nil
	}
	firstArgIsChoice := func(recipe command.Recipe) bool {
		for _, arg := range recipe.Args {
			if arg.Type == command.TypeFlag {
				continue
			}
			return len(arg.Choices) > 0
		}
		return false
	}
	// O comando é o nome de uma receita: só os argumentos livres depois dele
	// mudam. Um template chamado "base" não muda o comando, e um chamado
	// "postgres" não muda "db postgres" (que tem choices fixas).
	renameLine := func(text string) string {
		if text == "" {
			return text
		}
		tokens, err := manifest.SplitLine(text)
		if err != nil || len(tokens) < 2 {
			return text
		}
		recipe, ok := recipeOf(tokens[0])
		if !ok {
			cmd, rest, _ := strings.Cut(text, " ")
			return cmd + " " + rename.Replace(rest)
		}
		byName := map[string]command.Arg{}
		var positional []command.Arg
		hasFields := false
		for _, arg := range recipe.Args {
			byName[arg.Name] = arg
			if arg.Type == command.TypeFields {
				hasFields = true
			}
			if arg.Type != command.TypeFlag && arg.Type != command.TypeFields {
				positional = append(positional, arg)
			}
		}
		out := []string{tokens[0]}
		pos := 0
		for _, tok := range tokens[1:] {
			switch {
			case strings.HasPrefix(tok, "-") || byName[tok].Type == command.TypeFlag:
				out = append(out, tok)
			case strings.Contains(tok, ":"):
				key, val, _ := strings.Cut(tok, ":")
				if arg, named := byName[key]; named {
					if len(arg.Choices) > 0 || arg.Type == command.TypeFlag {
						out = append(out, tok)
					} else {
						out = append(out, key+":"+rename.Replace(val))
					}
				} else if hasFields {
					out = append(out, rename.Replace(key)+":"+val)
				} else {
					out = append(out, rename.Replace(tok))
				}
			default:
				if pos < len(positional) && len(positional[pos].Choices) > 0 {
					out = append(out, tok)
				} else {
					out = append(out, rename.Replace(tok))
				}
				pos++
			}
		}
		return manifest.JoinLine(out)
	}
	renamed := make([]manifest.Run, len(runs))
	for index, run := range runs {
		run.Line = renameLine(run.Line)
		if recipe, ok := recipeOf(run.Command); !ok || !firstArgIsChoice(recipe) {
			run.Name = rename.Replace(run.Name)
		}
		run.Files, run.Kept, run.Merged = list(run.Files), list(run.Kept), list(run.Merged)
		run.Uses = slices.Clone(run.Uses)
		for index := range run.Uses {
			run.Uses[index] = renameLine(run.Uses[index])
		}
		run.Shared, run.Inserts, run.Merges = slices.Clone(run.Shared), slices.Clone(run.Inserts), slices.Clone(run.Merges)
		for index := range run.Shared {
			shared := &run.Shared[index]
			if content, err := readInside(source, shared.Path); err == nil && shared.IsInitial(string(content)) {
				*shared = manifest.NewShared(shared.Path, rename.Replace(string(content)))
			}
			shared.Path = rename.Replace(shared.Path)
		}
		for index := range run.Inserts {
			insert := &run.Inserts[index]
			if content, err := readInside(source, insert.Path); err == nil {
				if lines, at := patch.FindMarked(content, insert.Count, insert.Mark); at >= 0 {
					insert.Mark = patch.Mark(list(lines)...)
				}
			}
			insert.Path = rename.Replace(insert.Path)
		}
		for index, merge := range run.Merges {
			value := map[string]any{}
			if content, err := json.Marshal(merge.Value); err == nil && json.Unmarshal([]byte(rename.Replace(string(content))), &value) == nil {
				merge.Value = value
			}
			run.Merges[index] = manifest.Merge{Path: rename.Replace(merge.Path), Value: merge.Value}
		}
		renamed[index] = run
	}
	return renamed
}

// warnReservedTemplateName avisa quando o nome do template colide com um
// identificador comum da stack ou com um banco usado no projeto, caso em que a
// troca de palavras inteiras pode alterar código gerado pelas receitas.
func warnReservedTemplateName(source, from, to string, m manifest.Manifest) string {
	if from == "" || from == to || m.Language == "" {
		return ""
	}
	slug := project.Slug(from)
	snake := strings.ReplaceAll(slug, "-", "_")
	matches := func(word string) bool {
		return word != "" && (from == word || slug == word || snake == word)
	}
	reserved := false
	if stack, ok := command.StackFor(source, m.Language); ok {
		for _, word := range stack.ReservedNames {
			if matches(word) {
				reserved = true
				break
			}
		}
	}
	if !reserved {
		for _, run := range m.Commands {
			if (run.Command == "db" || run.Command == "compose") && matches(run.Name) {
				reserved = true
				break
			}
		}
	}
	if !reserved {
		return ""
	}
	return fmt.Sprintf("o nome do template %q coincide com um identificador comum da stack ou do banco; a troca por %q pode alterar código gerado (evite nomes como api, app ou postgres ao salvar o template)", from, to)
}

// readInside lê um arquivo de source, sem sair dela: o caminho vem do lock.
func readInside(source, rel string) ([]byte, error) {
	root, err := os.OpenRoot(source)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(filepath.FromSlash(rel))
}

func renameValue(rename *project.WordReplacer, value any) any {
	switch typed := value.(type) {
	case string:
		return rename.Replace(typed)
	case []any:
		for index := range typed {
			typed[index] = renameValue(rename, typed[index])
		}
	case map[string]any:
		for key := range typed {
			typed[key] = renameValue(rename, typed[key])
		}
	}
	return value
}

func renameTemplateValue(rename *project.WordReplacer, value any) any {
	switch typed := value.(type) {
	case string:
		return replaceOutsideTemplates(rename, typed)
	case []any:
		for index := range typed {
			typed[index] = renameTemplateValue(rename, typed[index])
		}
	case map[string]any:
		for key := range typed {
			typed[key] = renameTemplateValue(rename, typed[key])
		}
	}
	return value
}

// replaceOutsideTemplates aplica rename.Replace apenas fora de diretivas Go
// template ({{...}}), para que um template chamado "name" não estrague
// placeholders como {{.name}} em layout ou receitas.
func replaceOutsideTemplates(rename *project.WordReplacer, text string) string {
	if !strings.Contains(text, "{{") {
		return rename.Replace(text)
	}
	var out strings.Builder
	for len(text) > 0 {
		open := strings.Index(text, "{{")
		if open < 0 {
			out.WriteString(rename.Replace(text))
			break
		}
		out.WriteString(rename.Replace(text[:open]))
		rest := text[open:]
		close := strings.Index(rest, "}}")
		if close < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:close+2])
		text = rest[close+2:]
	}
	return out.String()
}

// readProjectName devolve o nome do projeto em source (do project.crud ou da pasta).
func readProjectName(source string) string {
	config, _, _, err := readConfig(source)
	if err == nil {
		if from, _ := config["name"].(string); from != "" {
			return from
		}
	}
	return filepath.Base(source)
}

// renameRecipe troca o nome do projeto nos caminhos e linhas de uma receita em
// .crudding/commands/, sem alterar nomes de comandos nem os caminhos "from"
// (que apontam para arquivos dentro da pasta da receita, onde os nomes não mudam).
func renameRecipe(rename *project.WordReplacer, content []byte) []byte {
	if rename.Replace(string(content)) == string(content) {
		return content
	}
	var recipe map[string]any
	if json.Unmarshal(content, &recipe) != nil {
		return content
	}
	r := recipeRenamer{rename: rename}
	for key, value := range recipe {
		switch key {
		case "languages", "once":
		case "requires", "conflicts":
			r.commandRefs(value)
		case "args":
			r.objectList(value, "name", "type", "inherit", "refs", "required")
		case "use":
			r.useList(value)
		case "files", "append", "merge":
			r.objectList(value, "from")
		case "slots":
			r.objectMap(value, "from")
		case "vars":
			r.mapValues(value)
		case "edit":
			r.objectList(value)
		default:
			recipe[key] = r.any(value)
		}
	}
	if !r.changed {
		return content
	}
	return encodeRecipeJSON(recipe, content)
}

type recipeRenamer struct {
	rename  *project.WordReplacer
	changed bool
}

func (r *recipeRenamer) text(text string) string {
	next := replaceOutsideTemplates(r.rename, text)
	if next != text {
		r.changed = true
	}
	return next
}

func (r *recipeRenamer) any(value any) any {
	switch typed := value.(type) {
	case string:
		return r.text(typed)
	case []any:
		for index := range typed {
			typed[index] = r.any(typed[index])
		}
	case map[string]any:
		renamed := make(map[string]any, len(typed))
		for key, item := range typed {
			renamed[r.text(key)] = r.any(item)
		}
		return renamed
	}
	return value
}

// commandRefs renomeia só o argumento depois do nome do comando ("model item").
func (r *recipeRenamer) commandRefs(value any) {
	list, ok := value.([]any)
	if !ok {
		return
	}
	for index, item := range list {
		if text, ok := item.(string); ok {
			if cmd, rest, hasArgs := strings.Cut(text, " "); hasArgs {
				list[index] = cmd + " " + r.text(rest)
			}
		}
	}
}

// objectList renomeia os campos de uma lista de objetos JSON, pulando skipFields.
func (r *recipeRenamer) objectList(value any, skipFields ...string) {
	list, ok := value.([]any)
	if !ok {
		return
	}
	for _, item := range list {
		if obj, ok := item.(map[string]any); ok {
			for field, fieldVal := range obj {
				if !slices.Contains(skipFields, field) {
					obj[field] = r.any(fieldVal)
				}
			}
		}
	}
}

// objectMap renomeia os campos dos objetos dentro de um mapa JSON, pulando skipFields.
func (r *recipeRenamer) objectMap(value any, skipFields ...string) {
	obj, ok := value.(map[string]any)
	if !ok {
		return
	}
	for _, item := range obj {
		if inner, ok := item.(map[string]any); ok {
			for field, fieldVal := range inner {
				if !slices.Contains(skipFields, field) {
					inner[field] = r.any(fieldVal)
				}
			}
		}
	}
}

// mapValues renomeia os valores de um objeto JSON sem alterar os nomes das chaves.
func (r *recipeRenamer) mapValues(value any) {
	if obj, ok := value.(map[string]any); ok {
		for key, item := range obj {
			obj[key] = r.any(item)
		}
	}
}

// useList renomeia condições e valores de argumentos em "use", preservando o nome
// do comando chamado e os nomes dos argumentos.
func (r *recipeRenamer) useList(value any) {
	list, ok := value.([]any)
	if !ok {
		return
	}
	for _, item := range list {
		if obj, ok := item.(map[string]any); ok {
			if when, exists := obj["when"]; exists {
				obj["when"] = r.any(when)
			}
			r.mapValues(obj["args"])
		}
	}
}

func encodeRecipeJSON(recipe map[string]any, original []byte) []byte {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if bytes.Contains(original, []byte("\n")) {
		encoder.SetIndent("", "  ")
	}
	if encoder.Encode(recipe) != nil {
		return original
	}
	if !bytes.HasSuffix(original, []byte("\n")) {
		return bytes.TrimSuffix(out.Bytes(), []byte("\n"))
	}
	return out.Bytes()
}

// renamer troca o nome do template pelo do projeto. A forma exata ("Meu
// Template") vira o nome digitado; slug (meu-template) e snake_case
// (meu_template) viram as formas equivalentes. Para nomes compostos (com mais de
// uma palavra), também troca PascalCase (MeuTemplate), camelCase (meuTemplate) e
// a forma sem separador (meutemplate, comum em pacotes Java/Kotlin). Para nomes
// de uma palavra com pelo menos 3 caracteres (ex.: demo), também troca
// PascalCase no início de identificadores (DemoApplication -> LojaApiApplication),
// sem alterar ocorrências no meio (MyDemo). Num nome de uma palavra só,
// snake_case e slug coincidem e ganha o snake_case, que continua válido como
// pacote Python, Go ou Java. Só palavras inteiras (ou fronteiras
// camelCase/PascalCase) mudam: um template "api" não mexe em "fastapi".
func renamer(from, to string, extraFrom ...string) *project.WordReplacer {
	toSlug := project.Slug(to)
	snake := func(slug string) string { return strings.ReplaceAll(slug, "-", "_") }
	flat := func(slug string) string { return strings.ReplaceAll(slug, "-", "") }
	pascal := func(slug string) string {
		var b strings.Builder
		for _, part := range strings.Split(slug, "-") {
			if part != "" {
				b.WriteString(strings.ToUpper(part[:1]) + part[1:])
			}
		}
		return b.String()
	}
	camel := func(slug string) string {
		p := pascal(slug)
		if p == "" {
			return ""
		}
		return strings.ToLower(p[:1]) + p[1:]
	}
	var pairs [][2]string
	add := func(source string) {
		if source == "" {
			return
		}
		fromSlug := project.Slug(source)
		pairs = append(pairs, [2]string{snake(fromSlug), snake(toSlug)}, [2]string{fromSlug, toSlug}, [2]string{source, to})
		if strings.Contains(fromSlug, "-") {
			pairs = append(pairs,
				[2]string{pascal(fromSlug), pascal(toSlug)},
				[2]string{camel(fromSlug), camel(toSlug)},
				[2]string{flat(fromSlug), flat(toSlug)},
			)
		} else if len(fromSlug) >= 3 {
			pairs = append(pairs, [2]string{pascal(fromSlug), pascal(toSlug)})
		}
	}
	add(from)
	for _, extra := range extraFrom {
		if extra != from && extra != to {
			add(extra)
		}
	}
	return project.NewWordReplacer(pairs)
}
