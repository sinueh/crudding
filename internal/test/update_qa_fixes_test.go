package test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
)

func replaceWorktree(t *testing.T, repo string, files map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == ".git" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(repo, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	for rel, content := range files {
		writeFile(t, repo, rel, content)
	}
}

// Se qualquer alvo do --all tem conflito, nada é gravado no disco (nem os alvos
// anteriores que não tinham conflito), e o --json mantém o formato {"updates": [...]}.
func TestUpdateAllAtomicOnPackConflict(t *testing.T) {
	_, _ = iacPackRepo(t)
	root := apiTemplateWithInfra(t)
	runOK(t, "add", "terraform", "lambda")

	// Só o pacote iac tem conflito; o template api-padrao não tem.
	writeFile(t, root, "infra/modules/lambda/main.tf",
		"resource \"aws_lambda_function\" \"pagamentos\" {\n  runtime = \"nodejs20.x\"\n  handler = \"index.handler\"\n}\n")
	before := readTree(t, root)

	code, stdout, stderr := runCLI("update", "--all", "--json")
	if code == 0 {
		t.Fatalf("esperado erro de conflito; stdout=%s", stdout)
	}
	if !strings.Contains(stderr, "nada foi gravado") {
		t.Errorf("stderr = %q", stderr)
	}
	assertSameTree(t, before, readTree(t, root))

	var resp struct {
		Command string `json:"command"`
		Error   string `json:"error"`
		Updates []struct {
			Template  string   `json:"template"`
			Pack      string   `json:"pack"`
			Created   []string `json:"created"`
			Modified  []string `json:"modified"`
			Removed   []string `json:"removed"`
			Conflicts []struct {
				Path string `json:"path"`
			} `json:"conflicts"`
		} `json:"updates"`
	}
	if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
		t.Fatalf("stdout não é JSON: %v\n%s", err, stdout)
	}
	if resp.Command != "update" || resp.Error == "" || len(resp.Updates) != 2 {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Updates[0].Template != "api-padrao" || resp.Updates[1].Pack != "iac" || resp.Updates[1].Template != "" {
		t.Errorf("targets = %+v", resp.Updates)
	}
	if len(resp.Updates[1].Conflicts) != 1 || resp.Updates[1].Conflicts[0].Path != "infra/modules/lambda/main.tf" {
		t.Errorf("conflicts = %+v", resp.Updates[1].Conflicts)
	}
	for _, u := range resp.Updates {
		if len(u.Created) != 0 || len(u.Modified) != 0 || len(u.Removed) != 0 {
			t.Errorf("não gravou nada, mas reportou mudanças: %+v", u)
		}
	}
}

// Remover o último CRUD do template (que remove test-db) e atualizar para uma
// versão que adiciona outro CRUD restaura test-db, e remover test-db à mão com
// CRUDs instalados é recusado.
func TestUpdatePreservesTestDBAfterRemovingTemplateCRUD(t *testing.T) {
	templatesDir(t)
	tree := readTree(t, newProject(t, goLayered, "db postgres -- crud category name:str"))
	maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, tree)
	gitTag(t, repo, "v1")

	mustAdd(t, repo, "crud coupon code:str:unique")
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "baseapi", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "baseapi", "loja")
	root := filepath.Join(work, "loja")
	t.Chdir(root)

	mustRemove(t, root, "crud category")
	if exists(root, "internal/routes/api_database_test.go") {
		t.Fatal("api_database_test.go deveria ter saído ao remover o único crud")
	}

	runUpdate(t, "v2")
	if !exists(root, "internal/routes/api_database_test.go") {
		t.Fatalf("api_database_test.go não foi restaurado no update")
	}
	if lock := readFile(t, root, ".crudding/lock.json"); !strings.Contains(lock, "test-db") {
		t.Errorf("lock perdeu test-db:\n%s", lock)
	}
	runFail(t, "test-db é usado por", "remove", "test-db")
}

// Um template chamado "name" não corrompe {{.name}} no layout do project.crud
// nem em receitas/templates de .crudding/commands/.
func TestTemplateNamedNamePreservesLayoutPlaceholders(t *testing.T) {
	templatesDir(t)
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:name", "l:python", "f:fastapi", "a:layered", "--", "crud", "item", "title:str")
	source := filepath.Join(work, "name")
	writeFile(t, source, ".crudding/commands/note.crud", `{"args":[{"name":"name","type":"name"}],"files":[{"from":"note.tmpl","to":"notes/{{.name}}.txt"}]}`)
	writeFile(t, source, ".crudding/commands/note/note.tmpl", "name={{.name}}\n")

	runOK(t, "add", "template", source, "name")
	runOK(t, "template", "use", "name", "billing_name")
	root := filepath.Join(work, "billing_name")
	t.Chdir(root)

	cfg := readFile(t, root, "project.crud")
	if strings.Contains(cfg, "{{.billing_name}}") || !strings.Contains(cfg, "{{.name}}") {
		t.Fatalf("project.crud corrompido:\n%s", cfg)
	}
	tmpl := readFile(t, root, ".crudding/commands/note/note.tmpl")
	if !strings.Contains(tmpl, "{{.name}}") {
		t.Fatalf("note.tmpl corrompido:\n%s", tmpl)
	}
	mustAdd(t, root, "crud order qty:int")
	mustAdd(t, root, "note hello")
	if !exists(root, "notes/hello.txt") {
		t.Errorf("notes/hello.txt não foi criado")
	}
}

// Um template chamado "postgres" mantém "db postgres" no project.crud para que
// novos CRUDs continuem usando Postgres e gerando migrações SQL.
func TestTemplateNamedPostgresPreservesDBCommand(t *testing.T) {
	templatesDir(t)
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:postgres", "l:python", "f:fastapi", "a:layered", "--", "db", "postgres", "orm:sqlalchemy", "--", "crud", "item", "title:str")
	source := filepath.Join(work, "postgres")
	runOK(t, "add", "template", source, "postgres")

	out := runOK(t, "template", "use", "postgres", "billing_pg", "--json")
	var used struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &used); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(used.Warnings, func(w string) bool { return strings.Contains(w, "identificador comum") }) {
		t.Errorf("esperado aviso de nome reservado, got %v", used.Warnings)
	}
	root := filepath.Join(work, "billing_pg")
	t.Chdir(root)

	cfg := readFile(t, root, "project.crud")
	if !strings.Contains(cfg, `"db postgres orm:sqlalchemy"`) {
		t.Fatalf("db postgres foi alterado no project.crud:\n%s", cfg)
	}
	res := mustAdd(t, root, "crud order qty:int")
	if !slices.ContainsFunc(res.Created, func(p string) bool { return strings.HasPrefix(p, "migrations/") && strings.Contains(p, "order") }) {
		t.Errorf("order não gerou migração SQL: %v", res.Created)
	}

	// Flag sem hífen duplo (ex.: "protected") também não é renomeada num template chamado "protected".
	work2 := t.TempDir()
	t.Chdir(work2)
	runOK(t, "new", "n:protected", "l:python", "f:fastapi", "a:layered", "--", "auth", "--", "crud", "item", "title:str", "protected")
	runOK(t, "add", "template", filepath.Join(work2, "protected"), "protected")
	runOK(t, "template", "use", "protected", "target_protected")
	if cfg2 := readFile(t, filepath.Join(work2, "target_protected"), "project.crud"); !strings.Contains(cfg2, `"crud item title:str protected"`) {
		t.Errorf("flag protected sem -- foi alterada no project.crud:\n%s", cfg2)
	}
}

// Se o projeto customizou layout.handler, o replay de comandos próprios no
// crudding update respeita o caminho customizado e migra o arquivo junto.
func TestUpdateRespectsCustomProjectLayout(t *testing.T) {
	templatesDir(t)
	v1Tree := readTree(t, newProject(t, goLayered, "db postgres"))
	maps.DeleteFunc(v1Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, v1Tree)
	gitTag(t, repo, "v1")

	// v2 troca a arquitetura para hexagonal.
	v2Tree := readTree(t, newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "hexagonal"}, "db postgres"))
	maps.DeleteFunc(v2Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	replaceWorktree(t, repo, v2Tree)
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "baseapi", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "baseapi", "loja")
	root := filepath.Join(work, "loja")
	t.Chdir(root)

	// Customiza layout.handler antes de adicionar crud task.
	cfg := readFile(t, root, "project.crud")
	writeFile(t, root, "project.crud", strings.Replace(cfg, `"internal/handlers/{{.name}}.go"`, `"internal/api/{{.name}}.go"`, 1))
	mustAdd(t, root, "crud task title:str")
	if !exists(root, "internal/api/task.go") {
		t.Fatal("esperado internal/api/task.go")
	}

	got := runUpdate(t, "v2", "--force")
	for _, w := range got.Warnings {
		if strings.Contains(w, "internal/handlers/task.go") && strings.Contains(w, "apagado") {
			t.Errorf("aviso falso de arquivo apagado: %s", w)
		}
	}
	handler := readFile(t, root, "internal/api/task.go")
	if !strings.Contains(handler, "internal/domain") || !strings.Contains(handler, "internal/ports") {
		t.Errorf("internal/api/task.go não foi migrado para hexagonal:\n%s", handler)
	}
}

// Remover todos os comandos de um pacote remove a entrada dele de packs no
// project.crud; adicionar comando de um pacote já registrado com outra versão
// no cache local emite aviso.
func TestPackRemovePrunesManifestAndAddWarnsVersionDrift(t *testing.T) {
	_, packsDir := iacPackRepo(t)
	// Garante os templates de sqs no cache local (v1) para testar segundo add com versão antiga.
	writeFile(t, filepath.Join(packsDir, "iac"), "terraform/sqs/main.tf.tmpl", "resource \"aws_sqs_queue\" \"{{.Project.Slug}}\" {}\n")
	writeFile(t, filepath.Join(packsDir, "iac"), "terraform/sqs/block.tf.tmpl", "module \"sqs\" {\n  source = \"./modules/sqs\"\n}\n")
	root := apiTemplateWithInfra(t)

	runOK(t, "add", "terraform", "lambda")
	runUpdate(t, "--pack", "iac", "v2")
	if m := loadProject(t, root); m.Packs["iac"].Ref != "v2" {
		t.Fatalf("packs = %+v", m.Packs)
	}

	// Adiciona outro comando do pack iac enquanto o cache local segue em v1: deve avisar.
	addOut := runOK(t, "add", "terraform", "sqs", "--json")
	var added struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(addOut), &added); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(added.Warnings, func(w string) bool { return strings.Contains(w, "versão local") && strings.Contains(w, "--from v1") }) {
		t.Errorf("esperado aviso de divergência de versão local com --from, got %v", added.Warnings)
	}

	// Remove ambos os comandos: packs["iac"] deve sair do project.crud.
	runOK(t, "remove", "terraform", "sqs")
	runOK(t, "remove", "terraform", "lambda")
	if m := loadProject(t, root); len(m.Packs) != 0 {
		t.Errorf("packs órfão após remover tudo: %+v", m.Packs)
	}

	// Re-adicionar registra novamente v1 (a versão realmente usada do cache local).
	runOK(t, "add", "terraform", "lambda")
	if m := loadProject(t, root); m.Packs["iac"].Ref != "v1" {
		t.Errorf("esperado ref v1 após re-adicionar, got %+v", m.Packs)
	}
}

// Rollback que muda de framework/arquitetura avisa sobre comandos adicionados
// depois do update.
func TestRollbackWarnsPostUpdateCommandsOnStackChange(t *testing.T) {
	templatesDir(t)
	v1Tree := readTree(t, newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "layered"}, ""))
	maps.DeleteFunc(v1Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, v1Tree)
	gitTag(t, repo, "v1")

	v2Tree := readTree(t, newProject(t, command.Config{Language: "go", Framework: "chi", Architecture: "layered"}, ""))
	maps.DeleteFunc(v2Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	replaceWorktree(t, repo, v2Tree)
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "baseapi", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "baseapi", "loja")
	root := filepath.Join(work, "loja")
	t.Chdir(root)

	runUpdate(t, "v2")
	mustAdd(t, root, "crud review rating:int")
	rb := runUpdate(t, "rollback", "--force")
	if !slices.ContainsFunc(rb.Warnings, func(w string) bool {
		return strings.Contains(w, "crud review") && strings.Contains(w, "depois do update")
	}) {
		t.Errorf("esperado aviso sobre crud review após rollback de stack, got %v", rb.Warnings)
	}
}

// Detalhes de saída JSON/UX: --pack não emite "template" redundante, projeto sem
// template mas com packs sugere --pack, e conflito exclusivo de migração não
// afirma que --force aplicará o lado "template".
func TestUpdateJSONPackAndMigrationConflictUX(t *testing.T) {
	_, _ = iacPackRepo(t)
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:shop", "l:go", "f:gin", "a:layered")
	root := filepath.Join(work, "shop")
	t.Chdir(root)
	writeFile(t, root, "infra/main.tf", "terraform {}\n")
	runOK(t, "add", "terraform", "lambda")

	// Sem template mas com pack: update list sugere --pack.
	runFail(t, "--pack", "update", "list")

	// update list --pack e update --pack --dry-run não devem emitir "template".
	listOut := runOK(t, "update", "list", "--pack", "iac", "--json")
	var listMap map[string]any
	if err := json.Unmarshal([]byte(listOut), &listMap); err != nil {
		t.Fatal(err)
	}
	if _, hasTemplate := listMap["template"]; hasTemplate {
		t.Errorf("list --pack --json não deveria emitir template: %s", listOut)
	}
	dryOut := runOK(t, "update", "--pack", "iac", "--dry-run", "--json")
	var dryMap map[string]any
	if err := json.Unmarshal([]byte(dryOut), &dryMap); err != nil {
		t.Fatal(err)
	}
	if _, hasTemplate := dryMap["template"]; hasTemplate {
		t.Errorf("update --pack --dry-run --json não deveria emitir template: %s", dryOut)
	}

	// Conflito exclusivo de migração: mensagem esclarece que migração fica a do projeto.
	templatesDir(t)
	tree := readTree(t, newProject(t, goLayered, "db postgres -- crud item title:str"))
	maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, tree)
	gitTag(t, repo, "v1")
	mig := "migrations/000001_create_item.up.sql"
	orig := readFile(t, repo, mig)
	writeFile(t, repo, mig, strings.Replace(orig, "NOT NULL", "NOT NULL DEFAULT ''", 1))
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "t-mig", "--ref", "v1")
	work2 := t.TempDir()
	t.Chdir(work2)
	runOK(t, "template", "use", "t-mig", "app-mig")
	root2 := filepath.Join(work2, "app-mig")
	t.Chdir(root2)
	writeFile(t, root2, mig, strings.Replace(readFile(t, root2, mig), "NOT NULL", "NOT NULL DEFAULT 'x'", 1))

	code, stdout, stderr := runCLI("update", "v2", "--json")
	if code == 0 {
		t.Fatalf("esperado conflito de migração")
	}
	if strings.Contains(stderr, `lado "template"`) || !strings.Contains(stderr, "migrações continuam as") {
		t.Errorf("stderr contraditório para conflito exclusivo de migração:\n%s", stderr)
	}
	var migErr struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &migErr); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(migErr.Error, `lado "template"`) || !strings.Contains(migErr.Error, "migrações continuam as") {
		t.Errorf("json error = %q", migErr.Error)
	}
}

// commands create respeita fronteiras de identificador: exemplo "ping" não
// corrompe "typing" nem "mapping", mas continua trocando "run_ping" e "pingJob".
func TestCommandsCreateRespectsIdentifierBoundaries(t *testing.T) {
	root := customProject(t, nil)
	src := "from typing import Dict\n\ndef run_ping(mapping: Dict[str, str]) -> str:\n    return \"ping\"\n\ndef pingJob(PingRepo): return ping_handler\n"
	writeFile(t, root, "src/jobs/ping/task.py", src)
	writeFile(t, root, "src/main.py", "from typing import Dict\nfrom src.jobs.ping.task import run_ping\n")
	t.Chdir(root)

	runOK(t, "commands", "create", "pingcmd", "ping", "src/jobs/ping", "--register", "src/main.py")
	tmpl := readFile(t, root, ".crudding/commands/pingcmd/task.py.tmpl")
	if strings.Contains(tmpl, "ty{{") || strings.Contains(tmpl, "map{{") {
		t.Fatalf("template corrompeu typing/mapping:\n%s", tmpl)
	}
	runOK(t, "add", "pingcmd", "health_check")
	got := readFile(t, root, "src/jobs/health_check/task.py")
	want := "from typing import Dict\n\ndef run_health_check(mapping: Dict[str, str]) -> str:\n    return \"health_check\"\n\ndef healthCheckJob(HealthCheckRepo): return health_check_handler\n"
	if got != want {
		t.Errorf("health_check/task.py =\n%s\nesperado:\n%s", got, want)
	}
	mainPy := readFile(t, root, "src/main.py")
	if strings.Count(mainPy, "from typing import Dict") != 1 {
		t.Errorf("from typing import Dict foi duplicado no --register:\n%s", mainPy)
	}
	if !strings.Contains(mainPy, "from src.jobs.health_check.task import run_health_check") {
		t.Errorf("registro não inseriu health_check:\n%s", mainPy)
	}
}

// Se o template remove um comando (ex.: auth) do qual um comando próprio do
// projeto depende (ex.: crud com :owner), o update mantém a dependência no
// projeto com aviso, sem quebrar o código.
func TestUpdateKeepsRemovedTemplateDependencyRequiredByProject(t *testing.T) {
	templatesDir(t)
	v1Tree := readTree(t, newProject(t, command.Config{Language: "go", Framework: "raw", Architecture: "flat"}, "db postgres -- auth -- crud category name:str"))
	maps.DeleteFunc(v1Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, v1Tree)
	gitTag(t, repo, "v1")

	// v2 remove auth e adiciona crud tag.
	v2Tree := readTree(t, newProject(t, command.Config{Language: "go", Framework: "raw", Architecture: "flat"}, "db postgres -- crud category name:str -- crud tag label:str"))
	maps.DeleteFunc(v2Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	replaceWorktree(t, repo, v2Tree)
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "edge-api", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "edge-api", "derived_owner", "--", "crud", "favorite", "user:owner", "category:ref")
	root := filepath.Join(work, "derived_owner")
	t.Chdir(root)

	got := runUpdate(t, "v2", "--force")
	if !slices.ContainsFunc(got.Warnings, func(w string) bool {
		return strings.Contains(w, "auth") && strings.Contains(w, "mantido no projeto") && strings.Contains(w, "favorite")
	}) {
		t.Errorf("esperado aviso mantendo auth, got %v", got.Warnings)
	}
	if !exists(root, "auth/middlewares/auth.go") {
		t.Errorf("auth/middlewares/auth.go foi apagado mesmo com favorite dependendo de auth")
	}
	if !exists(root, "tag_handler.go") {
		t.Errorf("tag_handler.go da v2 não foi criado")
	}
	routes := readFile(t, root, "routes.go")
	if !strings.Contains(routes, "authMiddleware") {
		t.Errorf("routes.go perdeu authMiddleware:\n%s", routes)
	}
	if m := loadProject(t, root); !m.Has("auth") || !m.Has("crud favorite") {
		t.Errorf("manifesto perdeu auth ou favorite: %+v", m.Commands)
	}
	// Depois, o projeto ainda consegue remover favorite e auth limpos.
	mustRemove(t, root, "crud favorite")
	mustRemove(t, root, "auth")
	if exists(root, "auth/middlewares/auth.go") {
		t.Errorf("auth/middlewares/auth.go ficou após remove auth")
	}
}

// Sem cache local em CRUDDING_COMMANDS_DIR (ex.: CI ou outra máquina), o update
// do template usa os packs registrados em project.crud para reexecutar os
// comandos dos pacotes na versão nova do template.
func TestUpdateTemplateWithoutLocalPackCache(t *testing.T) {
	_, packsDir := iacPackRepo(t)
	dir := templatesDir(t)
	repo, commit := gitRepo(t, map[string]string{
		"project.crud":                         `{"version": 3, "name": "api-padrao", "layout": {}, "commands": ["base"]}`,
		"Dockerfile":                           "FROM golang:1.26\n",
		"infra/main.tf":                        "terraform {}\n",
		".crudding/commands/base.crud":         `{"once": true, "files": [{"from": "main.tf.tmpl", "to": "infra/main.tf"}]}`,
		".crudding/commands/base/main.tf.tmpl": "terraform {}\n\n{{slot \"modules\"}}\n",
	})
	gitTag(t, repo, "v1")
	writeFile(t, repo, "Dockerfile", "FROM golang:1.27\n")
	writeFile(t, repo, "infra/main.tf", "terraform {\n  required_version = \">= 1.8\"\n}\n")
	writeFile(t, repo, ".crudding/commands/base/main.tf.tmpl", "terraform {\n  required_version = \">= 1.8\"\n}\n\n{{slot \"modules\"}}\n")
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", "file://"+repo, "api-padrao", "--ref", "v1")
	_ = dir
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "api-padrao", "pagamentos")
	root := filepath.Join(work, "pagamentos")
	t.Chdir(root)
	runOK(t, "add", "terraform", "lambda")

	// Simula máquina/CI sem cache local de pacotes.
	if err := os.RemoveAll(packsDir); err != nil {
		t.Fatal(err)
	}

	out := runOK(t, "update", "--all", "--json")
	var all struct {
		Updates []struct {
			Warnings []string `json:"warnings"`
		} `json:"updates"`
	}
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Updates) != 2 {
		t.Fatalf("updates = %+v", all.Updates)
	}
	if docker := readFile(t, root, "Dockerfile"); !strings.Contains(docker, "1.27") {
		t.Errorf("Dockerfile não atualizou: %s", docker)
	}
	if mainTF := readFile(t, root, "infra/main.tf"); !strings.Contains(mainTF, "required_version") || !strings.Contains(mainTF, "memory  = 256") {
		t.Errorf("infra/main.tf perdeu mudanças do template ou do pack:\n%s", mainTF)
	}
	if lambda := readFile(t, root, "infra/modules/lambda/main.tf"); !strings.Contains(lambda, "nodejs22.x") {
		t.Errorf("lambda/main.tf não atualizou: %s", lambda)
	}
}

// Quando o próprio template já trazia um comando de pacote instalado na v1,
// crudding update --pack aplica o diff v1 -> v2 nos arquivos (e não só no
// project.crud).
func TestUpdatePackIncludedInTemplate(t *testing.T) {
	_, _ = iacPackRepo(t)
	templatesDir(t)

	tplSrc := t.TempDir()
	writeFile(t, tplSrc, "project.crud", `{"version": 3, "name": "api-pack", "layout": {}, "commands": []}`)
	writeFile(t, tplSrc, "infra/main.tf", "terraform {}\n")
	t.Chdir(tplSrc)
	runOK(t, "add", "terraform", "lambda")

	files := readTree(t, tplSrc)
	maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, _ := gitRepo(t, files)
	gitTag(t, repo, "v1")

	runOK(t, "template", "pull", "file://"+repo, "api-pack", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "api-pack", "minha-api")
	root := filepath.Join(work, "minha-api")
	t.Chdir(root)

	got := runUpdate(t, "--pack", "iac", "v2")
	if got.UpToDate || !slices.Contains(got.Created, "infra/modules/lambda/outputs.tf") {
		t.Fatalf("esperado outputs.tf criado, got %+v", got)
	}
	if mainTF := readFile(t, root, "infra/modules/lambda/main.tf"); !strings.Contains(mainTF, "nodejs22.x") {
		t.Errorf("lambda/main.tf não atualizou para v2:\n%s", mainTF)
	}
}

// Uma migração nova (keep: true) introduzida na v2 de uma receita de pacote é
// criada no projeto e renumerada após as migrações existentes.
func TestUpdatePackCreatesNewKeepMigration(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)

	recipeV1 := `{"summary":"audit","files":[{"from":"audit.txt","to":"audit.txt"}]}`
	recipeV2 := `{"summary":"audit","files":[{"from":"audit.txt","to":"audit.txt"},{"from":"mig.up.sql","to":"migrations/{{.Migration}}_create_audit.up.sql","keep":true}]}`
	repo, commit := gitRepo(t, map[string]string{
		"audit.crud":      recipeV1,
		"audit/audit.txt": "v1\n",
	})
	gitTag(t, repo, "v1")
	writeFile(t, repo, "audit.crud", recipeV2)
	writeFile(t, repo, "audit/audit.txt", "v2\n")
	writeFile(t, repo, "audit/mig.up.sql", "CREATE TABLE audit (id INT);\n")
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "commands", "pull", "file://"+repo, "obs", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:shop", "l:go", "f:raw", "a:flat", "--", "db", "postgres", "--", "crud", "product", "name:str")
	root := filepath.Join(work, "shop")
	t.Chdir(root)
	runOK(t, "add", "audit")

	got := runUpdate(t, "--pack", "obs", "v2")
	if !slices.Contains(got.Created, "migrations/000002_create_audit.up.sql") {
		t.Fatalf("migração nova da v2 do pacote não foi criada; created=%v warnings=%v", got.Created, got.Warnings)
	}
	if !exists(root, "migrations/000002_create_audit.up.sql") {
		t.Fatalf("migrations/000002_create_audit.up.sql ausente no disco")
	}
	// Num update futuro (ou re-execução), a migração já existente não é duplicada.
	if lock := readFile(t, root, ".crudding/lock.json"); !strings.Contains(lock, "migrations/000002_create_audit.up.sql") {
		t.Errorf("lock não registrou a nova migração:\n%s", lock)
	}
}

// Quando o template remove o exemplo e a receita de um comando criado com
// commands create, o import compartilhado ("unique": true) em main.go continua
// presente enquanto houver outra cópia do comando no projeto.
func TestUpdatePreservesSharedUniqueInsertWhenRecipeDropped(t *testing.T) {
	templatesDir(t)
	source := newProject(t, command.Config{Language: "go", Framework: "raw", Architecture: "flat"}, "")
	writeFile(t, source, "workers/ping_job.go", "package workers\n\nfunc StartPingJob() {}\n")
	mainGo := readFile(t, source, "main.go")
	mainGo = strings.Replace(mainGo, "import (\n", "import (\n\t\"example.com/demo/workers\"\n", 1)
	mainGo = strings.Replace(mainGo, "func main() {\n", "func main() {\n\tworkers.StartPingJob()\n", 1)
	writeFile(t, source, "main.go", mainGo)
	t.Chdir(source)
	runOK(t, "commands", "create", "worker", "ping_job", "workers/ping_job.go", "--register", "main.go")

	v1Files := readTree(t, source)
	maps.DeleteFunc(v1Files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, v1Files)
	gitTag(t, repo, "v1")

	t.Chdir(repo)
	runOK(t, "remove", "worker", "ping_job")
	if err := os.RemoveAll(filepath.Join(repo, ".crudding/commands/worker.crud")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(repo, ".crudding/commands/worker")); err != nil {
		t.Fatal(err)
	}
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "tpl-worker", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-worker", "appu5")
	root := filepath.Join(work, "appu5")
	t.Chdir(root)
	runOK(t, "add", "worker", "sync_bank")

	runUpdate(t, "v2")
	gotMain := readFile(t, root, "main.go")
	if !strings.Contains(gotMain, `"example.com/appu5/workers"`) || !strings.Contains(gotMain, "workers.StartSyncBank()") {
		t.Fatalf("import compartilhado foi removido de main.go:\n%s", gotMain)
	}
	if strings.Contains(gotMain, "workers.StartPingJob()") {
		t.Errorf("StartPingJob do template deveria ter saído:\n%s", gotMain)
	}
}

// Quando o template remove uma migração anterior (ex.: auth) e desloca o número
// da migração seguinte (000002_create_activity -> 000001_create_activity), o
// update alinha a migração sem duplicar (quando mantida) nem ressuscitar (quando
// o CRUD foi removido no projeto).
func TestUpdateAlignsShiftedMigrationWithoutDuplicatingOrResurrecting(t *testing.T) {
	for _, removedInProject := range []bool{false, true} {
		name := "kept"
		if removedInProject {
			name = "removed"
		}
		t.Run(name, func(t *testing.T) {
			templatesDir(t)
			v1Tree := readTree(t, newProject(t, goLayered, "db postgres -- auth -- crud activity note:text"))
			maps.DeleteFunc(v1Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
			repo, commit := gitRepo(t, v1Tree)
			gitTag(t, repo, "v1")

			v2Tree := readTree(t, newProject(t, goLayered, "db postgres -- crud activity note:text"))
			maps.DeleteFunc(v2Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
			replaceWorktree(t, repo, v2Tree)
			commit()
			gitTag(t, repo, "v2")

			runOK(t, "template", "pull", repo, "tpl-shift", "--ref", "v1")
			work := t.TempDir()
			t.Chdir(work)
			runOK(t, "template", "use", "tpl-shift", "app-shift", "--", "crud", "deal", "amount:decimal")
			root := filepath.Join(work, "app-shift")
			t.Chdir(root)
			if removedInProject {
				mustRemove(t, root, "crud activity")
			}

			runUpdate(t, "v2")
			entries, err := os.ReadDir(filepath.Join(root, "migrations"))
			if err != nil {
				t.Fatal(err)
			}
			var activityMigs []string
			for _, e := range entries {
				if strings.Contains(e.Name(), "create_activity.up.sql") {
					activityMigs = append(activityMigs, e.Name())
				}
			}
			if len(activityMigs) != 1 || activityMigs[0] != "000002_create_activity.up.sql" {
				t.Errorf("migrações de activity = %v, esperado apenas [000002_create_activity.up.sql]", activityMigs)
			}
		})
	}
}

// Um arquivo que já existia antes do comando (ex.: .env.example) não é apagado
// pelo remove mesmo quando usado como arquivo shared.
func TestRemovePreservesPreexistingFileWithSharedFile(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:p6b", "l:go", "f:gin", "a:flat")
	root := filepath.Join(work, "p6b")
	t.Chdir(root)

	writeFile(t, root, ".env.example", "CUSTOM=1\n")
	runOK(t, "add", "db", "postgres")
	runOK(t, "remove", "db")
	if !exists(root, ".env.example") {
		t.Fatalf(".env.example pré-existente do usuário foi apagado no remove")
	}
}

// Um arquivo shared com slots renderiza text/template ao ser criado.
func TestSharedFileRendersGoTemplate(t *testing.T) {
	root := customProject(t, map[string]string{
		"envcmd.crud":     `{"files":[{"from":"env.tmpl","to":"templated.env","shared":true}],"slots":{"env":{"lines":["A=1"]}}}`,
		"envcmd/env.tmpl": "# For {{.Project.Slug}}\n{{slot \"env\"}}\n",
	})
	mustAdd(t, root, "envcmd")
	got := readFile(t, root, "templated.env")
	if !strings.Contains(got, "# For demo\n") || strings.Contains(got, "{{.Project.Slug}}") {
		t.Errorf("templated.env não renderizou create:\n%s", got)
	}
}

// Uma receita de pacote restrita a outra linguagem ("languages": ["python"])
// não sombreia nem quebra o comando embutido de mesmo nome em Go.
func TestPackWithOtherLanguageDoesNotShadowBuiltin(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)
	repo, _ := gitRepo(t, map[string]string{
		"service.crud": `{"languages":["python"],"files":[{"from":"s.py","to":"s.py"}]}`,
		"service/s.py": "pass\n",
	})
	gitTag(t, repo, "v1")
	runOK(t, "commands", "pull", "file://"+repo, "pypack", "--ref", "v1")

	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:goproj", "l:go", "f:gin", "a:flat", "--", "crud", "product", "name:str")
	if !exists(filepath.Join(work, "goproj"), "product_service.go") {
		t.Fatalf("product_service.go não foi criado pelo builtin de Go")
	}
}

// use[i].when enxerga vars publicados por use[j] anterior (j < i) na mesma receita.
func TestUseChainSeesVarsPublishedByEarlierUse(t *testing.T) {
	root := customProject(t, map[string]string{
		"u1.crud":    `{"vars":{"HasU1":"yes"},"files":[{"from":"a.txt","to":"a.txt"}]}`,
		"u1/a.txt":   "a\n",
		"u2.crud":    `{"files":[{"from":"b.txt","to":"b.txt"}]}`,
		"u2/b.txt":   "b\n",
		"combo.crud": `{"use":[{"command":"u1"},{"when":"{{eq .Project.HasU1 \"yes\"}}","command":"u2"}]}`,
	})
	mustAdd(t, root, "combo")
	if !exists(root, "a.txt") || !exists(root, "b.txt") {
		t.Fatalf("combo não executou u2 a partir do var de u1: a=%v b=%v", exists(root, "a.txt"), exists(root, "b.txt"))
	}
}

// crudding skill --json instala a skill e devolve JSON válido.
func TestSkillCommandSupportsJSON(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	out := runOK(t, "skill", "--json")
	var resp struct {
		Command string   `json:"command"`
		Path    string   `json:"path"`
		Files   []string `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("stdout não é JSON: %v\n%s", err, out)
	}
	if resp.Command != "skill" || len(resp.Files) == 0 || !exists(dir, ".agents/skills/crudding/SKILL.md") {
		t.Errorf("resp = %+v", resp)
	}
}

// outline extrai async def em Python e funções multilinha / classes de 1 linha /
// métodos de 1 linha em TypeScript.
func TestOutlinePythonAsyncAndNodeMultiline(t *testing.T) {
	root := customProject(t, map[string]string{
		"show.crud": `{"files":[{"from":"mod.py","to":"mod.py"},{"from":"mod.ts","to":"mod.ts"}],"outline":["mod.py","mod.ts"]}`,
		"show/mod.py": "class Service:\n    async def async_method(self, x: int) -> str:\n        return str(x)\n\nasync def top_async(y: str) -> None:\n    pass\n",
		"show/mod.ts": "export class CustomError extends Error {}\n\nexport class Svc {\n  async run(id: string): Promise<void> {}\n}\n\nexport async function fetchThing(\n  id: string,\n  force: boolean,\n): Promise<void> {\n}\n",
	})
	t.Chdir(root)
	res := runJSON(t, "add", "show")
	py := strings.Join(res.Outline["mod.py"], "\n")
	if !strings.Contains(py, "async def Service.async_method(self, x: int) -> str") || !strings.Contains(py, "async def top_async(y: str) -> None") {
		t.Errorf("outline Python perdeu async def:\n%s", py)
	}
	ts := strings.Join(res.Outline["mod.ts"], "\n")
	if !strings.Contains(ts, "class CustomError extends Error {}") ||
		!strings.Contains(ts, "run(id: string): Promise<void>") ||
		!strings.Contains(ts, "async function fetchThing(id: string, force: boolean): Promise<void>") {
		t.Errorf("outline TS incompleto:\n%s", ts)
	}
}

// No --force, mudar a unidade de indentação no template (4 espaços -> tabs,
// 4 -> 2 ou 2 -> 4) converte também os níveis internos de blocos adicionados
// pelo projeto, sem misturar tabs e espaços nem quebrar indentação Python.
func TestForceMergeReindentsNestedBlocksOnIndentStyleChange(t *testing.T) {
	cases := []struct {
		name      string
		v1        string
		proj      string
		v2        string
		wantLines []string
		forbid    string
	}{
		{
			name:      "4spaces-to-tabs",
			v1:        "def calc(items):\n    total = 0\n    for item in items:\n        total += item\n    return total\n",
			proj:      "def calc(items):\n    total = 0\n    for item in items:\n        if item < 0:\n            raise ValueError('neg')\n        total += item\n    return total\n",
			v2:        "def calc(items):\n\ttotal = 0\n\tfor item in items:\n\t\ttotal += max(0, item)\n\treturn total\n",
			wantLines: []string{"\t\tif item < 0:\n", "\t\t\traise ValueError('neg')\n"},
			forbid:    "\t ",
		},
		{
			name:      "4spaces-to-2spaces",
			v1:        "def calc(items):\n    total = 0\n    for item in items:\n        total += item\n    return total\n",
			proj:      "def calc(items):\n    total = 0\n    for item in items:\n        if item < 0:\n            raise ValueError('neg')\n        total += item\n    return total\n",
			v2:        "def calc(items):\n  total = 0\n  for item in items:\n    total += max(0, item)\n  return total\n",
			wantLines: []string{"    if item < 0:\n", "      raise ValueError('neg')\n"},
		},
		{
			name:      "2spaces-to-4spaces",
			v1:        "def calc(items):\n  total = 0\n  for item in items:\n    total += item\n  return total\n",
			proj:      "def calc(items):\n  total = 0\n  for item in items:\n    if item < 0:\n      raise ValueError('neg')\n    total += item\n  return total\n",
			v2:        "def calc(items):\n    total = 0\n    for item in items:\n        total += max(0, item)\n    return total\n",
			wantLines: []string{"        if item < 0:\n", "            raise ValueError('neg')\n"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			templatesDir(t)
			repo, commit := gitRepo(t, map[string]string{
				"project.crud": `{"version": 3, "name": "tpl", "layout": {}, "commands": []}`,
				"calc.py":      tc.v1,
			})
			gitTag(t, repo, "v1")
			writeFile(t, repo, "calc.py", tc.v2)
			commit()
			gitTag(t, repo, "v2")

			runOK(t, "template", "pull", repo, "tpl", "--ref", "v1")
			work := t.TempDir()
			t.Chdir(work)
			runOK(t, "template", "use", "tpl", "proj")
			root := filepath.Join(work, "proj")
			t.Chdir(root)
			writeFile(t, root, "calc.py", tc.proj)

			runUpdate(t, "v2", "--force")
			got := readFile(t, root, "calc.py")
			for _, want := range tc.wantLines {
				if !strings.Contains(got, want) {
					t.Errorf("faltou %q em calc.py:\n%q", want, got)
				}
			}
			if tc.forbid != "" && strings.Contains(got, tc.forbid) {
				t.Errorf("calc.py misturou indentação (%q):\n%q", tc.forbid, got)
			}
		})
	}
}

// Quando template e pack definem a mesma chave em package.json com valores
// diferentes, crudding update --all reporta conflito sem gravar nada (em vez de
// o pack sobrescrever silenciosamente o valor do template).
func TestUpdateAllDetectsConflictingPackageJSONKeysBetweenTemplateAndPack(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)
	templatesDir(t)

	packRepo, commitPack := gitRepo(t, map[string]string{
		"metrics.crud":       `{"merge":[{"into":"package.json","value":{"dependencies":{"prom":"^1.0.0"}}}]}`,
		"metrics/dummy.txt":  "",
	})
	gitTag(t, packRepo, "v1")
	writeFile(t, packRepo, "metrics.crud", `{"merge":[{"into":"package.json","value":{"dependencies":{"prom":"^2.0.0","shared-pkg":"^2.0.0"},"scripts":{"check":"vitest"}}}]}`)
	commitPack()
	gitTag(t, packRepo, "v2")
	runOK(t, "commands", "pull", "file://"+packRepo, "obs", "--ref", "v1")

	tplRepo, commitTpl := gitRepo(t, map[string]string{
		"project.crud": `{"version": 3, "name": "tpl-pkg", "layout": {}, "commands": []}`,
		"package.json": "{\n  \"name\": \"tpl-pkg\",\n  \"dependencies\": {},\n  \"scripts\": {}\n}\n",
	})
	gitTag(t, tplRepo, "v1")
	writeFile(t, tplRepo, "package.json", "{\n  \"name\": \"tpl-pkg\",\n  \"dependencies\": {\n    \"shared-pkg\": \"^1.0.0\"\n  },\n  \"scripts\": {\n    \"check\": \"tsc --noEmit\"\n  }\n}\n")
	commitTpl()
	gitTag(t, tplRepo, "v2")
	runOK(t, "template", "pull", "file://"+tplRepo, "tpl-pkg", "--ref", "v1")

	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-pkg", "app-pkg")
	root := filepath.Join(work, "app-pkg")
	t.Chdir(root)
	runOK(t, "add", "metrics")
	before := readTree(t, root)

	code, stdout, _ := runCLI("update", "--all", "--json")
	if code == 0 {
		t.Fatalf("esperado conflito em package.json entre template e pack; stdout=%s", stdout)
	}
	assertSameTree(t, before, readTree(t, root))
	if !strings.Contains(stdout, "dependencies.shared-pkg") || !strings.Contains(stdout, "scripts.check") {
		t.Errorf("conflito em package.json não detalhou as chaves conflitantes:\n%s", stdout)
	}
	// No modo texto, falha no 2º alvo não imprime sucesso do 1º alvo em stdout.
	code2, textOut, _ := runCLI("update", "--all")
	if code2 == 0 || strings.Contains(textOut, "Confira as mudanças") {
		t.Errorf("update --all em texto não deveria imprimir sucesso do 1º alvo ao falhar: code=%d stdout=%q", code2, textOut)
	}
}

// Mesmo quando o pack v1 já tinha package.json em run.Merged (sobrescrevendo
// outra chave), uma nova colisão na v2 entre template e pack é detectada.
func TestUpdateAllDetectsPackJSONConflictWhenAlreadyMergedInV1(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)
	templatesDir(t)

	packRepo, commitPack := gitRepo(t, map[string]string{
		"tooling.crud":      `{"merge":[{"into":"package.json","value":{"scripts":{"dev":"pack-dev"}}}]}`,
		"tooling/dummy.txt": "",
	})
	gitTag(t, packRepo, "v1")
	writeFile(t, packRepo, "tooling.crud", `{"merge":[{"into":"package.json","value":{"scripts":{"dev":"pack-dev","test":"pack-test-v2"}}}]}`)
	commitPack()
	gitTag(t, packRepo, "v2")
	runOK(t, "commands", "pull", "file://"+packRepo, "tools", "--ref", "v1")

	tplRepo, commitTpl := gitRepo(t, map[string]string{
		"project.crud": `{"version": 3, "name": "tpl-t", "layout": {}, "commands": []}`,
		"package.json": "{\n  \"name\": \"tpl-t\",\n  \"scripts\": {\n    \"dev\": \"tpl-dev\"\n  }\n}\n",
	})
	gitTag(t, tplRepo, "v1")
	writeFile(t, tplRepo, "package.json", "{\n  \"name\": \"tpl-t\",\n  \"scripts\": {\n    \"dev\": \"tpl-dev\",\n    \"test\": \"tpl-test-v2\"\n  }\n}\n")
	commitTpl()
	gitTag(t, tplRepo, "v2")
	runOK(t, "template", "pull", "file://"+tplRepo, "tpl-t", "--ref", "v1")

	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-t", "app-t")
	root := filepath.Join(work, "app-t")
	t.Chdir(root)
	runOK(t, "add", "tooling")
	before := readTree(t, root)

	code, stdout, _ := runCLI("update", "--all", "--json")
	if code == 0 {
		t.Fatalf("esperado conflito em scripts.test mesmo com package.json já em merged na v1; stdout=%s", stdout)
	}
	assertSameTree(t, before, readTree(t, root))
	if !strings.Contains(stdout, "scripts.test") {
		t.Errorf("conflito não citou scripts.test:\n%s", stdout)
	}
}

// use aplica o default do argumento name do comando filho antes de registrar
// a chave em Uses, permitindo compartilhamento e remoção limpa.
func TestUseResolvesChildDefaultNameKey(t *testing.T) {
	root := customProject(t, map[string]string{
		"child.crud":   `{"args":[{"name":"name","type":"name","default":"main"}],"files":[{"from":"c.txt","to":"child_{{.name}}.txt"}]}`,
		"child/c.txt":  "child\n",
		"p1.crud":      `{"use":[{"command":"child"}],"files":[{"from":"p.txt","to":"p1.txt"}]}`,
		"p1/p.txt":     "p1\n",
		"p2.crud":      `{"use":[{"command":"child"}],"files":[{"from":"p.txt","to":"p2.txt"}]}`,
		"p2/p.txt":     "p2\n",
	})
	mustAdd(t, root, "p1")
	mustAdd(t, root, "p2")
	mustRemove(t, root, "p1")
	if !exists(root, "child_main.txt") {
		t.Fatalf("child_main.txt deveria continuar enquanto p2 o usa")
	}
	mustRemove(t, root, "p2")
	if exists(root, "child_main.txt") {
		t.Fatalf("child_main.txt ficou órfão após remover p1 e p2")
	}
}

// outline lida com funções e métodos de 1 linha com corpo em TS e Python sem
// engolir o fechamento da classe nem a função seguinte.
func TestOutlineOneLinerBodyInPythonAndNode(t *testing.T) {
	root := customProject(t, map[string]string{
		"show.crud":   `{"files":[{"from":"one.py","to":"one.py"},{"from":"one.ts","to":"one.ts"}],"outline":["one.py","one.ts"]}`,
		"show/one.py": "def one_liner() -> int: return 1\n\ndef normal_fn() -> None:\n    pass\n",
		"show/one.ts": "export class Box {\n  ping(): string { return \"pong\"; }\n}\n\nexport function oneLiner(): number { return 1; }\n\nexport function afterClass(): void {\n}\n",
	})
	t.Chdir(root)
	res := runJSON(t, "add", "show")
	if got := res.Outline["one.py"]; !slices.Contains(got, "def one_liner() -> int") || !slices.Contains(got, "def normal_fn() -> None") {
		t.Errorf("outline Python one-liner = %q", got)
	}
	if got := res.Outline["one.ts"]; !slices.Contains(got, "class Box { ping(): string }") || !slices.Contains(got, "function oneLiner(): number") || !slices.Contains(got, "function afterClass(): void") {
		t.Errorf("outline TS one-liner = %q", got)
	}
}

// No --force de 4 espaços -> tabs, um bloco menos indentado que a linha âncora
// (ex.: elif x > 0: em 4 espaços após return em 8 espaços) também é convertido
// para tabs sem misturar espaços e tabs.
func TestForceMergeReindentsLessIndentedElifOnIndentStyleChange(t *testing.T) {
	templatesDir(t)
	v1 := "def classify(x):\n    if x > 10:\n        return 'big'\n    return 'small'\n"
	proj := "def classify(x):\n    if x > 10:\n        return 'large'\n    elif x > 0:\n        return 'pos'\n    return 'small'\n"
	v2 := "def classify(x):\n\tif x > 100:\n\t\treturn 'huge'\n\treturn 'normal'\n"
	repo, commit := gitRepo(t, map[string]string{
		"project.crud": `{"version": 3, "name": "tpl", "layout": {}, "commands": []}`,
		"app.py":       v1,
	})
	gitTag(t, repo, "v1")
	writeFile(t, repo, "app.py", v2)
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "tpl", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl", "proj")
	root := filepath.Join(work, "proj")
	t.Chdir(root)
	writeFile(t, root, "app.py", proj)

	runUpdate(t, "v2", "--force")
	got := readFile(t, root, "app.py")
	if !strings.Contains(got, "\telif x > 0:\n") || strings.Contains(got, "    elif") {
		t.Errorf("elif não foi convertido para tab:\n%q", got)
	}
}

// Converter texto CRLF no projeto para arquivo binário no template v2 não
// transforma bytes 0x0a do binário em 0x0d 0x0a.
func TestUpdateCRLFTextToBinaryPreservesBytes(t *testing.T) {
	templatesDir(t)
	binaryV2 := string([]byte{0x00, 0x01, 0x0a, 0x02, 0x0a, 0xff})
	repo, commit := gitRepo(t, map[string]string{
		"project.crud": `{"version": 3, "name": "tpl", "layout": {}, "commands": []}`,
		"data.dat":     "hello\nworld\n",
	})
	gitTag(t, repo, "v1")
	writeFile(t, repo, "data.dat", binaryV2)
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "tpl", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl", "proj")
	root := filepath.Join(work, "proj")
	t.Chdir(root)
	writeFile(t, root, "data.dat", "hello\r\nworld\r\n")

	runUpdate(t, "v2")
	if got := readFile(t, root, "data.dat"); got != binaryV2 {
		t.Fatalf("binário corrompido: got %x, want %x", []byte(got), []byte(binaryV2))
	}
}

// Em projeto crudding init, editar uma linha dentro de um bloco inserido pelo
// pacote (ex.: infra/main.tf) e uma chave JSON do pacote em package.json gera
// exatamente 1 conflito por item (sem duplicar bloco no --force, sem conflito
// duplicado e mantendo remove funcional depois).
func TestUpdatePackInitEditedInsertAndJSONKeyNoDuplication(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)

	packA, commitA := gitRepo(t, map[string]string{
		"add-tf-a.crud":         `{"args":[{"name":"name","type":"name"}],"files":[{"from":"root.tf.tmpl","to":"infra/main.tf","shared":true}],"slots":{"resources":{"from":"block.tf.tmpl"}},"merge":[{"into":"package.json","value":{"dependencies":{"pkg-a":"^1.0.0"}}}]}`,
		"add-tf-a/root.tf.tmpl": "terraform {}\n\n{{slot \"resources\"}}\n",
		"add-tf-a/block.tf.tmpl": "module \"{{.name}}_a\" {\n  source = \"./modules/a\"\n  ver    = \"v1\"\n}\n",
	})
	gitTag(t, packA, "v1")
	writeFile(t, packA, "add-tf-a.crud", `{"args":[{"name":"name","type":"name"}],"files":[{"from":"root.tf.tmpl","to":"infra/main.tf","shared":true}],"slots":{"resources":{"from":"block.tf.tmpl"}},"merge":[{"into":"package.json","value":{"dependencies":{"pkg-a":"^2.0.0"}}}]}`)
	writeFile(t, packA, "add-tf-a/block.tf.tmpl", "module \"{{.name}}_a\" {\n  source = \"./modules/a\"\n  ver    = \"v2\"\n}\n")
	commitA()
	gitTag(t, packA, "v2")
	runOK(t, "commands", "pull", "file://"+packA, "pack-a", "--ref", "v1")

	root := t.TempDir()
	t.Chdir(root)
	writeFile(t, root, "infra/main.tf", "terraform {}\n")
	writeFile(t, root, "package.json", "{\n  \"name\": \"init-proj\",\n  \"dependencies\": {}\n}\n")
	runOK(t, "init")
	runOK(t, "add", "add-tf-a", "web")

	// Edita 1 linha dentro do bloco inserido e a versão de pkg-a em package.json.
	writeFile(t, root, "infra/main.tf", strings.Replace(readFile(t, root, "infra/main.tf"), `ver    = "v1"`, `ver    = "v1-edited"`, 1))
	writeFile(t, root, "package.json", strings.Replace(readFile(t, root, "package.json"), `"^1.0.0"`, `"^1.5.0"`, 1))

	dry := runUpdate(t, "--pack", "pack-a", "v2", "--dry-run")
	pkgConflicts := 0
	for _, c := range dry.Conflicts {
		if c.Path == "package.json" {
			pkgConflicts++
			if strings.Contains(c.Project, `"^1.0.0"`) {
				t.Errorf("conflito JSON exibiu valor antigo da v1: %+v", c)
			}
		}
	}
	if pkgConflicts != 1 {
		t.Errorf("esperado exatamente 1 conflito em package.json, got %d (%+v)", pkgConflicts, dry.Conflicts)
	}

	runUpdate(t, "--pack", "pack-a", "v2", "--force")
	mainTF := readFile(t, root, "infra/main.tf")
	if strings.Count(mainTF, `module "web_a"`) != 1 || !strings.Contains(mainTF, `ver    = "v2"`) {
		t.Fatalf("infra/main.tf duplicou ou não atualizou o bloco:\n%s", mainTF)
	}
	runOK(t, "remove", "add-tf-a", "web")
	if pkg := readFile(t, root, "package.json"); strings.Contains(pkg, "pkg-a") {
		t.Errorf("pkg-a ficou órfão após remove:\n%s", pkg)
	}
}

// Em projeto crudding init, update --pack atualiza pack-a mesmo quando outro
// pacote instalado (pack-b) declara requires para o comando de pack-a.
func TestUpdatePackInitWithCrossPackRequires(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)

	packA, commitA := gitRepo(t, map[string]string{
		"add-a.crud":     `{"files":[{"from":"a.tf","to":"infra/a.tf"}]}`,
		"add-a/a.tf":     "# a v1\n",
	})
	gitTag(t, packA, "v1")
	writeFile(t, packA, "add-a/a.tf", "# a v2\n")
	commitA()
	gitTag(t, packA, "v2")
	runOK(t, "commands", "pull", "file://"+packA, "pack-a", "--ref", "v1")

	packB, _ := gitRepo(t, map[string]string{
		"add-b.crud": `{"requires":["add-a"],"files":[{"from":"b.tf","to":"infra/b.tf"}]}`,
		"add-b/b.tf": "# b v1\n",
	})
	gitTag(t, packB, "v1")
	runOK(t, "commands", "pull", "file://"+packB, "pack-b", "--ref", "v1")

	root := t.TempDir()
	t.Chdir(root)
	runOK(t, "init")
	runOK(t, "add", "add-a")
	runOK(t, "add", "add-b")

	runUpdate(t, "--pack", "pack-a", "v2")
	if got := readFile(t, root, "infra/a.tf"); got != "# a v2\n" {
		t.Fatalf("infra/a.tf não foi atualizado com cross-pack requires: %q", got)
	}
	if got := readFile(t, root, "infra/b.tf"); got != "# b v1\n" {
		t.Errorf("infra/b.tf mudou indevidamente: %q", got)
	}
}

// Após "go mod tidy" agrupar diretivas require num bloco require (...), um
// update --force ou rollback --force não deixa linhas de módulos nem ")" órfãos
// fora de bloco no go.mod.
func TestForceMergeAndRollbackKeepGoModValidAfterTidy(t *testing.T) {
	templatesDir(t)
	v1Tree := readTree(t, newProject(t, goLayered, ""))
	maps.DeleteFunc(v1Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, v1Tree)
	gitTag(t, repo, "v1")

	v2Tree := readTree(t, newProject(t, goLayered, "db postgres -- auth --refresh"))
	maps.DeleteFunc(v2Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	replaceWorktree(t, repo, v2Tree)
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "tpl-gomod", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-gomod", "proj-gomod")
	root := filepath.Join(work, "proj-gomod")
	t.Chdir(root)

	runUpdate(t, "v2")
	// Simula o formato gerado por "go mod tidy" (dois blocos require: diretas + indirect).
	writeFile(t, root, "go.mod", "module example.com/proj_gomod\n\ngo 1.27\n\nrequire (\n\tgithub.com/gin-gonic/gin v1.10.0\n\tgithub.com/golang-jwt/jwt/v5 v5.2.1\n\tgithub.com/google/uuid v1.6.0\n\tgithub.com/lib/pq v1.10.9\n\tgolang.org/x/crypto v0.26.0\n)\n\nrequire (\n\tgopkg.in/yaml.v3 v3.0.1 // indirect\n)\n")

	runUpdate(t, "rollback", "--force")
	gomod := readFile(t, root, "go.mod")
	// Confere balanceamento de parênteses e ausência de linhas órfãs fora de bloco.
	inBlock := false
	for _, line := range strings.Split(gomod, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if inBlock {
			if trimmed == ")" {
				inBlock = false
			}
			continue
		}
		if strings.HasSuffix(trimmed, "(") {
			inBlock = true
			continue
		}
		if trimmed == ")" {
			t.Fatalf("go.mod ficou com ')' órfão:\n%s", gomod)
		}
		if !strings.HasPrefix(trimmed, "module ") && !strings.HasPrefix(trimmed, "go ") && !strings.HasPrefix(trimmed, "require ") {
			t.Fatalf("go.mod ficou com linha órfã %q fora de bloco:\n%s", trimmed, gomod)
		}
	}
	if inBlock {
		t.Fatalf("go.mod ficou com bloco aberto:\n%s", gomod)
	}
}

// Rollback recusa (sem --force) quando um comando adicionado depois do update
// depende (requires) de algo que o update trouxe (ex.: auth ou db postgres).
func TestRollbackBlocksWhenPostUpdateCommandRequiresRemovedPiece(t *testing.T) {
	templatesDir(t)
	v1Tree := readTree(t, newProject(t, goLayered, "db postgres"))
	maps.DeleteFunc(v1Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, v1Tree)
	gitTag(t, repo, "v1")

	v2Tree := readTree(t, newProject(t, goLayered, "db postgres -- auth --refresh"))
	maps.DeleteFunc(v2Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	replaceWorktree(t, repo, v2Tree)
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "tpl-rb-dep", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-rb-dep", "proj-rb-dep")
	root := filepath.Join(work, "proj-rb-dep")
	t.Chdir(root)

	runUpdate(t, "v2")
	mustAdd(t, root, "crud order buyer:owner total:decimal")
	before := readTree(t, root)

	runFail(t, `crud order precisa de "auth"`, "update", "rollback")
	assertSameTree(t, before, readTree(t, root))

	// Com --force permite, mas avisa sobre a dependência quebrada.
	rb := runUpdate(t, "rollback", "--force")
	if !slices.ContainsFunc(rb.Warnings, func(w string) bool {
		return strings.Contains(w, "crud order") && strings.Contains(w, `"auth"`)
	}) {
		t.Errorf("esperado warning de dependência no rollback --force, got %v", rb.Warnings)
	}
}

// Quando o update --force troca o banco SQL do projeto (ex.: db mysql -> db
// postgres), avisa que as migrações existentes permanecem no dialeto antigo.
func TestUpdateForceWarnsWhenDBDialectChangesWithExistingMigrations(t *testing.T) {
	templatesDir(t)
	v1Tree := readTree(t, newProject(t, goLayered, ""))
	maps.DeleteFunc(v1Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, v1Tree)
	gitTag(t, repo, "v1")

	v2Tree := readTree(t, newProject(t, goLayered, "db postgres"))
	maps.DeleteFunc(v2Tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	replaceWorktree(t, repo, v2Tree)
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "template", "pull", repo, "tpl-db", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-db", "proj-db")
	root := filepath.Join(work, "proj-db")
	t.Chdir(root)

	mustAdd(t, root, "db mysql -- crud product name:str")
	got := runUpdate(t, "v2", "--force")
	if !slices.ContainsFunc(got.Warnings, func(w string) bool {
		return strings.Contains(w, "mysql") && strings.Contains(w, "postgres") && strings.Contains(w, "migrations/")
	}) {
		t.Errorf("esperado aviso de dialeto das migrações, got %v", got.Warnings)
	}
}
