package test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding"
	"github.com/sinueh/crudding/internal/command"
)

type cliSummary struct {
	Command                                                            string
	Executed, Created, Modified, Removed, Edit, Routes, Next, Warnings []string
	Outline                                                            map[string][]string
}

func runJSON(t *testing.T, args ...string) cliSummary {
	t.Helper()
	var summary cliSummary
	output := runOK(t, append(args, "--json")...)
	if err := json.Unmarshal([]byte(output), &summary); err != nil {
		t.Fatalf("JSON inválido: %v\n%s", err, output)
	}
	return summary
}

func TestCLIProjectLifecycle(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	created := runJSON(t, "new", "n:loja", "lang:go", "--framework=gin", "a:layered", "d:postgres", "--", "crud", "category", "name:str")
	if strings.Join(created.Executed, "|") != "base|compose postgres|db postgres|model category|migration category|repository category|service category|handler category|test-base|test-db|test category|crud category" {
		t.Errorf("executed = %q", created.Executed)
	}
	if created.Next[0] != "cd loja" || created.Next[len(created.Next)-1] != "go run ./cmd/api" {
		t.Errorf("next = %q", created.Next)
	}

	// O JSON traz as assinaturas do que foi gerado, para ninguém precisar ler.
	if got := strings.Join(created.Outline["internal/service/category.go"], "\n"); !strings.Contains(got, "func (s *CategoryService) GetByID(id uint) (types.CategoryResponse, error)") {
		t.Errorf("outline = %q", created.Outline)
	}
	if got := created.Outline["internal/models/category.go"]; len(got) != 1 || got[0] != "type Category struct{ ID uint; Name string }" {
		t.Errorf("outline do model = %q", got)
	}
	python := runJSON(t, "new", "n:py", "lang:python", "f:fastapi", "a:layered", "--", "auth", "--", "model", "category", "name:str")
	if got := strings.Join(python.Outline["src/app/auth/middlewares.py"], "\n"); !strings.Contains(got, "def get_current_user(credentials: HTTPAuthorizationCredentials = Depends(security_scheme)) -> dict") {
		t.Errorf("outline do auth = %q", got)
	}
	node := runJSON(t, "new", "n:no", "lang:node", "r:ts", "f:express", "a:layered", "--", "auth", "--", "crud", "category", "name:str", "note:text?", "buyer:owner")
	for file, want := range map[string]string{
		"src/auth/middleware.ts":           "async function authenticate(request: HttpRequest, roles: string[] = []): Promise<RequestUser>",
		"src/models/category.ts":           "interface Category { id: number; name: string; note: string | null; buyer_id: string }",
		"src/services/category-service.ts": "class CategoryService { constructor(repository: CategoryRepository); list(owner: string): Promise<Category[]>; get(owner: string, id: number): Promise<Category | null>; create(owner: string, data: CategoryCreate): Promise<Category>; update(owner: string, id: number, changes: CategoryPatch): Promise<Category | null>; delete(owner: string, id: number): Promise<boolean> }",
		"tests/login.ts":                   "async function login(role = \"user\"): Promise<string>",
	} {
		if got := node.Outline[file]; !slices.Contains(got, want) {
			t.Errorf("outline de %s = %q", file, got)
		}
	}
	if got := python.Outline["src/app/models/category.py"]; !slices.Contains(got, "class Category: name: str; id: int | None") {
		t.Errorf("outline do model em Python = %q", got)
	}

	// Funciona de qualquer subpasta do projeto.
	t.Chdir(filepath.Join(dir, "loja", "internal"))
	added := runJSON(t, "add", "crud", "product", "name:str", "category:ref")
	if len(added.Routes) != 5 || len(added.Created) == 0 {
		t.Errorf("add = %+v", added)
	}
	if info := runOK(t, "info"); !strings.Contains(info, "crud product (name:str category:ref)") || !strings.Contains(info, "go + gin + layered") {
		t.Errorf("info = %s", info)
	}
	if list := runOK(t, "commands"); !strings.Contains(list, "✓ category, product") {
		t.Errorf("commands = %s", list)
	}
	runFail(t, "remove crud product", "remove", "crud", "category")
	if removed := runJSON(t, "remove", "crud", "name:product"); len(removed.Removed) == 0 || len(removed.Warnings) != 1 {
		t.Errorf("remove = %+v", removed)
	}
	text := runOK(t, "remove", "crud", "category")
	if !strings.Contains(text, "removido:") || !strings.Contains(text, "aviso:") {
		t.Errorf("remove = %s", text)
	}
}

func TestCLICopyOverridesBuiltin(t *testing.T) {
	root := newProject(t, command.Config{Language: "python", Framework: "flask", Architecture: "flat"}, "")
	t.Chdir(root)
	runOK(t, "commands", "copy", "service")
	runFail(t, "já está em", "commands", "copy", "service")
	runFail(t, "não encontrado", "commands", "copy", "../x")
	const file = ".crudding/commands/service/service.py.tmpl"
	writeFile(t, root, file, "# da casa\n"+readFile(t, root, file))
	result := runJSON(t, "add", "crud", "product", "name:str") // crud usa o service do projeto
	found := false
	for _, created := range result.Created {
		found = found || strings.Contains(readFile(t, root, created), "# da casa")
	}
	if !found {
		t.Error("o crud não usou o service copiado")
	}
	if list := runOK(t, "commands"); !strings.Contains(list, "["+command.ProjectLabel+"]") {
		t.Errorf("commands = %s", list)
	}
}

func TestCLIInit(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	runFail(t, "project.crud", "info")
	runOK(t, "init", "l:go", "f:gin", "a:layered")
	runFail(t, "já existe", "init", "l:go")
	before := readTree(t, root)
	runOK(t, "init") // os templates antigos mandavam rodar de novo
	assertSameTree(t, before, readTree(t, root))
	runOK(t, "add", "model", "item", "name:str")
	runFail(t, "internal/routes/routes.go não existe", "add", "crud", "other", "name:str")
	writeFile(t, root, "internal/routes/routes.go", "package routes\n")
	runFail(t, `marker "// crudding:imports" não encontrado`, "add", "crud", "other", "name:str")
}

func TestCLIErrorsAndHelp(t *testing.T) {
	t.Chdir(t.TempDir())
	runFail(t, "comando desconhecido: nada", "nada")
	runFail(t, "argumento desconhecido", "template", "nada")
	runFail(t, "não encontrado", "template", "use", "nada", "x")
	runFail(t, "uso:", "template", "use", "nada", "--json") // sem o nome, perguntaria
	runFail(t, "arch, framework", "new", "n:x", "l:go")
	runFail(t, `runtime Node não suportado(a): "js" (opções: ts)`, "new", "n:x", "l:node", "r:js", "f:express", "a:flat")
	runFail(t, "não suportado", "new", "n:x", "l:go", "f:django", "a:flat")
	runFail(t, "argumento desconhecido", "new", "n:x", "cor:azul")
	runFail(t, "informe também db", "new", "n:x", "l:python", "f:flask", "a:flat", "orm:sqlalchemy")
	runFail(t, `"--"`, "new", "n:x", "l:go", "f:gin", "a:flat", "--", "auth", "--", "--", "db")
	runFail(t, "inválido", "new", "n:../x", "l:go", "f:gin", "a:flat")
	if entries, _ := os.ReadDir("."); len(entries) != 0 {
		t.Errorf("os erros deixaram %v", entries)
	}
	if got := runOK(t, "new", "l:python", "f"); strings.Contains(got, "gin") || !strings.Contains(got, "fastapi") {
		t.Errorf("new l:python f = %s", got)
	}
	for _, args := range [][]string{{"--help"}, {"new", "--help"}, {"add", "--help"}, {"remove", "-h"}, {"commands", "--help"}, {"init", "--help"}, {"template", "--help"}, {"add", "template", "--help"}, {"template"}, {"info", "--help"}, {"stacks"}, {"commands"}} {
		if got := runOK(t, args...); got == "" {
			t.Errorf("%v não imprimiu nada", args)
		}
	}
	// A ajuda de um comando embutido não precisa de projeto.
	if got := runOK(t, "add", "crud", "--help"); !strings.Contains(got, "crudding add crud <name> <campo:tipo>...") {
		t.Errorf("add crud --help = %s", got)
	}
}

func TestCLISkill(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writeFile(t, root, ".agents/skills/crudding/references/antigo.md", "x")
	runOK(t, "skill")
	want, err := crudding.Skill.ReadFile(".agents/skills/crudding/SKILL.md")
	if err != nil || readFile(t, root, ".agents/skills/crudding/SKILL.md") != string(want) {
		t.Errorf("SKILL.md diferente da embutida (%v)", err)
	}
	if exists(root, ".agents/skills/crudding/references/antigo.md") {
		t.Error("arquivo de uma versão anterior da skill ficou")
	}
}

// json:true e json:false são a flag; um campo chamado json (json:str) não.
func TestCLIFieldNamedJSON(t *testing.T) {
	t.Chdir(t.TempDir())
	runOK(t, "new", "n:loja", "l:go", "f:gin", "a:flat")
	t.Chdir("loja")
	if got := runJSON(t, "add", "model", "payload", "json:str", "json:true"); !slices.Contains(got.Executed, "model payload") {
		t.Errorf("executed = %q", got.Executed)
	}
	if got := readFile(t, ".", "payload_model.go"); !strings.Contains(got, "JSON") {
		t.Errorf("payload_model.go sem o campo json:\n%s", got)
	}
}

// Com --json, um erro também sai no stdout, num objeto, além do texto no stderr.
func TestCLIErrorAsJSON(t *testing.T) {
	for args, want := range map[string]string{"bogus --json": "comando desconhecido: bogus", "--json": "falta o comando"} {
		code, stdout, _ := runCLI(strings.Fields(args)...)
		var got struct{ Error string }
		if err := json.Unmarshal([]byte(stdout), &got); err != nil || code != 2 || !strings.Contains(got.Error, want) {
			t.Errorf("crudding %s: código %d, stdout %q", args, code, stdout)
		}
	}
	t.Chdir(t.TempDir())
	runOK(t, "new", "n:loja", "l:go", "f:gin", "a:flat")
	t.Chdir("loja")
	code, stdout, stderr := runCLI("add", "crud", "bad", "x:nope", "--json")
	var got struct{ Command, Error string }
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout não é JSON: %v\n%s", err, stdout)
	}
	if code != 1 || got.Command != "add" || !strings.Contains(got.Error, `tipo "nope" desconhecido`) || !strings.Contains(stderr, `tipo "nope"`) {
		t.Errorf("código %d, %+v, stderr %q", code, got, stderr)
	}
	runFail(t, `o item "ad min" tem espaços`, "add", "crud", "z", "n:str", "roles:ad min")
	if code, stdout, _ := runCLI("add", "crud", "bad", "x:nope"); code != 1 || stdout != "" {
		t.Errorf("sem --json: código %d, stdout %q", code, stdout)
	}
}
