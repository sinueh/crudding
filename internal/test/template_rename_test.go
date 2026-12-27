package test

import (
	"path/filepath"
	"testing"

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
