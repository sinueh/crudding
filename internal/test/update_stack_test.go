package test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/template"
)

// Casos de borda do update quando a stack do template muda, ou quando o template
// passa a ter o que o projeto já tinha.

// stackTemplate cria um template, na tag v1, a partir de um projeto novo com
// from; na v2, o conteúdo dele é trocado pelo de um projeto com to. Devolve o
// projeto "loja", criado da v1 com os comandos de steps, que vira a pasta atual.
func stackTemplate(t *testing.T, from, to command.Config, base string, steps ...string) string {
	t.Helper()
	templatesDir(t)
	files := func(config command.Config) map[string]string {
		tree := readTree(t, newProject(t, config, base))
		maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
		return tree
	}
	repo, commit := gitRepo(t, files(from))
	gitTag(t, repo, "v1")
	entries, err := os.ReadDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != ".git" {
			if err := os.RemoveAll(filepath.Join(repo, entry.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
	for rel, content := range files(to) {
		writeFile(t, repo, rel, content)
	}
	commit()
	gitTag(t, repo, "v2")
	runOK(t, "template", "pull", repo, "base-modelo", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, append([]string{"template", "use", "base-modelo", "loja", "--"}, steps...)...)
	root := filepath.Join(work, "loja")
	t.Chdir(root)
	return root
}

// O template troca de arquitetura: o código do comando que o projeto executou
// vai para os caminhos novos, com o que o usuário mudou nele, e o rollback
// devolve tudo como era.
func TestUpdateArchitectureChange(t *testing.T) {
	flat := command.Config{Language: "go", Framework: "gin", Architecture: "flat"}
	root := stackTemplate(t, flat, goLayered, "", "crud", "product", "name:str")
	service := readFile(t, root, "product_service.go")
	writeFile(t, root, "product_service.go", strings.Replace(service, "\n}\n", "\n}\n\n// regra minha\nfunc Desconto() int { return 10 }\n", 1))
	writeFile(t, root, "routes.go", readFile(t, root, "routes.go")+"\n// rota minha\n")
	before := readTree(t, root)

	got := runUpdate(t)
	if len(got.Conflicts) != 0 {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	for _, rel := range []string{"product_service.go", "routes.go", "main.go"} {
		if exists(root, rel) {
			t.Errorf("%s ficou", rel)
		}
	}
	if got := readFile(t, root, "internal/service/product.go"); !strings.Contains(got, "package service") || !strings.Contains(got, "func Desconto() int") {
		t.Errorf("service/product.go:\n%s", got)
	}
	if got := readFile(t, root, "internal/routes/routes.go"); !strings.Contains(got, "// rota minha") {
		t.Errorf("routes.go:\n%s", got)
	}
	if m := loadProject(t, root); m.Architecture != "layered" || m.Layout["service"] != "internal/service/{{.name}}.go" {
		t.Errorf("project.crud: %s, %v", m.Architecture, m.Layout)
	}
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
	// O lock conhece os caminhos novos: o comando sai e volta neles.
	runUpdate(t)
	mustRemove(t, root, "crud product")
	if exists(root, "internal/handlers/product.go") {
		t.Error("o remove deixou internal/handlers/product.go")
	}
	mustAdd(t, root, "crud product name:str")
}

// O template troca de framework: o go.mod troca o pacote, as rotas que o
// comando do projeto pôs vão para o framework novo, e o que o usuário mudou no
// handler continua.
func TestUpdateFrameworkChange(t *testing.T) {
	chi := command.Config{Language: "go", Framework: "chi", Architecture: "layered"}
	root := stackTemplate(t, goLayered, chi, "db postgres", "crud", "product", "name:str")
	const handler = "internal/handlers/product.go"
	writeFile(t, root, handler, readFile(t, root, handler)+"\n// regra minha\nfunc Extra() {}\n")

	got := runUpdate(t)
	if len(got.Conflicts) != 0 || len(got.Warnings) != 0 {
		t.Fatalf("update = %+v", got)
	}
	if got := readFile(t, root, "go.mod"); strings.Contains(got, "gin-gonic") || !strings.Contains(got, "go-chi/chi") {
		t.Errorf("go.mod:\n%s", got)
	}
	if got := readFile(t, root, "internal/routes/routes.go"); strings.Contains(got, "gin") || !strings.Contains(got, "product") {
		t.Errorf("routes.go:\n%s", got)
	}
	if got := readFile(t, root, handler); !strings.Contains(got, "func Extra() {}") {
		t.Errorf("%s perdeu a mudança:\n%s", handler, got)
	}
	if m := loadProject(t, root); m.Framework != "chi" {
		t.Errorf("framework = %q", m.Framework)
	}
}

// O template passa a executar um comando que o projeto já executou, com outros
// argumentos: é um conflito, porque a tabela não acompanharia o código. Com
// --force fica a linha do template e o código acompanha, mas a migração, que o
// projeto pode já ter aplicado, não muda: fica, com um aviso para criar outra.
func TestUpdateTemplateRunsProjectCommand(t *testing.T) {
	templatesDir(t)
	tree := readTree(t, newProject(t, goLayered, "db postgres"))
	maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, tree)
	gitTag(t, repo, "v1")
	mustAdd(t, repo, "crud product name:str price:decimal")
	commit()
	gitTag(t, repo, "v2")
	runOK(t, "template", "pull", repo, "base-modelo", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "base-modelo", "loja", "--", "crud", "product", "name:str")
	root := filepath.Join(work, "loja")
	t.Chdir(root)

	const migration = "migrations/000001_create_product.up.sql"
	applied := readFile(t, root, migration)
	got := runUpdate(t, "--dry-run")
	if !slices.ContainsFunc(got.Conflicts, func(c template.Conflict) bool { return c.Path == migration }) {
		t.Errorf("sem conflito na migração: %+v", got.Conflicts)
	}
	failUpdate(t, root, "mudaram nos dois lados")
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, migration+": mudou no projeto e no template") }) ||
		slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "ficaram as dos dois") }) {
		t.Errorf("avisos = %q", got.Warnings)
	}
	runUpdate(t, "--force")
	if got := readFile(t, root, migration); got != applied {
		t.Errorf("a migração mudou:\n%s", got)
	}
	m := loadProject(t, root)
	if index := m.Find("crud product"); index < 0 || m.Commands[index].Line != "crud product name:str price:decimal" {
		t.Errorf("commands = %+v", m.Commands)
	}
	if !strings.Contains(readFile(t, root, "internal/models/product.go"), "Price") {
		t.Error("o model não ganhou o price")
	}
	mustRemove(t, root, "crud product")
}

// Dois arquivos que o template renomeou trocando os nomes entre si: cada um leva
// as mudanças do projeto para o lugar certo.
func TestUpdateSwappedRenames(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"x.txt": "alfa\nbeta\ngama\n", "y.txt": "delta\nepsilon\nzeta\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "x.txt", "alfa\nbeta\ngama\nmeu x\n")
	writeFile(t, root, "y.txt", "delta\nepsilon\nzeta\nmeu y\n")
	release(t, repo, commit, "v6", map[string]string{"y2.txt": "alfa\nbeta\ngama\n", "x2.txt": "delta\nepsilon\nzeta\n"}, "x.txt", "y.txt")
	got := runUpdate(t, "v6")
	if len(got.Conflicts) != 0 || !slices.Equal(got.Removed, []string{"x.txt", "y.txt"}) {
		t.Errorf("update = %+v", got)
	}
	for rel, want := range map[string]string{"y2.txt": "alfa\nbeta\ngama\nmeu x\n", "x2.txt": "delta\nepsilon\nzeta\nmeu y\n"} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
}

// O template renomeou um arquivo para um caminho em que o projeto já tem um
// arquivo dele: não é um renome. O antigo fica, com o aviso, e o novo é um
// conflito, em vez de o do projeto ser trocado.
func TestUpdateRenameOntoProjectFile(t *testing.T) {
	repo, commit, root := updateProject(t)
	script := "#!/bin/sh\necho build\necho test\necho deploy\n"
	release(t, repo, commit, "v5", map[string]string{"a.sh": script})
	runUpdate(t, "v5")
	writeFile(t, root, "a.sh", script+"echo meu\n")
	writeFile(t, root, "b.sh", "meu b\n")
	release(t, repo, commit, "v6", map[string]string{"b.sh": script}, "a.sh")
	got := runUpdate(t, "v6", "--dry-run")
	if !slices.ContainsFunc(got.Conflicts, func(c template.Conflict) bool { return c.Path == "b.sh" }) || slices.Contains(got.Removed, "a.sh") {
		t.Errorf("update = %+v", got)
	}
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, "a.sh: saiu do template") }) {
		t.Errorf("avisos = %v", got.Warnings)
	}
}

// Um package.json criado pelo projeto e pelo template é juntado chave por chave.
func TestUpdateJSONCreatedOnBothSides(t *testing.T) {
	repo, commit, root := updateProject(t)
	writeFile(t, root, "package.json", "{\n  \"name\": \"loja\",\n  \"dependencies\": {\n    \"zod\": \"^4\"\n  }\n}\n")
	release(t, repo, commit, "v5", map[string]string{"package.json": "{\n  \"name\": \"loja\",\n  \"dependencies\": {\n    \"express\": \"^5\"\n  }\n}\n"})
	if got := runUpdate(t, "v5"); len(got.Conflicts) != 0 {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	if got, want := readFile(t, root, "package.json"), "{\n  \"name\": \"loja\",\n  \"dependencies\": {\n    \"express\": \"^5\",\n    \"zod\": \"^4\"\n  }\n}\n"; got != want {
		t.Errorf("package.json = %q, esperado %q", got, want)
	}
}
