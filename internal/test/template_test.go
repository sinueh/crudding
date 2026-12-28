package test

import (
	"archive/zip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/remote"
	"github.com/sinueh/crudding/internal/template"
)

func templatesDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "templates")
	t.Setenv(template.DirEnv, dir)
	return dir
}

func TestTemplateLifecycle(t *testing.T) {
	dir := templatesDir(t)
	// Um template guardado por uma versão antiga é usado como está.
	source := oldProject(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(dir, "meu-modelo"), os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	before := readTree(t, dir)
	work := t.TempDir()
	t.Chdir(work)
	if got := runOK(t, "template", "list"); !strings.Contains(got, "meu-modelo  python + lambda + custom; comandos: ola") {
		t.Errorf("list = %s", got)
	}
	runJSON(t, "template", "use", "meu-modelo", "Loja Nova", "--", "item", "nota", "--", "ola")
	assertSameTree(t, before, readTree(t, dir))

	root := filepath.Join(work, "Loja Nova")
	for _, rel := range []string{"node_modules", ".env", "out/app.log", "src/meu_modelo"} {
		if exists(root, rel) {
			t.Errorf("%s não deveria ter sido copiado", rel)
		}
	}
	for rel, want := range map[string]string{
		"scripts/run.sh": "echo loja-nova", "src/loja_nova/main.py": "import loja_nova", "src/nota/view.tsx": "export const Nota",
		"ola.txt": "oi Loja Nova", "src/logo.png": "\x00meu-modelo", "src/loja_nova/sub/vazio/.gitkeep": "", "README.md": "loja_nova: rode",
	} {
		if got := readFile(t, root, rel); !strings.Contains(got, want) {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
	if info, err := os.Stat(filepath.Join(root, "scripts/run.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("run.sh perdeu o bit de execução (%v)", err)
	}
	if m, err := manifest.Read(root); err != nil || m.Name != "Loja Nova" || m.Framework != "lambda" || !slices.Equal(m.Ignore, []string{"*.log"}) {
		t.Errorf("project.crud = %+v, %v", m, err)
	}

	// Salvar o projeto, exportar, importar e usar de novo.
	runOK(t, "add", "template", "Loja Nova", "base")
	runFail(t, "já existe", "add", "template", "Loja Nova", "base")
	runOK(t, "template", "export", "base")
	runFail(t, "já existe", "template", "export", "base")
	saved := readTree(t, filepath.Join(dir, "base"))
	if err := os.RemoveAll(filepath.Join(dir, "base")); err != nil {
		t.Fatal(err)
	}
	runOK(t, "template", "import", "base.zip")
	assertSameTree(t, saved, readTree(t, filepath.Join(dir, "base")))
	runOK(t, "template", "base", "n:outra")
	copied := filepath.Join(work, "outra")
	mustRemove(t, copied, "item nota")
	mustRemove(t, copied, "ola")
	mustAdd(t, copied, "item compra")

	// Um comando que falha não deixa projeto pela metade.
	runFail(t, "nada", "template", "use", "base", "quebrada", "--", "item", "x", "--", "nada")
	if exists(work, "quebrada") {
		t.Error("o projeto que falhou ficou no disco")
	}
	runFail(t, "já existe", "template", "use", "base", "outra")
}

// Um projeto do "crudding new" vira template com o que foi executado nele.
func TestTemplateFromGeneratedProject(t *testing.T) {
	templatesDir(t)
	root := newProject(t, command.Config{Language: "go", Framework: "gin", Architecture: "layered"}, "crud category name:str")
	if _, _, err := template.Save(root, "api"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "loja")
	if _, err := template.Use("api", target, "loja", nil); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, target, "go.mod"); !strings.Contains(got, "loja") || strings.Contains(got, "demo") {
		t.Errorf("go.mod = %s", got)
	}
	mustAdd(t, target, "crud product name:str category:ref")
	mustRemove(t, target, "crud product")
	mustRemove(t, target, "crud category")
}

func TestTemplatePullAndUpdate(t *testing.T) {
	dir := templatesDir(t)
	repo, commit := gitRepo(t, map[string]string{"api/README.md": "# api\n"}) // sem project.crud
	origin := remote.Remote{URL: "file://" + repo, Path: "api"}
	if info, _, err := template.Pull(origin, "base"); err != nil || info.Name != "base" || info.Remote.URL != origin.URL {
		t.Fatalf("Pull = %+v, %v", info, err)
	}
	if got := readFile(t, dir, "base/README.md"); got != "# base\n" {
		t.Errorf("README.md = %q", got)
	}
	if _, _, updated, err := template.Update("base"); err != nil || updated {
		t.Errorf("Update sem mudanças = %v, %v", updated, err)
	}
	writeFile(t, repo, "api/novo.txt", "x")
	commit()
	if _, _, updated, err := template.Update("base"); err != nil || !updated || !exists(dir, "base/novo.txt") {
		t.Errorf("Update = %v, %v", updated, err)
	}
	if list, err := template.List(); err != nil || len(list) != 1 || list[0].Remote == nil {
		t.Errorf("List = %+v, %v", list, err)
	}
	before := readTree(t, dir)
	if err := os.Symlink("/etc/passwd", filepath.Join(repo, "api/link")); err != nil {
		t.Skipf("symlink indisponível: %v", err)
	}
	commit()
	if _, _, _, err := template.Update("base"); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("Update com symlink = %v", err)
	}
	assertSameTree(t, before, readTree(t, dir))
}

func TestTemplateRejections(t *testing.T) {
	dir := templatesDir(t)
	source := t.TempDir()
	writeFile(t, source, "a.txt", "a")
	for _, name := range []string{"../x", ".oculto", "a/b"} {
		if _, _, err := template.Save(source, name); err == nil {
			t.Errorf("Save aceitou o nome %q", name)
		}
		if _, err := template.Use(name, filepath.Join(t.TempDir(), "x"), "x", nil); err == nil {
			t.Errorf("Use aceitou o nome %q", name)
		}
	}
	if _, _, err := template.Save(filepath.Dir(dir), "x"); err == nil || !strings.Contains(err.Error(), "dentro de") {
		t.Errorf("Save de uma pasta que contém os templates = %v", err)
	}
	for _, entry := range []string{"../fora.txt", "/fora.txt", "x/../../fora.txt"} {
		target := filepath.Join(t.TempDir(), "mau.zip")
		file, err := os.Create(target)
		if err != nil {
			t.Fatal(err)
		}
		archive := zip.NewWriter(file)
		if _, err := archive.Create(entry); err != nil {
			t.Fatal(err)
		}
		if archive.Close() != nil || file.Close() != nil {
			t.Fatal("gravar o zip")
		}
		if _, _, err := template.Import(target); err == nil || !strings.Contains(err.Error(), "inválido") {
			t.Errorf("Import de %s = %v", entry, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("sobrou %v", entries)
	}
}

// Os caminhos "from" e os nomes de comandos em .crudding/commands/ não mudam
// quando coincidem com o nome do template, mas os destinos do projeto mudam.
func TestTemplatePreservesRecipeFromPaths(t *testing.T) {
	templatesDir(t)
	source := filepath.Join(t.TempDir(), "clinic")
	writeFile(t, source, manifest.FileName, `{"version": 3, "name": "clinic", "language": "python", "framework": "raw", "architecture": "flat", "layout": {}, "commands": []}`)
	writeFile(t, source, ".crudding/commands/clinic-base.crud", `{"summary": "base clinic", "files": [{"from": "clinic_init.py.tmpl", "to": "src/clinic/init.py"}]}`)
	writeFile(t, source, ".crudding/commands/clinic-base/clinic_init.py.tmpl", "APP = 'clinic'\n")
	writeFile(t, source, ".crudding/commands/job.crud", `{
  "summary": "clinic job",
  "args": [{"name": "name", "type": "name"}],
  "use": [{"command": "clinic-base"}],
  "requires": ["clinic-base"],
  "files": [{"from": "clinic_job.py.tmpl", "to": "src/clinic/{{.name}}_job.py"}]
}`)
	writeFile(t, source, ".crudding/commands/job/clinic_job.py.tmpl", "from clinic import init\nJOB = '{{.name}}'\n")

	if _, _, err := template.Save(source, "clinic"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "medflow")
	if _, err := template.Use("clinic", target, "medflow", []command.Step{{Command: "job", Args: []string{"sync"}}}); err != nil {
		t.Fatalf("Use falhou: %v", err)
	}
	if got := readFile(t, target, "src/medflow/sync_job.py"); !strings.Contains(got, "from medflow import init") {
		t.Errorf("sync_job.py = %q", got)
	}
	if !exists(target, "src/medflow/init.py") {
		t.Error("faltou src/medflow/init.py")
	}
}
