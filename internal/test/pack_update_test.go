package test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
)

const terraformPackRecipeV1 = `{
  "summary": "adiciona um módulo Terraform",
  "args": [
    { "name": "module", "type": "name", "choices": ["api_gateway", "lambda", "sqs"] }
  ],
  "files": [
    { "from": "{{.module}}/main.tf.tmpl", "to": "infra/modules/{{.module.Kebab}}/main.tf" },
    { "from": "root.tf.tmpl", "to": "infra/main.tf", "shared": true }
  ],
  "slots": {
    "modules": { "from": "{{.module}}/block.tf.tmpl" }
  }
}`

const terraformPackRecipeV2 = `{
  "summary": "adiciona um módulo Terraform",
  "args": [
    { "name": "module", "type": "name", "choices": ["api_gateway", "lambda", "sqs"] }
  ],
  "files": [
    { "from": "{{.module}}/main.tf.tmpl", "to": "infra/modules/{{.module.Kebab}}/main.tf" },
    { "from": "{{.module}}/outputs.tf.tmpl", "to": "infra/modules/{{.module.Kebab}}/outputs.tf" },
    { "from": "root.tf.tmpl", "to": "infra/main.tf", "shared": true }
  ],
  "slots": {
    "modules": { "from": "{{.module}}/block.tf.tmpl" }
  }
}`

// iacPackRepo cria um repositório git de pacote de comandos (Terraform) com as
// tags v1 e v2, e baixa a v1 no diretório de pacotes dos testes.
func iacPackRepo(t *testing.T) (string, string) {
	t.Helper()
	packsDir := t.TempDir()
	t.Setenv(command.UserDirEnv, packsDir)

	repo, commit := gitRepo(t, map[string]string{
		"terraform.crud":                 terraformPackRecipeV1,
		"terraform/root.tf.tmpl":         "terraform {}\n\n{{slot \"modules\"}}\n",
		"terraform/lambda/main.tf.tmpl":  "resource \"aws_lambda_function\" \"{{.Project.Slug}}\" {\n  runtime = \"nodejs18.x\"\n  handler = \"index.handler\"\n}\n",
		"terraform/lambda/block.tf.tmpl": "module \"lambda\" {\n  source  = \"./modules/lambda\"\n  service = \"{{.Project.Slug}}\"\n}\n",
	})
	gitTag(t, repo, "v1")

	writeFile(t, repo, "terraform.crud", terraformPackRecipeV2)
	writeFile(t, repo, "terraform/lambda/main.tf.tmpl", "resource \"aws_lambda_function\" \"{{.Project.Slug}}\" {\n  runtime = \"nodejs22.x\"\n  handler = \"index.handler\"\n}\n")
	writeFile(t, repo, "terraform/lambda/outputs.tf.tmpl", "output \"lambda_arn\" {\n  value = aws_lambda_function.{{.Project.Slug}}.arn\n}\n")
	writeFile(t, repo, "terraform/lambda/block.tf.tmpl", "module \"lambda\" {\n  source  = \"./modules/lambda\"\n  service = \"{{.Project.Slug}}\"\n  memory  = 256\n}\n")
	commit()
	gitTag(t, repo, "v2")

	runOK(t, "commands", "pull", "file://"+repo, "iac", "--ref", "v1")
	return repo, packsDir
}

// apiTemplateWithInfra cria um template git com v1 e v2 e um projeto derivado
// dele em v1, já pronto para receber comandos do pacote iac.
func apiTemplateWithInfra(t *testing.T) string {
	t.Helper()
	dir := templatesDir(t)
	repo, commit := gitRepo(t, map[string]string{
		"project.crud":  `{"version": 3, "name": "api-padrao", "layout": {}, "commands": []}`,
		"Dockerfile":    "FROM golang:1.26\nWORKDIR /app\n",
		"infra/main.tf": "terraform {}\n",
	})
	gitTag(t, repo, "v1")

	writeFile(t, repo, "Dockerfile", "FROM golang:1.27\nWORKDIR /app\n")
	commit()
	gitTag(t, repo, "v2")

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runOK(t, "template", "pull", "file://"+repo, "api-padrao", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "api-padrao", "pagamentos")
	root := filepath.Join(work, "pagamentos")
	t.Chdir(root)
	return root
}

func TestUpdatePackWithTemplateAndRollback(t *testing.T) {
	_, _ = iacPackRepo(t)
	root := apiTemplateWithInfra(t)

	runOK(t, "add", "terraform", "lambda")
	m := loadProject(t, root)
	if pack, ok := m.Packs["iac"]; !ok || pack.Ref != "v1" || len(pack.Commit) != 40 {
		t.Fatalf("packs = %+v", m.Packs)
	}
	if info := runOK(t, "info"); !strings.Contains(info, "pacote: iac v1 (") {
		t.Errorf("info = %s", info)
	}

	// Customização do usuário na IaC e na API: nenhuma pode ser perdida.
	writeFile(t, root, "infra/modules/lambda/main.tf", readFile(t, root, "infra/modules/lambda/main.tf")+"\n# custom timeout\n")
	writeFile(t, root, "Dockerfile", readFile(t, root, "Dockerfile")+"ENV APP=pagamentos\n")
	before := readTree(t, root)

	// update list --pack iac
	listOut := runOK(t, "update", "list", "--pack", "iac", "--json")
	var listed struct {
		Pack     string `json:"pack"`
		Versions []struct {
			Name    string `json:"name"`
			Current bool   `json:"current"`
			Latest  bool   `json:"latest"`
		} `json:"versions"`
	}
	if err := json.Unmarshal([]byte(listOut), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Pack != "iac" || len(listed.Versions) < 2 {
		t.Fatalf("list = %+v", listed)
	}

	// --dry-run não grava nada.
	dry := runUpdate(t, "--pack", "iac", "--dry-run")
	if !strings.HasPrefix(dry.From, "v1 (") || !strings.HasPrefix(dry.To, "v2 (") || len(dry.Conflicts) != 0 {
		t.Fatalf("dry-run = %+v", dry)
	}
	assertSameTree(t, before, readTree(t, root))

	// Atualiza só o pacote iac para v2.
	got := runUpdate(t, "--pack", "iac", "v2")
	if !strings.HasPrefix(got.To, "v2 (") || len(got.Conflicts) != 0 {
		t.Fatalf("update = %+v", got)
	}
	if !slices.Contains(got.Created, "infra/modules/lambda/outputs.tf") {
		t.Errorf("expected outputs.tf created, got %v", got.Created)
	}
	mainTF := readFile(t, root, "infra/modules/lambda/main.tf")
	if !strings.Contains(mainTF, `runtime = "nodejs22.x"`) || !strings.Contains(mainTF, "# custom timeout") {
		t.Errorf("lambda/main.tf = %s", mainTF)
	}
	rootTF := readFile(t, root, "infra/main.tf")
	if !strings.Contains(rootTF, "memory  = 256") {
		t.Errorf("infra/main.tf = %s", rootTF)
	}
	// O template da API não mudou (segue em v1).
	if docker := readFile(t, root, "Dockerfile"); !strings.Contains(docker, "FROM golang:1.26") {
		t.Errorf("Dockerfile mudou num update de pacote: %s", docker)
	}
	if m = loadProject(t, root); m.Packs["iac"].Ref != "v2" || m.Template.Ref != "v1" {
		t.Fatalf("versions after pack update: template=%+v packs=%+v", m.Template, m.Packs)
	}

	// Rollback desfaz byte a byte o update do pacote.
	rb := runUpdate(t, "rollback")
	if !strings.HasPrefix(rb.To, "v1 (") {
		t.Fatalf("rollback = %+v", rb)
	}
	assertSameTree(t, before, readTree(t, root))
}

func TestUpdateAllTemplateAndPack(t *testing.T) {
	_, _ = iacPackRepo(t)
	root := apiTemplateWithInfra(t)
	runOK(t, "add", "terraform", "lambda")

	writeFile(t, root, "Dockerfile", readFile(t, root, "Dockerfile")+"ENV CUSTOM=1\n")
	writeFile(t, root, "infra/modules/lambda/main.tf", readFile(t, root, "infra/modules/lambda/main.tf")+"# custom\n")

	out := runOK(t, "update", "--all", "--json")
	var all struct {
		Updates []struct {
			Template string `json:"template"`
			Pack     string `json:"pack"`
			To       string `json:"to"`
			UpToDate bool   `json:"up_to_date"`
		} `json:"updates"`
	}
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Updates) != 2 || all.Updates[0].Template != "api-padrao" || all.Updates[1].Pack != "iac" {
		t.Fatalf("updates = %+v", all.Updates)
	}
	if docker := readFile(t, root, "Dockerfile"); !strings.Contains(docker, "FROM golang:1.27") || !strings.Contains(docker, "ENV CUSTOM=1") {
		t.Errorf("Dockerfile = %s", docker)
	}
	if lambda := readFile(t, root, "infra/modules/lambda/main.tf"); !strings.Contains(lambda, "nodejs22.x") || !strings.Contains(lambda, "# custom") {
		t.Errorf("lambda = %s", lambda)
	}
	if outputs := readFile(t, root, "infra/modules/lambda/outputs.tf"); !strings.Contains(outputs, "aws_lambda_function.pagamentos.arn") {
		t.Errorf("outputs.tf = %s", outputs)
	}

	// Rodar de novo: ambos já estão em dia.
	out2 := runOK(t, "update", "--all", "--json")
	var all2 struct {
		Updates []struct {
			UpToDate bool `json:"up_to_date"`
		} `json:"updates"`
	}
	if err := json.Unmarshal([]byte(out2), &all2); err != nil {
		t.Fatal(err)
	}
	for _, u := range all2.Updates {
		if !u.UpToDate {
			t.Errorf("expected up_to_date, got %+v", all2.Updates)
		}
	}

	// Dois rollbacks voltam iac para v1 e depois api-padrao para v1.
	runUpdate(t, "rollback")
	runUpdate(t, "rollback")
	if m := loadProject(t, root); m.Template.Ref != "v1" || m.Packs["iac"].Ref != "v1" {
		t.Fatalf("after double rollback: template=%+v packs=%+v", m.Template, m.Packs)
	}
}

func TestUpdatePackConflictAndForce(t *testing.T) {
	_, _ = iacPackRepo(t)
	root := apiTemplateWithInfra(t)
	runOK(t, "add", "terraform", "lambda")

	// Edita a mesma linha que o pacote v2 muda (conflito) e acrescenta uma linha própria.
	writeFile(t, root, "infra/modules/lambda/main.tf",
		"resource \"aws_lambda_function\" \"pagamentos\" {\n  runtime = \"nodejs20.x\"\n  handler = \"index.handler\"\n  timeout = 30\n}\n")
	before := readTree(t, root)

	if code, _, stderr := runCLI("update", "--pack", "iac", "v2"); code == 0 || !strings.Contains(stderr, "mudaram nos dois lados") {
		t.Fatalf("expected conflict error, code=%d stderr=%s", code, stderr)
	}
	assertSameTree(t, before, readTree(t, root))

	got := runUpdate(t, "--pack", "iac", "v2", "--force")
	if len(got.Conflicts) == 0 {
		t.Fatalf("expected conflict reported on --force, got %+v", got)
	}
	mainTF := readFile(t, root, "infra/modules/lambda/main.tf")
	if !strings.Contains(mainTF, `runtime = "nodejs22.x"`) || !strings.Contains(mainTF, "timeout = 30") {
		t.Errorf("lambda/main.tf after --force = %s", mainTF)
	}
}

func TestUpdatePackOnNewProjectWithoutTemplate(t *testing.T) {
	_, _ = iacPackRepo(t)
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "new", "n:shop", "l:go", "f:gin", "a:layered")
	root := filepath.Join(work, "shop")
	t.Chdir(root)

	writeFile(t, root, "infra/main.tf", "terraform {}\n")
	runOK(t, "add", "terraform", "lambda")
	writeFile(t, root, "infra/modules/lambda/main.tf", readFile(t, root, "infra/modules/lambda/main.tf")+"# kept\n")

	got := runUpdate(t, "--pack", "iac", "v2")
	if !strings.HasPrefix(got.To, "v2 (") || len(got.Conflicts) != 0 {
		t.Fatalf("update = %+v", got)
	}
	mainTF := readFile(t, root, "infra/modules/lambda/main.tf")
	if !strings.Contains(mainTF, `runtime = "nodejs22.x"`) || !strings.Contains(mainTF, "# kept") {
		t.Errorf("lambda/main.tf = %s", mainTF)
	}
	// Remove continua funcionando com o lock atualizado (inclui outputs.tf da v2).
	runOK(t, "remove", "terraform", "lambda")
	if _, err := os.Stat(filepath.Join(root, "infra/modules/lambda/outputs.tf")); !os.IsNotExist(err) {
		t.Errorf("expected outputs.tf removed by crudding remove, err=%v", err)
	}
}

func TestUpdatePackOnInitProjectWithoutLocalPackInstalled(t *testing.T) {
	_, packsDir := iacPackRepo(t)
	root := t.TempDir()
	t.Chdir(root)
	runOK(t, "init")
	writeFile(t, root, "infra/main.tf", "terraform {}\n")
	runOK(t, "add", "terraform", "lambda")

	// Simula outra máquina onde o pacote nunca foi baixado com commands pull.
	if err := os.RemoveAll(packsDir); err != nil {
		t.Fatal(err)
	}

	got := runUpdate(t, "--pack", "iac", "v2")
	if !strings.HasPrefix(got.To, "v2 (") || len(got.Conflicts) != 0 {
		t.Fatalf("update = %+v", got)
	}
	if mainTF := readFile(t, root, "infra/modules/lambda/main.tf"); !strings.Contains(mainTF, `runtime = "nodejs22.x"`) {
		t.Errorf("lambda/main.tf = %s", mainTF)
	}
}
