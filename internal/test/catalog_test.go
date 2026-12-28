package test

import (
	"go/format"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
)

// allFields usa todos os tipos de campo.
const allFields = "title:str body:text? amount:int rate:float? price:decimal active:bool day:date? at:datetime code:uuid? category:ref author:owner"

func stackName(config command.Config) string {
	return path.Join(config.Language, config.Runtime, config.Framework, config.Architecture)
}

// Tudo o que os comandos embutidos acrescentam sai com o remove, em qualquer
// stack: o projeto volta byte a byte ao que era, menos as migrações.
func TestBuiltinCommandsRoundTrip(t *testing.T) {
	for _, config := range command.Combinations() {
		t.Run(stackName(config), func(t *testing.T) {
			t.Parallel()
			root := newProject(t, config, "")
			before := readTree(t, root)
			for _, database := range []string{"", "postgres", "mysql", "mongo"} {
				if database != "" {
					mustAdd(t, root, "db "+database)
				}
				mustAdd(t, root, "auth --refresh -- crud category name:str -- crud product "+allFields+" -- crud log_line text:str --protected -- crud note text:str roles:admin -- crud page text:str roles:admin read:public -- crud seat code:str:unique spot:int?:min=3:unique buyer:owner")
				for name, content := range readTree(t, root) {
					if strings.HasSuffix(name, ".go") {
						if formatted, err := format.Source([]byte(content)); err != nil || string(formatted) != content {
							t.Errorf("%s não está no formato do gofmt: %v", name, err)
						}
					}
				}
				for _, line := range []string{"crud product", "crud category", "crud note", "crud page", "crud seat", "crud log_line", "auth"} {
					mustRemove(t, root, line)
				}
				if database != "" {
					mustRemove(t, root, "db")
				}
				after := readTree(t, root)
				maps.DeleteFunc(after, func(name, _ string) bool { return strings.HasPrefix(name, "migrations/") })
				assertSameTree(t, before, after)
				if t.Failed() {
					t.Fatalf("banco %q", database)
				}
			}
		})
	}
}

// As peças rodadas uma a uma dão o mesmo projeto que o crud, que só as compõe.
func TestPiecesEqualCrud(t *testing.T) {
	for _, config := range command.Combinations() {
		t.Run(stackName(config), func(t *testing.T) {
			t.Parallel()
			const fields = " name:str price:decimal"
			whole := readTree(t, newProject(t, config, "db postgres -- crud product"+fields))
			pieces := readTree(t, newProject(t, config, "db postgres -- model product"+fields+" -- migration product -- repository product -- service product -- handler product -- test product"))
			for _, tree := range []map[string]string{whole, pieces} { // só um deles registra o crud
				for name := range tree {
					if name == manifest.FileName || name == manifest.LockFile {
						delete(tree, name)
					}
				}
			}
			assertSameTree(t, whole, pieces)
		})
	}
}

// Um model só com owner, ou só com opcionais sem validação, não sobra import nem
// deixa classe vazia.
func TestModelsWithFewFields(t *testing.T) {
	root := newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "layered"}, "auth -- model cart buyer:owner -- model flag active:bool?")
	for _, name := range []string{"cart", "flag"} {
		if types := readFile(t, root, "internal/types/"+name+".go"); strings.Contains(types, "import") {
			t.Errorf("import sem uso em types/%s.go:\n%s", name, types)
		}
	}
	root = newProject(t, command.Config{Language: "python", Framework: "flask", Architecture: "layered"}, "auth -- model cart buyer:owner")
	if model := readFile(t, root, "src/app/models/cart.py"); strings.Count(model, "BaseModel):\n    pass\n") != 2 {
		t.Errorf("cart.py:\n%s", model)
	}
	root = newProject(t, command.Config{Language: "node", Runtime: "ts", Framework: "raw", Architecture: "layered"}, "auth -- model cart buyer:owner")
	if model := readFile(t, root, "src/models/cart.ts"); strings.Count(model, "z.object({});") != 2 {
		t.Errorf("cart.ts:\n%s", model)
	}
}

// Os imports relativos do Node apontam para arquivos que existem, em qualquer
// arquitetura, e só o TS tem anotações de tipo.
func TestNodeImports(t *testing.T) {
	imports := regexp.MustCompile(`(?:from|import|import\()\s*"(\.[^"]+)\.js"`)
	for _, config := range command.Combinations() {
		if config.Language != "node" || config.Framework != "raw" {
			continue
		}
		t.Run(stackName(config), func(t *testing.T) {
			t.Parallel()
			root := newProject(t, config, "db mysql -- auth --refresh -- crud category name:str -- crud cart_item category:ref buyer:owner")
			for name, content := range readTree(t, root) {
				if path.Ext(name) != "."+config.Runtime {
					continue
				}
				for _, match := range imports.FindAllStringSubmatch(content, -1) {
					if target := path.Join(path.Dir(name), match[1]) + "." + config.Runtime; !exists(root, target) {
						t.Errorf("%s importa %s, que não existe", name, target)
					}
				}
			}
		})
	}
}

// Cada peça traz só o código dela.
func TestPieceBringsOnlyItsCode(t *testing.T) {
	root := newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "layered"}, "")
	before := readTree(t, root)
	result := mustAdd(t, root, "model product name:str")
	if got := strings.Join(result.Created, " "); got != "internal/models/product.go internal/types/product.go" {
		t.Errorf("model criou %q", got)
	}
	after := readTree(t, root)
	for name, content := range before {
		if name != manifest.FileName && name != manifest.LockFile && after[name] != content {
			t.Errorf("model alterou %s", name)
		}
	}
	failAdd(t, root, "handler product", "crudding add service product")
	failAdd(t, root, "service product", "crudding add repository product")
	mustAdd(t, root, "repository product")
	mustAdd(t, root, "service product")
	mustAdd(t, root, "handler product")
	if routes := readFile(t, root, "internal/routes/routes.go"); !strings.Contains(routes, "product") {
		t.Error("handler não registrou as rotas")
	}
}

// Node é só TypeScript: o runtime vem sozinho, e um projeto antigo em JavaScript
// é recusado em vez de ganhar código TS.
func TestNodeIsTypeScript(t *testing.T) {
	root := newProject(t, command.Config{Language: "node", Framework: "express", Architecture: "flat"}, "")
	if m := loadProject(t, root); m.Runtime != "ts" || !exists(root, "tsconfig.json") || !exists(root, "src/main.ts") {
		t.Fatalf("runtime = %q", m.Runtime)
	}
	writeFile(t, root, manifest.FileName, strings.Replace(readFile(t, root, manifest.FileName), `"runtime": "ts"`, `"runtime": "js"`, 1))
	before := readTree(t, root)
	failAdd(t, root, "crud product name:str", `o runtime "js" não é mais suportado em Node (opções: ts)`)
	assertSameTree(t, before, readTree(t, root))
}

func TestBuiltinDependencies(t *testing.T) {
	root := newProject(t, command.Config{Language: "python", Framework: "fastapi", Architecture: "modular"}, "db postgres")
	failAdd(t, root, "crud product name:str category:ref", "crudding add crud category")
	failAdd(t, root, "crud note text:str --protected", "crudding add auth")
	failAdd(t, root, "crud note text:str author:owner", "crudding add auth")
	failAdd(t, root, "crud note text:str read:public", "precisa de --protected ou roles")
	failAdd(t, root, "auth -- crud note text:str author:owner read:public", "não combina com um campo owner")
	failAdd(t, root, "db mysql", "não pode ser usado junto")
	failAdd(t, root, "crud class name:str", "palavra reservada")
	failAdd(t, root, "crud decimal name:str", "quebraria o código gerado")
	for _, table := range []string{"users", "refresh_tokens", "schema_migrations"} {
		failAdd(t, root, "crud "+table+" email:str", "já é usada pelo auth ou pelas migrações")
		failAdd(t, root, "model "+table+" email:str", "já é usada pelo auth ou pelas migrações")
	}
	failAdd(t, root, "crud y name:str roles:", "argumento roles sem valor")
	failAdd(t, root, "crud y name:str roles:,", "não tem nenhum item")
	failAdd(t, root, "base", "já foi executado")
	node := newProject(t, command.Config{Language: "node", Framework: "express", Architecture: "flat"}, "")
	failAdd(t, node, "crud date name:str", "quebraria o código gerado")
	failAdd(t, node, "crud note text:str --protected", "crudding add auth")
	mustAdd(t, root, "crud category name:str -- crud product name:str category:ref")
	failAdd(t, root, "crud product name:str", "crud product já foi executado")
	for line, want := range map[string]string{"crud category": "remove crud product", "model product": "remove crud product", "db": "crudding remove crud category"} {
		name, arg, _ := strings.Cut(line, " ")
		if _, err := command.Remove(root, name, arg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("remove %s: err = %v, esperado algo com %q", line, err, want)
		}
	}
}

func TestDatabasesCoexist(t *testing.T) {
	root := newProject(t, command.Config{Language: "go", Framework: "chi", Architecture: "flat"}, "db mongo -- db postgres")
	compose := readFile(t, root, "docker-compose.yml")
	if !strings.Contains(compose, "postgres") || !strings.Contains(compose, "mongo") {
		t.Errorf("docker-compose.yml:\n%s", compose)
	}
	mustRemove(t, root, "db mongo")
	compose = readFile(t, root, "docker-compose.yml")
	if !strings.Contains(compose, "postgres") || strings.Contains(compose, "mongo") {
		t.Errorf("docker-compose.yml depois do remove:\n%s", compose)
	}
}

func TestNewCleansUpOnFailure(t *testing.T) {
	parent := t.TempDir()
	catalog, err := command.OpenCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	config := command.Config{Name: "demo", Language: "go", Framework: "gin", Architecture: "flat"}
	if _, err := command.New(parent+"/demo", config, catalog, parseSteps(t, "crud a x:str -- nada")); err == nil {
		t.Fatal("New com comando inexistente deveria falhar")
	}
	if exists(parent, "demo") {
		t.Error("New que falhou deixou a pasta")
	}
	writeFile(t, parent, "demo/meu.txt", "x")
	if _, err := command.New(parent+"/demo", config, catalog, nil); err == nil || !strings.Contains(err.Error(), "já existe") {
		t.Errorf("New sobre pasta existente: %v", err)
	}
	if readFile(t, parent, "demo/meu.txt") != "x" {
		t.Error("New mexeu na pasta existente")
	}
}

// O bloco grande do banco fica num arquivo próprio, e não no meio do config.
func TestDatabaseHasItsOwnFile(t *testing.T) {
	for _, config := range []command.Config{goLayered, pythonLayered} {
		root := newProject(t, config, "db postgres")
		file := map[string]string{"go": "internal/config/postgres.go", "python": "src/app/config/postgres.py"}[config.Language]
		if got := readFile(t, root, file); !strings.Contains(got, "schema_migrations") {
			t.Errorf("%s = %s", file, got)
		}
	}
}

// Em Python, um campo com o nome do tipo (date: date | None = None) esconderia o
// tipo dentro da classe: ele vem com outro nome. Os builtins são recusados.
func TestPythonFieldsNamedLikeTypes(t *testing.T) {
	root := newProject(t, command.Config{Language: "python", Framework: "fastapi", Architecture: "flat"}, "model appointment date:date datetime:datetime? day:date")
	model := readFile(t, root, "src/appointment_model.py")
	for _, want := range []string{"from datetime import date as _date, datetime as _datetime\n", "    date: _date | None = None\n", "    day: _date\n", "    datetime: _datetime | None = None\n"} {
		if !strings.Contains(model, want) {
			t.Errorf("sem %q:\n%s", want, model)
		}
	}
	other := newProject(t, command.Config{Language: "python", Framework: "fastapi", Architecture: "flat"}, "model visit day:date")
	if model := readFile(t, other, "src/visit_model.py"); !strings.Contains(model, "from datetime import date\n") || !strings.Contains(model, "day: date\n") {
		t.Errorf("sem campo date, o tipo mudou de nome:\n%s", model)
	}
	for _, name := range []string{"str", "int", "float", "bool"} {
		failAdd(t, root, "model thing "+name+":int", "palavra reservada")
	}
}

// Com o ORM, a DATABASE_URL sem driver (postgresql://, a do .env.example) usa o
// driver instalado: o SQLAlchemy 2.1 escolheria o psycopg 3.
func TestPythonORMUsesInstalledDriver(t *testing.T) {
	for db, want := range map[string]string{"postgres": `url.set(drivername="postgresql+psycopg2")`, "mysql": `url.set(drivername="mysql+pymysql")`} {
		root := newProject(t, command.Config{Language: "python", Framework: "fastapi", Architecture: "flat"}, "db "+db+" orm:sqlalchemy")
		if got := readFile(t, root, "src/config/"+db+".py"); !strings.Contains(got, want) {
			t.Errorf("%s:\n%s", db, got)
		}
	}
}

// Quem herda os campos de outra execução depende dela: sem model order, a
// migration order nem é lida de novo.
func TestInheritedArgsAreADependency(t *testing.T) {
	root := newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "flat"}, "db postgres -- model order total:decimal -- migration order")
	if _, err := command.Remove(root, "model", "order"); err == nil || !strings.Contains(err.Error(), "crudding remove migration order") {
		t.Errorf("remove model order: %v", err)
	}
	mustRemove(t, root, "migration order")
	mustRemove(t, root, "model order")
	// Com os campos dados à migração, sem model, não há de quem depender.
	mustAdd(t, root, "migration audit at:datetime")
}

// Depois de um remove a migração fica; adicionar o crud de novo avisa que a nova
// não muda a tabela.
func TestReAddWarnsAboutKeptMigration(t *testing.T) {
	root := newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "flat"}, "db postgres -- crud supplier name:str")
	if got := mustAdd(t, root, "crud other x:str"); len(got.Warnings) != 0 {
		t.Errorf("avisos sem migração antiga: %q", got.Warnings)
	}
	mustRemove(t, root, "crud supplier")
	got := mustAdd(t, root, "crud supplier name:str phone:str?")
	if !slices.ContainsFunc(got.Warnings, func(w string) bool {
		return strings.HasPrefix(w, "migrations/000001_create_supplier.up.sql já cria a tabela supplier") && strings.Contains(w, "ALTER TABLE")
	}) {
		t.Errorf("avisos = %q", got.Warnings)
	}
}

// glob, nas receitas, não sai do projeto.
func TestGlobStaysInProject(t *testing.T) {
	root := customProject(t, map[string]string{
		"g.crud": `{"args": [{"name": "p"}], "warnings": ["{{range glob .p}}{{.}} {{end}}"], "files": [{"from": "f", "to": "out.txt"}]}`,
		"g/f":    "x",
	})
	writeFile(t, root, "a/x.txt", "x")
	if got := mustAdd(t, root, "g p:a/*.txt"); !slices.Equal(got.Warnings, []string{"a/x.txt"}) {
		t.Errorf("avisos = %q", got.Warnings)
	}
	mustRemove(t, root, "g")
	failAdd(t, root, "g p:../*", "inválido")
}

// O DATETIME do MySQL não guarda o fuso: em Python, o repository grava em UTC e
// lê como UTC. No Postgres (TIMESTAMPTZ) o banco cuida disso.
func TestPythonMySQLDatetimeInUTC(t *testing.T) {
	for db, want := range map[string]bool{"mysql": true, "postgres": false} {
		root := newProject(t, command.Config{Language: "python", Framework: "fastapi", Architecture: "flat"}, "db "+db+" -- crud slot starts:datetime")
		got := readFile(t, root, "src/slot_repository.py")
		if strings.Contains(got, "astimezone(timezone.utc)") != want || strings.Contains(got, "replace(tzinfo=timezone.utc)") != want {
			t.Errorf("%s:\n%s", db, got)
		}
	}
}
