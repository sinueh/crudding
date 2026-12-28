package test

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/remote"
	"github.com/sinueh/crudding/internal/template"
)

type updateResult struct {
	Created, Modified, Removed, Edit, Warnings []string
	Conflicts                                  []template.Conflict
	From, To                                   string
	UpToDate                                   bool `json:"up_to_date"`
}

func runUpdate(t *testing.T, args ...string) updateResult {
	t.Helper()
	var result updateResult
	if err := json.Unmarshal([]byte(runOK(t, append(append([]string{"update"}, args...), "--json")...)), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func gitTag(t *testing.T, repo, name string) {
	t.Helper()
	if out, err := exec.Command("git", "-C", repo, "tag", name).CombinedOutput(); err != nil {
		t.Fatalf("git tag: %v\n%s", err, out)
	}
}

const numbered = "um\ndois\ntres\nquatro\ncinco\nseis\nsete\noito\n"

// updateProject cria um template com as versões v2 e v3 e um projeto, "loja", na
// v2. Devolve o repositório, o commit dele e a raiz do projeto, que vira a pasta
// atual.
func updateProject(t *testing.T) (string, func(), string) {
	t.Helper()
	return updateProjectNamed(t, "loja")
}

// updateProjectNamed é o updateProject com outro nome de projeto.
func updateProjectNamed(t *testing.T, name string) (string, func(), string) {
	t.Helper()
	dir := templatesDir(t)
	repo, commit := gitRepo(t, map[string]string{
		"project.crud":                      `{"version": 2, "name": "base-api", "layout": {"a": "a"}, "commands": [{"command": "ola", "files": ["ola.txt"]}]}`,
		"Dockerfile":                        "FROM python:3.13\n" + numbered,
		"src/base_api/main.py":              "import base_api\n",
		"velho.txt":                         "velho\n",
		"mudado.txt":                        "x\n",
		"ola.txt":                           "oi\n",
		"run.sh":                            "echo\n",
		"troca":                             "arquivo\n",
		".crudding/commands/hello.crud":     helloRecipe,
		".crudding/commands/hello/a.tmpl":   "v2",
		".crudding/commands/ola.crud":       `{"summary": "ola", "files": [{"from": "a.tmpl", "to": "ola.txt"}]}`,
		".crudding/commands/ola/a.tmpl":     "oi\n",
		".crudding/commands/extra.crud":     `{"summary": "extra", "files": [{"from": "a.tmpl", "to": "novo/base-api.txt"}]}`,
		".crudding/commands/extra/a.tmpl":   "base-api\n",
		".crudding/commands/hello/.gitkeep": "",
	})
	gitTag(t, repo, "v2")
	writeFile(t, repo, "project.crud", `{"version": 2, "name": "base-api", "layout": {"a": "a", "b": "b"}, "ignore": ["*.log"], "commands": [{"command": "ola", "files": ["ola.txt"]}, {"command": "extra", "files": ["novo/base-api.txt"]}]}`)
	writeFile(t, repo, "Dockerfile", "FROM python:3.14\n"+numbered)
	writeFile(t, repo, "novo/base-api.txt", "base-api\n")
	writeFile(t, repo, "ola.txt", "oi v3\n")
	writeFile(t, repo, ".crudding/commands/hello/a.tmpl", "v3")
	for _, rel := range []string{"velho.txt", "mudado.txt", "troca"} {
		if err := os.Remove(filepath.Join(repo, rel)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, repo, "troca/dentro.txt", "pasta\n")
	if err := os.Chmod(filepath.Join(repo, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	commit()
	gitTag(t, repo, "v3")
	gitTag(t, repo, "v4.0.0-rc.1")

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runOK(t, "template", "pull", "file://"+repo, "modelo", "--ref", "v2")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "modelo", name)
	root := filepath.Join(work, name)
	t.Chdir(root)
	return repo, commit, root
}

func TestUpdateAndRollback(t *testing.T) {
	_, _, root := updateProject(t)
	if m := loadProject(t, root); m.Template == nil || m.Template.Name != "modelo" || m.Template.Ref != "v2" || len(m.Template.Commit) != 40 {
		t.Fatalf("template = %+v", m.Template)
	}
	if got := runOK(t, "info"); !strings.Contains(got, "template: modelo v2 (") {
		t.Errorf("info = %s", got)
	}
	// O que o projeto muda: um arquivo do template, um comando novo e um removido.
	writeFile(t, root, "Dockerfile", readFile(t, root, "Dockerfile")+"meu\n")
	writeFile(t, root, "mudado.txt", "meu\n")
	mustAdd(t, root, "hello")
	mustRemove(t, root, "ola")
	before := readTree(t, root)

	if got := runUpdate(t, "--dry-run"); !strings.HasPrefix(got.To, "v3 (") || !slices.Contains(got.Removed, "velho.txt") {
		t.Errorf("dry-run = %+v", got)
	}
	assertSameTree(t, before, readTree(t, root))

	got := runUpdate(t)
	if !strings.HasPrefix(got.From, "v2 (") || !strings.HasPrefix(got.To, "v3 (") || len(got.Conflicts) != 0 {
		t.Errorf("update = %+v", got)
	}
	if want := []string{"novo/loja.txt", "troca/dentro.txt"}; !slices.Equal(got.Created, want) {
		t.Errorf("created = %v", got.Created)
	}
	if want := []string{"troca", "velho.txt"}; !slices.Equal(got.Removed, want) {
		t.Errorf("removed = %v", got.Removed)
	}
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "mudado.txt") {
		t.Errorf("warnings = %v", got.Warnings)
	}
	for rel, want := range map[string]string{
		"Dockerfile": "FROM python:3.14\n" + numbered + "meu\n", "mudado.txt": "meu\n", "novo/loja.txt": "loja\n",
		"hello.txt": "v3", ".crudding/commands/hello/a.tmpl": "v3", "troca/dentro.txt": "pasta\n",
	} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
	if exists(root, "ola.txt") {
		t.Error("o arquivo do comando removido voltou")
	}
	if info, err := os.Stat(filepath.Join(root, "run.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("run.sh não ficou executável (%v)", err)
	}
	m := loadProject(t, root)
	if !m.Has("hello") || !m.Has("extra") || m.Has("ola") || m.Layout["b"] != "b" || !slices.Equal(m.Ignore, []string{"*.log"}) || m.Template.Ref != "v3" {
		t.Errorf("project.crud = %+v", m)
	}
	mustRemove(t, root, "hello")
	mustAdd(t, root, "hello")
	if got := readFile(t, root, "hello.txt"); got != "v3" {
		t.Errorf("hello.txt = %q", got)
	}
	mustRemove(t, root, "hello")
	if got := runUpdate(t); !got.UpToDate {
		t.Errorf("segundo update = %+v", got)
	}

	// O que mudou depois do update continua; o resto volta.
	writeFile(t, root, "Dockerfile", readFile(t, root, "Dockerfile")+"depois\n")
	runUpdate(t, "rollback")
	if got := readFile(t, root, "Dockerfile"); got != "FROM python:3.13\n"+numbered+"meu\ndepois\n" {
		t.Errorf("Dockerfile = %q", got)
	}
	if m := loadProject(t, root); m.Has("hello") || m.Has("extra") || m.Template.Ref != "v2" {
		t.Errorf("project.crud = %+v", m)
	}
	runFail(t, "nenhum update para desfazer", "update", "rollback")
}

func TestRollbackIsExact(t *testing.T) {
	repo, commit, root := updateProject(t)
	// Formatado à mão: o rollback devolve o arquivo como era.
	writeFile(t, root, "project.crud", strings.ReplaceAll(readFile(t, root, "project.crud"), "  ", "\t"))
	writeFile(t, root, "Dockerfile", "FROM python:3.12\n"+numbered)
	first := readTree(t, root)

	runUpdate(t, "3", "--force")

	writeFile(t, repo, "Dockerfile", "FROM python:3.15\n"+numbered)
	commit()
	gitTag(t, repo, "v3.1")
	second := readTree(t, root)
	if got := runUpdate(t); !strings.HasPrefix(got.To, "v3.1 (") {
		t.Errorf("update = %+v", got)
	}
	if got := readFile(t, root, "Dockerfile"); got != "FROM python:3.15\n"+numbered {
		t.Errorf("Dockerfile = %q", got)
	}

	// Os dados do rollback não vão para o git nem para um template.
	if got := readFile(t, root, ".crudding/updates/.gitignore"); got != "*\n" {
		t.Errorf(".gitignore = %q", got)
	}
	runOK(t, "add", "template", root, "copia")
	if exists(os.Getenv("CRUDDING_TEMPLATES_DIR"), "copia/.crudding/updates") {
		t.Error("os updates foram para o template")
	}
	if loadProject(t, filepath.Join(os.Getenv("CRUDDING_TEMPLATES_DIR"), "copia")).Template != nil {
		t.Error("o template salvo guardou o template de que ele veio")
	}

	runUpdate(t, "rollback")
	assertSameTree(t, second, readTree(t, root))
	// O que o --force trocou também volta.
	runUpdate(t, "rollback")
	assertSameTree(t, first, readTree(t, root))
	if info, err := os.Stat(filepath.Join(root, "run.sh")); err != nil || info.Mode().Perm()&0o100 != 0 {
		t.Errorf("run.sh continuou executável (%v)", err)
	}
}

// Sem --force, um conflito impede o update inteiro; com ele, só o trecho em
// conflito fica como no template.
func TestUpdateConflicts(t *testing.T) {
	repo, commit, root := updateProject(t)
	// Um título em rst não é confundido com as marcas do git.
	title := "=======\nTítulo\n=======\n"
	writeFile(t, repo, "logo.bin", "\x00v3")
	writeFile(t, repo, "Dockerfile", "FROM python:3.14\n"+title+numbered)
	commit()
	gitTag(t, repo, "v5")
	writeFile(t, root, "Dockerfile", "FROM python:3.13-slim\n"+numbered+"meu\n")
	writeFile(t, root, "logo.bin", "\x00meu")
	before := readTree(t, root)
	want := []template.Conflict{
		{Path: "Dockerfile", Project: "FROM python:3.13-slim\n", Template: "FROM python:3.14\n" + title},
		{Path: "logo.bin", Binary: true},
	}

	for _, text := range []string{"nada foi gravado", "projeto:  FROM python:3.13-slim", "template: FROM python:3.14", "binário", "--force"} {
		runFail(t, text, "update")
	}
	if got := runUpdate(t, "--dry-run"); !slices.Equal(got.Conflicts, want) || !slices.Equal(got.Edit, []string{"Dockerfile", "logo.bin"}) {
		t.Errorf("dry-run = %+v", got)
	}
	runUpdate(t, "--dry-run", "--force")
	assertSameTree(t, before, readTree(t, root))

	if got := runUpdate(t, "--force"); !slices.Equal(got.Conflicts, want) {
		t.Errorf("update = %+v", got)
	}
	if got := readFile(t, root, "Dockerfile"); got != "FROM python:3.14\n"+title+numbered+"meu\n" {
		t.Errorf("Dockerfile = %q", got)
	}
	if got := readFile(t, root, "logo.bin"); got != "\x00v3" {
		t.Errorf("logo.bin = %q", got)
	}
	if got := loadProject(t, root).Template.Ref; got != "v5" {
		t.Errorf("ref = %s", got)
	}

	// O rollback segue a mesma regra.
	writeFile(t, root, "Dockerfile", "FROM python:3.15\n"+title+numbered+"meu\n")
	updated := readTree(t, root)
	runFail(t, "antes:    FROM python:3.13-slim", "update", "rollback")
	assertSameTree(t, updated, readTree(t, root))
	runUpdate(t, "rollback", "--force")
	assertSameTree(t, before, readTree(t, root))
	runFail(t, "uso:", "update", "list", "--force")
}

func TestUpdateChoosesVersion(t *testing.T) {
	repo, commit, root := updateProject(t)
	if got := runOK(t, "update", "list"); !strings.Contains(got, "v3 ") || !strings.Contains(got, "mais nova") || strings.Index(got, "v4.0.0-rc.1") > strings.Index(got, "v2 ") {
		t.Errorf("list = %s", got)
	}
	original := readTree(t, root)
	runUpdate(t, "v3")
	if got := runUpdate(t, "v2"); !strings.HasPrefix(got.To, "v2 (") {
		t.Errorf("downgrade = %+v", got)
	}
	after := readTree(t, root)
	for rel, content := range original {
		if after[rel] != content {
			t.Errorf("%s = %q, esperado %q", rel, after[rel], content)
		}
	}

	// À frente da última tag, latest não volta; seguindo a branch, vai ao topo.
	writeFile(t, repo, "topo.txt", "1")
	commit()
	runUpdate(t, "main")
	writeFile(t, repo, "topo.txt", "2")
	commit()
	runUpdate(t, "latest")
	if got := readFile(t, root, "topo.txt"); got != "2" {
		t.Errorf("topo.txt = %q", got)
	}
	runUpdate(t, loadProject(t, root).Template.Commit[:10])
	runFail(t, "não existe", "update", "v9")
	runFail(t, "não existe", "update", "v3~1")
	runFail(t, "inesperados", "update", "--nope")
	runFail(t, "inesperados", "update", "v2", "v3")
}

// Um projeto de antes do update, sem o registro do template.
func TestUpdateWithoutRecord(t *testing.T) {
	_, _, root := updateProject(t)
	m := loadProject(t, root)
	m.Template = nil
	if err := manifest.Write(root, m); err != nil {
		t.Fatal(err)
	}
	before := readTree(t, root)
	runFail(t, "--template", "update")
	runFail(t, "--from", "update", "--template", "modelo")
	runFail(t, "não foi baixado", "update", "--template", "nada", "--from", "v2")
	runOK(t, "update", "list", "--template", "modelo")
	runUpdate(t, "--template", "modelo", "--from", "v2")
	if got := readFile(t, root, "Dockerfile"); !strings.HasPrefix(got, "FROM python:3.14") {
		t.Errorf("Dockerfile = %q", got)
	}
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
}

func TestUpdateFailureChangesNothing(t *testing.T) {
	_, _, root := updateProject(t)
	// Um arquivo do projeto no lugar de uma pasta do template.
	writeFile(t, root, "novo", "meu")
	before := readTree(t, root)
	runFail(t, "novo", "update")
	assertSameTree(t, before, readTree(t, root))
	if err := os.Remove(filepath.Join(root, "novo")); err != nil {
		t.Fatal(err)
	}

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "novo")); err != nil {
		t.Skipf("symlink indisponível: %v", err)
	}
	runFail(t, "novo", "update")
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("gravou fora do projeto: %v", entries)
	}
	if exists(root, ".crudding/updates") {
		t.Error("sobrou .crudding/updates")
	}
}

func TestUpdateRefusesUnsafeProjects(t *testing.T) {
	_, _, root := updateProject(t)
	good := loadProject(t, root)
	for want, change := range map[string]func(*manifest.Template){
		"ext::":      func(m *manifest.Template) { m.URL = "ext::sh -c touch" },
		"inválid":    func(m *manifest.Template) { m.URL = "--upload-pack=touch" },
		"subpasta":   func(m *manifest.Template) { m.Path = "../x" },
		"name":       func(m *manifest.Template) { m.Name = "../../x" },
		"não existe": func(m *manifest.Template) { m.Commit = "--output=x" },
	} {
		m, changed := good, *good.Template
		change(&changed)
		m.Template = &changed
		if err := manifest.Write(root, m); err != nil {
			t.Fatal(err)
		}
		runFail(t, want, "update", "v3")
	}
	if err := manifest.Write(root, good); err != nil {
		t.Fatal(err)
	}

	runUpdate(t)
	saved := readFile(t, root, ".crudding/updates/0001.json")
	writeFile(t, root, ".crudding/updates/0001.json", strings.Replace(saved, `"velho.txt"`, `"../velho.txt"`, 1))
	runFail(t, "caminho inválido", "update", "rollback")
	writeFile(t, root, ".crudding/updates/0001.json", saved)

	m := loadProject(t, root)
	m.Template.Commit = good.Template.Commit
	if err := manifest.Write(root, m); err != nil {
		t.Fatal(err)
	}
	runFail(t, "o git trocou os arquivos?", "update", "rollback")
}

func TestRecipesCannotWriteUpdates(t *testing.T) {
	root := customProject(t, map[string]string{
		"mau.crud": `{"summary": "x", "files": [{"from": "a", "to": ".crudding/updates/0001.json"}]}`, "mau/a": "x",
	})
	failAdd(t, root, "mau", "não pode ser alterado")
}

func TestRemotePublic(t *testing.T) {
	for url, want := range map[string]string{
		"https://user:senha@host/a.git":  "https://host/a.git",
		"https://token@host/a.git":       "https://host/a.git",
		"https://user:se@nha@host/a.git": "https://host/a.git",
		"https://host/a@b.git":           "https://host/a@b.git",
		"ssh://git:senha@host/a.git":     "ssh://git@host/a.git",
		"ssh://git@host/a.git":           "ssh://git@host/a.git",
		"git@host:grupo/a.git":           "git@host:grupo/a.git",
		"/home/x/a":                      "/home/x/a",
	} {
		if got := (remote.Remote{URL: url}).Public(); got != want {
			t.Errorf("Public(%s) = %s, esperado %s", url, got, want)
		}
	}
}

func TestRepoTagsOrder(t *testing.T) {
	repo, _ := gitRepo(t, map[string]string{"a": "a"})
	for _, tag := range []string{"v1", "v1.10.0", "v1.9.0", "2.0", "v3.0.0-rc.2", "v3.0.0-rc.10", "v3.0.0-beta", "outra"} {
		gitTag(t, repo, tag)
	}
	r, err := remote.Open(remote.Remote{URL: "file://" + repo})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	tags, err := r.Tags()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tag := range tags {
		names = append(names, tag.Name)
	}
	if got := strings.Join(names, " "); got != "v3.0.0-rc.10 v3.0.0-rc.2 v3.0.0-beta 2.0 v1.10.0 v1.9.0 v1 outra" {
		t.Errorf("tags = %s", got)
	}
	if latest, err := r.Latest(""); err != nil || latest.Name != "2.0" {
		t.Errorf("Latest = %+v, %v", latest, err)
	}
}

// Num projeto com peças embutidas, o código gerado sobrevive à troca de versão.
func TestUpdateGeneratedProject(t *testing.T) {
	templatesDir(t)
	source := newProject(t, command.Config{Language: "python", Framework: "fastapi", Architecture: "flat"}, "")
	files := readTree(t, source)
	for rel := range files {
		if strings.HasSuffix(rel, "/") {
			delete(files, rel)
		}
	}
	repo, commit := gitRepo(t, files)
	gitTag(t, repo, "v1")
	runOK(t, "template", "pull", repo, "api")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "api", "loja", "--", "crud", "product", "name:str")
	root := filepath.Join(work, "loja")
	t.Chdir(root)
	before := readTree(t, root)

	runIn := func(line string) {
		t.Helper()
		mustAdd(t, repo, line)
		commit()
	}
	runIn("crud category name:str")
	gitTag(t, repo, "v2")
	got := runUpdate(t)
	m := loadProject(t, root)
	if !m.Has("crud product") || !m.Has("crud category") {
		t.Errorf("comandos = %+v; %+v", m.Commands, got)
	}
	// Os dois lados puseram rotas no mesmo marker: ficam as dos dois.
	main := readFile(t, root, "src/main.py")
	if len(got.Conflicts) != 0 || !strings.Contains(main, "product_router") || !strings.Contains(main, "category_router") {
		t.Errorf("update = %+v\n%s", got, main)
	}
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
}

// O lock acompanha o nome do projeto e o update: o que cada lado criou continua
// podendo sair, mesmo que a receita do template tenha mudado.
func TestLockFollowsTemplateAndUpdate(t *testing.T) {
	templatesDir(t)
	source := newProject(t, goLayered, "db postgres -- crud product name:str")
	files := readTree(t, source)
	maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	files[".crudding/commands/page.crud"] = `{"args": [{"name": "name", "type": "name"}], "files": [{"from": "f", "to": "pages/{{.name}}"}]}`
	files[".crudding/commands/page/f"] = "x"
	repo, commit := gitRepo(t, files)
	gitTag(t, repo, "v1")
	runOK(t, "template", "pull", repo, "api")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "api", "loja")
	root := filepath.Join(work, "loja")
	t.Chdir(root)
	runOK(t, "add", "page", "home", "--", "crud", "cart", "total:decimal")
	mustRemove(t, root, "test product")
	before := readTree(t, root)

	writeFile(t, repo, ".crudding/commands/page.crud", strings.Replace(files[".crudding/commands/page.crud"], "pages/", "screens/", 1))
	mustAdd(t, repo, "page about -- model extra total:decimal")
	commit()
	gitTag(t, repo, "v2")
	runUpdate(t)
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
	runUpdate(t)

	m := loadProject(t, root)
	if m.Has("test product") || !m.Has("page about") || !m.Has("model extra") || !m.Has("test cart") {
		t.Errorf("commands = %+v", m.Commands)
	}
	for _, key := range []string{"page home", "page about", "crud cart", "crud product", "db postgres"} {
		for _, warning := range mustRemove(t, root, key).Warnings {
			if !strings.Contains(warning, "não apagado") {
				t.Errorf("%s: %s", key, warning)
			}
		}
	}
	for _, rel := range []string{"pages/home", "screens/about", "docker-compose.yml", "internal/config/postgres.go"} {
		if exists(root, rel) {
			t.Errorf("%s ficou", rel)
		}
	}
}

// O código que o projeto gerou com as receitas do template acompanha a versão
// nova delas, com o que o projeto mudou nele; as migrações dele não mudam.
func TestUpdateRegeneratesProjectCommands(t *testing.T) {
	templatesDir(t)
	source := newProject(t, goLayered, "db postgres -- crud product name:str")
	files := readTree(t, source)
	maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	const recipe = ".crudding/commands/health"
	files[recipe+".crud"] = `{"args": [{"name": "name", "type": "name"}],
  "files": [{"from": "h.tmpl", "to": "internal/handlers/{{.name}}_health.go"}],
  "inserts": [{"into": "{{.Layout.routes}}", "marker": "// crudding:routes", "lines": ["api.GET(\"/{{.name}}/health\", handlers.{{.name.Pascal}}Health)"]}]}`
	health := "package handlers\n\nimport \"github.com/gin-gonic/gin\"\n\n// {{.name}}\nfunc {{.name.Pascal}}Health(c *gin.Context) {\n\tc.JSON(200, gin.H{\"ok\": true})\n}\n"
	files[recipe+"/h.tmpl"] = health
	repo, commit := gitRepo(t, files)
	gitTag(t, repo, "v1")
	runOK(t, "template", "pull", repo, "api")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "api", "loja", "--", "crud", "order", "total:decimal", "--", "health", "order")
	root := filepath.Join(work, "loja")
	t.Chdir(root)
	const handler = "internal/handlers/order_health.go"
	writeFile(t, root, handler, strings.Replace(readFile(t, root, handler), "// order\n", "// order\n// minha regra\n", 1))
	migration := readFile(t, root, "migrations/000002_create_order.up.sql")
	before := readTree(t, root)

	// v2: a receita muda, e o template ganha uma migração.
	writeFile(t, repo, recipe+"/h.tmpl", strings.Replace(health, `gin.H{"ok": true}`, `gin.H{"status": "ok"}`, 1))
	mustAdd(t, repo, "migration audit at:datetime")
	commit()
	gitTag(t, repo, "v2")
	got := runUpdate(t)
	if len(got.Conflicts) != 0 || !slices.Contains(got.Modified, handler) {
		t.Fatalf("update = %+v", got)
	}
	if got := readFile(t, root, handler); !strings.Contains(got, "// minha regra\n") || !strings.Contains(got, `"status": "ok"`) {
		t.Errorf("%s =\n%s", handler, got)
	}
	if got := readFile(t, root, "internal/routes/routes.go"); strings.Count(got, "/order/health") != 1 {
		t.Errorf("routes.go =\n%s", got)
	}
	if got := readFile(t, root, "migrations/000002_create_order.up.sql"); got != migration || !exists(root, "migrations/000003_create_audit.up.sql") {
		t.Errorf("migrações: %v", got)
	}
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
	runUpdate(t)
	updated := readFile(t, root, handler)

	// v3: a receita sai do template; o código dela fica como está.
	if err := os.RemoveAll(filepath.Join(repo, recipe)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, recipe+".crud")); err != nil {
		t.Fatal(err)
	}
	commit()
	gitTag(t, repo, "v3")
	got = runUpdate(t)
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, "health order: não roda na versão nova") }) {
		t.Errorf("warnings = %v", got.Warnings)
	}
	if readFile(t, root, handler) != updated {
		t.Errorf("%s mudou", handler)
	}
	mustRemove(t, root, "health order")
}

// JSON é juntado chave por chave: dependências acrescentadas dos dois lados
// ficam todas, sem conflito por causa da vírgula. Um JSON com comentários vai
// pelo merge de texto, e o --force nunca perde uma linha que o projeto acrescentou.
func TestUpdateMergesJSON(t *testing.T) {
	repo, commit, root := updateProject(t)
	pkg := "{\n  \"dependencies\": {\n    \"express\": \"^5.3.0\",\n    \"zod\": \"^4.1.0\"\n  },\n  \"scripts\": {\"test\": \"x\"}\n}\n"
	tsconfig := "{\n  // comentário\n  \"a\": 1,\n  \"x\": 0,\n  \"b\": 1\n}\n"
	list := "deps = [\n  \"a\"\n]\n"
	for rel, content := range map[string]string{"package.json": pkg, "tsconfig.json": tsconfig, "deps.py": list} {
		writeFile(t, repo, rel, content)
	}
	commit()
	gitTag(t, repo, "v5")
	runUpdate(t, "v5")

	writeFile(t, root, "package.json", "{\n  \"dependencies\": {\n    \"express\": \"^5.3.0\",\n    \"zod\": \"^4.1.0\",\n    \"lodash\": \"^4.17.21\"\n  },\n  \"scripts\": {\"test\": \"y\"},\n  \"author\": \"eu\"\n}\n")
	writeFile(t, root, "tsconfig.json", strings.Replace(tsconfig, `"b": 1`, `"b": 3`, 1))
	writeFile(t, root, "deps.py", "deps = [\n  \"a\",\n  \"meu\"\n]\n")
	writeFile(t, repo, "package.json", "{\n  \"dependencies\": {\n    \"express\": \"^5.4.0\",\n    \"zod\": \"^4.1.0\",\n    \"helmet\": \"^8.0.0\"\n  },\n  \"scripts\": {\"test\": \"z\"}\n}\n")
	writeFile(t, repo, "tsconfig.json", strings.Replace(tsconfig, `"a": 1`, `"a": 2`, 1))
	writeFile(t, repo, "deps.py", "deps = [\n  \"a\",\n  \"tpl\"\n]\n")
	commit()
	gitTag(t, repo, "v6")

	want := []template.Conflict{
		{Path: "deps.py", Project: "  \"a\",\n  \"meu\"\n", Template: "  \"a\",\n  \"tpl\"\n"},
		{Path: "package.json", Project: "scripts.test: \"y\"\n", Template: "scripts.test: \"z\"\n"},
	}
	if got := runUpdate(t, "--dry-run"); !slices.Equal(got.Conflicts, want) {
		t.Errorf("conflicts = %+v", got.Conflicts)
	}
	runUpdate(t, "--force")
	for rel, want := range map[string]string{
		"package.json":  "{\n  \"dependencies\": {\n    \"express\": \"^5.4.0\",\n    \"zod\": \"^4.1.0\",\n    \"helmet\": \"^8.0.0\",\n    \"lodash\": \"^4.17.21\"\n  },\n  \"scripts\": {\"test\": \"z\"},\n  \"author\": \"eu\"\n}\n",
		"tsconfig.json": "{\n  // comentário\n  \"a\": 2,\n  \"x\": 0,\n  \"b\": 3\n}\n",
		"deps.py":       "deps = [\n  \"a\",\n  \"meu\",\n  \"tpl\"\n]\n",
	} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
}

// Uma linha que um lado pôs entre linhas que o outro trocou uma por uma vai para
// o mesmo lugar, sem conflito: o go get põe o pacote em ordem, entre dois que o
// template subiu de versão.
func TestUpdateInterleavesInsertedLines(t *testing.T) {
	repo, commit, root := updateProject(t)
	gomod := "require (\n\tgithub.com/gin-gonic/gin v1.10.0\n\tgithub.com/lib/pq v1.10.9\n)\n"
	pins := "a==1\nc==1\n"
	writeFile(t, repo, "go.mod", gomod)
	writeFile(t, repo, "pins.txt", pins)
	commit()
	gitTag(t, repo, "v5")
	runUpdate(t, "v5")

	writeFile(t, root, "go.mod", strings.Replace(gomod, "v1.10.0\n", "v1.10.0\n\tgithub.com/google/uuid v1.6.0\n", 1))
	writeFile(t, root, "pins.txt", "a==2\nc==2\n")
	writeFile(t, repo, "go.mod", strings.NewReplacer("v1.10.0", "v1.11.0", "v1.10.9", "v1.11.0").Replace(gomod))
	writeFile(t, repo, "pins.txt", "a==1\nb==1\nc==1\n")
	commit()
	gitTag(t, repo, "v6")
	if got := runUpdate(t); len(got.Conflicts) != 0 {
		t.Fatalf("conflicts = %+v", got.Conflicts)
	}
	for rel, want := range map[string]string{
		"go.mod":   "require (\n\tgithub.com/gin-gonic/gin v1.11.0\n\tgithub.com/google/uuid v1.6.0\n\tgithub.com/lib/pq v1.11.0\n)\n",
		"pins.txt": "a==2\nb==1\nc==2\n",
	} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
}

// Um arquivo que o template renomeou leva junto o que o projeto mudou nele. Um
// que saiu sem ser renomeado fica, e o aviso diz o que o projeto acrescentou.
func TestUpdateFollowsRenames(t *testing.T) {
	repo, commit, root := updateProject(t)
	script := "#!/bin/sh\ndocker compose up -d --wait\ngo run ./cmd/api\n"
	writeFile(t, repo, "scripts/dev.sh", script)
	if err := os.Chmod(filepath.Join(repo, "scripts/dev.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, "requirements.txt", "fastapi>=0.115\nuvicorn>=0.30\n")
	commit()
	gitTag(t, repo, "v5")
	runUpdate(t, "v5")

	writeFile(t, root, "scripts/dev.sh", script+"export APP_ENV=dev\n")
	writeFile(t, root, "requirements.txt", "fastapi>=0.115\nuvicorn>=0.30\nredis>=5\n")
	before := readTree(t, root)
	for _, rel := range []string{"scripts/dev.sh", "requirements.txt"} {
		if err := os.Remove(filepath.Join(repo, rel)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, repo, "scripts/run-dev.sh", strings.Replace(script, "--wait", "--wait --quiet-pull", 1))
	if err := os.Chmod(filepath.Join(repo, "scripts/run-dev.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, "pyproject.toml", "[project]\ndependencies = [\"fastapi>=0.115\", \"uvicorn>=0.30\"]\n")
	commit()
	gitTag(t, repo, "v6")

	got := runUpdate(t)
	if !slices.Contains(got.Removed, "scripts/dev.sh") || !slices.Contains(got.Created, "scripts/run-dev.sh") || len(got.Conflicts) != 0 {
		t.Errorf("update = %+v", got)
	}
	if got := readFile(t, root, "scripts/run-dev.sh"); got != strings.Replace(script, "--wait", "--wait --quiet-pull", 1)+"export APP_ENV=dev\n" {
		t.Errorf("run-dev.sh = %q", got)
	}
	if info, err := os.Stat(filepath.Join(root, "scripts/run-dev.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("run-dev.sh não ficou executável (%v)", err)
	}
	if !slices.ContainsFunc(got.Warnings, func(w string) bool {
		return strings.HasPrefix(w, "requirements.txt: saiu do template") && strings.Contains(w, "acrescentou nele: redis>=5;")
	}) || readFile(t, root, "requirements.txt") != "fastapi>=0.115\nuvicorn>=0.30\nredis>=5\n" {
		t.Errorf("warnings = %v", got.Warnings)
	}
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
}

// Se o projeto e a versão nova do template acrescentaram o mesmo comando com
// argumentos diferentes, o update para com conflito no project.crud, mesmo sem
// migração SQL; com --force, vale o do template, e o rollback desfaz.
func TestUpdateConflictingAddedCommand(t *testing.T) {
	templatesDir(t)
	source := newProject(t, command.Config{Language: "node", Framework: "raw", Architecture: "flat"}, "")
	files := readTree(t, source)
	maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, files)
	gitTag(t, repo, "v1")
	runOK(t, "template", "pull", repo, "tpl-mem")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-mem", "poc-mem", "--", "crud", "product", "title:str", "price:decimal")
	root := filepath.Join(work, "poc-mem")
	t.Chdir(root)
	before := readTree(t, root)

	mustAdd(t, repo, "crud product name:str")
	commit()
	gitTag(t, repo, "v2")

	runFail(t, "há trechos que mudaram nos dois lados", "update", "v2")
	assertSameTree(t, before, readTree(t, root))

	dry := runUpdate(t, "v2", "--dry-run")
	if !slices.ContainsFunc(dry.Conflicts, func(c template.Conflict) bool {
		return c.Path == manifest.FileName && strings.Contains(c.Project, "title:str") && strings.Contains(c.Template, "name:str")
	}) {
		t.Fatalf("faltou o conflito do project.crud: %+v", dry.Conflicts)
	}

	runUpdate(t, "v2", "--force")
	if got := readFile(t, root, "src/product-model.ts"); !strings.Contains(got, "name: string") || strings.Contains(got, "price") {
		t.Errorf("product-model.ts = %s", got)
	}
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
}

// Quando o projeto removeu o exemplo de um comando criado com commands create e
// o template depois aposenta a receita (e troca o próprio name no project.crud),
// as cópias do projeto continuam sem conflito falso nem perda do nome do módulo.
func TestUpdateRetiredExampleRecipeAndChangedName(t *testing.T) {
	templatesDir(t)
	source := newProject(t, goLayered, "")
	writeFile(t, source, "internal/webhooks/sample_webhook.go", "package webhooks\n\nfunc RegisterSampleWebhook() {}\n")
	routes := readFile(t, source, "internal/routes/routes.go")
	routes = strings.Replace(routes, "// crudding:imports", "\"example.com/demo/internal/webhooks\"\n\t// crudding:imports", 1)
	routes = strings.Replace(routes, "// crudding:routes", "webhooks.RegisterSampleWebhook()\n\t// crudding:routes", 1)
	writeFile(t, source, "internal/routes/routes.go", routes)
	t.Chdir(source)
	runOK(t, "commands", "create", "webhook", "sample_webhook", "internal/webhooks/sample_webhook.go", "--register", "internal/routes/routes.go")

	files := readTree(t, source)
	maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, files)
	gitTag(t, repo, "v1")
	runOK(t, "template", "pull", repo, "tpl-fleet")

	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-fleet", "cargo-api", "--", "webhook", "shipment_delivered")
	root := filepath.Join(work, "cargo-api")
	t.Chdir(root)
	mustRemove(t, root, "webhook sample_webhook")

	// v2: o template remove o exemplo, apaga a receita e muda o name no project.crud.
	t.Chdir(repo)
	mustRemove(t, repo, "webhook sample_webhook")
	if err := os.RemoveAll(filepath.Join(repo, ".crudding/commands/webhook")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, ".crudding/commands/webhook.crud")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, manifest.FileName, strings.Replace(readFile(t, repo, manifest.FileName), `"demo"`, `"novo-demo"`, 1))
	commit()
	gitTag(t, repo, "v2")

	t.Chdir(root)
	got := runUpdate(t, "v2")
	if len(got.Conflicts) != 0 {
		t.Fatalf("conflicts = %+v", got.Conflicts)
	}
	if gomod := readFile(t, root, "go.mod"); !strings.Contains(gomod, "example.com/cargo_api") {
		t.Errorf("go.mod perdeu o nome do projeto:\n%s", gomod)
	}
	updatedRoutes := readFile(t, root, "internal/routes/routes.go")
	if !strings.Contains(updatedRoutes, "webhooks.RegisterShipmentDelivered()") || !strings.Contains(updatedRoutes, `"example.com/cargo_api/internal/webhooks"`) {
		t.Errorf("routes.go perdeu o webhook do projeto:\n%s", updatedRoutes)
	}
	mustRemove(t, root, "webhook shipment_delivered")
	if afterRemove := readFile(t, root, "internal/routes/routes.go"); strings.Contains(afterRemove, "internal/webhooks") {
		t.Errorf("import órfão continuou em routes.go:\n%s", afterRemove)
	}
}

// Com --force, declarações novas com a mesma palavra-chave (const, var, def) não
// são confundidas com a linha modificada nem jogadas depois do return, e vírgulas
// entram antes de comentários inline mesmo com linha em branco entre itens.
func TestUpdateForceDeclarationsAndInlineComments(t *testing.T) {
	repo, commit, root := updateProject(t)
	baseCode := "export const CONFIG = {\n  timeout: 1000, // default\n  retries: 3\n};\n\nexport function bootInfo() {\n  const mode = \"v1\";\n  return mode;\n}\n"
	writeFile(t, repo, "constants.ts", baseCode)
	commit()
	gitTag(t, repo, "v5")
	runUpdate(t, "v5")

	oursCode := "export const CONFIG = {\n  timeout: 1000, // default\n  retries: 5, // custom\n\n  region: \"us-east-1\"\n};\n\nexport function bootInfo() {\n  const customTag = \"billing\";\n  const mode = \"poc\";\n  return `${mode}:${customTag}`;\n}\n"
	theirsCode := "export const CONFIG = {\n  timeout: 5000, // bumped\n  retries: 10 // max\n};\n\nexport function bootInfo() {\n  const mode = \"v2\";\n  return mode;\n}\n"
	writeFile(t, root, "constants.ts", oursCode)
	writeFile(t, repo, "constants.ts", theirsCode)
	commit()
	gitTag(t, repo, "v6")

	runUpdate(t, "v6", "--force")
	want := "export const CONFIG = {\n  timeout: 5000, // bumped\n  retries: 10, // max\n\n  region: \"us-east-1\"\n};\n\nexport function bootInfo() {\n  const customTag = \"billing\";\n  const mode = \"v2\";\n  return mode;\n}\n"
	if got := readFile(t, root, "constants.ts"); got != want {
		t.Errorf("constants.ts =\n%s\nesperado:\n%s", got, want)
	}
}

// Num downgrade (v3 -> v1), um comando que o projeto já tinha removido quando
// esteve na v1 não ressuscita, mesmo que a v3 também o tenha removido.
func TestUpdateDowngradeKeepsRemovedCommandsGone(t *testing.T) {
	templatesDir(t)
	source := newProject(t, goLayered, "crud warehouse name:str")
	files := readTree(t, source)
	maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, files)
	gitTag(t, repo, "v1")
	runOK(t, "template", "pull", repo, "tpl-down")

	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-down", "poc-down", "--", "crud", "truck", "plate:str")
	root := filepath.Join(work, "poc-down")
	t.Chdir(root)
	mustRemove(t, root, "crud warehouse")

	// v2: o template também remove warehouse.
	t.Chdir(repo)
	mustRemove(t, repo, "crud warehouse")
	commit()
	gitTag(t, repo, "v2")

	t.Chdir(root)
	runUpdate(t, "v2")
	runUpdate(t, "v1")
	if m := loadProject(t, root); m.Has("crud warehouse") || exists(root, "internal/models/warehouse.go") {
		t.Errorf("warehouse ressuscitou no downgrade: has=%v file=%v", m.Has("crud warehouse"), exists(root, "internal/models/warehouse.go"))
	}
}

// Quando o template muda o nível de indentação de um bloco (ex.: tira ou põe um
// if em Python), o update sem --force para como conflito em vez de intercalar
// linhas com o recuo antigo, e com --force ajusta o recuo das linhas extras.
func TestUpdateBlockIndentChangeConflictsAndForceReindents(t *testing.T) {
	repo, commit, root := updateProject(t)
	writeFile(t, repo, "processor.py", "def process(items):\n    if True:\n        items.append(\"step1_v1\")\n        items.append(\"step2_v1\")\n    return items\n")
	writeFile(t, repo, "bootstrap_hooks.py", "def setup_hooks(registry):\n    registry.append(\"auth\")\n    registry.append(\"metrics\")\n    return registry\n")
	commit()
	gitTag(t, repo, "v5")
	runUpdate(t, "v5")

	writeFile(t, root, "processor.py", "def process(items):\n    if True:\n        items.append(\"step1_v1\")\n        items.append(\"poc_audit\")\n        items.append(\"step2_v1\")\n    return items\n")
	writeFile(t, root, "bootstrap_hooks.py", "def setup_hooks(registry):\n    registry.append(\"auth\")\n    registry.append(\"clinic_audit\")\n    registry.append(\"metrics\")\n    return registry\n")

	writeFile(t, repo, "processor.py", "def process(items):\n    # v2 flat pipeline\n    items.append(\"step1_v2\")\n    items.append(\"step2_v2\")\n    return items\n")
	writeFile(t, repo, "bootstrap_hooks.py", "def setup_hooks(registry):\n    if registry is not None:\n        registry.append(\"auth\")\n        registry.append(\"metrics\")\n    return registry\n")
	commit()
	gitTag(t, repo, "v6")

	dry := runUpdate(t, "v6", "--dry-run")
	for _, rel := range []string{"bootstrap_hooks.py", "processor.py"} {
		if !slices.ContainsFunc(dry.Conflicts, func(c template.Conflict) bool { return c.Path == rel }) {
			t.Errorf("faltou conflito em %s: %+v", rel, dry.Conflicts)
		}
	}
	runFail(t, "nada foi gravado", "update", "v6")

	runUpdate(t, "v6", "--force")
	wantProcessor := "def process(items):\n    items.append(\"poc_audit\")\n    # v2 flat pipeline\n    items.append(\"step1_v2\")\n    items.append(\"step2_v2\")\n    return items\n"
	if got := readFile(t, root, "processor.py"); got != wantProcessor {
		t.Errorf("processor.py =\n%s\nesperado:\n%s", got, wantProcessor)
	}
	wantBootstrap := "def setup_hooks(registry):\n    if registry is not None:\n        registry.append(\"auth\")\n        registry.append(\"clinic_audit\")\n        registry.append(\"metrics\")\n    return registry\n"
	if got := readFile(t, root, "bootstrap_hooks.py"); got != wantBootstrap {
		t.Errorf("bootstrap_hooks.py =\n%s\nesperado:\n%s", got, wantBootstrap)
	}
}

// Com --force, decorators e chamadas de rota com o mesmo prefixo (@app.get,
// api.GET) mas primeiro argumento diferente não se confundem.
func TestUpdateForceDecoratorsAndRouteCalls(t *testing.T) {
	repo, commit, root := updateProject(t)
	writeFile(t, repo, "endpoints.py", "@app.get(\"/health\")\nasync def health_check():\n    return {\"status\": \"v1\"}\n")
	commit()
	gitTag(t, repo, "v5")
	runUpdate(t, "v5")

	writeFile(t, root, "endpoints.py", "@app.get(\"/metrics\")\nasync def metrics_ep():\n    return {\"count\": 10}\n\n@app.get(\"/health\", tags=[\"poc\"])\nasync def health_check():\n    return {\"status\": \"poc\"}\n")
	writeFile(t, repo, "endpoints.py", "@app.get(\"/health\", tags=[\"v2\"])\nasync def health_check():\n    return {\"status\": \"v2\"}\n")
	commit()
	gitTag(t, repo, "v6")

	runUpdate(t, "v6", "--force")
	want := "@app.get(\"/metrics\")\nasync def metrics_ep():\n    return {\"count\": 10}\n\n@app.get(\"/health\", tags=[\"v2\"])\nasync def health_check():\n    return {\"status\": \"v2\"}\n"
	if got := readFile(t, root, "endpoints.py"); got != want {
		t.Errorf("endpoints.py =\n%s\nesperado:\n%s", got, want)
	}
}

// Quando o projeto e a versão nova do template acrescentam comandos mutuamente
// exclusivos (once ou conflicts, como db postgres vs db mysql), o update para
// com conflito no project.crud em vez de deixar os dois; com --force, fica o do
// template, sem arquivos nem inserts duplicados, e o rollback desfaz.
func TestUpdateIncompatibleOnceAndConflictingCommands(t *testing.T) {
	templatesDir(t)
	source := newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "flat"}, "")
	writeFile(t, source, ".crudding/commands/cache.crud", `{
  "summary": "cache único por projeto",
  "once": true,
  "args": [{ "name": "driver", "type": "name" }],
  "files": [{ "from": "cache.go.tmpl", "to": "cache_{{.driver}}.go" }],
  "inserts": [{ "into": "{{.Layout.routes}}", "marker": "// crudding:middlewares", "lines": ["var cacheDriver = \"{{.driver}}\""] }]
}
`)
	writeFile(t, source, ".crudding/commands/cache/cache.go.tmpl", "package main\n\nfunc InitCache() string { return \"{{.driver}}\" }\n")
	files := readTree(t, source)
	maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, files)
	gitTag(t, repo, "v1")
	runOK(t, "template", "pull", repo, "tpl-excl")

	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "tpl-excl", "poc-excl", "--", "cache", "redis", "--", "db", "postgres", "--", "crud", "item", "name:str")
	root := filepath.Join(work, "poc-excl")

	t.Chdir(repo)
	mustAdd(t, repo, "cache memcached")
	mustAdd(t, repo, "db mysql")
	commit()
	gitTag(t, repo, "v2")

	t.Chdir(root)
	before := readTree(t, root)
	dry := runUpdate(t, "v2", "--dry-run")
	for _, want := range []template.Conflict{
		{Path: "project.crud", Project: "cache redis\n", Template: "cache memcached\n"},
		{Path: "project.crud", Project: "db postgres\n", Template: "db mysql\n"},
	} {
		if !slices.Contains(dry.Conflicts, want) {
			t.Errorf("faltou conflito %+v em %+v", want, dry.Conflicts)
		}
	}
	runFail(t, "nada foi gravado", "update", "v2")

	runUpdate(t, "v2", "--force")
	m := loadProject(t, root)
	if m.Has("cache redis") || !m.Has("cache memcached") || m.Has("db postgres") || !m.Has("db mysql") {
		t.Errorf("comandos após --force = %+v", m.Commands)
	}
	for _, gone := range []string{"cache_redis.go", "config/postgres.go"} {
		if exists(root, gone) {
			t.Errorf("%s não deveria ter sobrado após --force", gone)
		}
	}
	for _, present := range []string{"cache_memcached.go", "config/mysql.go"} {
		if !exists(root, present) {
			t.Errorf("faltou %s após --force", present)
		}
	}
	if mainGo := readFile(t, root, "main.go"); strings.Contains(mainGo, "ConnectPostgres") || strings.Count(mainGo, "var err error") != 1 {
		t.Errorf("main.go ficou com banco duplicado:\n%s", mainGo)
	}
	if routesGo := readFile(t, root, "routes.go"); strings.Count(routesGo, "var cacheDriver") != 1 {
		t.Errorf("routes.go ficou com cacheDriver duplicado:\n%s", routesGo)
	}

	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
}
