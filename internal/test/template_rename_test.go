package test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/project"
)

func TestWordReplacer(t *testing.T) {
	rename := project.NewWordReplacer([][2]string{{"api", "loja"}, {"base-api", "loja-nova"}})
	for text, want := range map[string]string{
		"api":                             "loja",
		"import fastapi\nfrom api import": "import fastapi\nfrom loja import",
		"api := r.Group(\"/api\")":        "loja := r.Group(\"/loja\")",
		"api_test.go api.go api-x":        "loja_test.go loja.go loja-x",
		"apiKey rapid apis capi":          "apiKey rapid apis capi",
		"base-api/api":                    "loja-nova/loja",
		"çapi api1 1api":                  "çapi api1 1api",
		"":                                "",
	} {
		if got := rename.Replace(text); got != want {
			t.Errorf("Replace(%q) = %q, esperado %q", text, got, want)
		}
	}
}

// Um template com um nome que é parte de outras palavras ("api", "t") não as
// estraga ao virar projeto.
func TestTemplateRenamesWholeWords(t *testing.T) {
	templatesDir(t)
	work := t.TempDir()
	t.Chdir(work)
	source := filepath.Join(work, "api")
	writeFile(t, source, "requirements.txt", "fastapi>=0.115\nrapidapi\n")
	writeFile(t, source, "src/api/main.py", "from api import rotas\nimport fastapi\n\napi = fastapi.FastAPI()\n")
	runOK(t, "add", "template", source)
	runOK(t, "template", "use", "api", "loja")
	root := filepath.Join(work, "loja")
	if got := readFile(t, root, "requirements.txt"); got != "fastapi>=0.115\nrapidapi\n" {
		t.Errorf("requirements.txt = %q", got)
	}
	if got := readFile(t, root, "src/loja/main.py"); got != "from loja import rotas\nimport fastapi\n\nloja = fastapi.FastAPI()\n" {
		t.Errorf("main.py = %q", got)
	}
}

// Um template com o nome de um comando ("base", "crud") troca o nome só nos
// argumentos: os comandos do registro e as receitas do projeto continuam, e o
// remove deles funciona.
func TestTemplateNamedLikeACommand(t *testing.T) {
	for _, name := range []string{"base", "crud", "product"} {
		t.Run(name, func(t *testing.T) {
			templatesDir(t)
			work := t.TempDir()
			t.Chdir(work)
			source := newProject(t, goLayered, "db postgres -- crud product name:str")
			if err := os.Rename(source, filepath.Join(work, name)); err != nil {
				t.Fatal(err)
			}
			source = filepath.Join(work, name)
			writeFile(t, source, ".crudding/commands/"+name+"-extra.crud", `{"files": [{"from": "x", "to": "extra.txt"}]}`)
			writeFile(t, source, ".crudding/commands/"+name+"-extra/x", "x\n")
			config := readFile(t, source, "project.crud")
			writeFile(t, source, "project.crud", strings.Replace(config, `"name": "demo"`, `"name": "`+name+`"`, 1))
			runOK(t, "add", "template", source)
			runOK(t, "template", "use", name, "loja")
			root := filepath.Join(work, "loja")
			m := loadProject(t, root)
			want := []string{"base", "db postgres", "crud product"}
			if name == "product" {
				want[2] = "crud loja"
			}
			var keys []string
			for _, run := range m.Commands {
				if run.Line != "" {
					keys = append(keys, run.Key())
				}
				if run.Err != nil {
					t.Errorf("%s: %v", run.Key(), run.Err)
				}
			}
			if !slices.Equal(keys, want) {
				t.Errorf("comandos = %v, esperado %v", keys, want)
			}
			if !exists(root, ".crudding/commands/"+name+"-extra.crud") {
				t.Errorf("a receita %s-extra foi renomeada", name)
			}
			t.Chdir(root)
			mustAdd(t, root, name+"-extra")
			if _, err := command.Remove(root, "crud", strings.TrimPrefix(want[2], "crud ")); err != nil {
				t.Errorf("remove %s: %v", want[2], err)
			}
		})
	}
}
