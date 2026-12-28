package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/remote"
)

// gitRepo cria um repositório com os arquivos dados e devolve o commit.
func gitRepo(t *testing.T, files map[string]string) (string, func()) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git não instalado")
	}
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for rel, content := range files {
		writeFile(t, repo, rel, content)
	}
	git("init", "-q", "-b", "main")
	commit := func() {
		t.Helper()
		git("add", "-A")
		git("commit", "-q", "-m", "x")
	}
	commit()
	return repo, commit
}

const helloRecipe = `{"summary": "oi", "files": [{"from": "a.tmpl", "to": "hello.txt"}]}`

func TestPullAndUpdate(t *testing.T) {
	packs := t.TempDir()
	t.Setenv(command.UserDirEnv, packs)
	repo, commit := gitRepo(t, map[string]string{"go/pack/hello.crud": helloRecipe, "go/pack/hello/a.tmpl": "v1 {{.Project.Name}}"})
	origin := remote.Remote{URL: "file://" + repo, Path: "go/pack"}

	pack, err := command.Pull(origin, "")
	if err != nil {
		t.Fatal(err)
	}
	if pack.Name != "pack" || strings.Join(pack.Commands, ",") != "hello" || len(pack.Remote.Commit) != 40 {
		t.Fatalf("Pull = %+v", pack)
	}
	if exists(pack.Dir, ".git") {
		t.Error(".git copiado para o pacote")
	}
	if _, err := command.Pull(origin, ""); err == nil || !strings.Contains(err.Error(), "commands update pack") {
		t.Errorf("Pull repetido: %v", err)
	}
	if _, updated, err := command.Update("pack"); err != nil || updated {
		t.Errorf("Update sem mudanças = %v, %v", updated, err)
	}

	// O pacote vale para qualquer projeto; o do projeto ganha dele.
	root := customProject(t, nil)
	mustAdd(t, root, "hello")
	if got := readFile(t, root, "hello.txt"); got != "v1 demo" {
		t.Errorf("hello.txt = %q", got)
	}
	mustRemove(t, root, "hello")

	writeFile(t, repo, "go/pack/hello/a.tmpl", "v2")
	commit()
	if after, updated, err := command.Update("pack"); err != nil || !updated || after.Remote.Commit == pack.Remote.Commit {
		t.Fatalf("Update = %+v, %v, %v", after, updated, err)
	}
	if got := readFile(t, packs, "pack/hello/a.tmpl"); got != "v2" {
		t.Errorf("a.tmpl = %q", got)
	}

	// Uma versão inválida não troca o pacote.
	before := readTree(t, packs)
	writeFile(t, repo, "go/pack/hello.crud", "{quebrado")
	commit()
	if _, _, err := command.Update("pack"); err == nil {
		t.Error("Update com receita inválida deveria falhar")
	}
	assertSameTree(t, before, readTree(t, packs))

	writeFile(t, root, ".crudding/commands/hello.crud", helloRecipe)
	writeFile(t, root, ".crudding/commands/hello/a.tmpl", "do projeto")
	mustAdd(t, root, "hello")
	if got := readFile(t, root, "hello.txt"); got != "do projeto" {
		t.Errorf("hello.txt = %q", got)
	}
}

func TestPullRejections(t *testing.T) {
	packs := t.TempDir()
	t.Setenv(command.UserDirEnv, packs)
	repo, commit := gitRepo(t, map[string]string{"ok/hello.crud": helloRecipe, "ok/hello/a.tmpl": "x", "vazio/a.txt": "x", "link/hello.crud": helloRecipe})
	for link, target := range map[string]string{"fora": t.TempDir(), "link/hello": "/etc"} {
		if err := os.Symlink(target, filepath.Join(repo, link)); err != nil {
			t.Skipf("symlink indisponível: %v", err)
		}
	}
	commit()
	url := "file://" + repo
	for _, tc := range []struct {
		remote remote.Remote
		name   string
		want   string
	}{
		{remote.Remote{URL: "--upload-pack=touch"}, "x", "inválid"},
		{remote.Remote{URL: "ext::sh -c touch"}, "x", "ext::"},
		{remote.Remote{URL: url, Ref: "--x"}, "x", "inválid"},
		{remote.Remote{URL: url, Ref: "nope"}, "x", "nope"},
		{remote.Remote{URL: url, Path: "../etc"}, "x", "subpasta"},
		{remote.Remote{URL: url, Path: "nao-existe"}, "x", "não existe"},
		{remote.Remote{URL: url, Path: "fora"}, "x", "fora do repositório"},
		{remote.Remote{URL: url, Path: "link"}, "x", "link"},
		{remote.Remote{URL: url, Path: "vazio"}, "x", "nenhum comando"},
		{remote.Remote{URL: url, Path: "ok"}, "../x", "nome de pacote inválido"},
		{remote.Remote{URL: url + "-nao-existe"}, "x", "clonar"},
	} {
		if _, err := command.Pull(tc.remote, tc.name); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Pull(%+v, %q) = %v, esperado algo com %q", tc.remote, tc.name, err, tc.want)
		}
	}
	if entries, _ := os.ReadDir(packs); len(entries) != 0 {
		t.Errorf("Pull recusado deixou %v", entries)
	}
}
