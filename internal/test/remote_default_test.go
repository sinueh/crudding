package test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sinueh/crudding/internal/command"
)

const alphaStackJSON = `{
  "name": "alpha",
  "label": "Alpha",
  "frameworks": ["http"],
  "runtimes": [],
  "orms": [],
  "layouts": {
    "flat": {
      "main": "main.alpha",
      "item": "{{.name}}.alpha"
    }
  }
}`

const betaStackJSON = `{
  "name": "beta",
  "label": "Beta",
  "frameworks": ["web"],
  "runtimes": [],
  "orms": [],
  "layouts": {
    "flat": {
      "main": "main.beta"
    }
  }
}`

const alphaBaseRecipe = `{
  "summary": "esqueleto alpha",
  "once": true,
  "files": [
    { "from": "main.alpha.tmpl", "to": "{{.Layout.main}}" }
  ],
  "vars": { "Run": "alpha run" }
}`

const alphaItemRecipe = `{
  "summary": "item alpha",
  "args": [{ "name": "name", "type": "name" }],
  "requires": ["base"],
  "files": [
    { "from": "item.alpha.tmpl", "to": "{{.Layout.item}}" }
  ],
  "slots": {
    "items": { "lines": ["register {{.name}}"] }
  }
}`

// gitRepoAt cria um repositório git no caminho exato dir com os arquivos dados.
func gitRepoAt(t *testing.T, dir string, files map[string]string) func() {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git não instalado")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for rel, content := range files {
		writeFile(t, dir, rel, content)
	}
	git("init", "-q", "-b", "main")
	commit := func() {
		t.Helper()
		git("add", "-A")
		git("commit", "-q", "-m", "x")
	}
	commit()
	return commit
}

// perLanguageRepos cria 2 repos autocontidos por linguagem: crudding-alpha (v1/v2) e crudding-beta.
func perLanguageRepos(t *testing.T) (alphaRepo, betaRepo string) {
	t.Helper()
	var commitAlpha func()
	alphaRepo, commitAlpha = gitRepo(t, map[string]string{
		"stack.json":           alphaStackJSON,
		"base.crud":            alphaBaseRecipe,
		"base/main.alpha.tmpl": "// v1 {{.Project.Name}}\n{{slot \"items\"}}\n",
		"item.crud":            alphaItemRecipe,
		"item/item.alpha.tmpl": "item {{.name}} v1\n",
	})
	gitTag(t, alphaRepo, "v1")
	writeFile(t, alphaRepo, "base/main.alpha.tmpl", "// v2 {{.Project.Name}}\n{{slot \"items\"}}\n")
	writeFile(t, alphaRepo, "item/item.alpha.tmpl", "item {{.name}} v2\n")
	commitAlpha()
	gitTag(t, alphaRepo, "v2")

	betaRepo, _ = gitRepo(t, map[string]string{
		"stack.json":          betaStackJSON,
		"base.crud":           `{"summary": "esqueleto beta", "once": true, "files": [{"from": "main.beta.tmpl", "to": "{{.Layout.main}}"}]}`,
		"base/main.beta.tmpl": "beta {{.Project.Name}}\n",
	})
	return alphaRepo, betaRepo
}

func mustReposJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestPerLanguageLazyAutoPullAndUpdate verifica o modelo de 1 repo autocontido
// por linguagem com download sob demanda:
// - usar "alpha" baixa só crudding-alpha (NÃO baixa crudding-beta)
// - crudding new l lista todas as linguagens conhecidas sem baixar nada
// - project.crud registra apenas crudding-alpha em packs
// - crudding update --pack crudding-alpha v2 faz merge 3-vias preservando edições
// - crudding commands update sem argumento atualiza o pacote oficial da linguagem
func TestPerLanguageLazyAutoPullAndUpdate(t *testing.T) {
	packsDir := t.TempDir()
	alphaRepo, betaRepo := perLanguageRepos(t)

	t.Setenv(command.UserDirEnv, packsDir)
	t.Setenv(command.DefaultDirEnv, "")
	t.Setenv(command.DefaultRepoBaseEnv, "off")
	t.Setenv(command.DefaultReposEnv, mustReposJSON(t, map[string]any{
		"alpha": map[string]string{"url": "file://" + alphaRepo, "ref": "v1"},
		"beta":  "file://" + betaRepo,
	}))

	// "crudding new l" lista linguagens conhecidas sem baixar nenhum repo.
	langsOut := runOK(t, "new", "l")
	if !strings.Contains(langsOut, "alpha") || !strings.Contains(langsOut, "beta") {
		t.Fatalf("new l = %q", langsOut)
	}
	if entries, _ := os.ReadDir(packsDir); len(entries) != 0 {
		t.Fatalf("new l não deveria baixar repos, mas baixou: %v", entries)
	}

	// Criar projeto alpha baixa APENAS crudding-alpha (NÃO beta).
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:app", "l:alpha", "f:http", "a:flat", "--", "item", "widget")
	if !exists(packsDir, "crudding-alpha/stack.json") {
		t.Fatal("crudding-alpha não foi baixado")
	}
	if exists(packsDir, "crudding-beta") {
		t.Fatal("crudding-beta não deveria ter sido baixado ao criar projeto alpha")
	}

	root := filepath.Join(work, "app")
	t.Chdir(root)
	if got := readFile(t, root, "main.alpha"); !strings.Contains(got, "// v1 app") || !strings.Contains(got, "register widget") {
		t.Fatalf("main.alpha = %q", got)
	}

	// Apenas crudding-alpha fica registrado em project.crud.
	m := loadProject(t, root)
	if len(m.Packs) != 1 {
		t.Fatalf("esperado 1 pack em project.crud, got %+v", m.Packs)
	}
	if pack, ok := m.Packs["crudding-alpha"]; !ok || pack.Ref != "v1" || len(pack.Commit) != 40 {
		t.Fatalf("crudding-alpha em packs = %+v", m.Packs)
	}

	// Update do pacote da linguagem preserva edição do usuário e não baixa beta.
	writeFile(t, root, "widget.alpha", readFile(t, root, "widget.alpha")+"custom user line\n")
	upd := runUpdate(t, "--pack", "crudding-alpha", "v2")
	if !strings.HasPrefix(upd.From, "v1 (") || !strings.HasPrefix(upd.To, "v2 (") || len(upd.Conflicts) != 0 {
		t.Fatalf("update = %+v", upd)
	}
	if got := readFile(t, root, "main.alpha"); !strings.Contains(got, "// v2 app") || !strings.Contains(got, "register widget") {
		t.Errorf("main.alpha após update = %q", got)
	}
	if got := readFile(t, root, "widget.alpha"); !strings.Contains(got, "item widget v2") || !strings.Contains(got, "custom user line") {
		t.Errorf("widget.alpha após update = %q", got)
	}
	if exists(packsDir, "crudding-beta") {
		t.Fatal("crudding-beta não deveria ter sido baixado no update de alpha")
	}

	// "crudding commands update" sem argumento dentro de um projeto alpha atualiza só crudding-alpha.
	out := runOK(t, "commands", "update")
	if !strings.Contains(out, "Pacote crudding-alpha") || strings.Contains(out, "crudding-beta") {
		t.Errorf("commands update = %q", out)
	}

	// "crudding stacks" carrega todas as linguagens registradas, agora baixando beta.
	stacksOut := runOK(t, "stacks")
	if !strings.Contains(stacksOut, "alpha") || !strings.Contains(stacksOut, "beta") {
		t.Fatalf("stacks = %q", stacksOut)
	}
	if !exists(packsDir, "crudding-beta/stack.json") {
		t.Fatal("crudding-beta deveria ter sido baixado por crudding stacks")
	}
}

// TestRealCommandsSplitIntoPerLanguageRepos monta 3 repositórios autocontidos a
// partir da árvore real de commands/ (crudding-go, crudding-python, crudding-node,
// cada um com os comandos comuns + os da própria linguagem direto na raiz),
// testa CRUDDING_COMMANDS_REPO_BASE e garante isolamento + lazy download.
func TestRealCommandsSplitIntoPerLanguageRepos(t *testing.T) {
	commandsDir := os.Getenv(command.DefaultDirEnv)
	if commandsDir == "" {
		t.Fatal("DefaultDirEnv não configurado em TestMain")
	}
	langs := []string{"go", "python", "node"}
	common := map[string]string{}
	byLang := map[string]map[string]string{"go": {}, "python": {}, "node": {}}
	for rel, content := range readTree(t, commandsDir) {
		if strings.HasSuffix(rel, "/") {
			continue
		}
		matched := false
		for _, lang := range langs {
			if sub, ok := strings.CutPrefix(rel, lang+"/"); ok {
				byLang[lang][sub] = content
				matched = true
				break
			}
		}
		if !matched {
			common[rel] = content
		}
	}
	reposBase := t.TempDir()
	for _, lang := range langs {
		files := map[string]string{}
		for rel, content := range common {
			files[rel] = content
		}
		for rel, content := range byLang[lang] {
			files[rel] = content
		}
		gitRepoAt(t, filepath.Join(reposBase, "crudding-"+lang), files)
	}

	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)
	t.Setenv(command.DefaultDirEnv, "")
	t.Setenv(command.DefaultRepoBaseEnv, "file://"+filepath.Join(reposBase, "crudding"))
	t.Setenv(command.DefaultReposEnv, "")
	t.Setenv(command.DefaultRefEnv, "")

	// 1. Projeto Go: baixa só crudding-go (não python nem node).
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:loja", "l:go", "f:gin", "a:layered", "--", "db", "postgres", "--", "auth", "--", "crud", "product", "name:str", "price:decimal")
	if !exists(packsDir, "crudding-go/stack.json") || !exists(packsDir, "crudding-go/crud.crud") {
		t.Fatal("crudding-go não baixado com seus comandos")
	}
	if exists(packsDir, "crudding-python") || exists(packsDir, "crudding-node") {
		t.Fatal("python ou node não deveria ter sido baixado para projeto Go")
	}

	goRoot := filepath.Join(work, "loja")
	m := loadProject(t, goRoot)
	if len(m.Packs) != 1 || m.Packs["crudding-go"].Name != "crudding-go" {
		t.Fatalf("esperado apenas crudding-go em packs, got %+v", m.Packs)
	}
	if !exists(goRoot, "internal/handlers/product.go") || !exists(goRoot, "docker-compose.yml") {
		t.Fatal("arquivos esperados do projeto Go não foram gerados")
	}

	// "crudding commands copy" funciona a partir de crudding-go com arquivos na raiz.
	t.Chdir(goRoot)
	runOK(t, "commands", "copy", "service")
	if !exists(goRoot, ".crudding/commands/service.crud") {
		t.Fatal("commands copy não copiou service.crud de crudding-go")
	}
	runOK(t, "remove", "crud", "product")

	// 2. Projeto Python: baixa agora crudding-python (ainda sem node) e não vaza comandos de Go.
	t.Chdir(work)
	runOK(t, "new", "n:pyapi", "l:python", "f:fastapi", "a:modular", "--", "db", "postgres", "--", "crud", "item", "title:str")
	if !exists(packsDir, "crudding-python/stack.json") {
		t.Fatal("crudding-python não foi baixado")
	}
	if exists(packsDir, "crudding-node") {
		t.Fatal("crudding-node não deveria ter sido baixado")
	}
	pyRoot := filepath.Join(work, "pyapi")
	if !exists(pyRoot, "src/app/item/controller.py") {
		t.Fatal("controller Python não foi gerado")
	}
	// test-base só existe em Go e Node, nunca em Python (isolamento de pacotes por linguagem).
	t.Chdir(pyRoot)
	runFail(t, "comando não encontrado: test-base", "add", "test-base")
}

// TestDefaultPackAutoPullConcurrent garante que várias aberturas simultâneas do
// catálogo fazem um único auto-pull por pacote sem corrida.
func TestDefaultPackAutoPullConcurrent(t *testing.T) {
	packsDir := t.TempDir()
	alphaRepo, _ := perLanguageRepos(t)
	t.Setenv(command.UserDirEnv, packsDir)
	t.Setenv(command.DefaultDirEnv, "")
	t.Setenv(command.DefaultRepoBaseEnv, "off")
	t.Setenv(command.DefaultReposEnv, mustReposJSON(t, map[string]string{
		"alpha": "file://" + alphaRepo,
	}))

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cat, err := command.OpenCatalogFor("", "alpha")
			if err != nil {
				errs <- err
				return
			}
			defer cat.Close()
			if _, ok := cat.LookupStack("alpha"); !ok {
				errs <- os.ErrNotExist
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("OpenCatalogFor concorrente falhou: %v", err)
	}
}

// TestUserPackOverridesOfficialPacksAndAddsCustomStack verifica:
// 1. Um pacote do usuário com nome alfabeticamente maior ("zebra") tem prioridade
//    sobre o pacote oficial (crudding-alpha).
// 2. Um pacote remoto de linguagem única (stack.json na raiz) adiciona uma nova
//    stack utilizável diretamente em "crudding stacks" e "crudding new".
func TestUserPackOverridesOfficialPacksAndAddsCustomStack(t *testing.T) {
	packsDir := t.TempDir()
	alphaRepo, _ := perLanguageRepos(t)
	t.Setenv(command.UserDirEnv, packsDir)
	t.Setenv(command.DefaultDirEnv, "")
	t.Setenv(command.DefaultRepoBaseEnv, "off")
	t.Setenv(command.DefaultReposEnv, mustReposJSON(t, map[string]string{
		"alpha": "file://" + alphaRepo,
	}))

	// Pacote "zebra" sobrescreve item.crud de alpha (em alpha/) e pacote "rustpack"
	// adiciona uma nova linguagem "rust" com stack.json direto na raiz.
	zebraRepo, _ := gitRepo(t, map[string]string{
		"alpha/item.crud":            alphaItemRecipe,
		"alpha/item/item.alpha.tmpl": "from zebra {{.name}}\n",
	})
	rustRepo, _ := gitRepo(t, map[string]string{
		"stack.json": `{
  "name": "rust",
  "label": "Rust",
  "frameworks": ["axum"],
  "runtimes": [],
  "orms": [],
  "layouts": {
    "layered": { "main": "src/main.rs" }
  }
}`,
		"base.crud": `{
  "summary": "esqueleto rust",
  "once": true,
  "files": [{ "from": "main.rs.tmpl", "to": "{{.Layout.main}}" }],
  "vars": { "Run": "cargo run" }
}`,
		"base/main.rs.tmpl": "fn main() { println!(\"{{.Project.Name}}\"); }\n",
	})
	runOK(t, "commands", "pull", "file://"+rustRepo, "rustpack")
	runOK(t, "new", "l:alpha", "f")
	runOK(t, "commands", "pull", "file://"+zebraRepo, "zebra")

	stacksOut := runOK(t, "stacks", "--json")
	var stacks []struct{ Language string }
	if err := json.Unmarshal([]byte(stacksOut), &stacks); err != nil {
		t.Fatal(err)
	}
	var langs []string
	for _, s := range stacks {
		langs = append(langs, s.Language)
	}
	if !slices.Contains(langs, "alpha") || !slices.Contains(langs, "rust") {
		t.Fatalf("stacks = %v", langs)
	}

	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:alphaapp", "l:alpha", "f:http", "a:flat", "--", "item", "box")
	if got := readFile(t, filepath.Join(work, "alphaapp"), "box.alpha"); got != "from zebra box\n" {
		t.Errorf("zebra não venceu o pacote oficial: box.alpha = %q", got)
	}

	runOK(t, "new", "n:rustapp", "l:rust", "f:axum", "a:layered")
	if got := readFile(t, filepath.Join(work, "rustapp"), "src/main.rs"); !strings.Contains(got, "rustapp") {
		t.Errorf("src/main.rs = %q", got)
	}
}

// TestOfflineDefaultPackFallbackAndDisable verifica:
// 1. Sem fontes locais e com remoto inacessível, o erro explica as env vars.
// 2. Com receitas em .crudding/commands/, comandos locais continuam rodando offline
//    mesmo quando o pacote oficial da linguagem não pode ser baixado.
// 3. Com CRUDDING_COMMANDS_REPO_BASE=off, o auto-pull é pulado.
func TestOfflineDefaultPackFallbackAndDisable(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)
	t.Setenv(command.DefaultDirEnv, "")
	t.Setenv(command.DefaultRepoBaseEnv, "file:///caminho/que/nao/existe/crudding")
	t.Setenv(command.DefaultReposEnv, "")
	t.Setenv(command.DefaultRefEnv, "")

	t.Chdir(t.TempDir())
	runFail(t, command.DefaultRepoBaseEnv, "stacks")
	runFail(t, command.DefaultDirEnv, "new", "n:x", "l:go", "f:gin", "a:flat")

	// Projeto Go com receita própria em .crudding/commands/ continua funcionando offline.
	root := t.TempDir()
	writeFile(t, root, "project.crud", `{"version": 3, "name": "demo", "language": "go", "layout": {}, "commands": []}`)
	writeFile(t, root, ".crudding/commands/hello.crud", helloRecipe)
	writeFile(t, root, ".crudding/commands/hello/a.tmpl", "offline {{.Project.Name}}")
	t.Chdir(root)
	runOK(t, "add", "hello")
	if got := readFile(t, root, "hello.txt"); got != "offline demo" {
		t.Errorf("hello.txt = %q", got)
	}
	runFail(t, "pacote padrão", "add", "inexistente")

	// Com CRUDDING_COMMANDS_REPO_BASE=off, o auto-pull não é tentado.
	t.Setenv(command.DefaultRepoBaseEnv, "off")
	runOK(t, "commands")
	if entries, _ := os.ReadDir(packsDir); len(entries) != 0 {
		t.Errorf("auto-pull desabilitado deixou %v", entries)
	}
}

// TestPullRejectsInvalidStackJSON garante que um stack.json quebrado (tanto na
// raiz quanto em <lang>/stack.json) é recusado no pull e no update.
func TestPullRejectsInvalidStackJSON(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)

	// 1. stack.json quebrado na raiz do pacote.
	rootRepo, commitRoot := gitRepo(t, map[string]string{
		"stack.json":           `{quebrado`,
		"base.crud":            alphaBaseRecipe,
		"base/main.alpha.tmpl": "x",
	})
	runFail(t, "stack.json", "commands", "pull", "file://"+rootRepo, "rootpack")
	if entries, _ := os.ReadDir(packsDir); len(entries) != 0 {
		t.Errorf("pull recusado deixou %v", entries)
	}
	writeFile(t, rootRepo, "stack.json", alphaStackJSON)
	commitRoot()
	runOK(t, "commands", "pull", "file://"+rootRepo, "rootpack")
	before := readTree(t, packsDir)
	writeFile(t, rootRepo, "stack.json", `{quebrado`)
	commitRoot()
	runFail(t, "stack.json", "commands", "update", "rootpack")
	assertSameTree(t, before, readTree(t, packsDir))

	// 2. stack.json quebrado em subpasta <lang>/stack.json.
	subRepo, _ := gitRepo(t, map[string]string{
		"rust/stack.json":           `{quebrado`,
		"rust/base.crud":            alphaBaseRecipe,
		"rust/base/main.alpha.tmpl": "x",
	})
	runFail(t, "stack.json", "commands", "pull", "file://"+subRepo, "subpack")
}
