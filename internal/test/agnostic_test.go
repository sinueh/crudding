package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/project"
	"github.com/sinueh/crudding/internal/template"
)

func TestInitAnyLanguageWithoutStack(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	// Qualquer linguagem válida é aceita no init mesmo sem stack.json no catálogo.
	runOK(t, "init", "n:java-starter", "l:java", "f:spring", "a:layered")
	m, err := manifest.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "java-starter" || m.Language != "java" || m.Framework != "spring" || m.Architecture != "layered" {
		t.Fatalf("manifest = %+v", m)
	}

	// Nome de linguagem inválido continua recusado.
	other := t.TempDir()
	t.Chdir(other)
	runFail(t, "linguagem inválida", "init", "l:Java!")

	// Linguagem conhecida no catálogo continua validando a arquitetura.
	runFail(t, "arquitetura não suportada", "init", "l:go", "a:inexistente")

	// "crudding new" continua exigindo uma stack conhecida (precisa de base).
	runFail(t, "linguagem não suportada", "new", "n:demo", "l:java", "f:spring", "a:layered")
}

func TestLanguageAgnosticJavaProjectLifecycle(t *testing.T) {
	root := filepath.Join(t.TempDir(), "java-starter")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	runOK(t, "init", "n:java-starter", "l:java", "f:spring", "a:layered")

	// Configura o layout do projeto Java no project.crud.
	m, err := manifest.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	m.Layout = map[string]string{
		"entity": "src/main/java/com/acme/javastarter/entity/{{.name.Pascal}}.java",
		"routes": "src/main/java/com/acme/javastarter/Routes.java",
	}
	if err := manifest.Write(root, m); err != nil {
		t.Fatal(err)
	}

	// Arquivo existente no projeto que será gerenciado via slot.
	writeFile(t, root, "src/main/java/com/acme/javastarter/Routes.java", "package com.acme.javastarter;\n\npublic class Routes {\n    public static void register() {\n    }\n}\n")
	writeFile(t, root, "src/main/resources/application.properties", "spring.application.name=java-starter\n")

	// Receita db simples para expor Database=postgres (testa SQL genérico).
	writeFile(t, root, ".crudding/commands/db.crud", `{
  "summary": "ativa postgres no projeto java",
  "once": true,
  "vars": { "Database": "postgres" },
  "append": [{ "into": "src/main/resources/application.properties", "lines": ["spring.datasource.driver-class-name=org.postgresql.Driver"] }]
}`)

	// Receita entity com fields tipados, slots, helpers genéricos e sem nenhum código Go para Java.
	writeFile(t, root, ".crudding/commands/entity.crud", `{
  "summary": "cria entidade Java com campos tipados e migração SQL",
  "args": [
    { "name": "name", "type": "name" },
    { "name": "fields", "type": "fields", "required": true, "refs": "entity" }
  ],
  "files": [
    { "from": "Entity.java.tmpl", "to": "{{.Layout.entity}}" },
    { "from": "Routes.java.tmpl", "to": "{{.Layout.routes}}", "existing": true },
    { "when": "{{eq .fields.Store \"sql\"}}", "from": "migration.up.sql.tmpl", "to": "migrations/{{.Migration}}_create_{{.name}}.up.sql", "keep": true }
  ],
  "slots": {
    "routes": { "lines": ["register(\"{{.name.Kebab}}\", {{.name.Pascal}}.class);"] }
  }
}`)

	writeFile(t, root, ".crudding/commands/entity/Routes.java.tmpl", `package {{replace (trimPrefix .Layout.routes.Dir "src/main/java/") "/" "."}};

public class {{.Layout.routes.Stem}} {
    public static void register() {
        {{slot "routes"}}
    }
}
`)

	writeFile(t, root, ".crudding/commands/entity/Entity.java.tmpl", `{{$types := dict "str" "String" "text" "String" "int" "Integer" "float" "Double" "decimal" "BigDecimal" "bool" "Boolean" "date" "LocalDate" "datetime" "Instant" "uuid" "UUID" "ref" "Long"}}package {{replace (trimPrefix .Layout.entity.Dir "src/main/java/") "/" "."}};

// App: {{.Project.Pascal}} ({{.Project.Snake}} / {{.Project.Camel}})
// File: {{.Layout.entity.Base}} ({{.Layout.entity.Stem}})
public class {{.name.Pascal}} {
    private Long id;
{{- range .fields.List}}
    private {{default "Object" (index $types .Kind)}} {{.Camel}}; // col={{.Column}} kind={{.Kind}} pascal={{.Pascal}}{{if .RefTable}} ref={{pascal .RefTable}}{{end}} sample={{.Sample}}
{{- end}}
{{- if eq .fields.Store "sql"}}
    public static final String INSERT_SQL = {{.fields.SQL.Insert}};
{{- end}}
    public static final String SAMPLE_JSON = {{json .fields.SamplePayload}};
}
`)

	writeFile(t, root, ".crudding/commands/entity/migration.up.sql.tmpl", `{{.fields.CreateTable}}`)

	runOK(t, "add", "db", "--", "entity", "category", "name:str", "--", "entity", "product", "name:str", "price:decimal:min=0", "category:ref")

	productJava := readFile(t, root, "src/main/java/com/acme/javastarter/entity/Product.java")
	for _, want := range []string{
		"package com.acme.javastarter.entity;",
		"// App: JavaStarter (java_starter / javaStarter)",
		"// File: Product.java (Product)",
		"public class Product {",
		"private String name; // col=name kind=str pascal=Name sample=\"sample name\"",
		"private BigDecimal price; // col=price kind=decimal pascal=Price sample=9.99",
		"private Long categoryId; // col=category_id kind=ref pascal=CategoryId ref=Category sample=1",
		`INSERT_SQL = "INSERT INTO \"product\" (\"name\", \"price\", \"category_id\") VALUES ($1, $2, $3) RETURNING \"id\"";`,
	} {
		if !strings.Contains(productJava, want) {
			t.Errorf("Product.java faltou %q:\n%s", want, productJava)
		}
	}

	routesJava := readFile(t, root, "src/main/java/com/acme/javastarter/Routes.java")
	if !strings.Contains(routesJava, `register("category", Category.class);`) || !strings.Contains(routesJava, `register("product", Product.class);`) {
		t.Errorf("Routes.java sem slots:\n%s", routesJava)
	}

	mig := readFile(t, root, "migrations/000002_create_product.up.sql")
	if !strings.Contains(mig, `REFERENCES "category" ("id")`) || !strings.Contains(mig, `CHECK ("price" >= 0)`) {
		t.Errorf("migração inesperada:\n%s", mig)
	}

	// Ref impede remover category antes de product.
	runFail(t, "entity product", "remove", "entity", "category")

	// Round-trip de remove.
	runOK(t, "remove", "entity", "product")
	if exists(root, "src/main/java/com/acme/javastarter/entity/Product.java") {
		t.Error("Product.java deveria ter sido removido")
	}
	routesAfter := readFile(t, root, "src/main/java/com/acme/javastarter/Routes.java")
	if strings.Contains(routesAfter, "Product.class") || !strings.Contains(routesAfter, "Category.class") {
		t.Errorf("Routes.java após remove:\n%s", routesAfter)
	}
}

func TestDeclarativeStackFieldsConfig(t *testing.T) {
	root := filepath.Join(t.TempDir(), "spring-api")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	// stack.json declarativo para Java (em .crudding/commands/) configura tipos,
	// field_case, keywords, clashes e placeholder JDBC "?" sem alterar o binário.
	writeFile(t, root, ".crudding/commands/stack.json", `{
  "name": "java",
  "label": "Java",
  "frameworks": ["spring"],
  "layouts": {
    "layered": {
      "entity": "src/main/java/app/{{.name.Pascal}}.java"
    }
  },
  "fields": {
    "types": {
      "str": "String",
      "text": "String",
      "int": "Integer",
      "decimal": "BigDecimal",
      "ref": "Long"
    },
    "user_type": "UUID",
    "field_case": "camel",
    "keywords": ["class", "package", "interface"],
    "reserved_fields": ["serial_*"],
    "clashes": ["object"],
    "placeholder": {
      "default": "?"
    }
  }
}`)

	writeFile(t, root, ".crudding/commands/db.crud", `{
  "summary": "postgres",
  "once": true,
  "vars": { "Database": "postgres" },
  "append": [{ "into": "src/main/resources/application.properties", "lines": ["spring.datasource.driver-class-name=org.postgresql.Driver"] }]
}`)

	writeFile(t, root, ".crudding/commands/entity.crud", `{
  "summary": "entidade java declarativa",
  "args": [
    { "name": "name", "type": "name" },
    { "name": "fields", "type": "fields", "required": true }
  ],
  "files": [{ "from": "Entity.java.tmpl", "to": "{{.Layout.entity}}" }]
}`)

	writeFile(t, root, ".crudding/commands/entity/Entity.java.tmpl", `public class {{.name.Pascal}} {
{{- range .fields.List}}
    private {{.Type}} {{.Name}};
{{- end}}
    public static final String INSERT = {{.fields.SQL.Insert}};
}
`)

	// init reconhece o stack.json local e já preenche o layout de layered!
	writeFile(t, root, "src/main/resources/application.properties", "spring.application.name=spring-api\n")
	runOK(t, "init", "n:spring-api", "l:java", "f:spring", "a:layered")
	runOK(t, "add", "db")

	// Validações declarativas de keywords, reserved_fields e clashes.
	runFail(t, "palavra reservada", "add", "entity", "class", "title:str")
	runFail(t, "palavra reservada", "add", "entity", "item", "package:str")
	runFail(t, "palavra reservada", "add", "entity", "item", "serial_version:int")
	runFail(t, "quebraria o código gerado", "add", "entity", "object", "title:str")

	// Geração usando types, field_case=camel e placeholder="?" (JDBC).
	runOK(t, "add", "entity", "order_item", "item_name:str", "total_price:decimal")
	got := readFile(t, root, "src/main/java/app/OrderItem.java")
	for _, want := range []string{
		"private String itemName;",
		"private BigDecimal totalPrice;",
		`INSERT = "INSERT INTO \"order_item\" (\"item_name\", \"total_price\") VALUES (?, ?) RETURNING \"id\"";`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("OrderItem.java faltou %q:\n%s", want, got)
		}
	}
}

func TestJavaTemplateRenameAndCommandsCreate(t *testing.T) {
	templatesDir(t)
	source := filepath.Join(t.TempDir(), "java-starter")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(source)

	runOK(t, "init", "n:java-starter", "l:java", "f:spring")
	writeFile(t, source, "pom.xml", "<project><artifactId>java-starter</artifactId></project>\n")
	writeFile(t, source, "src/main/java/com/acme/javastarter/JavaStarterApplication.java", `package com.acme.javastarter;

public class JavaStarterApplication {
    private String javaStarterConfig;
    public static JavaStarterApplication getJavaStarter() { return new JavaStarterApplication(); }
}
`)
	writeFile(t, source, "src/main/java/com/acme/javastarter/service/SampleJobService.java", `package com.acme.javastarter.service;

public class SampleJobService {
    public String run() { return "sample_job"; }
}
`)
	writeFile(t, source, "src/main/java/com/acme/javastarter/Registry.java", `package com.acme.javastarter;

import com.acme.javastarter.service.SampleJobService;

public class Registry {
    public void registerAll() {
        register(new SampleJobService());
    }
}
`)

	// Cria comando a partir do exemplo Java com --register.
	runOK(t, "commands", "create", "job", "sample_job",
		"src/main/java/com/acme/javastarter/service/SampleJobService.java",
		"--register", "src/main/java/com/acme/javastarter/Registry.java")

	// Salva como template e cria um novo projeto "order-service".
	if _, _, err := template.Save(source, "java-starter"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "order-service")
	if _, err := template.Use("java-starter", target, "order-service", []command.Step{{Command: "job", Args: []string{"send_invoice"}}}); err != nil {
		t.Fatalf("Use falhou: %v", err)
	}

	app := readFile(t, target, "src/main/java/com/acme/orderservice/OrderServiceApplication.java")
	for _, want := range []string{
		"package com.acme.orderservice;",
		"public class OrderServiceApplication {",
		"private String orderServiceConfig;",
		"public static OrderServiceApplication getOrderService() { return new OrderServiceApplication(); }",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("OrderServiceApplication.java faltou %q:\n%s", want, app)
		}
	}
	if got := readFile(t, target, "pom.xml"); !strings.Contains(got, "<artifactId>order-service</artifactId>") {
		t.Errorf("pom.xml = %q", got)
	}

	svc := readFile(t, target, "src/main/java/com/acme/orderservice/service/SendInvoiceService.java")
	if !strings.Contains(svc, "package com.acme.orderservice.service;") || !strings.Contains(svc, "public class SendInvoiceService {") {
		t.Errorf("SendInvoiceService.java = %q", svc)
	}
	reg := readFile(t, target, "src/main/java/com/acme/orderservice/Registry.java")
	if !strings.Contains(reg, "import com.acme.orderservice.service.SendInvoiceService;") || !strings.Contains(reg, "register(new SendInvoiceService());") {
		t.Errorf("Registry.java = %q", reg)
	}

	// Remover a cópia funciona no projeto novo.
	t.Chdir(target)
	runOK(t, "remove", "job", "send_invoice")
	if exists(target, "src/main/java/com/acme/orderservice/service/SendInvoiceService.java") {
		t.Error("SendInvoiceService.java deveria ter sido removido")
	}

	// Garante que palavras simples continuam respeitando fronteira de palavra inteira.
	r := project.NewWordReplacer([][2]string{{"api", "loja"}, {"Demo", "LojaApi"}, {"App1", "Shop"}, {"JavaStarter", "OrderService"}, {"javaStarter", "orderService"}})
	if got := r.Replace("fastapi apiKey api/v1 DemoApplication DemoApplicationTests Democracy MyDemo App1Application JavaStarterApplication getJavaStarter javaStarterConfig JavaStarterx"); got != "fastapi apiKey loja/v1 LojaApiApplication LojaApiApplicationTests Democracy MyDemo ShopApplication OrderServiceApplication getOrderService orderServiceConfig JavaStarterx" {
		t.Errorf("WordReplacer = %q", got)
	}
}

func TestSingleWordJavaTemplateRenameAndEmptyLanguageCatalog(t *testing.T) {
	templatesDir(t)
	source := filepath.Join(t.TempDir(), "demo")
	writeFile(t, source, "pom.xml", "<project><artifactId>demo</artifactId></project>\n")
	writeFile(t, source, "src/main/java/com/example/demo/DemoApplication.java", `package com.example.demo;

public class DemoApplication {
    public static void main(String[] args) {
        SpringApplication.run(DemoApplication.class, args);
    }
}
`)
	writeFile(t, source, "src/test/java/com/example/demo/DemoApplicationTests.java", `package com.example.demo;

class DemoApplicationTests {}
`)

	// Template salvo sem project.crud (como um projeto Spring Initializr recém-criado).
	if _, _, err := template.Save(source, "demo"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "loja-api")
	if _, err := template.Use("demo", target, "loja-api", nil); err != nil {
		t.Fatalf("Use falhou: %v", err)
	}

	app := readFile(t, target, "src/main/java/com/example/loja_api/LojaApiApplication.java")
	for _, want := range []string{
		"package com.example.loja_api;",
		"public class LojaApiApplication {",
		"SpringApplication.run(LojaApiApplication.class, args);",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("LojaApiApplication.java faltou %q:\n%s", want, app)
		}
	}
	testFile := readFile(t, target, "src/test/java/com/example/loja_api/LojaApiApplicationTests.java")
	if !strings.Contains(testFile, "class LojaApiApplicationTests {}") {
		t.Errorf("LojaApiApplicationTests.java = %q", testFile)
	}

	// Projeto sem linguagem (language: "") não deve listar comandos restritos a go/node/python.
	t.Chdir(target)
	out := runOK(t, "commands", "--json")
	for _, forbidden := range []string{`"name":"crud"`, `"name":"migration"`, `"name":"auth-migration"`} {
		if strings.Contains(out, forbidden) {
			t.Errorf("commands --json com language vazio não deveria listar %s:\n%s", forbidden, out)
		}
	}
	if !strings.Contains(out, `"name":"compose"`) {
		t.Errorf("commands --json deveria listar compose:\n%s", out)
	}
	runFail(t, "exige uma linguagem definida", "add", "crud", "product", "name:str")

	// Mesmo com .crudding/commands/stack.json presente, comandos do próprio projeto
	// continuam visíveis quando project.crud está com language vazio.
	writeFile(t, target, ".crudding/commands/stack.json", `{"name":"java","label":"Java","frameworks":["spring"],"layouts":{}}`)
	writeFile(t, target, ".crudding/commands/hello.crud", `{"summary":"cria hello","files":[{"from":"hello.tmpl","to":"hello.txt"}]}`)
	writeFile(t, target, ".crudding/commands/hello/hello.tmpl", "hello\n")
	out = runOK(t, "commands", "--json")
	if !strings.Contains(out, `"name":"hello"`) {
		t.Errorf("commands --json deveria listar hello do projeto:\n%s", out)
	}
	runOK(t, "add", "hello")
	if got := readFile(t, target, "hello.txt"); got != "hello\n" {
		t.Errorf("hello.txt = %q", got)
	}
}

func TestModelTemplatesEndWithNewline(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  command.Config
		file string
	}{
		{"go", command.Config{Name: "demo", Language: "go", Framework: "raw", Architecture: "flat"}, "product_model.go"},
		{"python", command.Config{Name: "demo", Language: "python", Framework: "fastapi", Architecture: "flat"}, "src/product_model.py"},
		{"node", command.Config{Name: "demo", Language: "node", Runtime: "ts", Framework: "raw", Architecture: "flat"}, "src/product-model.ts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newProject(t, tc.cfg, "model product name:str price:decimal:min=0")
			got := readFile(t, root, tc.file)
			if !strings.HasSuffix(got, "\n") {
				t.Errorf("%s não termina com quebra de linha:\n%q", tc.file, got)
			}
		})
	}
}

func TestStackJSONValidationAndProjectStacksVisibility(t *testing.T) {
	root := filepath.Join(t.TempDir(), "java-app")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	runOK(t, "init", "n:java-app", "l:java", "f:spring", "a:layered")

	// JSON malformado deve retornar erro explícito, não ser ignorado.
	writeFile(t, root, ".crudding/commands/stack.json", `{quebrado`)
	runFail(t, "stack.json", "stacks", "--json")
	runFail(t, "stack.json", "commands", "--json")

	// Campo "language" em vez de "name" deve orientar a usar "name".
	writeFile(t, root, ".crudding/commands/stack.json", `{"language":"java","frameworks":["spring"],"layouts":{}}`)
	runFail(t, `use "name"`, "stacks", "--json")

	// Tipo errado em initialisms (array em vez de objeto) deve falhar explicitamente.
	writeFile(t, root, ".crudding/commands/stack.json", `{"name":"java","frameworks":["spring"],"layouts":{},"fields":{"initialisms":["ID"]}}`)
	runFail(t, "stack.json", "stacks", "--json")

	// stack.json válido no projeto deve aparecer em "crudding stacks --json".
	writeFile(t, root, ".crudding/commands/stack.json", `{"name":"java","label":"Java","frameworks":["spring"],"layouts":{"layered":{"entity":"src/{{.name.Pascal}}.java"}}}`)
	out := runOK(t, "stacks", "--json")
	if !strings.Contains(out, `"language":"java"`) || !strings.Contains(out, `"spring"`) {
		t.Errorf("stacks --json deveria listar a stack local java:\n%s", out)
	}

	// Em projeto sem comandos disponíveis (sem catálogo padrão), "crudding commands" mostra mensagem clara.
	t.Setenv(command.DefaultDirEnv, "")
	t.Setenv(command.DefaultRepoBaseEnv, "off")
	t.Setenv(command.UserDirEnv, t.TempDir())
	got := runOK(t, "commands")
	if !strings.Contains(got, "nenhum comando disponível") {
		t.Errorf("commands vazio deveria avisar claramente:\n%s", got)
	}
	if help := runOK(t, "commands", "create", "--help"); !strings.Contains(help, "crudding commands create") {
		t.Errorf("commands create --help deveria exibir ajuda:\n%s", help)
	}
}

func TestCommandsCreateReplacesSimplePlurals(t *testing.T) {
	root := filepath.Join(t.TempDir(), "go-custom")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	runOK(t, "init", "n:go-custom", "l:go", "f:raw", "a:flat")
	writeFile(t, root, "go.mod", "module go-custom\n\ngo 1.27\n")
	writeFile(t, root, "tasks/sample_task.go", `package tasks

func listSampleTasks() string { return "/api/sample-tasks" }
func sampleTasksetup() string { return "keep" }
`)

	runOK(t, "commands", "create", "task", "sample_task", "tasks/sample_task.go")
	runOK(t, "add", "task", "audit_log")

	got := readFile(t, root, "tasks/audit_log.go")
	if !strings.Contains(got, "func listAuditLogs()") || !strings.Contains(got, `"/api/audit-logs"`) {
		t.Errorf("plurais simples deveriam ser substituídos:\n%s", got)
	}
	if !strings.Contains(got, "func sampleTasksetup()") {
		t.Errorf("sufixo não-plural não deveria ser substituído:\n%s", got)
	}
}

func TestCommandsOutsideProjectListsPackRecipesWithoutStackJSON(t *testing.T) {
	packsDir := t.TempDir()
	t.Setenv(command.DefaultDirEnv, "")
	t.Setenv(command.DefaultRepoBaseEnv, "off")
	t.Setenv(command.UserDirEnv, packsDir)

	// Pacote com receita restrita a python, mas sem stack.json.
	writeFile(t, packsDir, "py-ops/audit.crud", `{"summary":"auditoria","languages":["python"],"files":[{"from":"audit.py.tmpl","to":"audit.py"}]}`)
	writeFile(t, packsDir, "py-ops/audit/audit.py.tmpl", "AUDIT = True\n")

	t.Chdir(t.TempDir())
	out := runOK(t, "commands", "--json")
	if !strings.Contains(out, `"name":"audit"`) || !strings.Contains(out, `"language":"python"`) {
		t.Errorf("commands --json fora de projeto deveria listar audit para python:\n%s", out)
	}
}

func TestUpgradeV1WarnsWhenTemplateEndpointMissingFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "v1-nofiles")
	writeFile(t, root, "project.crud", `{"version":1,"name":"demo","language":"java","framework":"spring","template_endpoint":{"name":"sample_task"}}`)
	t.Chdir(root)
	got := runJSON(t, "init")
	if len(got.Warnings) == 0 || !strings.Contains(got.Warnings[0], "template_endpoint") {
		t.Errorf("esperava aviso de template_endpoint sem files, veio: %+v", got.Warnings)
	}
}

func TestRollbackWarnsOnPlainSQLMigration(t *testing.T) {
	templatesDir(t)
	repo, commit := gitRepo(t, map[string]string{
		"project.crud": `{"version":3,"name":"demo","language":"python","framework":"raw","architecture":"flat","layout":{},"commands":[]}`,
		"app.py":       "VERSION = 1\n",
	})
	gitTag(t, repo, "v1")

	runOK(t, "template", "pull", "file://"+repo, "plain-mig")
	projParent := t.TempDir()
	t.Chdir(projParent)
	runOK(t, "template", "use", "plain-mig", "app-proj")
	proj := filepath.Join(projParent, "app-proj")

	writeFile(t, repo, "migrations/000001_events.sql", "CREATE TABLE events (id INT);\n")
	writeFile(t, repo, "migrations/000001_events.down.sql", "DROP TABLE events;\n")
	commit()
	gitTag(t, repo, "v2")

	t.Chdir(proj)
	runOK(t, "update")
	rb := runJSON(t, "update", "rollback")
	if len(rb.Warnings) == 0 || !strings.Contains(rb.Warnings[0], "migrations/000001_events.sql") || !strings.Contains(rb.Warnings[0], "000001_events.down.sql") {
		t.Errorf("rollback deveria avisar sobre 000001_events.sql e .down.sql, veio: %+v", rb.Warnings)
	}
}

func TestCommandsCreateMultipleRegistersDistinctSlots(t *testing.T) {
	root := filepath.Join(t.TempDir(), "actix-starter")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	runOK(t, "init", "n:actix-starter", "l:rust", "f:actix", "a:layered")
	writeFile(t, root, "src/handlers/sample_item.rs", `use actix_web::{get, HttpResponse};

#[get("/api/sample-items")]
pub async fn list_sample_items() -> HttpResponse {
    HttpResponse::Ok().finish()
}
`)
	writeFile(t, root, "src/handlers/mod.rs", "pub mod sample_item;\n")
	writeFile(t, root, "src/routes.rs", `use actix_web::web;

pub fn configure(cfg: &mut web::ServiceConfig) {
    cfg.service(crate::handlers::sample_item::list_sample_items);
}
`)

	runOK(t, "commands", "create", "handler", "sample_item",
		"src/handlers/sample_item.rs",
		"--register", "src/handlers/mod.rs",
		"--register", "src/routes.rs")

	// Os arquivos originais não podem ter sido corrompidos por colisão de slots.
	if got := readFile(t, root, "src/handlers/mod.rs"); !strings.Contains(got, "pub mod sample_item;") || strings.Contains(got, "cfg.service") {
		t.Fatalf("mod.rs corrompido após commands create:\n%s", got)
	}
	if got := readFile(t, root, "src/routes.rs"); !strings.Contains(got, "cfg.service(crate::handlers::sample_item::list_sample_items);") || strings.Contains(got, "pub mod") {
		t.Fatalf("routes.rs corrompido após commands create:\n%s", got)
	}

	// Adicionar nova cópia deve registrar corretamente nos dois arquivos.
	runOK(t, "add", "handler", "invoice")
	modRS := readFile(t, root, "src/handlers/mod.rs")
	if !strings.Contains(modRS, "pub mod sample_item;") || !strings.Contains(modRS, "pub mod invoice;") || strings.Contains(modRS, "cfg.service") {
		t.Errorf("mod.rs após add invoice:\n%s", modRS)
	}
	routesRS := readFile(t, root, "src/routes.rs")
	if !strings.Contains(routesRS, "cfg.service(crate::handlers::sample_item::list_sample_items);") || !strings.Contains(routesRS, "cfg.service(crate::handlers::invoice::list_invoices);") {
		t.Errorf("routes.rs após add invoice:\n%s", routesRS)
	}
	invoiceRS := readFile(t, root, "src/handlers/invoice.rs")
	if !strings.Contains(invoiceRS, `#[get("/api/invoices")]`) || !strings.Contains(invoiceRS, "pub async fn list_invoices()") {
		t.Errorf("invoice.rs inesperado:\n%s", invoiceRS)
	}

	// Remover a cópia limpa ambos os arquivos mantendo sample_item.
	runOK(t, "remove", "handler", "invoice")
	if got := readFile(t, root, "src/handlers/mod.rs"); strings.Contains(got, "invoice") || !strings.Contains(got, "pub mod sample_item;") {
		t.Errorf("mod.rs após remove invoice:\n%s", got)
	}
	if got := readFile(t, root, "src/routes.rs"); strings.Contains(got, "invoice") || !strings.Contains(got, "list_sample_items") {
		t.Errorf("routes.rs após remove invoice:\n%s", got)
	}
}

func TestDeclarativeLockfilesMigrationsDirIgnoreAndReservedNames(t *testing.T) {
	templatesDir(t)
	repo, commit := gitRepo(t, map[string]string{
		"project.crud": `{"version":3,"name":"blood-starter","language":"blood","framework":"blood-http","architecture":"layered","layout":{},"commands":[]}`,
		".crudding/commands/stack.json": `{
  "name": "blood",
  "label": "Blood",
  "frameworks": ["blood-http"],
  "databases": ["postgres", "sqlite"],
  "migrations_dir": "db/migrate",
  "lockfiles": { "blood.lock": "blood lock" },
  "ignore": ["target"],
  "reserved_names": ["core"],
  "layouts": { "layered": {} }
}`,
		"blood.lock":                        "# lock v1\n",
		"target/build.artifact":             "ignored\n",
		"db/migrate/V000001__init.sql":      "CREATE TABLE init (id INT);\n",
		"src/main.blood":                    "namespace blood_starter\n",
	})
	gitTag(t, repo, "v1")

	runOK(t, "template", "pull", "file://"+repo, "blood-tpl")
	parent := t.TempDir()
	t.Chdir(parent)
	runOK(t, "template", "use", "blood-tpl", "loja-blood")
	proj := filepath.Join(parent, "loja-blood")

	// "ignore": ["target"] no stack.json não deve copiar target/.
	if exists(proj, "target/build.artifact") {
		t.Fatal("target/build.artifact deveria ter sido ignorado via stack.json.ignore")
	}

	// Projeto modifica blood.lock e adiciona migração V000002.
	writeFile(t, proj, "blood.lock", "# lock projeto\n")
	writeFile(t, proj, "db/migrate/V000002__product.sql", "CREATE TABLE product (id INT);\n")

	// Template v2 altera blood.lock e adiciona migração V000002 (deve renumerar para V000003!).
	writeFile(t, repo, "blood.lock", "# lock template v2\n")
	writeFile(t, repo, "db/migrate/V000002__audit.sql", "CREATE TABLE audit (id INT);\n")
	commit()
	gitTag(t, repo, "v2")

	t.Chdir(proj)
	up := runJSON(t, "update")
	if got := readFile(t, proj, "blood.lock"); got != "# lock projeto\n" {
		t.Errorf("blood.lock deveria ter ficado o do projeto: %q", got)
	}
	if !exists(proj, "db/migrate/V000003__audit.sql") {
		t.Errorf("migração Flyway em db/migrate deveria ter sido renumerada para V000003__audit.sql")
	}
	joinedWarnings := strings.Join(up.Warnings, "\n")
	if !strings.Contains(joinedWarnings, "blood lock") {
		t.Errorf("esperava aviso de lockfile 'blood lock', veio: %s", joinedWarnings)
	}
	if !strings.Contains(joinedWarnings, "db/migrate/V000003__audit") {
		t.Errorf("esperava aviso de renumeração em db/migrate, veio: %s", joinedWarnings)
	}

	// Rollback deve avisar sobre db/migrate/V000003__audit.sql apagada.
	rb := runJSON(t, "update", "rollback")
	if len(rb.Warnings) == 0 || !strings.Contains(rb.Warnings[0], "db/migrate/V000003__audit.sql") {
		t.Errorf("rollback deveria avisar sobre db/migrate/V000003__audit.sql, veio: %+v", rb.Warnings)
	}

	// reserved_names no stack.json dispara aviso quando o template se chama "core".
	coreSrc := filepath.Join(t.TempDir(), "core")
	writeFile(t, coreSrc, "project.crud", `{"version":3,"name":"core","language":"blood","framework":"blood-http","layout":{},"commands":[]}`)
	writeFile(t, coreSrc, ".crudding/commands/stack.json", `{"name":"blood","label":"Blood","frameworks":["blood-http"],"reserved_names":["core"],"layouts":{}}`)
	writeFile(t, coreSrc, "src/main.blood", "namespace core\n")
	runOK(t, "add", "template", coreSrc, "core")
	outParent := t.TempDir()
	t.Chdir(outParent)
	used := runJSON(t, "template", "use", "core", "minha-api")
	if !strings.Contains(strings.Join(used.Warnings, "\n"), "identificador comum da stack") {
		t.Errorf("esperava aviso de reserved_names para 'core', veio: %+v", used.Warnings)
	}
}
