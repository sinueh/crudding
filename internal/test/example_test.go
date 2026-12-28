package test

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandsCreate(t *testing.T) {
	root := customProject(t, map[string]string{"outro.crud": `{"files": [{"from": "a", "to": "a"}]}`})
	job := "class User:\n    table = f\"{user}s {{user}} {UserRepo}\"\n\ndef userJob(order_user): return USER\n"
	writeFile(t, root, "app/jobs/user.py", job)
	writeFile(t, root, "app/user/__init__.py", "")
	writeFile(t, root, "app/main.py", "from app.jobs.user import User\n\nJOBS = [\n    User,\n]\n")
	writeFile(t, root, "package.json", `{"user": 1}`)
	t.Chdir(filepath.Join(root, "app")) // os caminhos são relativos ao diretório atual
	for _, tc := range []struct{ want, args string }{
		{"uso:", "job user"},
		{"não existe", "job user jobs/nada.py"},
		{"não tem o nome do exemplo", "job user main.py"},
		{"fora do projeto", "job user ../../user"},
		{"inválido", "Job user jobs/user.py"},
		{"snake_case", "job User jobs/user.py"},
		{"já existe", "outro user jobs/user.py"},
	} {
		before := readTree(t, root)
		if tc.want == "fora do projeto" {
			writeFile(t, filepath.Dir(root), "user", "x")
		}
		runFail(t, tc.want, append([]string{"commands", "create"}, strings.Fields(tc.args)...)...)
		assertSameTree(t, before, readTree(t, root))
	}
	result := runJSON(t, "commands", "create", "job", "user", "jobs", "user", "--register", "main.py,../package.json")
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "package.json") { // sem comentários não há marker
		t.Errorf("warnings = %q", result.Warnings)
	}
	before := readTree(t, root)
	runOK(t, "add", "job", "sale_item")
	want := "class SaleItem:\n    table = f\"{sale_item}s {{sale_item}} {SaleItemRepo}\"\n\ndef saleItemJob(order_sale_item): return USER\n"
	if got := readFile(t, root, "app/jobs/sale_item.py"); got != want {
		t.Errorf("sale_item.py = %s", got)
	}
	if !exists(root, "app/sale_item/__init__.py") {
		t.Error("faltou app/sale_item/__init__.py")
	}
	runOK(t, "remove", "job", "sale_item")
	assertSameTree(t, before, readTree(t, root))
	runOK(t, "remove", "job", "user")
	runOK(t, "add", "job", "user")
	if got := readFile(t, root, "app/jobs/user.py"); got != job {
		t.Errorf("user.py voltou diferente:\n%s", got)
	}
}

// Em Python, um __init__.py pai não é apagado no remove se uma subpasta ainda
// guarda código do usuário no próprio __init__.py.
func TestRemoveKeepsParentInitWhenChildInitEdited(t *testing.T) {
	root := customProject(t, map[string]string{
		"job.crud": `{"args": [{"name": "name", "type": "name"}], "packages": ["pkg/sub"], "files": [{"from": "j.tmpl", "to": "pkg/sub/{{.name}}.py"}]}`,
		"job/j.tmpl": "X = 1\n",
	})
	mustAdd(t, root, "job sync")
	writeFile(t, root, "pkg/sub/__init__.py", "# código do usuário\nEXPORTED = True\n")
	mustRemove(t, root, "job sync")
	if !exists(root, "pkg/__init__.py") || !exists(root, "pkg/sub/__init__.py") {
		t.Errorf("__init__.py apagado indevidamente: pkg=%v sub=%v", exists(root, "pkg/__init__.py"), exists(root, "pkg/sub/__init__.py"))
	}
}
