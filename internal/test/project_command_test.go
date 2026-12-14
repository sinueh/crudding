package test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/cli"
	"github.com/sinueh/crudding/internal/generator/common"
	"github.com/sinueh/crudding/internal/manifest"
)

const workerRecipe = `{
  "summary": "cria um worker de fila",
  "args": [
    { "name": "name", "type": "name", "help": "nome do worker" },
    { "name": "queue", "default": "default", "help": "fila consumida" }
  ],
  "files": [
    { "from": "worker.go.tmpl", "to": "internal/workers/{{.name.Snake}}/worker.go" }
  ],
  "inserts": [
    { "marker": "// crudding:workers", "lines": ["\"{{.name.Kebab}}:{{.queue}}\","] }
  ],
  "append": [
    { "into": "go.mod", "lines": ["// workers: {{.Project.ProjectName}}"] }
  ],
  "next": ["go build ./internal/workers/{{.name}}"]
}
`

const workerTemplate = `package {{.name.Snake}}

// {{.name.Pascal}} consome a fila {{.queue}} do projeto {{.Project.ProjectName}}.
func {{.name.Pascal}}() string { return "{{.queue}}" }
`

const workerRegistry = `package workers

var All = []string{
	// crudding:workers
}
`

// setupCommandProject gera um projeto Go com a receita worker e um arquivo
// com o marker (listado em files, para o insert sem into achá-lo).
func setupCommandProject(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	chdirTemp(t, tmp)
	runOK(t, "new", "n:meu-app", "l:go", "f:gin", "a:layered")
	root := filepath.Join(tmp, "meu-app")
	chdirTemp(t, root)

	writeFile(t, root, ".crudding/commands/worker.crud", workerRecipe)
	writeFile(t, root, ".crudding/commands/worker/worker.go.tmpl", workerTemplate)
	writeFile(t, root, "internal/workers/registry.go", workerRegistry)
	m, err := manifest.Read(filepath.Join(root, manifest.FileName))
	if err != nil {
		t.Fatal(err)
	}
	m.Files = append(m.Files, "internal/workers/registry.go")
	if err := manifest.Write(root, m); err != nil {
		t.Fatal(err)
	}
	return root
}

func runCLI(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := cli.Run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func runOK(t *testing.T, args ...string) string {
	t.Helper()
	code, stdout, stderr := runCLI(args...)
	if code != 0 {
		t.Fatalf("Run(%v) exit code = %d, stderr = %q", args, code, stderr)
	}
	return stdout
}

func runFail(t *testing.T, wantErr string, args ...string) {
	t.Helper()
	code, _, stderr := runCLI(args...)
	if code != 1 {
		t.Fatalf("Run(%v) exit code = %d, want 1 (stderr = %q)", args, code, stderr)
	}
	if !strings.Contains(stderr, wantErr) {
		t.Fatalf("Run(%v) stderr = %q, want %q", args, stderr, wantErr)
	}
}

func TestProjectCommandAddAndRemove(t *testing.T) {
	root := setupCommandProject(t)

	out := runOK(t, "add", "worker", "email_sender", "queue:emails")
	if !strings.Contains(out, "worker email_sender executado.") || !strings.Contains(out, "go build ./internal/workers/email_sender") {
		t.Fatalf("stdout = %q", out)
	}
	worker := readFile(t, root, "internal/workers/email_sender/worker.go")
	for _, want := range []string{"package email_sender", "func EmailSender()", `return "emails"`, "projeto meu-app"} {
		if !strings.Contains(worker, want) {
			t.Fatalf("worker.go = %q, missing %q", worker, want)
		}
	}
	if registry := readFile(t, root, "internal/workers/registry.go"); !strings.Contains(registry, "\t\"email-sender:emails\",\n\t// crudding:workers") {
		t.Fatalf("registry.go = %q, want the line indented right before the marker", registry)
	}
	if goMod := readFile(t, root, "go.mod"); !strings.Contains(goMod, "// workers: meu-app") {
		t.Fatalf("go.mod = %q, missing appended line", goMod)
	}

	m, err := manifest.Read(filepath.Join(root, manifest.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Commands) != 1 {
		t.Fatalf("Commands = %+v, want 1 run", m.Commands)
	}
	run := m.Commands[0]
	if run.Command != "worker" || run.Name != "email_sender" || run.Args["queue"] != "emails" {
		t.Fatalf("run = %+v", run)
	}
	if !slices.Equal(run.Files, []string{"internal/workers/email_sender/worker.go"}) || !slices.Equal(run.Directories, []string{"internal/workers/email_sender"}) {
		t.Fatalf("run files/directories = %v / %v", run.Files, run.Directories)
	}
	if len(run.Inserts) != 1 || run.Inserts[0].Path != "internal/workers/registry.go" || !slices.Equal(run.Edited, []string{"go.mod"}) {
		t.Fatalf("run inserts/edited = %+v / %v", run.Inserts, run.Edited)
	}
	if !slices.Contains(m.Files, "internal/workers/email_sender/worker.go") {
		t.Fatalf("manifest files missing the created worker: %v", m.Files)
	}

	runFail(t, "já foi executado", "add", "worker", "email_sender")
	runOK(t, "add", "worker", "report")
	if registry := readFile(t, root, "internal/workers/registry.go"); !strings.Contains(registry, `"report:default",`) {
		t.Fatalf("registry.go = %q, missing default queue", registry)
	}

	if listing := runOK(t, "commands"); !strings.Contains(listing, "crudding add worker <name> [queue:<valor>]") || !strings.Contains(listing, "executado: email_sender, report") {
		t.Fatalf("commands = %q", listing)
	}

	runFail(t, "informe qual remover", "remove", "worker")
	out = runOK(t, "remove", "worker", "email_sender")
	if !strings.Contains(out, "go.mod foi alterado por append/merge") {
		t.Fatalf("remove stdout = %q, missing go.mod warning", out)
	}
	if _, err := os.Stat(filepath.Join(root, "internal/workers/email_sender")); !os.IsNotExist(err) {
		t.Fatalf("worker directory still exists (err = %v)", err)
	}
	registry := readFile(t, root, "internal/workers/registry.go")
	if strings.Contains(registry, "email-sender") || !strings.Contains(registry, `"report:default",`) || !strings.Contains(registry, "// crudding:workers") {
		t.Fatalf("registry.go after remove = %q", registry)
	}

	runOK(t, "remove", "worker") // a única execução que sobrou
	if registry := readFile(t, root, "internal/workers/registry.go"); registry != workerRegistry {
		t.Fatalf("registry.go = %q, want the original content", registry)
	}
	m, _ = manifest.Read(filepath.Join(root, manifest.FileName))
	if len(m.Commands) != 0 || slices.ContainsFunc(m.Files, func(f string) bool { return strings.Contains(f, "email_sender") || strings.Contains(f, "report") }) {
		t.Fatalf("manifest after remove: commands = %+v, files = %v", m.Commands, m.Files)
	}
	runFail(t, "nenhuma execução de worker", "remove", "worker")
}

func TestProjectCommandArgsAndHelp(t *testing.T) {
	setupCommandProject(t)

	help := runOK(t, "add", "worker", "--help")
	for _, want := range []string{"cria um worker de fila", "crudding add worker <name> [queue:<valor>] [--json]", "crudding remove worker <name>", "padrão: default"} {
		if !strings.Contains(help, want) {
			t.Fatalf("help = %q, missing %q", help, want)
		}
	}
	runFail(t, "falta o argumento name", "add", "worker")
	runFail(t, "snake_case", "add", "worker", "Bad-Name")
	runFail(t, `argumento desconhecido "colour"`, "add", "worker", "x", "colour:red")
	runFail(t, "argumentos inesperados", "add", "worker", "a", "b", "c")

	code, out, stderr := runCLI("add", "worker", "mailer", "--json")
	if code != 0 {
		t.Fatalf("--json exit code = %d, stderr = %q", code, stderr)
	}
	var report struct {
		Command string   `json:"command"`
		Created []string `json:"created"`
		Next    []string `json:"next"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("stdout is not a single JSON object: %v\n%s", err, out)
	}
	if report.Command != "add worker" || !slices.Equal(report.Created, []string{"internal/workers/mailer/worker.go"}) || len(report.Next) != 1 {
		t.Fatalf("report = %+v", report)
	}

	if code, _, stderr := runCLI("add", "nothing-here"); code != 2 || !strings.Contains(stderr, "comando desconhecido") {
		t.Fatalf("unknown project command: code = %d, stderr = %q", code, stderr)
	}
}

func TestProjectCommandOnceAndBuiltins(t *testing.T) {
	root := setupCommandProject(t)
	writeFile(t, root, ".crudding/commands/cors.crud", `{
  "summary": "libera CORS",
  "once": true,
  "inserts": [{ "into": "internal/workers/registry.go", "marker": "// crudding:workers", "lines": ["\"cors\","] }]
}`)
	writeFile(t, root, ".crudding/commands/endpoint.crud", workerRecipe)

	runOK(t, "add", "cors")
	runFail(t, "só pode ser executado uma vez", "add", "cors")
	runOK(t, "remove", "cors")
	runOK(t, "add", "cors")

	listing := runOK(t, "commands")
	if !strings.Contains(listing, `ignorado: "add endpoint" é um comando embutido`) || !strings.Contains(listing, "crudding add cors") {
		t.Fatalf("commands = %q", listing)
	}
}

func TestProjectCommandRejectsUnsafeRecipes(t *testing.T) {
	root := setupCommandProject(t)
	cases := map[string]struct{ recipe, args, wantErr string }{
		"escape": {
			recipe:  `{"files": [{"from": "worker.go.tmpl", "to": "../fora.go"}]}`,
			wantErr: "inválido",
		},
		"manifest": {
			recipe:  `{"inserts": [{"into": "project.crud", "marker": "x", "lines": ["y"]}]}`,
			wantErr: "project.crud não pode ser alterado",
		},
		"commands-dir": {
			recipe:  `{"files": [{"from": "worker.go.tmpl", "to": ".crudding/commands/x.crud"}]}`,
			wantErr: "não pode ser alterado",
		},
		"arg-escape": {
			recipe:  `{"args": [{"name": "dir"}], "files": [{"from": "worker.go.tmpl", "to": "{{.dir}}/x.go"}]}`,
			args:    "dir:../../fora",
			wantErr: "inválido",
		},
		"template-escape": {
			recipe:  `{"files": [{"from": "../worker.crud", "to": "x.go"}]}`,
			wantErr: "preencha from",
		},
		"unknown-field": {
			recipe:  `{"filez": []}`,
			wantErr: `unknown field "filez"`,
		},
		"missing-marker": {
			recipe:  `{"files": [{"from": "x.tmpl", "to": "novo.txt"}], "inserts": [{"into": "go.mod", "marker": "// crudding:nao-existe", "lines": ["x"]}]}`,
			wantErr: "não encontrado",
		},
	}
	writeFile(t, root, ".crudding/commands/bad/worker.go.tmpl", "x")
	writeFile(t, root, ".crudding/commands/bad/x.tmpl", "x")
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			writeFile(t, root, ".crudding/commands/bad.crud", tc.recipe)
			args := []string{"add", "bad"}
			if tc.args != "" {
				args = append(args, tc.args)
			}
			runFail(t, tc.wantErr, args...)
			for _, leftover := range []string{"novo.txt", "x.go", "../fora.go"} {
				if _, err := os.Stat(filepath.Join(root, leftover)); err == nil {
					t.Fatalf("%s was created despite the error", leftover)
				}
			}
		})
	}
}

func TestRemoveBlockOnlyRemovesFirstMatchingSequence(t *testing.T) {
	content := []byte("a\n}\nb\n  x\n  }\nc\n")
	got, ok := common.RemoveBlock(content, []string{"x", "}"})
	if !ok || string(got) != "a\n}\nb\nc\n" {
		t.Fatalf("RemoveBlock = %q, %v", got, ok)
	}
	if _, ok := common.RemoveBlock(content, []string{"x", "c"}); ok {
		t.Fatal("RemoveBlock matched a non-consecutive sequence")
	}
}

func TestProjectCommandTravelsWithTemplate(t *testing.T) {
	t.Setenv("CRUDDING_TEMPLATES_DIR", t.TempDir())
	root := setupCommandProject(t)
	runOK(t, "add", "worker", "email_sender")
	runOK(t, "init") // lista as receitas escritas à mão em files, para irem com o template
	runOK(t, "add", "template", root, "n:workers-base")

	tmp := t.TempDir()
	chdirTemp(t, tmp)
	runOK(t, "template", "use", "workers-base", "novo-app")
	project := filepath.Join(tmp, "novo-app")
	chdirTemp(t, project)

	if worker := readFile(t, project, "internal/workers/email_sender/worker.go"); !strings.Contains(worker, "projeto novo-app") {
		t.Fatalf("worker.go = %q, want the project name renamed", worker)
	}
	if listing := runOK(t, "commands"); !strings.Contains(listing, "executado: email_sender") {
		t.Fatalf("commands = %q", listing)
	}
	runOK(t, "add", "worker", "billing")
	if worker := readFile(t, project, "internal/workers/billing/worker.go"); !strings.Contains(worker, "projeto novo-app") {
		t.Fatalf("billing worker = %q", worker)
	}
	runOK(t, "remove", "worker", "email_sender")
	if registry := readFile(t, project, "internal/workers/registry.go"); strings.Contains(registry, "email-sender") || !strings.Contains(registry, "billing") {
		t.Fatalf("registry.go = %q", registry)
	}
}

func TestProjectCommandTemplatesCannotEscapeProject(t *testing.T) {
	root := setupCommandProject(t)
	outside := filepath.Join(t.TempDir(), "segredo.txt")
	if err := os.WriteFile(outside, []byte("segredo"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, ".crudding/commands/leak.crud", `{"files": [{"from": "link.tmpl", "to": "vazou.txt", "raw": true}]}`)
	writeFile(t, root, ".crudding/commands/leak/.keep", "")
	if err := os.Symlink(outside, filepath.Join(root, ".crudding/commands/leak/link.tmpl")); err != nil {
		t.Skipf("symlink indisponível: %v", err)
	}
	runFail(t, "comando leak", "add", "leak")
	writeFile(t, root, ".crudding/commands/leak.crud", `{"files": [{"from": "link.tmpl", "to": "vazou.txt"}]}`)
	runFail(t, "comando leak", "add", "leak")
	if _, err := os.Stat(filepath.Join(root, "vazou.txt")); err == nil {
		t.Fatal("a symlink to a file outside the project was copied into it")
	}
}
