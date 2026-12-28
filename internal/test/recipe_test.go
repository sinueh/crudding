package test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/patch"
)

func TestCustomRecipeRoundTrip(t *testing.T) {
	root := customProject(t, map[string]string{
		"worker.crud": `{
			"args": [{"name": "name", "type": "name"}, {"name": "queue", "default": "padrao"}],
			"files": [{"from": "w.txt.tmpl", "to": "workers/{{.name.Kebab}}/w.txt"}, {"from": "raw.txt", "to": "workers/{{.name}}/raw.txt", "raw": true}],
			"inserts": [{"marker": "# workers", "lines": ["start {{.name.Pascal}}", "  on {{.queue}}"]}],
			"append": [{"into": "deps.txt", "lines": ["redis", "{{.queue}}"]}],
			"merge": [{"into": "conf.json", "value": {"workers": {"{{.name}}": true}}}],
			"routes": ["GET /{{.name.Kebab}}"], "next": ["make run"],
			"warnings": ["cuidado"], "edit": [{"path": "workers/{{.name.Kebab}}/w.txt", "reason": "lógica"}]
		}`,
		"worker/w.txt.tmpl": "{{.name.Camel}} {{.name.Snake}} {{.Project.Name}} {{.queue}}\n",
		"worker/raw.txt":    "{{intacto}}\n",
	})
	writeFile(t, root, "main.txt", "a\n  # workers\nb\n")
	writeFile(t, root, "deps.txt", "flask\n")
	writeFile(t, root, "conf.json", `{"a": "x & y"}`)
	before := readTree(t, root)

	result := mustAdd(t, root, "worker send_mail queue:fila")
	if got := readFile(t, root, "workers/send-mail/w.txt"); got != "sendMail send_mail demo fila\n" {
		t.Errorf("w.txt = %q", got)
	}
	if got := readFile(t, root, "workers/send_mail/raw.txt"); got != "{{intacto}}\n" {
		t.Errorf("raw.txt = %q", got)
	}
	if got := readFile(t, root, "main.txt"); got != "a\n  start SendMail\n    on fila\n  # workers\nb\n" {
		t.Errorf("main.txt = %q", got)
	}
	if got := readFile(t, root, "deps.txt"); got != "flask\nredis\nfila\n" {
		t.Errorf("deps.txt = %q", got)
	}
	if got := readFile(t, root, "conf.json"); !strings.Contains(got, `"send_mail": true`) || !strings.Contains(got, "x & y") {
		t.Errorf("conf.json = %s", got)
	}
	if len(result.Routes) != 1 || result.Routes[0] != "GET /send-mail" || len(result.Edit) != 1 || len(result.Warnings) != 1 {
		t.Errorf("resultado = %+v", result)
	}

	// redis tem dois donos: só sai com o último.
	mustAdd(t, root, "worker other")
	mustRemove(t, root, "worker send_mail")
	if got := readFile(t, root, "deps.txt"); got != "flask\nredis\npadrao\n" {
		t.Errorf("deps.txt com um worker = %q", got)
	}
	// O remove não precisa da receita.
	recipes := map[string]string{}
	for name, content := range before {
		if strings.HasPrefix(name, manifest.CommandsDir) && !strings.HasSuffix(name, "/") {
			recipes[name] = content
		}
	}
	if err := os.RemoveAll(filepath.Join(root, manifest.CommandsDir)); err != nil {
		t.Fatal(err)
	}
	removed := mustRemove(t, root, "worker")
	for name, content := range recipes {
		writeFile(t, root, name, content)
	}
	if len(removed.Warnings) != 0 {
		t.Errorf("avisos = %q", removed.Warnings)
	}
	assertSameTree(t, before, readTree(t, root))
}

// O merge não reescreve o que não é dele, e o remove tira só o que ele pôs.
func TestMergeRoundTrip(t *testing.T) {
	root := customProject(t, map[string]string{
		"dep.crud": `{
			"args": [{"name": "name", "type": "name"}],
			"merge": [{"into": "package.json", "value": {"dependencies": {"{{.name}}": "^1", "shared": "^1", "mine": "^1"}, "extra": {"on": true}}}]
		}`,
		"swap.crud": `{"merge": [{"into": "package.json", "value": {"name": "novo"}}]}`,
	})
	const original = "{\n\t\"name\": \"x\",\n\t\"files\": [\"a\", \"b\"],\n\t\"dependencies\": {\n\t\t\"mine\": \"^1\",\n\t\t\"z\": \"^2\"\n\t}\n}\n"
	writeFile(t, root, "package.json", original)
	mustAdd(t, root, "dep b -- dep c")
	want := "{\n\t\"name\": \"x\",\n\t\"files\": [\"a\", \"b\"],\n\t\"dependencies\": {\n\t\t\"b\": \"^1\",\n\t\t\"c\": \"^1\",\n\t\t\"mine\": \"^1\",\n\t\t\"shared\": \"^1\",\n\t\t\"z\": \"^2\"\n\t},\n\t\"extra\": {\n\t\t\"on\": true\n\t}\n}\n"
	if got := readFile(t, root, "package.json"); got != want {
		t.Errorf("package.json = %s", got)
	}
	mustRemove(t, root, "dep b")
	if got := readFile(t, root, "package.json"); !strings.Contains(got, "shared") || strings.Contains(got, `"b": `) {
		t.Errorf("package.json com um dono = %s", got)
	}
	if removed := mustRemove(t, root, "dep c"); len(removed.Warnings) != 0 || readFile(t, root, "package.json") != original {
		t.Errorf("package.json = %s, avisos = %q", readFile(t, root, "package.json"), removed.Warnings)
	}

	// Um valor que o usuário mudou fica, com aviso; um trocado pelo comando não volta.
	mustAdd(t, root, "dep b -- swap")
	writeFile(t, root, "package.json", strings.Replace(readFile(t, root, "package.json"), `"b": "^1"`, `"b": "^9"`, 1))
	if removed := mustRemove(t, root, "dep b"); len(removed.Warnings) != 1 || !strings.Contains(removed.Warnings[0], "dependencies.b") {
		t.Errorf("avisos = %q", removed.Warnings)
	}
	if removed := mustRemove(t, root, "swap"); len(removed.Warnings) != 1 || !strings.Contains(removed.Warnings[0], "trocou valores") {
		t.Errorf("avisos = %q", removed.Warnings)
	}
}

func TestRecipeArgs(t *testing.T) {
	root := customProject(t, map[string]string{
		"x.crud": `{
			"args": [{"name": "name", "type": "name"}, {"name": "level", "choices": ["low", "high"], "required": true}, {"name": "on", "type": "flag"}, {"name": "tags", "type": "list"}],
			"files": [{"from": "x.tmpl", "to": "{{.name}}.txt"}]
		}`,
		"x/x.tmpl": `{{.level}} {{.on}} {{quoted .tags}}`,
	})
	for line, want := range map[string]string{
		"x a low":                            "low false ",
		"x b level:high --on tags:p,q":       `high true "p", "q"`,
		"x name:c --level=high --tags p":     `high false "p"`,
		"x d low on:false":                   "low false ",
		"x --name e --level low tags:http:x": `low false "http:x"`,
	} {
		result := mustAdd(t, root, line)
		if got := readFile(t, root, result.Created[0]); got != want {
			t.Errorf("%s: %q, esperado %q", line, got, want)
		}
	}
	for line, want := range map[string]string{
		"x":                  "falta o argumento name",
		"x z":                "falta o argumento level",
		"x z medium":         "inválido (use low, high)",
		"x z low sobra":      "argumentos inesperados: sobra",
		"x z low --nada":     "opção desconhecida",
		"x z low nada:1":     "argumento desconhecido",
		"x z low level:high": "mais de uma vez",
		"x z low on:talvez":  "use true ou false",
		"x Z low":            "snake_case",
		"x z --level":        "falta o valor",
		"x z low tags:":      "argumento tags sem valor",
		"x z low --tags=":    "argumento tags sem valor",
		"x z low tags:,":     "não tem nenhum item",
		"x z level:":         "argumento level sem valor",
	} {
		if line == "x z low level:high" {
			want = "argumentos inesperados: low" // level já veio pelo nome
		}
		failAdd(t, root, line, want)
	}
}

func TestUseRequiresConflictsOnce(t *testing.T) {
	file := func(extra string) string {
		return `{` + extra + `"args": [{"name": "name", "type": "name"}], "files": [{"from": "f", "to": "{{.name}}/` + "KIND" + `"}]}`
	}
	recipe := func(kind, extra string) string { return strings.ReplaceAll(file(extra), "KIND", kind) }
	root := customProject(t, map[string]string{
		"part.crud": recipe("part", ""), "part/f": "p",
		"top.crud": recipe("top", `"requires": ["part {{.name}}"],`), "top/f": "t",
		"all.crud": `{"args": [{"name": "name", "type": "name"}], "use": [
			{"command": "part", "args": {"name": "{{.name}}"}}, {"command": "top", "args": {"name": "{{.name}}"}}]}`,
		"anti.crud":   recipe("anti", `"conflicts": ["part {{.name}}"],`),
		"anti/f":      "a",
		"single.crud": `{"once": true, "files": [{"from": "f", "to": "single"}]}`, "single/f": "s",
		"loop.crud": `{"use": [{"command": "loop"}]}`,
	})
	failAdd(t, root, "top a", "crudding add part a")
	failAdd(t, root, "loop", "ciclo")
	mustAdd(t, root, "part a")
	failAdd(t, root, "anti a", "não pode ser usado junto")
	mustAdd(t, root, "anti b -- single")
	failAdd(t, root, "single", "já foi executado")

	// all só executa o que falta, e o remove dele não leva a peça de antes.
	mustAdd(t, root, "all a")
	if _, err := command.Remove(root, "part", "a"); err == nil || !strings.Contains(err.Error(), "remove all a") {
		t.Errorf("remove part a: %v", err)
	}
	mustRemove(t, root, "all a")
	if !exists(root, "a/part") || exists(root, "a/top") {
		t.Error("remove all a deveria tirar só o top")
	}
	mustAdd(t, root, "all c")
	mustRemove(t, root, "all c")
	if exists(root, "c") {
		t.Error("remove all c deixou a pasta c")
	}
	mustAdd(t, root, "part d")
	if _, err := command.Remove(root, "part", ""); err == nil || !strings.Contains(err.Error(), "mais de uma vez") {
		t.Errorf("remove part sem nome: %v", err)
	}
}

func TestBatchRollsBackEverything(t *testing.T) {
	root := newProject(t, command.Config{Language: "go", Framework: "fiber", Architecture: "hexagonal"}, "db postgres")
	failAdd(t, root, "crud a x:str -- crud b y:str a:ref -- crud c z:ref", "crud")
	failAdd(t, root, "auth -- nada", "nada")
	writeFile(t, root, "internal/handlers/a.go", "package handlers\n")
	failAdd(t, root, "crud a x:str", "internal/handlers/a.go já existe")
}

func TestRemoveKeepsUserChanges(t *testing.T) {
	root := newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "layered"}, "crud product name:str")
	const routes = "internal/routes/routes.go"
	content := readFile(t, root, routes)
	line := ""
	for _, candidate := range strings.Split(content, "\n") {
		if strings.Contains(candidate, "product") && strings.Contains(candidate, "POST") {
			line = candidate
		}
	}
	writeFile(t, root, routes, strings.Replace(content, line, line+" // meu", 1))
	changed := readFile(t, root, routes)
	result := mustRemove(t, root, "crud product")
	if !strings.Contains(strings.Join(result.Warnings, "\n"), routes) {
		t.Errorf("avisos = %q, esperado um sobre %s", result.Warnings, routes)
	}
	if got := readFile(t, root, routes); !strings.Contains(got, "// meu") {
		t.Errorf("o bloco alterado foi apagado:\nantes %s\ndepois %s", changed, got)
	}
}

func TestUnsafeRecipesAreRefused(t *testing.T) {
	for name, tc := range map[string]struct{ recipe, args, want string }{
		"fora":          {recipe: `{"files": [{"from": "f", "to": "../fora.txt"}]}`, want: "inválido"},
		"absoluto":      {recipe: `{"files": [{"from": "f", "to": "/tmp/fora.txt"}]}`, want: "inválido"},
		"project.crud":  {recipe: `{"inserts": [{"into": "project.crud", "marker": "x", "lines": ["y"]}]}`, want: "não pode ser alterado"},
		"append":        {recipe: `{"append": [{"into": "../x", "lines": ["y"]}]}`, want: "inválido"},
		"merge":         {recipe: `{"merge": [{"into": "project.crud", "value": {"a": 1}}]}`, want: "não pode ser alterado"},
		"comandos":      {recipe: `{"files": [{"from": "f", "to": ".crudding/commands/x.crud"}]}`, want: "não pode ser alterado"},
		"argumento":     {recipe: `{"args": [{"name": "dir"}], "files": [{"from": "f", "to": "{{.dir}}/x"}]}`, args: " dir:../../fora", want: "inválido"},
		"from":          {recipe: `{"files": [{"from": "../bad.crud", "to": "x"}]}`, want: "inválido"},
		"packages":      {recipe: `{"packages": ["../x"], "files": [{"from": "f", "to": "x"}]}`, want: "inválido"},
		"desconhecido":  {recipe: `{"filez": []}`, want: `unknown field "filez"`},
		"vazia":         {recipe: `{"summary": "x"}`, want: "não faz nada"},
		"sem marker":    {recipe: `{"files": [{"from": "f", "to": "novo"}], "inserts": [{"into": "a.txt", "marker": "# nao", "lines": ["x"]}]}`, want: "não encontrado"},
		"chave errada":  {recipe: `{"files": [{"from": "f", "to": "{{.nada}}"}]}`, want: "nada"},
		"layout errado": {recipe: `{"files": [{"from": "f", "to": "{{.Layout.nada}}"}]}`, want: `acrescente a chave em "layout"`},
	} {
		t.Run(name, func(t *testing.T) {
			root := customProject(t, map[string]string{"bad.crud": tc.recipe, "bad/f": "x"})
			writeFile(t, root, "a.txt", "a\n")
			failAdd(t, root, "bad"+tc.args, tc.want)
			if exists(root, "../fora.txt") {
				t.Error("criou um arquivo fora do projeto")
			}
		})
	}
}

func TestRecipeSymlinksDoNotEscape(t *testing.T) {
	root := customProject(t, map[string]string{"leak.crud": `{"files": [{"from": "link", "to": "vazou.txt"}]}`, "leak/.keep": ""})
	outside := t.TempDir()
	writeFile(t, outside, "segredo.txt", "segredo")
	if err := os.Symlink(filepath.Join(outside, "segredo.txt"), filepath.Join(root, ".crudding/commands/leak/link")); err != nil {
		t.Skipf("symlink indisponível: %v", err)
	}
	failAdd(t, root, "leak", "leak")
}

// O lock pode ter sido editado ou vir de terceiros: o remove não confia nos caminhos
// dele.
func TestRemoveRefusesUnsafeLock(t *testing.T) {
	root := customProject(t, map[string]string{"x.crud": `{"files": [{"from": "f", "to": "x.txt"}]}`, "x/f": "x"})
	mustAdd(t, root, "x")
	writeFile(t, filepath.Dir(root), "vizinho.txt", "fica")
	lock := readFile(t, root, manifest.LockFile)
	for _, rel := range []string{"../vizinho.txt", manifest.LockFile, manifest.FileName} {
		for _, item := range []string{`"%s"`, `{"%s": "compartilhado x"}`, `{"%s": "avulsa x"}`, `{"%s": {}}`} {
			writeFile(t, root, manifest.LockFile, strings.Replace(lock, `"x.txt"`, fmt.Sprintf(item, rel), 1))
			if _, err := command.Remove(root, "x", ""); err == nil || !strings.Contains(err.Error(), manifest.LockFile) {
				t.Errorf("%s em %s: err = %v", rel, item, err)
			}
		}
	}
	if !exists(filepath.Dir(root), "vizinho.txt") {
		t.Error("apagou um arquivo fora do projeto")
	}
}

func TestOldManifestIsRefused(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, manifest.FileName, `{"version": 1, "name": "x", "language": "go", "endpoints": []}`)
	if _, _, err := manifest.Find(root); err == nil || !strings.Contains(err.Error(), "version") && !strings.Contains(err.Error(), "versão") {
		t.Errorf("err = %v", err)
	}
}

func TestRemoveBlockOnlyRemovesFirstMatchingSequence(t *testing.T) {
	content := []byte("a\n}\nb\n  x\n  }\nc\n")
	if got, ok := patch.RemoveMarked(content, 2, patch.Mark("x", "}")); !ok || string(got) != "a\n}\nb\nc\n" {
		t.Fatalf("RemoveMarked = %q, %v", got, ok)
	}
	if _, ok := patch.RemoveMarked(content, 2, patch.Mark("x", "c")); ok {
		t.Fatal("RemoveMarked aceitou linhas que não são seguidas")
	}
}

// Um comando que mais de um usa só sai com o último deles; o que o usuário rodou
// à parte, nunca.
func TestSharedUse(t *testing.T) {
	root := customProject(t, map[string]string{
		"base-kit.crud": `{"once": true, "files": [{"from": "f", "to": "base-kit"}]}`, "base-kit/f": "b",
		"kit.crud": `{"once": true, "requires": ["base-kit"], "use": [{"command": "base-kit"}], "files": [{"from": "f", "to": "kit"}]}`, "kit/f": "k",
		"page.crud": `{"args": [{"name": "name", "type": "name"}], "requires": ["kit"], "use": [{"command": "kit"}], "files": [{"from": "f", "to": "{{.name}}"}]}`, "page/f": "p",
	})
	before := readTree(t, root)
	mustAdd(t, root, "page a -- page b")
	if _, err := command.Remove(root, "kit", ""); err == nil || !strings.Contains(err.Error(), "remove page") {
		t.Errorf("remove kit: %v", err)
	}
	mustRemove(t, root, "page a")
	if !exists(root, "kit") || !exists(root, "base-kit") || exists(root, "a") {
		t.Error("remove page a deveria levar só a página")
	}
	mustRemove(t, root, "page b")
	assertSameTree(t, before, readTree(t, root))

	mustAdd(t, root, "kit -- page a")
	mustRemove(t, root, "page a")
	if !exists(root, "kit") {
		t.Error("remove page a levou o kit que o usuário adicionou")
	}
}

// Um 409 não devolve o texto do banco, que traz nomes de tabelas e constraints.
func TestConflictHidesDatabaseError(t *testing.T) {
	for _, config := range []command.Config{
		{Language: "go", Framework: "gin", Architecture: "flat"},
		{Language: "go", Framework: "fiber", Architecture: "flat"},
		{Language: "go", Framework: "raw", Architecture: "flat"},
		{Language: "python", Framework: "fastapi", Architecture: "flat"},
		{Language: "node", Framework: "express", Architecture: "flat"},
	} {
		t.Run(config.Language+"/"+config.Framework, func(t *testing.T) {
			root := newProject(t, config, "db postgres -- crud product name:str:unique")
			found := false
			for name, content := range readTree(t, root) {
				for line := range strings.Lines(content) {
					if strings.Contains(line, "StatusConflict") && strings.Contains(line, "err.Error()") {
						t.Errorf("%s responde o 409 com o erro do banco: %s", name, strings.TrimSpace(line))
					}
					if strings.Contains(line, "ProductConflictError(str(exc))") || strings.Contains(line, "ConflictError(error.message") {
						t.Errorf("%s leva o erro do banco ao 409: %s", name, strings.TrimSpace(line))
					}
				}
				if strings.Contains(content, "ErrProductConflict.Error()") || strings.Contains(content, "operação recusada pelo banco") {
					found = true
				}
			}
			if !found {
				t.Error("nenhum arquivo tem a mensagem fixa do 409")
			}
		})
	}
}
