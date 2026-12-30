package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
)

func copyDirInto(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o644)
	})
	if err != nil {
		t.Fatalf("copiar %s -> %s: %v", src, dst, err)
	}
}

func TestSlotsFastAPIAddAndRemoveRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "loja")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := command.Init(root, command.Config{
		Name:         "loja",
		Language:     "python",
		Framework:    "fastapi",
		Architecture: "layered",
	}); err != nil {
		t.Fatal(err)
	}
	copyDirInto(t, filepath.Join("..", "..", "examples", "slots-vs-markers", "fastapi-slots", ".crudding", "commands"), filepath.Join(root, ".crudding", "commands"))

	mustAdd(t, root, "base")
	baseTree := readTree(t, root)

	// Nenhum comentário de marker deve aparecer no projeto gerado.
	for rel, content := range baseTree {
		if strings.HasPrefix(rel, ".crudding/") {
			continue
		}
		if strings.Contains(content, "crudding:") {
			t.Fatalf("%s não deveria conter marker: %s", rel, content)
		}
	}

	mustAdd(t, root, "db postgres -- auth -- crud category name:str roles:admin read:public -- crud product category:ref name:str price:decimal:min=0 stock:int:min=0 roles:admin read:public")

	mainPy := readFile(t, root, "src/app/main.py")
	if strings.Contains(mainPy, "# crudding:") {
		t.Fatalf("main.py não deveria conter markers:\n%s", mainPy)
	}
	for _, want := range []string{
		"from src.app.auth.handlers import router as auth_router",
		"from src.app.controllers.category_controller import router as category_router",
		"from src.app.controllers.product_controller import router as product_router",
		"app.include_router(auth_router)",
		`app.include_router(category_router, prefix="/category"`,
		`app.include_router(product_router, prefix="/product"`,
	} {
		if !strings.Contains(mainPy, want) {
			t.Fatalf("main.py não contém %q:\n%s", want, mainPy)
		}
	}
	// Unique=true deve deduplicar imports compartilhados entre category e product.
	if got := strings.Count(mainPy, "from fastapi import Depends"); got != 1 {
		t.Fatalf("expected 1 Depends import, got %d:\n%s", got, mainPy)
	}

	// Indentação preservada em config.py (4 espaços) e docker-compose.yml (2 espaços).
	configPy := readFile(t, root, "src/app/config/config.py")
	if !strings.Contains(configPy, "    DATABASE_URL: str = os.getenv(") {
		t.Fatalf("config.py sem indentação esperada:\n%s", configPy)
	}
	composeYml := readFile(t, root, "docker-compose.yml")
	if !strings.Contains(composeYml, "services:\n  postgres:") || !strings.Contains(composeYml, "volumes:\n  postgres_data:") {
		t.Fatalf("docker-compose.yml sem indentação esperada:\n%s", composeYml)
	}

	// Remove tudo na ordem inversa: os arquivos gerados voltam byte a byte ao base.
	mustRemove(t, root, "crud product")
	mustRemove(t, root, "crud category")
	mustRemove(t, root, "auth")
	mustRemove(t, root, "db postgres")

	after := readTree(t, root)
	for rel := range after {
		if strings.HasPrefix(rel, "migrations/") {
			delete(after, rel)
		}
	}
	assertSameTree(t, baseTree, after)
}

func TestSlotsUpdateV1MarkersToV2SlotsToV3Syntax(t *testing.T) {
	dir := templatesDir(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// v1: template FastAPI usando markers (# crudding:imports / # crudding:routes).
	v1Files := map[string]string{
		"project.crud": `{
  "version": 3,
  "name": "base-api",
  "language": "python",
  "framework": "fastapi",
  "architecture": "layered",
  "layout": {
    "main": "src/app/main.py",
    "handler": "src/app/controllers/{{.name}}_controller.py"
  },
  "commands": ["base"]
}`,
		"src/__init__.py":     "",
		"src/app/__init__.py": "",
		"src/app/main.py": `from fastapi import FastAPI
# crudding:imports

app = FastAPI(title="base-api")


@app.get("/health")
def health() -> dict:
    return {"status": "ok"}


# crudding:routes
`,
		".crudding/commands/base.crud": `{
  "summary": "esqueleto FastAPI",
  "once": true,
  "files": [{ "from": "main.py.tmpl", "to": "{{.Layout.main}}" }]
}`,
		".crudding/commands/base/main.py.tmpl": `from fastapi import FastAPI
# crudding:imports

app = FastAPI(title="{{.Project.Name}}")


@app.get("/health")
def health() -> dict:
    return {"status": "ok"}


# crudding:routes
`,
		".crudding/commands/endpoint.crud": `{
  "summary": "endpoint FastAPI",
  "args": [{ "name": "name", "type": "name" }],
  "requires": ["base"],
  "files": [{ "from": "controller.py.tmpl", "to": "{{.Layout.handler}}" }],
  "inserts": [
    { "into": "{{.Layout.main}}", "marker": "# crudding:imports", "unique": true, "lines": ["from {{.Layout.handler.Module}} import router as {{.name}}_router"] },
    { "into": "{{.Layout.main}}", "marker": "# crudding:routes", "lines": ["app.include_router({{.name}}_router, prefix=\"/{{.name}}\")"] }
  ]
}`,
		".crudding/commands/endpoint/controller.py.tmpl": `from fastapi import APIRouter

router = APIRouter()


@router.get("/")
def list_{{.name}}() -> list:
    return []
`,
	}

	repo, commit := gitRepo(t, v1Files)
	gitTag(t, repo, "v1.0.0")

	// v2: migra o template para slots (sem markers em nenhum arquivo).
	writeFile(t, repo, "src/app/main.py", `from fastapi import FastAPI

app = FastAPI(title="base-api")


@app.get("/health")
def health() -> dict:
    return {"status": "ok"}
`)
	writeFile(t, repo, ".crudding/commands/base/main.py.tmpl", `from fastapi import FastAPI
{{slot "imports"}}

app = FastAPI(title="{{.Project.Name}}")


@app.get("/health")
def health() -> dict:
    return {"status": "ok"}


{{slot "routes"}}
`)
	writeFile(t, repo, ".crudding/commands/endpoint.crud", `{
  "summary": "endpoint FastAPI",
  "args": [{ "name": "name", "type": "name" }],
  "requires": ["base"],
  "files": [{ "from": "controller.py.tmpl", "to": "{{.Layout.handler}}" }],
  "slots": {
    "imports": { "unique": true, "lines": ["from {{.Layout.handler.Module}} import router as {{.name}}_router"] },
    "routes": { "lines": ["app.include_router({{.name}}_router, prefix=\"/{{.name}}\")"] }
  }
}`)
	commit()
	gitTag(t, repo, "v2.0.0")

	// v3: muda a sintaxe do roteador e do FastAPI no template.
	writeFile(t, repo, "src/app/main.py", `from fastapi import APIRouter, FastAPI

app = FastAPI(title="API v2 - base-api")
api_v2 = APIRouter(prefix="/api/v2")


@api_v2.get("/health")
def health() -> dict:
    return {"status": "ok"}


app.include_router(api_v2)
`)
	writeFile(t, repo, ".crudding/commands/base/main.py.tmpl", `from fastapi import APIRouter, FastAPI
{{slot "imports"}}

app = FastAPI(title="API v2 - {{.Project.Name}}")
api_v2 = APIRouter(prefix="/api/v2")


@api_v2.get("/health")
def health() -> dict:
    return {"status": "ok"}


{{slot "routes"}}
app.include_router(api_v2)
`)
	writeFile(t, repo, ".crudding/commands/endpoint.crud", `{
  "summary": "endpoint FastAPI",
  "args": [{ "name": "name", "type": "name" }],
  "requires": ["base"],
  "files": [{ "from": "controller.py.tmpl", "to": "{{.Layout.handler}}" }],
  "slots": {
    "imports": { "unique": true, "lines": ["from {{.Layout.handler.Module}} import router as {{.name}}_router"] },
    "routes": { "lines": ["api_v2.include_router({{.name}}_router, prefix=\"/{{.name}}\", tags=[\"{{.name.Pascal}}\"])"] }
  }
}`)
	commit()
	gitTag(t, repo, "v3.0.0")

	// Cria projeto a partir da v1 (com markers) e adiciona dois endpoints.
	runOK(t, "template", "pull", "file://"+repo, "fastapi-tpl", "--ref", "v1.0.0")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "fastapi-tpl", "loja")
	root := filepath.Join(work, "loja")
	t.Chdir(root)
	runOK(t, "add", "endpoint", "product", "--", "endpoint", "order")

	mainV1 := readFile(t, root, "src/app/main.py")
	if !strings.Contains(mainV1, "# crudding:routes") {
		t.Fatalf("esperava marker na v1:\n%s", mainV1)
	}

	// Update v1.0.0 -> v2.0.0 (markers -> slots): zero conflitos, markers somem!
	u2 := runUpdate(t, "v2.0.0")
	if len(u2.Conflicts) > 0 {
		t.Fatalf("conflitos inesperados v1->v2: %+v", u2.Conflicts)
	}
	mainV2 := readFile(t, root, "src/app/main.py")
	if strings.Contains(mainV2, "# crudding:") {
		t.Fatalf("markers deveriam ter sumido na v2:\n%s", mainV2)
	}
	if !strings.Contains(mainV2, `app.include_router(product_router, prefix="/product")`) ||
		!strings.Contains(mainV2, `app.include_router(order_router, prefix="/order")`) {
		t.Fatalf("rotas perdidas na v2:\n%s", mainV2)
	}

	// Update v2.0.0 -> v3.0.0 (mudança de sintaxe): zero conflitos, rotas migram para api_v2!
	u3 := runUpdate(t, "v3.0.0")
	if len(u3.Conflicts) > 0 {
		t.Fatalf("conflitos inesperados v2->v3: %+v", u3.Conflicts)
	}
	mainV3 := readFile(t, root, "src/app/main.py")
	for _, want := range []string{
		`app = FastAPI(title="API v2 - loja")`,
		`api_v2.include_router(product_router, prefix="/product", tags=["Product"])`,
		`api_v2.include_router(order_router, prefix="/order", tags=["Order"])`,
		`app.include_router(api_v2)`,
	} {
		if !strings.Contains(mainV3, want) {
			t.Fatalf("v3 não contém %q:\n%s", want, mainV3)
		}
	}
}
