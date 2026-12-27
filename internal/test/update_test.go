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
		"hello.txt": "v2", ".crudding/commands/hello/a.tmpl": "v3", "troca/dentro.txt": "pasta\n",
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
