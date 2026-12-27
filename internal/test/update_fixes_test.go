package test

import (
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
	config := "import os\n\n# crudding:env\nDEBUG = False\nPORT = 8000\nHOST = '0.0.0.0'\n"
	release(t, repo, commit, "v5", map[string]string{
		"project.crud":                  `{"version": 2, "name": "base-api", "layout": {"a": "a", "b": "b", "config": "config.py"}, "ignore": ["*.log"], "commands": [{"command": "ola", "files": ["ola.txt"]}, {"command": "extra", "files": ["novo/base-api.txt"]}]}`,
		"config.py":                     config,
		".crudding/commands/env.crud":   `{"summary": "env", "args": [{"name": "name", "type": "name"}], "inserts": [{"into": "{{.Layout.config}}", "marker": "# crudding:env", "lines": ["{{.name}} = os.environ['{{.name}}']"]}]}`,
		".crudding/commands/hello.crud": helloRecipe,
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
