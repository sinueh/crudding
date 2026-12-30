package test

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/patch"
)

func storedCommands(t *testing.T, root string) []string {
	t.Helper()
	var saved struct {
		Version  int
		Commands []string
	}
	if err := json.Unmarshal([]byte(readFile(t, root, manifest.FileName)), &saved); err != nil || saved.Version != 3 {
		t.Fatalf("project.crud: versão %d, %v", saved.Version, err)
	}
	return saved.Commands
}

func loadProject(t *testing.T, root string) manifest.Manifest {
	t.Helper()
	m, err := command.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range m.Commands {
		if run.Err != nil {
			t.Fatalf("%s: %v", run.Line, run.Err)
		}
	}
	return m
}

// oldRecord é um registro das versões antigas, que copiava o código inserido.
func oldRecord(t *testing.T, root string, run manifest.Run) map[string]any {
	t.Helper()
	content, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(content, &record); err != nil {
		t.Fatal(err)
	}
	var shared, inserts []map[string]any
	for _, file := range run.Shared {
		initial := map[string]string{"docker-compose.yml": "services:\n\nvolumes:\n", ".env.example": ""}[file.Path]
		if !file.IsInitial(initial) {
			t.Fatalf("conteúdo inicial de %s desconhecido", file.Path)
		}
		shared = append(shared, map[string]any{"path": file.Path, "content": initial})
	}
	for _, insert := range run.Inserts {
		lines, at := patch.FindMarked([]byte(readFile(t, root, insert.Path)), insert.Count, insert.Mark)
		if at < 0 {
			t.Fatalf("%s: linhas de %s não achadas", insert.Path, run.Key())
		}
		inserts = append(inserts, map[string]any{"path": insert.Path, "lines": lines, "each": insert.Each})
	}
	record["shared"], record["inserts"] = shared, inserts
	return record
}

// toOldFormat grava o projeto como as versões antigas: com os registros dentro do
// project.crud ou em .crudding/runs.
func toOldFormat(t *testing.T, root string, inRuns bool) {
	t.Helper()
	m := loadProject(t, root)
	var config map[string]any
	if err := json.Unmarshal([]byte(readFile(t, root, manifest.FileName)), &config); err != nil {
		t.Fatal(err)
	}
	var keys []string
	var all, group []map[string]any
	for _, run := range m.Commands { // as peças vêm antes de quem as usou
		record := oldRecord(t, root, run)
		all, group = append(all, record), append(group, record)
		if !inRuns || run.Line == "" {
			continue
		}
		keys = append(keys, run.Key())
		content, err := json.Marshal(group)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, root, ".crudding/runs/"+strings.ReplaceAll(run.Key(), " ", ".")+".json", string(content))
		group = nil
	}
	config["version"], config["commands"] = 2, any(all)
	if inRuns {
		config["version"], config["commands"] = 3, keys
	}
	content, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, manifest.FileName, string(content))
	if err := os.Remove(filepath.Join(root, manifest.LockFile)); err != nil {
		t.Fatal(err)
	}
}

// O project.crud guarda os comandos como foram digitados; o lock, onde está o que
// eles criaram, sem copiar o código.
func TestManifestKeepsOnlyTheCommands(t *testing.T) {
	root := newProject(t, goLayered, "db postgres -- auth -- crud product name:str -- crud order total:decimal product:ref")
	if got, want := storedCommands(t, root), []string{"base", "db postgres", "auth", "crud product name:str", "crud order total:decimal product:ref"}; !slices.Equal(got, want) {
		t.Errorf("commands = %v", got)
	}
	if content := readFile(t, root, manifest.FileName); strings.Count(content, "\n") > 30 {
		t.Errorf("project.crud = %s", content)
	}
	if entries, err := os.ReadDir(filepath.Join(root, ".crudding")); err != nil || len(entries) != 1 {
		t.Errorf(".crudding = %v, %v", entries, err)
	}
	lock := readFile(t, root, manifest.LockFile)
	for _, want := range []string{
		"  \"model product\": [\n    \"internal/models/product.go\",\n    \"internal/types/product.go\"\n  ],\n",
		"    {\"internal/routes/routes.go\": \"8 linhas ",
		"  \"crud product\": [\n    {\"usa\": [\"model product\", \"migration product\", \"repository product\", \"service product\", \"handler product\", \"test product\"]}\n  ],\n",
	} {
		if !strings.Contains(lock, want) {
			t.Errorf("o lock não tem %q:\n%s", want, lock)
		}
	}
	if strings.Contains(lock, "NewProductHandler") || !json.Valid([]byte(lock)) {
		t.Errorf("lock = %s", lock)
	}
}

// Um projeto sem nada executado não tem lock.
func TestNoLockWithoutCommands(t *testing.T) {
	root := customProject(t, map[string]string{"x.crud": `{"files": [{"from": "f", "to": "x.txt"}]}`, "x/f": "x"})
	mustAdd(t, root, "x")
	if !exists(root, manifest.LockFile) {
		t.Error("falta o lock")
	}
	mustRemove(t, root, "x")
	if exists(root, manifest.LockFile) {
		t.Error("o lock ficou")
	}
}

// Sem o lock, as receitas dão a mesma conta: conferido desfazendo em outra ordem.
func TestLoadWithoutLock(t *testing.T) {
	for _, config := range []command.Config{goLayered, pythonLayered, nodeLayered} {
		t.Run(config.Language, func(t *testing.T) {
			t.Parallel()
			root := newProject(t, config, "")
			before := readTree(t, root)
			mustAdd(t, root, "db postgres -- auth -- crud product name:str -- crud order total:decimal")
			lock := readFile(t, root, manifest.LockFile)
			if err := os.Remove(filepath.Join(root, manifest.LockFile)); err != nil {
				t.Fatal(err)
			}
			mustAdd(t, root, "model extra total:decimal")
			mustRemove(t, root, "model extra")
			if got := readFile(t, root, manifest.LockFile); got != lock {
				t.Errorf("lock refeito:\n%s\noriginal:\n%s", got, lock)
			}
			var kept []string
			for _, run := range loadProject(t, root).Commands {
				kept = append(kept, run.Kept...)
			}
			for name := range readTree(t, root) {
				if strings.HasSuffix(name, ".sql") && !slices.Contains(kept, name) {
					t.Errorf("a migração %s não foi achada: %v", name, kept)
				}
			}
			for _, key := range []string{"crud product", "auth", "crud order", "db postgres"} {
				mustRemove(t, root, key)
			}
			after := readTree(t, root)
			maps.DeleteFunc(after, func(name, _ string) bool { return strings.HasPrefix(name, "migrations") })
			assertSameTree(t, before, after)
		})
	}
}

// Projetos das versões anteriores continuam valendo e são convertidos na primeira
// gravação, sem perder o que só o registro antigo sabia.
func TestManifestConvertsOldRecords(t *testing.T) {
	for _, config := range []command.Config{goLayered, pythonLayered, nodeLayered} {
		for name, inRuns := range map[string]bool{"versão 2": false, "runs": true} {
			t.Run(config.Language+"/"+name, func(t *testing.T) {
				t.Parallel()
				root := newProject(t, config, "db postgres -- crud product name:str -- crud order total:decimal")
				mustRemove(t, root, "test product")
				want := readTree(t, root)
				toOldFormat(t, root, inRuns)
				old := readTree(t, root)
				failAdd(t, root, "crud product name:str", "já foi executado") // ler ou falhar não converte
				assertSameTree(t, old, readTree(t, root))

				mustAdd(t, root, "model extra total:decimal")
				mustRemove(t, root, "model extra")
				got := readTree(t, root)
				if lines := storedCommands(t, root); len(lines) != 4 || lines[2] != "crud product name:str" {
					t.Errorf("commands = %v", lines)
				}
				if m := loadProject(t, root); m.Has("test product") || exists(root, manifest.RunsDir) {
					t.Error("a peça removida voltou, ou sobrou .crudding/runs")
				}
				delete(got, manifest.FileName) // a linha do db sai escrita de outro jeito
				delete(want, manifest.FileName)
				assertSameTree(t, want, got)
				mustRemove(t, root, "crud product")
				mustRemove(t, root, "crud order")
				mustRemove(t, root, "db")
				if exists(root, "docker-compose.yml") {
					t.Error("o docker-compose.yml ficou")
				}
			})
		}
	}
}

func TestOldRecordsInTemplate(t *testing.T) {
	root := newProject(t, goLayered, "db postgres -- crud product name:str")
	toOldFormat(t, root, true)
	templatesDir(t)
	runOK(t, "add", "template", root, "modelo")
	t.Chdir(t.TempDir())
	runOK(t, "template", "use", "modelo", "loja")
	if exists("loja", manifest.RunsDir) {
		t.Error("os registros antigos foram copiados")
	}
	mustRemove(t, "loja", "crud product")
	mustRemove(t, "loja", "db")
	if exists("loja", "docker-compose.yml") {
		t.Error("o docker-compose.yml ficou: o nome do projeto mudou nele e não na conta do que saiu dele")
	}
}

// O que já era do usuário fica, mesmo que um comando também use.
func TestRemoveKeepsWhatWasTheUsers(t *testing.T) {
	root := customProject(t, map[string]string{
		"lib.crud": `{"args": [{"name": "name", "type": "name"}], "append": [{"into": "deps.txt", "lines": ["shared", "{{.name}}"]}],
			"merge": [{"into": "conf.json", "value": {"a": 1, "deep": {"x": "recipe", "y": 2}}}]}`,
	})
	writeFile(t, root, "deps.txt", "mine\nshared\n")
	writeFile(t, root, "conf.json", "{\n  \"a\": 1,\n  \"deep\": {\n    \"z\": 3\n  }\n}\n")
	before := readTree(t, root)

	mustAdd(t, root, "lib one -- lib two")
	toOldFormat(t, root, false) // o registro antigo também sabia
	mustRemove(t, root, "lib two")
	mustRemove(t, root, "lib one")
	assertSameTree(t, before, readTree(t, root))
}

// Uma peça tirada à parte não volta, nem na leitura nem com outro comando.
func TestRemovedPieceStaysRemoved(t *testing.T) {
	root := newProject(t, goLayered, "crud product name:str")
	test := "internal/routes/product_test.go"
	whole := readTree(t, root)
	mustRemove(t, root, "test product")
	if m := loadProject(t, root); m.Has("test product") || exists(root, test) {
		t.Error("test product continua")
	}
	mustAdd(t, root, "crud order total:decimal")
	mustRemove(t, root, "crud order")
	if m := loadProject(t, root); m.Has("test product") {
		t.Error("test product voltou")
	}

	// Posta de volta à parte, é do usuário; e a linha dela fica.
	mustAdd(t, root, "test product")
	if got := storedCommands(t, root); !slices.Contains(got, "test product") || !exists(root, test) {
		t.Errorf("commands = %v", got)
	}
	mustAdd(t, root, "model extra total:decimal")
	mustRemove(t, root, "model extra")
	if got := storedCommands(t, root); !slices.Contains(got, "test product") {
		t.Errorf("commands = %v", got)
	}
	mustRemove(t, root, "test product")
	mustRemove(t, root, "crud product")
	mustAdd(t, root, "crud product name:str")
	assertSameTree(t, whole, readTree(t, root))

	// A peça veio antes do crud: quando ela sai, o crud não a assume.
	root = newProject(t, goLayered, "model product name:str -- crud product")
	_, err := command.Remove(root, "model", "product")
	if err == nil {
		t.Error("removeu um model em uso")
	}
}

func TestPieceRunBeforeIsNotAdopted(t *testing.T) {
	root := customProject(t, map[string]string{
		"part.crud": `{"files": [{"from": "f", "to": "part"}]}`, "part/f": "x",
		"all.crud": `{"use": [{"command": "part"}], "files": [{"from": "f", "to": "all"}]}`, "all/f": "x",
	})
	mustAdd(t, root, "part -- all")
	mustRemove(t, root, "part")
	if m := loadProject(t, root); m.Has("part") {
		t.Errorf("commands = %+v", m.Commands)
	}
	mustAdd(t, root, "part")
	mustRemove(t, root, "all")
	if !exists(root, "part") {
		t.Error("remove all levou o part do usuário")
	}
}

// O remove não depende da receita: ela pode ter sumido ou mudado.
func TestRemoveWithoutRecipe(t *testing.T) {
	recipes := map[string]string{
		"page.crud":       `{"args": [{"name": "name", "type": "name"}], "files": [{"from": "f", "to": "{{.name}}"}, {"from": "a.txt.tmpl", "to": "a.txt", "existing": true}], "slots": {"m": {"lines": ["{{.name}}", "{"]}}}`,
		"page/f":          "p",
		"page/a.txt.tmpl": "{{slot \"m\"}}\n",
		"lib.crud":        `{"append": [{"into": "deps.txt", "lines": ["shared", "lib"]}]}`,
		"top.crud":        `{"use": [{"command": "page", "args": {"name": "inner"}}], "files": [{"from": "f", "to": "top"}]}`, "top/f": "t",
	}
	for name, change := range map[string]map[string]string{
		"apagada": {"page.crud": "", "lib.crud": "", "top.crud": ""},
		"trocada": {
			"page.crud": `{"args": [{"name": "name", "type": "name"}], "files": [{"from": "f", "to": "new/{{.name}}"}, {"from": "a.txt.tmpl", "to": "a.txt", "existing": true}], "slots": {"m": {"lines": ["new"]}}}`,
			"lib.crud":  `{"append": [{"into": "deps.txt", "lines": ["new"]}]}`,
			"top.crud":  `{"use": [{"command": "lib"}], "files": [{"from": "f", "to": "new/top"}]}`,
		},
		"com erro": {"page.crud": `{"args": [{"name": "name", "type": "name"}, {"name": "x", "required": true}], "files": [{"from": "f", "to": "{{.name}}"}]}`, "top.crud": "{"},
	} {
		t.Run(name, func(t *testing.T) {
			root := customProject(t, recipes)
			writeFile(t, root, "deps.txt", "shared\n")
			writeFile(t, root, "a.txt", "")
			before := readTree(t, root)
			mustAdd(t, root, "page a -- page name:b -- top -- lib")
			for rel, content := range change {
				if content == "" {
					if err := os.Remove(filepath.Join(root, ".crudding/commands", rel)); err != nil {
						t.Fatal(err)
					}
					continue
				}
				writeFile(t, root, ".crudding/commands/"+rel, content)
			}
			t.Chdir(root)
			if out := runOK(t, "info"); name != "trocada" && !strings.Contains(out, "page a (a receita não pôde ser lida") {
				t.Errorf("info = %s", out)
			}
			// Outro comando não perde o que está anotado.
			writeFile(t, root, ".crudding/commands/other.crud", `{"files": [{"from": "f", "to": "other"}]}`)
			writeFile(t, root, ".crudding/commands/other/f", "o")
			lock := readFile(t, root, manifest.LockFile)
			mustAdd(t, root, "other")
			mustRemove(t, root, "other")
			if got := readFile(t, root, manifest.LockFile); got != lock {
				t.Errorf("lock:\n%s\nantes:\n%s", got, lock)
			}
			for _, line := range []string{"page a", "top", "lib", "page b"} {
				mustRemove(t, root, line)
			}
			after := readTree(t, root)
			for _, tree := range []map[string]string{before, after} {
				maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasPrefix(name, manifest.CommandsDir) })
			}
			assertSameTree(t, before, after)
		})
	}
}

// Sem a receita e sem o lock não há como saber o que apagar.
func TestRemoveLostCommand(t *testing.T) {
	root := customProject(t, map[string]string{"page.crud": `{"args": [{"name": "name", "type": "name"}], "files": [{"from": "f", "to": "{{.name}}"}]}`, "page/f": "p"})
	mustAdd(t, root, "page a")
	for _, rel := range []string{".crudding/commands/page.crud", manifest.LockFile} {
		if err := os.Remove(filepath.Join(root, rel)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := command.Remove(root, "page", "a"); err == nil || !strings.Contains(err.Error(), "tire a linha") || !exists(root, "a") {
		t.Errorf("err = %v", err)
	}
	writeFile(t, root, ".crudding/commands/other.crud", `{"files": [{"from": "f", "to": "other"}]}`)
	writeFile(t, root, ".crudding/commands/other/f", "o")
	mustAdd(t, root, "other")
	if strings.Contains(readFile(t, root, manifest.LockFile), "page") { // não pode parecer que ele não criou nada
		t.Error("o lock ganhou um registro vazio")
	}
}

// Mudar o layout ou o nome do projeto não muda o que já foi criado.
func TestRemoveAfterEditingProject(t *testing.T) {
	root := newProject(t, goLayered, "")
	before := readTree(t, root)
	mustAdd(t, root, "db postgres -- crud product name:str")
	edit := func(old, text string) {
		t.Helper()
		content := readFile(t, root, manifest.FileName)
		if !strings.Contains(content, old) {
			t.Fatalf("%q não está em %s", old, content)
		}
		writeFile(t, root, manifest.FileName, strings.Replace(content, old, text, 1))
	}
	edit("internal/service/", "internal/services/")
	edit(`"name": "demo"`, `"name": "outro"`)
	mustRemove(t, root, "crud product")
	mustRemove(t, root, "db postgres")
	edit("internal/services/", "internal/service/")
	edit(`"name": "outro"`, `"name": "demo"`)
	after := readTree(t, root)
	maps.DeleteFunc(after, func(name, _ string) bool { return strings.HasPrefix(name, "migrations") })
	assertSameTree(t, before, after)
}

func TestLockDamagedOrMerged(t *testing.T) {
	root := newProject(t, goLayered, "crud product name:str")
	stored, lock := readFile(t, root, manifest.FileName), readFile(t, root, manifest.LockFile)
	mustAdd(t, root, "crud order total:decimal")
	want := readFile(t, root, manifest.LockFile)

	// Um conflito do git: valem as linhas dos dois lados.
	conflict := "<<<<<<< HEAD\n" + want + "=======\n" + strings.Replace(lock, "{\n", "{\n  \"crud cart\": [\n    {\"usa\": [\"model cart\"]}\n  ],\n  \"model cart\": [\n    \"cart.go\"\n  ],\n", 1) + ">>>>>>> outra\n"
	writeFile(t, root, manifest.LockFile, conflict)
	mustAdd(t, root, "model extra total:decimal")
	mustRemove(t, root, "model extra")
	if got := readFile(t, root, manifest.LockFile); got != want {
		t.Errorf("lock = %s\nesperado %s", got, want)
	}

	for _, bad := range []string{"{", "[]", `{"a": {}}`, `{"a": [1]}`, `{"a": [{}]}`, `{"a": [{"a.go": "nada"}]}`, `{"a": [{"a.go": "0 linhas x"}]}`, `{"a": [{"a.go": ["b"]}]}`, `{"a": [{"usa": [1]}]}`} {
		writeFile(t, root, manifest.LockFile, bad)
		failAdd(t, root, "model extra total:decimal", "apague o arquivo")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(want)); err != nil { // um formatador mexeu
		t.Fatal(err)
	}
	writeFile(t, root, manifest.LockFile, compact.String())
	mustAdd(t, root, "model extra total:decimal")
	mustRemove(t, root, "model extra")
	if got := readFile(t, root, manifest.LockFile); got != want {
		t.Errorf("lock = %s", got)
	}
	writeFile(t, root, manifest.LockFile, strings.ReplaceAll(want, "\n", "\r\n")) // autocrlf
	mustRemove(t, root, "crud order")
	if got := readFile(t, root, manifest.FileName); got != stored {
		t.Errorf("project.crud = %s", got)
	}

	// Um ciclo no lock não trava.
	custom := customProject(t, map[string]string{})
	writeFile(t, custom, manifest.FileName, strings.Replace(readFile(t, custom, manifest.FileName), `"commands": []`, `"commands": ["a"]`, 1))
	writeFile(t, custom, manifest.LockFile, `{"a": [{"usa": ["b"]}], "b": [{"usa": ["a", "b", "c"]}]}`)
	if _, err := command.Remove(custom, "a", ""); err != nil {
		t.Error(err)
	}
}

func TestLockRows(t *testing.T) {
	run := manifest.Run{
		Files: []string{"a.go", "usa", "com espaço", "tab\t\"aspas\" <x>"}, Kept: []string{"k"}, Merged: []string{"m"}, Uses: []string{"a b", "c"},
		Shared:  []manifest.Shared{manifest.NewShared("s", "")},
		Inserts: append(append(manifest.NewInserts("i", []string{"x"}, false), manifest.NewInserts("i", []string{"x", "y"}, false)...), manifest.NewInserts("i", []string{"x", "y"}, true)...),
		Merges:  []manifest.Merge{{Path: "j", Value: map[string]any{"a.b": map[string]any{"<tab\t>": "v"}}}},
	}
	var read manifest.Run
	if err := read.SetRows(run.Rows()); err != nil || !reflect.DeepEqual(read, run) {
		t.Errorf("SetRows = %+v, %v\nesperado %+v", read, err, run)
	}
}

func TestCommandLineRoundTrip(t *testing.T) {
	for _, tokens := range [][]string{
		{"crud", "product", "name:str", "price:decimal?"},
		{"page", `title:Olá, "mundo"`, "--protected", `a\b`, "", "x\ny", "ç ã"},
		{"db", "postgres", "--engine=x y"},
	} {
		line := manifest.JoinLine(tokens)
		if got, err := manifest.SplitLine(line); err != nil || !slices.Equal(got, tokens) {
			t.Errorf("%s = %q, %v", line, got, err)
		}
	}
	for _, line := range []string{"", "  ", `x "y`} {
		if got, err := manifest.SplitLine(line); err == nil {
			t.Errorf("SplitLine(%q) = %q", line, got)
		}
	}

	root := customProject(t, map[string]string{
		"page.crud": `{"args": [{"name": "name", "type": "name"}, {"name": "title"}], "append": [{"into": "a.txt", "lines": ["{{.title}}"]}]}`,
	})
	writeFile(t, root, "a.txt", "a\n")
	t.Chdir(root)
	runOK(t, "add", "page", "home", `title:Olá, "mundo"`)
	if got := storedCommands(t, root); !slices.Equal(got, []string{`page home "title:Olá, \"mundo\""`}) {
		t.Errorf("commands = %q", got)
	}
	mustRemove(t, root, "page home")
	if got := readFile(t, root, "a.txt"); got != "a\n" {
		t.Errorf("a.txt = %q", got)
	}
}

// Um merge no git junta as linhas de duas branches, com uma repetida.
func TestCommandsFromTwoBranches(t *testing.T) {
	root := newProject(t, goLayered, "crud product name:str")
	stored := readFile(t, root, manifest.FileName)
	mustAdd(t, root, "crud order total:decimal")
	writeFile(t, root, manifest.FileName, strings.Replace(stored, `"crud product name:str"`, `"crud product name:str", "crud order total:decimal", "crud product name:str"`, 1))
	mustAdd(t, root, "model extra total:decimal")
	if got := storedCommands(t, root); !slices.Equal(got, []string{"base", "crud product name:str", "crud order total:decimal", "model extra total:decimal"}) {
		t.Errorf("commands = %v", got)
	}
}

// Num projeto Python antigo a conexão está no config, e é de lá que as peças novas
// a importam.
func TestPythonDatabaseInConfig(t *testing.T) {
	root := newProject(t, pythonLayered, "db postgres")
	mustAdd(t, root, "crud product name:str")
	if got := readFile(t, root, "src/app/repositories/product_repository.py"); !strings.Contains(got, "from src.app.config.postgres import get_connection") {
		t.Errorf("product_repository.py = %s", got)
	}
	if err := os.Remove(filepath.Join(root, "src/app/config/postgres.py")); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, root, "crud order total:decimal")
	if got := readFile(t, root, "src/app/repositories/order_repository.py"); !strings.Contains(got, "from src.app.config.config import get_connection") {
		t.Errorf("order_repository.py = %s", got)
	}
}
