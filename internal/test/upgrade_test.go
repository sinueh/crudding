package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
)

// oldProject é um projeto da versão 1 com um endpoint de exemplo e uma cópia
// dele: os moldes ficam em .crudding/item_exemplo e há um comando próprio.
func oldProject(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "meu-modelo")
	view := "export const ItemExemplo = () => <a href={`/${item_exemplo}/${id}`} style={{ color: 'red' }}>{itemExemplo.id}</a>\n"
	files := map[string]string{
		"src/item-exemplo/view.tsx":                        view,
		".crudding/item_exemplo/src/item-exemplo/view.tsx": view,
		"src/pedido/view.tsx":                              "// cópia já editada\n",
		"src/routes.ts": "import { ItemExemplo } from './item-exemplo/view'\nimport { Pedido } from './pedido/view'\n\nexport const routes = {\n" +
			"  'item-exemplo': ItemExemplo,\n  pedido: Pedido,\n}\n",
		"README.md":                         "# Meu modelo\n\nmeu_modelo: rode `crudding add endpoint nota`, que copia `.crudding/item_exemplo/` (veja\n`template_endpoint.files`).\n",
		"notas.md":                          "add endpoint não é daqui\n",
		".crudding/commands/ola.crud":       `{"summary": "oi", "files": [{"from": "a.tmpl", "to": "ola.txt"}]}`,
		".crudding/commands/ola/a.tmpl":     "oi {{.Project.Name}}\n",
		"scripts/run.sh":                    "#!/bin/sh\necho meu-modelo\n",
		"node_modules/x/index.js":           "x\n",
		".env":                              "SENHA=1\n",
		"out/app.log":                       "x\n",
		"src/logo.png":                      "\x89PNG\x00meu-modelo",
		"src/meu_modelo/main.py":            "import meu_modelo\n",
		"src/meu_modelo/sub/vazio/.gitkeep": "",
		manifest.FileName: `{"version": 1, "name": "meu-modelo", "language": "python", "framework": "lambda", "architecture": "custom",
			"endpoints": ["item_exemplo", "pedido"], "ignore": ["*.log"], "files": ["README.md"], "commands": [],
			"template_endpoint": {"name": "item_exemplo", "files": [".crudding/item_exemplo/src/item-exemplo/view.tsx"], "register": ["src/routes.ts"]}}`,
	}
	for rel, content := range files {
		writeFile(t, root, rel, content)
	}
	if err := os.Chmod(filepath.Join(root, "scripts/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// O endpoint de exemplo da versão 1 vira um comando que faz o que
// "add endpoint" fazia.
func TestUpgradeTurnsExampleIntoCommand(t *testing.T) {
	root := oldProject(t)
	if _, err := add(root, "item nota"); err == nil || !strings.Contains(err.Error(), "crudding init") {
		t.Fatalf("add antes de converter: %v", err)
	}
	t.Chdir(root)
	if got := runJSON(t, "init"); len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "crudding add item <nome>") {
		t.Errorf("init = %+v", got)
	}

	readme := readFile(t, root, "README.md")
	for _, want := range []string{"crudding add item nota", "`.crudding/commands/item/`", "`.crudding/commands/item.crud`"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md sem %q:\n%s", want, readme)
		}
	}
	if got := readFile(t, root, "notas.md"); got != "add endpoint não é daqui\n" {
		t.Errorf("notas.md = %q", got)
	}
	if exists(root, ".crudding/item_exemplo") {
		t.Error("os moldes antigos ficaram")
	}

	before := readTree(t, root)
	mustAdd(t, root, "item nota_fiscal")
	want := strings.NewReplacer("item_exemplo", "nota_fiscal", "itemExemplo", "notaFiscal", "ItemExemplo", "NotaFiscal").Replace(readFile(t, root, "src/item-exemplo/view.tsx"))
	if got := readFile(t, root, "src/nota-fiscal/view.tsx"); got != want {
		t.Errorf("view.tsx = %s\nesperado: %s", got, want)
	}
	routes := readFile(t, root, "src/routes.ts")
	if !strings.Contains(routes, "import { NotaFiscal } from './nota-fiscal/view'\n") || !strings.Contains(routes, "  'nota-fiscal': NotaFiscal,\n") {
		t.Errorf("routes.ts = %s", routes)
	}
	mustRemove(t, root, "item nota_fiscal")
	assertSameTree(t, before, readTree(t, root))

	// O exemplo e a cópia que já existia também podem sair, e o exemplo, voltar.
	result := mustRemove(t, root, "item pedido")
	if got := readFile(t, root, "src/routes.ts"); strings.Contains(got, "import { Pedido }") || exists(root, "src/pedido") {
		t.Errorf("remove pedido deixou:\n%s", got)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "src/routes.ts") { // a linha foi editada: sem aspas em pedido
		t.Errorf("remove pedido: avisos = %q", result.Warnings)
	}
	view := readFile(t, root, "src/item-exemplo/view.tsx")
	mustRemove(t, root, "item item_exemplo")
	if got := readFile(t, root, "src/routes.ts"); strings.Contains(got, "xemplo") {
		t.Errorf("remove item_exemplo deixou:\n%s", got)
	}
	mustAdd(t, root, "item item_exemplo")
	if got := readFile(t, root, "src/item-exemplo/view.tsx"); got != view {
		t.Errorf("o exemplo voltou diferente:\n%s", got)
	}
	mustAdd(t, root, "ola") // os comandos próprios continuam
}

// Com o exemplo já removido do projeto, as linhas dele vêm da cópia guardada em
// .crudding/<exemplo>/.
func TestUpgradeWithRemovedExample(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".crudding/tarefa_exemplo/jobs/tarefa_exemplo.py", "def tarefa_exemplo(): ...\n")
	writeFile(t, root, ".crudding/tarefa_exemplo/jobs/__init__.py", "import os\nfrom jobs.tarefa_exemplo import tarefa_exemplo\n\nJOBS = [\n    tarefa_exemplo,\n]\n")
	writeFile(t, root, "jobs/__init__.py", "import os\n\nJOBS = [\n]\n")
	writeFile(t, root, manifest.FileName, `{"version": 1, "name": "x", "endpoints": [],
		"template_endpoint": {"name": "tarefa_exemplo", "files": [".crudding/tarefa_exemplo/jobs/tarefa_exemplo.py"], "register": ["jobs/__init__.py"]}}`)
	if _, err := command.Upgrade(root); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, root, "tarefa limpar")
	want := "import os\nfrom jobs.limpar import limpar\n# crudding:tarefa-1\n\nJOBS = [\n    limpar,\n    # crudding:tarefa-2\n]\n"
	if got := readFile(t, root, "jobs/__init__.py"); got != want {
		t.Errorf("__init__.py = %s", got)
	}
}

func TestUpgradeFailureChangesNothing(t *testing.T) {
	root := oldProject(t)
	if err := os.Remove(filepath.Join(root, ".crudding/item_exemplo/src/item-exemplo/view.tsx")); err != nil {
		t.Fatal(err)
	}
	before := readTree(t, root)
	if _, err := command.Upgrade(root); err == nil || !strings.Contains(err.Error(), "não existe") {
		t.Errorf("Upgrade = %v", err)
	}
	assertSameTree(t, before, readTree(t, root))
}
