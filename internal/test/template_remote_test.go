package test

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/cli"
	"github.com/sinueh/crudding/internal/generator/custom"
	"github.com/sinueh/crudding/internal/project"
)

// gitRepo cria um repositório git local com o projeto gerado por config em
// <repo>/<sub> e devolve a pasta do repositório e uma função de commit.
func gitRepo(t *testing.T, config project.Config, sub string) (string, func(message string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git não instalado")
	}
	repo := t.TempDir()
	generated, _ := generateProject(t, config)
	if err := os.CopyFS(filepath.Join(repo, sub), os.DirFS(generated)); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	commit := func(message string) {
		git("add", "-A")
		git("commit", "-q", "-m", message)
	}
	commit("v1")
	return repo, commit
}

func TestTemplatePullAndUpdate(t *testing.T) {
	t.Setenv("CRUDDING_TEMPLATES_DIR", t.TempDir())
	repo, commit := gitRepo(t, project.Config{ProjectName: "Base", Language: "go", Framework: "chi", Architecture: "layered"}, "go/base")
	url := "file://" + repo

	target, m, remote, err := custom.Pull(url, custom.PullOptions{Path: "go/base"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "base" || filepath.Base(target) != "base" || remote.Path != "go/base" || len(remote.Commit) != 40 {
		t.Fatalf("Pull = %q, %q, %+v", target, m.Name, remote)
	}
	if _, err := os.Stat(filepath.Join(target, ".git")); !os.IsNotExist(err) {
		t.Errorf(".git copiado para o template: %v", err)
	}
	remotes, err := custom.Remotes()
	if err != nil || remotes["base"].URL != url {
		t.Fatalf("Remotes() = %+v, %v", remotes, err)
	}
	if _, _, _, err := custom.Pull(url, custom.PullOptions{Path: "go/base"}); err == nil || !strings.Contains(err.Error(), "crudding template update base") {
		t.Errorf("Pull repetido: err = %v", err)
	}

	// Sem commit novo, o Update não mexe em nada.
	if _, _, _, updated, err := custom.Update("base"); err != nil || updated {
		t.Fatalf("Update sem mudanças = %v, %v", updated, err)
	}

	// Commit novo: o template é trocado e o commit registrado muda.
	readme := filepath.Join(repo, "go", "base", "README.md")
	if err := os.WriteFile(readme, []byte("# v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit("v2")
	if _, _, after, updated, err := custom.Update("base"); err != nil || !updated || after.Commit == remote.Commit {
		t.Fatalf("Update = %+v, %v, %v", after, updated, err)
	}
	assertFileContains(t, target, "README.md", "# v2")

	// Se a versão nova for inválida, o template antigo volta inteiro.
	before := readTree(t, target)
	remotes, _ = custom.Remotes()
	if err := os.WriteFile(filepath.Join(repo, "go", "base", "project.crud"), []byte("{quebrado"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit("v3")
	if _, _, _, _, err := custom.Update("base"); err == nil {
		t.Fatal("Update com project.crud inválido deveria falhar")
	}
	if !maps.Equal(readTree(t, target), before) {
		t.Error("Update que falhou alterou o template")
	}
	if after, _ := custom.Remotes(); after["base"].Commit != remotes["base"].Commit {
		t.Error("Update que falhou alterou o commit registrado")
	}
	if list, err := custom.List(); err != nil || len(list) != 1 {
		t.Errorf("List() = %v, %v (backup do Update listado?)", list, err)
	}

	if err := custom.Remove("base"); err != nil {
		t.Fatal(err)
	}
	if after, _ := custom.Remotes(); len(after) != 0 {
		t.Errorf("Remove não apagou a origem: %+v", after)
	}
}

func TestTemplatePullRejections(t *testing.T) {
	t.Setenv("CRUDDING_TEMPLATES_DIR", t.TempDir())
	repo, commit := gitRepo(t, project.Config{ProjectName: "Base", Language: "python", Framework: "flask", Architecture: "flat"}, "")
	if err := os.Symlink(t.TempDir(), filepath.Join(repo, "fora")); err != nil {
		t.Fatal(err)
	}
	commit("symlink para fora do repositório")
	for _, testCase := range []struct {
		url  string
		opts custom.PullOptions
		want string
	}{
		{"--upload-pack=touch", custom.PullOptions{Name: "x"}, "inválido"},
		{"ext::sh -c touch", custom.PullOptions{Name: "x"}, "ext::"},
		{"file://" + repo, custom.PullOptions{Path: "../etc"}, "subpasta"},
		{"file://" + repo, custom.PullOptions{Name: "x", Path: "nao-existe"}, "não existe"},
		{"file://" + repo, custom.PullOptions{Name: "x", Path: "fora"}, "aponta para fora do repositório"},
		{"file://" + repo, custom.PullOptions{Name: "x", Ref: "nope"}, "nope"},
		{"file://" + filepath.Join(repo, "nao-existe"), custom.PullOptions{Name: "x"}, "clonar"},
	} {
		if _, _, _, err := custom.Pull(testCase.url, testCase.opts); err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("Pull(%q, %+v) err = %v, want contendo %q", testCase.url, testCase.opts, err, testCase.want)
		}
	}
	if list, _ := custom.List(); len(list) != 0 {
		t.Errorf("Pull recusado instalou templates: %v", list)
	}
}

func TestCLITemplatePull(t *testing.T) {
	templatesDir := t.TempDir()
	t.Setenv("CRUDDING_TEMPLATES_DIR", templatesDir)
	repo, _ := gitRepo(t, project.Config{ProjectName: "Base", Language: "go", Framework: "gin", Architecture: "modular"}, "")

	var stdout, stderr bytes.Buffer
	args := []string{"template", "pull", "file://" + repo, "api-base", "--ref", "main"}
	if code := cli.Run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("Run(%v) = %d, stderr = %q", args, code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "crudding template update api-base") {
		t.Errorf("stdout do pull:\n%s", stdout.String())
	}

	stdout.Reset()
	if code := cli.Run([]string{"template", "list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("list: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "remoto: file://"+repo+" @ main") {
		t.Errorf("list sem a origem:\n%s", stdout.String())
	}

	stdout.Reset()
	if code := cli.Run([]string{"template", "update", "api-base"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "já está atualizado") {
		t.Errorf("update = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}

	stderr.Reset()
	if code := cli.Run([]string{"template", "pull", "file://" + repo, "--ref"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "precisa de um valor") {
		t.Errorf("pull --ref sem valor = %d, stderr = %q", code, stderr.String())
	}
}
