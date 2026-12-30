package test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// O template mudou uma linha e o projeto, a seguinte: não é conflito.
func TestUpdateNeighbourLines(t *testing.T) {
	repo, commit, root := updateProject(t)
	python := "\nimport m  # noqa\n\n\ndef f():\n    pass\n"
	release(t, repo, commit, "v5", map[string]string{"n.txt": "a\nb\nc\nd\n", "m.py": python})
	runUpdate(t, "v5")
	writeFile(t, root, "n.txt", "a\nB\nc\nD\n")
	writeFile(t, root, "m.py", "\nimport os\nimport m\n\n\ndef f():\n    pass\n")
	release(t, repo, commit, "v6", map[string]string{"n.txt": "A\nb\nC\nd\n", "m.py": "\"\"\"doc\"\"\"\nimport m  # noqa\n\n\ndef f():\n    pass\n"})
	got := runUpdate(t, "v6")
	if len(got.Conflicts) != 0 {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	for rel, want := range map[string]string{
		"n.txt": "A\nB\nC\nD\n",
		"m.py":  "\"\"\"doc\"\"\"\nimport os\nimport m\n\n\ndef f():\n    pass\n",
	} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
	// Mudar a mesma linha continua sendo conflito.
	writeFile(t, root, "n.txt", "A\nB\nmeu\nD\n")
	release(t, repo, commit, "v7", map[string]string{"n.txt": "A\nb\ntemplate\nd\n"})
	failUpdate(t, root, "mudaram nos dois lados", "v7")
}

// Um formatador realinhou o bloco no projeto e o template acrescentou uma linha:
// o --force fica com o do template e com as linhas que só o projeto
// acrescentou, uma vez cada.
func TestUpdateForceKeepsRealignedBlock(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"schema.prisma": "model X {\n  id   String\n  nome String\n  del  DateTime?\n}\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "schema.prisma", "model X {\n  id    String\n  nome  String\n  email String\n  del   DateTime?\n  lista Y[]\n}\n")
	release(t, repo, commit, "v6", map[string]string{"schema.prisma": "model X {\n  id     String\n  nome   String\n  del    DateTime?\n  criado DateTime\n}\n"})
	got := runUpdate(t, "v6", "--force")
	if len(got.Conflicts) != 1 {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
	want := "model X {\n  id     String\n  nome   String\n  email String\n  del    DateTime?\n  lista Y[]\n  criado DateTime\n}\n"
	if got := readFile(t, root, "schema.prisma"); got != want {
		t.Errorf("schema.prisma = %q, esperado %q", got, want)
	}
}

func TestUpdateKeepsMoreLockfiles(t *testing.T) {
	repo, commit, root := updateProject(t)
	locks := []string{"composer.lock", "Cargo.lock", "Gemfile.lock"}
	files := map[string]string{}
	for _, rel := range locks {
		files[rel] = "a\nb\n"
	}
	release(t, repo, commit, "v5", files)
	runUpdate(t, "v5")
	for _, rel := range locks {
		writeFile(t, root, rel, "a\nprojeto\n")
		files[rel] = "a\ntemplate\n"
	}
	release(t, repo, commit, "v6", files)
	got := runUpdate(t, "v6")
	if len(got.Conflicts) != 0 {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
	for _, rel := range locks {
		if got := readFile(t, root, rel); got != "a\nprojeto\n" {
			t.Errorf("%s = %q", rel, got)
		}
	}
}

// O template renomeou um arquivo em que um comando do projeto inseriu código, e o
// comando não roda mais na versão nova: o registro e o layout vão para o nome
// novo, o remove o acha, e a ordem dos comandos fica a mesma.
func TestUpdateRenameCarriesRecords(t *testing.T) {
	repo, commit, root := updateProject(t)
	config := "import os\n\nDEBUG = False\nPORT = 8000\nHOST = '0.0.0.0'\n"
	configTmpl := "import os\n\n{{slot \"env\"}}\nDEBUG = False\nPORT = 8000\nHOST = '0.0.0.0'\n"
	release(t, repo, commit, "v5", map[string]string{
		"project.crud":                        `{"version": 2, "name": "base-api", "layout": {"a": "a", "b": "b", "config": "config.py"}, "ignore": ["*.log"], "commands": [{"command": "ola", "files": ["ola.txt"]}, {"command": "extra", "files": ["novo/base-api.txt"]}]}`,
		"config.py":                           config,
		".crudding/commands/env.crud":         `{"summary": "env", "args": [{"name": "name", "type": "name"}], "files": [{"from": "config.py.tmpl", "to": "{{.Layout.config}}", "existing": true}], "slots": {"env": {"lines": ["{{.name}} = os.environ['{{.name}}']"]}}}`,
		".crudding/commands/env/config.py.tmpl": configTmpl,
		".crudding/commands/hello.crud":       helloRecipe,
	})
	runUpdate(t, "v5")
	runOK(t, "add", "env", "banco")
	runOK(t, "add", "hello")
	lines := func() []string {
		var list []string
		for _, run := range loadProject(t, root).Commands {
			if run.Line != "" {
				list = append(list, run.Line)
			}
		}
		return list
	}
	order := lines()
	if err := os.Remove(filepath.Join(repo, "config.py")); err != nil {
		t.Fatal(err)
	}
	release(t, repo, commit, "v6", map[string]string{"settings.py": config})
	got := runUpdate(t, "v6")
	if len(got.Conflicts) != 0 || !slices.Contains(got.Created, "settings.py") {
		t.Fatalf("update = %+v", got)
	}
	if got := readFile(t, root, "settings.py"); !strings.Contains(got, "banco = os.environ['banco']") {
		t.Fatalf("settings.py = %q", got)
	}
	m := loadProject(t, root)
	if m.Layout["config"] != "settings.py" {
		t.Errorf("layout.config = %q", m.Layout["config"])
	}
	if lock := readFile(t, root, ".crudding/lock.json"); strings.Contains(lock, "config.py") {
		t.Errorf("lock.json ainda fala de config.py:\n%s", lock)
	}
	if got := lines(); !slices.Equal(got, order) {
		t.Errorf("comandos = %q, antes %q", got, order)
	}
	runOK(t, "remove", "env", "banco")
	if got := readFile(t, root, "settings.py"); got != config {
		t.Errorf("settings.py depois do remove = %q", got)
	}
}

// Um arquivo que a versão nova da receita cria para um comando que o projeto
// removeu não volta; o do comando do projeto é criado.
func TestUpdateRemovedCommandStaysRemoved(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{
		"project.crud":                   `{"version": 3, "name": "base-api", "language": "", "layout": {"a": "a", "b": "b"}, "ignore": ["*.log"], "commands": ["ola", "extra", "item item_exemplo"]}`,
		".crudding/lock.json":            `{"extra": ["novo/base-api.txt"], "item item_exemplo": ["src/item_exemplo.py"], "ola": ["ola.txt"]}`,
		".crudding/commands/item.crud":   `{"summary": "item", "args": [{"name": "name", "type": "name"}], "files": [{"from": "a.tmpl", "to": "src/{{.name}}.py"}]}`,
		".crudding/commands/item/a.tmpl": "{{.name}}\n",
		"src/item_exemplo.py":            "item_exemplo\n",
	})
	runUpdate(t, "v5")
	runOK(t, "add", "item", "pedido")
	runOK(t, "remove", "item", "item_exemplo")
	release(t, repo, commit, "v6", map[string]string{
		".crudding/lock.json":            `{"extra": ["novo/base-api.txt"], "item item_exemplo": ["src/item_exemplo.py", "tests/test_item_exemplo.py"], "ola": ["ola.txt"]}`,
		".crudding/commands/item.crud":   `{"summary": "item", "args": [{"name": "name", "type": "name"}], "files": [{"from": "a.tmpl", "to": "src/{{.name}}.py"}, {"from": "t.tmpl", "to": "tests/test_{{.name}}.py"}]}`,
		".crudding/commands/item/t.tmpl": "test {{.name}}\n",
		"tests/test_item_exemplo.py":     "test item_exemplo\n",
	})
	got := runUpdate(t, "v6")
	if slices.Contains(got.Created, "tests/test_item_exemplo.py") || exists(root, "tests/test_item_exemplo.py") || exists(root, "src/item_exemplo.py") {
		t.Errorf("o comando removido voltou: %+v", got)
	}
	if got := readFile(t, root, "tests/test_pedido.py"); got != "test pedido\n" {
		t.Errorf("tests/test_pedido.py = %q", got)
	}
}

// O template mudou uma linha e acrescentou um bloco depois dela, e o projeto
// acrescentou outro no mesmo ponto: ficam os dois, com o aviso.
func TestUpdateWarnsWhenBothAddBlocks(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"main.py": "app = FastAPI()\n\napp.include_router(r)\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "main.py", "app = FastAPI()\n\n\n@app.get(\"/health\")\ndef health():\n    return 0\n\n\napp.include_router(r)\n")
	release(t, repo, commit, "v6", map[string]string{"main.py": "app = FastAPI(version=\"2\")\n\n\n@app.get(\"/health\")\ndef health():\n    return 1\n\n\napp.include_router(r)\n"})
	got := runUpdate(t, "v6")
	if len(got.Conflicts) != 0 || !slices.ContainsFunc(got.Warnings, func(w string) bool {
		return strings.HasPrefix(w, "main.py: o projeto e o template acrescentaram linhas no mesmo ponto")
	}) {
		t.Errorf("update = %+v", got)
	}
}

// Uma migração que o projeto tem pode já ter sido aplicada: voltar a uma versão
// do template sem ela não a apaga, e o rollback, que devolve tudo como era, avisa
// que vai apagá-la.
func TestUpdateKeepsAppliedMigrations(t *testing.T) {
	templatesDir(t)
	tree := readTree(t, newProject(t, goLayered, "db postgres"))
	maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, tree)
	gitTag(t, repo, "v1")
	mustAdd(t, repo, "crud genre name:str")
	commit()
	gitTag(t, repo, "v2")
	runOK(t, "template", "pull", repo, "base-modelo", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "base-modelo", "loja")
	root := filepath.Join(work, "loja")
	t.Chdir(root)

	const migration = "migrations/000001_create_genre.up.sql"
	got := runUpdate(t, "v2")
	if !exists(root, migration) {
		t.Fatalf("a migração não veio: %+v", got)
	}
	got = runUpdate(t, "rollback", "--dry-run")
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, migration+": o rollback apaga") }) {
		t.Errorf("rollback sem aviso da migração: %q", got.Warnings)
	}
	got = runUpdate(t, "v1")
	if !exists(root, migration) || !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, migration+": saiu do template") }) {
		t.Errorf("a migração saiu na volta à v1: %q", got.Warnings)
	}
	if exists(root, "internal/models/genre.go") {
		t.Error("o model da v2 ficou na volta à v1")
	}
}

// O template renomeou um arquivo de um comando à mão (git mv), e o lock dele
// continuou com o caminho antigo: o update passa o registro do projeto para o
// novo, e o remove do comando apaga o arquivo.
func TestUpdateFollowsRenameMissingFromTemplateLock(t *testing.T) {
	templatesDir(t)
	tree := readTree(t, newProject(t, goLayered, "db postgres"))
	maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, tree)
	gitTag(t, repo, "v1")
	const old, renamed = "internal/config/postgres.go", "internal/config/database.go"
	if err := os.Rename(filepath.Join(repo, old), filepath.Join(repo, renamed)); err != nil {
		t.Fatal(err)
	}
	commit()
	gitTag(t, repo, "v2")
	runOK(t, "template", "pull", repo, "base-modelo", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "base-modelo", "loja")
	root := filepath.Join(work, "loja")
	t.Chdir(root)

	runUpdate(t, "v2")
	if lock := readFile(t, root, ".crudding/lock.json"); strings.Contains(lock, old) || !strings.Contains(lock, renamed) {
		t.Errorf("lock:\n%s", lock)
	}
	result := mustRemove(t, root, "db postgres")
	if exists(root, renamed) {
		t.Errorf("%s ficou: %+v", renamed, result)
	}
}

// Com --json, um update parado por conflitos também responde no stdout: o
// resumo, os trechos e o erro.
func TestUpdateConflictsAsJSON(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"n.txt": "a\nb\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "n.txt", "a\nmeu\n")
	release(t, repo, commit, "v6", map[string]string{"n.txt": "a\ntemplate\n"})
	code, stdout, stderr := runCLI("update", "v6", "--json")
	var got struct {
		Conflicts []struct{ Path string }
		Error     string
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("código %d, stdout não é JSON: %v\n%s", code, err, stdout)
	}
	if code == 0 || len(got.Conflicts) != 1 || got.Conflicts[0].Path != "n.txt" || !strings.Contains(got.Error, "--force") || !strings.Contains(stderr, "mudaram nos dois lados") {
		t.Errorf("código %d, %+v, stderr %q", code, got, stderr)
	}
	if strings.Count(stdout, "\n") != 1 {
		t.Errorf("mais de um objeto no stdout:\n%s", stdout)
	}
}

// Uma migração do template que um update renumerou continua sendo a mesma nos
// próximos: voltar a uma versão sem ela a mantém com aviso, ir de novo não cria
// outra, e uma mudança do template nela é avisada como mudança, não como apagada.
func TestUpdateFollowsRenumberedMigration(t *testing.T) {
	templatesDir(t)
	tree := readTree(t, newProject(t, goLayered, "db postgres"))
	maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, tree)
	gitTag(t, repo, "v1")
	mustAdd(t, repo, "crud genre name:str")
	commit()
	gitTag(t, repo, "v2")
	const inTemplate = "migrations/000001_create_genre.up.sql"
	writeFile(t, repo, inTemplate, readFile(t, repo, inTemplate)+"-- v3\n")
	commit()
	gitTag(t, repo, "v3")
	runOK(t, "template", "pull", repo, "base-modelo", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "base-modelo", "loja", "--", "crud", "product", "name:str")
	root := filepath.Join(work, "loja")
	t.Chdir(root)

	genre := func() []string {
		entries, _ := os.ReadDir(filepath.Join(root, "migrations"))
		var names []string
		for _, entry := range entries {
			if strings.Contains(entry.Name(), "_create_genre.") {
				names = append(names, entry.Name())
			}
		}
		return names
	}
	runUpdate(t, "v2")
	if got := genre(); !slices.Equal(got, []string{"000002_create_genre.down.sql", "000002_create_genre.up.sql"}) {
		t.Fatalf("migrações do genre = %v", got)
	}
	const inProject = "migrations/000002_create_genre.up.sql"
	got := runUpdate(t, "v1")
	if !exists(root, inProject) || !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, inProject+": saiu do template") }) {
		t.Errorf("voltar à v1: avisos = %q", got.Warnings)
	}
	runUpdate(t, "v2")
	if got := genre(); len(got) != 2 {
		t.Errorf("a v2 de novo duplicou a migração: %v", got)
	}
	if lock := readFile(t, root, ".crudding/lock.json"); !strings.Contains(lock, inProject) {
		t.Errorf("o lock não tem %s:\n%s", inProject, lock)
	}
	got = runUpdate(t, "v3")
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, inProject+": mudou no template") }) ||
		slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "apagado do projeto") }) {
		t.Errorf("v3: avisos = %q", got.Warnings)
	}
	if strings.Contains(readFile(t, root, inProject), "-- v3") {
		t.Error("a migração do projeto mudou")
	}
}

// O template apaga um arquivo que o projeto mudou (fica, com aviso), e o projeto
// volta a uma versão que o tem: as linhas que o projeto acrescentou ficam, sem
// conflito, e ir de novo à versão sem ele não o apaga.
func TestUpdateKeepsAdditionsAcrossDeleteAndBack(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"NOTAS.md": "# notas\n\nlinha do template\n"})
	runUpdate(t, "v5")
	const mine = "# notas\n\nlinha do template\nlinha do projeto\n"
	writeFile(t, root, "NOTAS.md", mine)
	release(t, repo, commit, "v6", nil, "NOTAS.md")
	if got := runUpdate(t, "v6"); !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, "NOTAS.md: saiu do template") }) {
		t.Fatalf("v6: avisos = %q", got.Warnings)
	}
	got := runUpdate(t, "v5")
	if len(got.Conflicts) != 0 || slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "ficaram as dos dois") }) {
		t.Errorf("v5 de novo: conflitos %+v, avisos %q", got.Conflicts, got.Warnings)
	}
	if got := readFile(t, root, "NOTAS.md"); got != mine {
		t.Errorf("NOTAS.md = %q", got)
	}
	runUpdate(t, "v6")
	if !exists(root, "NOTAS.md") {
		t.Error("a v6 de novo apagou NOTAS.md, que tem uma linha do projeto")
	}
}
