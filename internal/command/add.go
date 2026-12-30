package command

import (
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

// Step é um comando com os argumentos como vieram da linha de comando.
type Step struct {
	Command string
	Args    []string
}

// IncompatibleCommandError indica que um comando não pode ser executado porque
// outro comando mutuamente exclusivo (once ou conflicts) já está presente.
type IncompatibleCommandError struct {
	ExistingKey string
	Message     string
}

func (e *IncompatibleCommandError) Error() string { return e.Message }

// MissingRequirementError indica que um comando depende de outro (requires) que
// ainda não está executado no projeto.
type MissingRequirementError struct {
	Required string
	Provider string
	Message  string
}

func (e *MissingRequirementError) Error() string { return e.Message }

// Result é o que uma sequência de comandos mudou.
type Result struct {
	// Keys são as execuções, na ordem, incluindo as disparadas por use.
	Keys                       []string
	Created, Modified, Removed []string
	Edit                       []Edit
	// Outline são as assinaturas dos arquivos que as receitas apontam, por caminho.
	Outline                map[string][]string
	Routes, Next, Warnings []string
}

func (r *Result) add(changes patch.Result) {
	for _, file := range changes.Created {
		appendNew(&r.Created, file)
	}
	for _, file := range changes.Modified {
		if !slices.Contains(r.Created, file) {
			appendNew(&r.Modified, file)
		}
	}
	for _, file := range changes.Removed {
		appendNew(&r.Removed, file)
	}
}

func appendNew(list *[]string, values ...string) {
	for _, value := range values {
		if !slices.Contains(*list, value) {
			*list = append(*list, value)
		}
	}
}

// session executa comandos em sequência sobre o mesmo projeto: m acompanha o que
// já foi feito e o journal permite desfazer tudo se um deles falhar.
type session struct {
	root    string
	m       manifest.Manifest
	catalog *Catalog
	journal patch.Journal
	result  Result
	toShow  []string // arquivos de outline das receitas
	running []string // pilha de use, para recusar ciclos
	// replay refaz a conta do que os comandos fizeram, sem gravar nem conferir nada.
	replay bool
	// lock é, no replay, o que o projeto tem anotado de cada execução, e recovering,
	// as que estão sendo tiradas só dele.
	lock       map[string]manifest.Run
	recovering []string
}

// commit roda steps, sincroniza arquivos com slots e grava o project.crud e o
// lock; em qualquer erro, desfaz tudo.
func (s *session) commit(steps func() error) (Result, error) {
	err := steps()
	if err == nil {
		err = s.syncSlots()
	}
	if err == nil {
		if _, err = manifest.Save(s.root, s.m, &s.journal); err == nil {
			appendNew(&s.result.Modified, manifest.FileName)
			s.result.Outline = s.outline()
			return s.result, nil
		}
	}
	if rollbackErr := s.journal.Rollback(); rollbackErr != nil {
		err = errors.Join(err, fmt.Errorf("desfazer alterações: %w", rollbackErr))
	}
	return Result{}, err
}

// ExpectedInserts renderiza em memória (sem gravar nada em disco) os blocos de
// insert gerados por line na versão atual do catálogo. Usado pelo update --pack
// para localizar e limpar blocos editados pelo usuário em cópias temporárias.
func ExpectedInserts(root string, catalog *Catalog, m manifest.Manifest, line string) ([]patch.Insert, error) {
	tokens, err := manifest.SplitLine(line)
	if err != nil {
		return nil, err
	}
	recipe, err := catalog.Load(m.Language, tokens[0])
	if err != nil {
		return nil, err
	}
	values, err := recipe.parseArgs(tokens[1:])
	if err != nil {
		return nil, err
	}
	if values, err = recipe.complete(values, m); err != nil {
		return nil, err
	}
	s := &session{root: root, m: m, catalog: catalog, replay: true}
	scope, err := s.scope(recipe, values)
	if err != nil {
		return nil, err
	}
	run := manifest.Run{Command: recipe.Name, Name: recipe.runName(values), Line: line}
	changes, err := s.build(recipe, scope, &run)
	if err != nil {
		return nil, err
	}
	return changes.Inserts, nil
}

// Add executa os comandos de steps, em ordem, no projeto em root. É tudo ou
// nada: se um falhar, o projeto fica como estava.
func Add(root string, catalog *Catalog, steps []Step) (Result, error) {
	m, err := load(root, catalog)
	if err == nil {
		err = checkRuntime(m)
	}
	if err != nil {
		return Result{}, err
	}
	s := &session{root: root, m: m, catalog: catalog}
	return s.commit(func() error {
		for _, step := range steps {
			if err := s.step(step, manifest.JoinLine(append([]string{step.Command}, step.Args...))); err != nil {
				return err
			}
		}
		return nil
	})
}

// step executa um comando do usuário; line é como ele fica no project.crud.
func (s *session) step(step Step, line string) error {
	recipe, err := s.catalog.Load(s.m.Language, step.Command)
	if err != nil {
		return err
	}
	values, err := recipe.parseArgs(step.Args)
	if err == nil {
		err = s.run(recipe, values, line)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", step.Command, err)
	}
	return nil
}

// run executa uma receita. line fica vazia se outra a executou por use.
func (s *session) run(recipe Recipe, values map[string]string, line string) error {
	if slices.Contains(s.running, recipe.Name) {
		return fmt.Errorf("use em ciclo: %s", strings.Join(append(s.running, recipe.Name), " -> "))
	}
	s.running = append(s.running, recipe.Name)
	defer func() { s.running = s.running[:len(s.running)-1] }()

	key := recipe.key(values)
	values, err := recipe.complete(values, s.m)
	if err == nil {
		key = recipe.key(values)
	}
	if s.m.Has(key) {
		return fmt.Errorf("%s %w (para refazer: crudding remove %s)", key, errDone, key)
	}
	if err != nil {
		return err
	}
	run := manifest.Run{Command: recipe.Name, Name: recipe.runName(values), Line: line}
	if !s.replay && recipe.Once && len(s.m.Names(recipe.Name)) > 0 {
		existing := recipe.Name
		if names := s.m.Names(recipe.Name); names[0] != "" {
			existing = recipe.Name + " " + names[0]
		}
		return &IncompatibleCommandError{
			ExistingKey: existing,
			Message:     fmt.Sprintf("%s só pode ser executado uma vez (para desfazer: crudding remove %s)", recipe.Name, recipe.Name),
		}
	}
	scope, err := s.scope(recipe, values)
	if err != nil {
		return err
	}
	conflicts, err := scope.renderAll("conflicts", recipe.Conflicts)
	if err != nil {
		return err
	}
	for _, key := range conflicts {
		if !s.replay && s.m.Has(key) {
			return &IncompatibleCommandError{
				ExistingKey: key,
				Message:     fmt.Sprintf("não pode ser usado junto com %s", key),
			}
		}
	}

	if run.Uses, err = s.use(recipe, values, scope, key); err != nil {
		return err
	}
	if len(run.Uses) > 0 {
		// Os comandos usados podem ter mudado vars e o número da migração.
		if scope, err = s.scope(recipe, values); err != nil {
			return err
		}
	}
	if run.Requires, err = s.requires(recipe, scope, values); err != nil {
		return err
	}

	if !s.replay || !s.fromLock(&run) {
		changes, err := s.build(recipe, scope, &run)
		if err != nil {
			return err
		}
		if !s.replay {
			applied, err := patch.Apply(s.root, changes, &s.journal)
			if err != nil {
				return err
			}
			s.result.add(applied)
		}
	}

	for _, arg := range recipe.Args {
		if arg.Type != TypeName && values[arg.Name] != "" {
			if run.Args == nil {
				run.Args = map[string]string{}
			}
			run.Args[arg.Name] = values[arg.Name]
		}
	}
	for key, text := range recipe.Vars {
		value, err := scope.render("vars."+key, text)
		if err != nil {
			return err
		}
		if value == "" {
			continue
		}
		if run.Vars == nil {
			run.Vars = map[string]string{}
		}
		run.Vars[key] = value
	}
	if run.Routes, err = scope.renderAll("routes", recipe.Routes); err != nil {
		return err
	}
	s.m.Commands = append(s.m.Commands, run)
	if s.replay {
		return nil
	}
	if recipe.source != "" && recipe.source != ProjectLabel && recipe.source != BuiltinLabel {
		if origin, ok := PackOrigin(recipe.source); ok {
			if recorded, exists := s.m.Packs[recipe.source]; !exists {
				if s.m.Packs == nil {
					s.m.Packs = map[string]manifest.Template{}
				}
				s.m.Packs[recipe.source] = origin
			} else if recorded.Commit != "" && origin.Commit != "" && recorded.Commit != origin.Commit {
				fromArg := origin.Ref
				if fromArg == "" {
					fromArg = origin.Commit
				}
				appendNew(&s.result.Warnings, fmt.Sprintf("pacote %s: %s foi gerado da versão local %s, mas o %s registra %s; rode crudding commands update %s ou crudding update --pack %s --from %s", recipe.source, recipe.Name, origin.Version(), manifest.FileName, recorded.Version(), recipe.source, recipe.source, fromArg))
			}
		}
	}
	s.result.Keys = append(s.result.Keys, run.Key())
	return s.report(recipe, scope, run)
}

// scope são os dados da receita. No replay, o número da migração vira um padrão.
func (s *session) scope(recipe Recipe, values map[string]string) (*scope, error) {
	scope, err := newScope(s.root, s.m, recipe, values)
	if err == nil && s.replay {
		scope.data["Migration"] = migrationPattern
	}
	return scope, err
}

// use executa os comandos de recipe.Use que ainda não foram executados e devolve
// as chaves deles e as dos que outro comando já tinha executado por use: esses
// passam a ter mais de um dono. Os que o usuário rodou à parte são só dele. No
// replay, não executa os que o lock de owner não tem: foram removidos à parte, ou a
// receita só passou a usá-los depois.
func (s *session) use(recipe Recipe, recipeValues map[string]string, scope *scope, owner string) (used []string, err error) {
	for index, use := range recipe.Use {
		label := fmt.Sprintf("use[%d]", index)
		if ok, err := scope.when(label, use.When); err != nil || !ok {
			if err != nil {
				return nil, err
			}
			continue
		}
		name, err := scope.render(label+".command", use.Command)
		if err != nil {
			return nil, err
		}
		other, err := s.catalog.Load(s.m.Language, name)
		if err != nil {
			return nil, err
		}
		values := map[string]string{}
		for _, key := range sortedKeys(use.Args) {
			value, err := scope.render(label+".args."+key, use.Args[key])
			if err != nil {
				return nil, err
			}
			if value != "" {
				values[key] = value
			}
		}
		key := other.key(values)
		if completed, cerr := other.complete(values, s.m); cerr == nil {
			key = other.key(completed)
		}
		if s.m.Has(key) {
			if usedBy(s.m.Commands, key) {
				appendNew(&used, key)
			}
			continue
		}
		if record, ok := s.lock[owner]; ok && !slices.Contains(record.Uses, key) {
			continue
		}
		if err := s.run(other, values, ""); err != nil {
			return nil, fmt.Errorf("%s: %w", other.Name, err)
		}
		appendNew(&used, key)
		// Atualiza o scope para que os próximos itens de use enxerguem vars
		// publicados pelos comandos que acabaram de executar.
		if scope, err = s.scope(recipe, recipeValues); err != nil {
			return nil, err
		}
	}
	return used, nil
}

// usedBy diz se alguma das execuções tem key em uses.
func usedBy(runs []manifest.Run, key string) bool {
	return slices.ContainsFunc(runs, func(run manifest.Run) bool { return slices.Contains(run.Uses, key) })
}

// requires confere as dependências, incluindo as dos campos ref.
func (s *session) requires(recipe Recipe, scope *scope, values map[string]string) ([]string, error) {
	keys, err := scope.renderAll("requires", recipe.Requires)
	if err != nil {
		return nil, err
	}
	// Quem herda argumentos de outra execução (migration product, os campos de
	// model product) depende dela: sem ela, nem a receita dele é lida de novo.
	for _, arg := range recipe.Args {
		if key := manifest.Key(arg.Inherit, recipe.runName(values)); arg.Inherit != "" && s.m.Has(key) && key != recipe.key(values) {
			appendNew(&keys, key)
		}
	}
	if arg, ok := recipe.argOf(TypeFields); ok {
		list, err := parseFields(s.m, values[arg.Name])
		if err != nil {
			return nil, err
		}
		for _, field := range list {
			switch {
			case field.IsUser():
				appendNew(&keys, "auth")
			case field.IsRef() && arg.Refs != "" && field.Name != recipe.runName(values):
				appendNew(&keys, manifest.Key(arg.Refs, field.Name))
			}
		}
	}
	for _, key := range keys {
		if !s.replay && !s.m.Has(key) {
			provider := s.provider(key)
			return nil, &MissingRequirementError{
				Required: key,
				Provider: provider,
				Message:  fmt.Sprintf("precisa de %q, que ainda não foi executado; rode antes: crudding add %s", key, provider),
			}
		}
	}
	return keys, nil
}

// provider é o comando a sugerir para ter key: dentro de um crud, outro crud, e
// não só a peça que falta.
func (s *session) provider(key string) string {
	command, name, _ := strings.Cut(key, " ")
	if outer, err := s.catalog.Load(s.m.Language, s.running[0]); err == nil && name != "" &&
		slices.ContainsFunc(outer.Use, func(use Use) bool { return use.Command == command }) {
		return manifest.Key(outer.Name, name)
	}
	return key
}

// build traduz a receita num patch e anota em run o que o remove precisa saber.
func (s *session) build(recipe Recipe, scope *scope, run *manifest.Run) (patch.Patch, error) {
	var p patch.Patch
	active := func(label, condition string, err *error) bool {
		ok, whenErr := scope.when(label, condition)
		*err = whenErr
		return ok && whenErr == nil
	}

	for index, file := range recipe.Files {
		label := fmt.Sprintf("files[%d]", index)
		var err error
		if !active(label, file.When, &err) {
			if err != nil {
				return p, err
			}
			continue
		}
		files, err := s.files(scope, label, file)
		if err != nil {
			return p, err
		}
		for _, created := range files {
			p.Files = append(p.Files, created)
			if file.Keep {
				run.Kept = append(run.Kept, created.Path)
			} else {
				run.Files = append(run.Files, created.Path)
			}
		}
	}

	// share garante que um arquivo usado por vários comandos exista.
	share := func(rel, content string) {
		run.Shared = append(run.Shared, manifest.NewShared(rel, content))
		planned := slices.ContainsFunc(p.Files, func(file patch.File) bool { return file.Path == rel })
		if !planned && !s.exists(rel) {
			p.Files = append(p.Files, patch.File{Path: rel, Content: []byte(content)})
		}
	}
	packages, err := scope.renderAll("packages", recipe.Packages)
	if err != nil {
		return p, err
	}
	var packageDirs []string
	for _, dir := range packages {
		for ; dir != "."; dir = path.Dir(dir) {
			if err := checkPath(dir); err != nil {
				return p, fmt.Errorf("packages: %w", err)
			}
			appendNew(&packageDirs, dir)
		}
	}
	for _, dir := range packageDirs {
		if !s.replay && s.exists(dir+"/__init__.py") && !s.owned(dir+"/__init__.py") {
			continue // já era do usuário
		}
		share(dir+"/__init__.py", "")
	}

	for index, insert := range recipe.Inserts {
		label := fmt.Sprintf("inserts[%d]", index)
		var err error
		if !active(label, insert.When, &err) {
			if err != nil {
				return p, err
			}
			continue
		}
		marker := strings.TrimSpace(insert.Marker)
		var into string
		if insert.Into == "" {
			into, err = s.fileWithMarker(marker)
		} else {
			into, err = scope.path(label+".into", insert.Into)
		}
		if err != nil {
			return p, fmt.Errorf("%s: %w", label, err)
		}
		if insert.Create != "" && !slices.ContainsFunc(run.Shared, func(file manifest.Shared) bool { return file.Path == into }) {
			if s.replay || !s.exists(into) || s.owned(into) {
				created, err := scope.render(label+".create", insert.Create)
				if err != nil {
					return p, err
				}
				share(into, created)
			}
		}
		lines, err := scope.lines(label, insert.From, insert.Lines)
		if err != nil {
			return p, err
		}
		if insert.Unique {
			lines = s.claim(&p, run, into, lines)
		} else if len(lines) > 0 {
			run.Inserts = append(run.Inserts, manifest.NewInserts(into, lines, false)...)
		}
		if len(lines) > 0 {
			p.Inserts = append(p.Inserts, patch.Insert{Path: into, Marker: marker, Lines: lines})
		}
	}

	for index, edit := range recipe.Append {
		label := fmt.Sprintf("append[%d]", index)
		var err error
		if !active(label, edit.When, &err) {
			if err != nil {
				return p, err
			}
			continue
		}
		into, err := scope.path(label+".into", edit.Into)
		if err != nil {
			return p, err
		}
		lines, err := scope.lines(label, edit.From, edit.Lines)
		if err != nil {
			return p, err
		}
		if lines = s.claim(&p, run, into, lines); len(lines) > 0 {
			p.Rewrites = append(p.Rewrites, patch.Rewrite{Path: into, Edit: func(content []byte) ([]byte, error) {
				text := strings.TrimRight(string(content), "\n")
				if text != "" {
					text += "\n"
				}
				return []byte(text + strings.Join(lines, "\n") + "\n"), nil
			}})
		}
	}

	for index, merge := range recipe.Merge {
		label := fmt.Sprintf("merge[%d]", index)
		var err error
		if !active(label, merge.When, &err) {
			if err != nil {
				return p, err
			}
			continue
		}
		into, err := scope.path(label+".into", merge.Into)
		if err != nil {
			return p, err
		}
		var values map[string]any
		if merge.From != "" {
			from, err := scope.render(label+".from", merge.From)
			if err != nil {
				return p, err
			}
			content, err := scope.file(from)
			if err != nil {
				return p, err
			}
			if err := json.Unmarshal(content, &values); err != nil {
				return p, fmt.Errorf("%s: decodificar %s: %w", label, from, err)
			}
		} else {
			rendered, err := scope.value(label+".value", merge.Value)
			if err != nil {
				return p, err
			}
			values = rendered.(map[string]any)
		}
		if err := s.claimMerge(&p, run, into, values); err != nil {
			return p, fmt.Errorf("%s: %s: %w", label, into, err)
		}
		p.Rewrites = append(p.Rewrites, patch.Rewrite{Path: into, Edit: func(content []byte) ([]byte, error) { return mergeJSON(content, values) }})
	}

	if !s.replay {
		s.formatGo(&p)
	}
	return p, nil
}

// files expande uma entrada de files: um arquivo ou a árvore de uma pasta.
func (s *session) files(scope *scope, label string, file File) ([]patch.File, error) {
	from, err := scope.render(label+".from", file.From)
	if err != nil {
		return nil, err
	}
	if !fs.ValidPath(from) {
		return nil, fmt.Errorf("%s.from: caminho %q inválido: use um caminho relativo à pasta do comando", label, from)
	}
	info, err := fs.Stat(scope.recipe.templates, from)
	if err != nil {
		return nil, fmt.Errorf("%s: o comando %s não tem %s", label, scope.recipe.Name, from)
	}
	read := func(name string, raw bool) ([]byte, error) {
		if raw {
			return scope.raw(name)
		}
		return scope.file(name)
	}
	if !info.IsDir() {
		to, err := scope.path(label+".to", file.To)
		if err != nil {
			return nil, err
		}
		if s.replay { // só interessa o caminho
			if to, ok := s.onDisk(to); ok {
				return []patch.File{{Path: to}}, nil
			}
			return nil, nil
		}
		content, err := read(from, file.Raw)
		if err == nil && !file.Raw && hasSlotSentinel(content) {
			content = expandSlots(content, nil)
		}
		return []patch.File{{Path: to, Content: content}}, err
	}
	to, err := scope.render(label+".to", file.To)
	if err != nil {
		return nil, err
	}
	var files []patch.File
	err = fs.WalkDir(scope.recipe.templates, from, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s não é um arquivo comum", name)
		}
		rel, rendered := path.Join(to, strings.TrimPrefix(name, from)), false
		if !file.Raw {
			rel, rendered = strings.CutSuffix(rel, ".tmpl")
		}
		if err := checkPath(rel); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		if s.replay {
			if rel, ok := s.onDisk(rel); ok {
				files = append(files, patch.File{Path: rel})
			}
			return nil
		}
		content, err := read(name, !rendered)
		if err == nil && rendered && hasSlotSentinel(content) {
			content = expandSlots(content, nil)
		}
		files = append(files, patch.File{Path: rel, Content: content})
		return err
	})
	return files, err
}

// claim anota em run as linhas avulsas (imports, dependências) que ele usa e
// devolve as que ainda faltam no arquivo. Uma linha que já estava lá só é anotada
// se for de outro comando: as do usuário não podem sair no remove.
func (s *session) claim(p *patch.Patch, run *manifest.Run, into string, lines []string) []string {
	content := s.planned(p, into)
	var missing, claimed []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" || slices.ContainsFunc(missing, func(other string) bool { return patch.SameLine(other, line) }) {
			continue
		}
		switch {
		case s.replay:
		case !patch.HasLine(content, line):
			missing = append(missing, line)
		case !claims(s.m.Commands, into, line):
			continue
		}
		claimed = append(claimed, line)
	}
	run.Inserts = append(run.Inserts, manifest.NewInserts(into, claimed, true)...)
	return missing
}

// planned é o conteúdo de rel antes das mudanças de p, que pode estar criando-o.
func (s *session) planned(p *patch.Patch, rel string) []byte {
	for _, file := range p.Files {
		if file.Path == rel {
			return file.Content
		}
	}
	content, _ := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
	return content
}

// claimMerge anota em run o que um merge acrescenta ao JSON into, para o remove
// tirar. Um valor trocado não tem volta: fica em Merged, só para o aviso.
func (s *session) claimMerge(p *patch.Patch, run *manifest.Run, into string, values map[string]any) error {
	if s.replay {
		run.Merges = append(run.Merges, manifest.Merge{Path: into, Value: values})
		return nil
	}
	content := s.planned(p, into)
	if content == nil {
		return nil // o patch.Apply recusa, dizendo que o arquivo não existe
	}
	var current map[string]any
	if err := json.Unmarshal(content, &current); err != nil {
		return fmt.Errorf("decodificar JSON: %w", err)
	}
	claimed, replaced := claimJSON(current, values, ownedJSON(s.m.Commands, into))
	if len(claimed) > 0 {
		run.Merges = append(run.Merges, manifest.Merge{Path: into, Value: claimed})
	}
	if replaced {
		appendNew(&run.Merged, into)
	}
	return nil
}

// claims diz se alguma das execuções usa a linha avulsa line de rel.
func claims(runs []manifest.Run, rel, line string) bool {
	return claimsMark(runs, rel, patch.Mark(line))
}

func claimsMark(runs []manifest.Run, rel, mark string) bool {
	return slices.ContainsFunc(runs, func(run manifest.Run) bool {
		return slices.ContainsFunc(run.Inserts, func(insert manifest.Insert) bool {
			return insert.Each && insert.Path == rel && insert.Mark == mark
		})
	})
}

// owned diz se rel foi criado como arquivo compartilhado por outro comando.
func (s *session) owned(rel string) bool {
	return slices.ContainsFunc(s.m.Commands, func(run manifest.Run) bool {
		return slices.ContainsFunc(run.Shared, func(file manifest.Shared) bool { return file.Path == rel })
	})
}

// formatGo passa o gofmt nos arquivos novos e nos alterados que já o seguiam.
func (s *session) formatGo(p *patch.Patch) {
	if s.m.Language != "go" {
		return
	}
	format := func(rel string) {
		p.Rewrites = append(p.Rewrites, patch.Rewrite{Path: rel, Edit: func(content []byte) ([]byte, error) { return formatGo(content), nil }})
	}
	var seen []string
	for _, file := range p.Files {
		if strings.HasSuffix(file.Path, ".go") {
			seen = append(seen, file.Path)
			format(file.Path)
		}
	}
	for _, insert := range p.Inserts {
		if !strings.HasSuffix(insert.Path, ".go") || slices.Contains(seen, insert.Path) {
			continue
		}
		seen = append(seen, insert.Path)
		if content, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(insert.Path))); err == nil && isFormattedGo(content) {
			format(insert.Path)
		}
	}
}

func (s *session) exists(rel string) bool {
	_, err := os.Lstat(filepath.Join(s.root, filepath.FromSlash(rel)))
	return err == nil
}

// skippedDirs são pastas em que o fileWithMarker não procura.
var skippedDirs = []string{".git", ".crudding", "node_modules", ".venv", "venv", "vendor", "__pycache__"}

// fileWithMarker devolve o único arquivo do projeto que tem a linha marker.
func (s *session) fileWithMarker(marker string) (string, error) {
	var found []string
	err := filepath.WalkDir(s.root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if slices.Contains(skippedDirs, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(name)
		if err != nil || !strings.Contains(string(content), marker) {
			return nil
		}
		if slices.ContainsFunc(strings.Split(string(content), "\n"), func(line string) bool { return strings.TrimSpace(line) == marker }) {
			rel, err := filepath.Rel(s.root, name)
			if err != nil {
				return err
			}
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	switch {
	case err != nil:
		return "", fmt.Errorf("procurar o marker %q: %w", marker, err)
	case len(found) == 0:
		return "", fmt.Errorf("nenhum arquivo do projeto tem a linha %q", marker)
	case len(found) > 1:
		return "", fmt.Errorf("a linha %q aparece em mais de um arquivo: %s; informe into", marker, strings.Join(found, ", "))
	}
	return found[0], nil
}

// report junta ao resultado o que a receita diz ao usuário.
func (s *session) report(recipe Recipe, scope *scope, run manifest.Run) error {
	for index, edit := range recipe.Edit {
		label := fmt.Sprintf("edit[%d]", index)
		file, err := scope.render(label+".path", edit.Path)
		if err != nil {
			return err
		}
		reason, err := scope.render(label+".reason", edit.Reason)
		if err != nil {
			return err
		}
		if file != "" {
			s.result.Edit = append(s.result.Edit, Edit{Path: file, Reason: reason})
		}
	}
	outline, err := scope.renderAll("outline", recipe.Outline)
	if err != nil {
		return err
	}
	appendNew(&s.toShow, outline...)
	appendNew(&s.result.Routes, run.Routes...)
	next, err := scope.renderAll("next", recipe.Next)
	if err != nil {
		return err
	}
	appendNew(&s.result.Next, next...)
	warnings, err := scope.renderAll("warnings", recipe.Warnings)
	appendNew(&s.result.Warnings, warnings...)
	return err
}
