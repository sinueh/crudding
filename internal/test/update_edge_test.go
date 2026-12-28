package test

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/template"
)

// Casos de borda do update: o que acontece no dia a dia de quem usa um template
// (Windows, git, gente apagando e mexendo em arquivos) e o que não pode deixar o
// projeto pela metade.

// release grava files no template, apaga remove, faz o commit e põe a tag.
func release(t *testing.T, repo string, commit func(), tag string, files map[string]string, remove ...string) {
	t.Helper()
	for rel, content := range files {
		writeFile(t, repo, rel, content)
	}
	for _, rel := range remove {
		if err := os.RemoveAll(filepath.Join(repo, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	commit()
	gitTag(t, repo, tag)
}

// failUpdate confere que o update falha com want na mensagem e sem mexer no
// projeto.
func failUpdate(t *testing.T, root, want string, args ...string) {
	t.Helper()
	before := readTree(t, root)
	runFail(t, want, append([]string{"update"}, args...)...)
	assertSameTree(t, before, readTree(t, root))
}

func gitIn(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Windows (ou core.autocrlf) troca o fim das linhas do projeto inteiro. Isso não é
// uma mudança do usuário: o update não vê um conflito em cada linha, mantém o \r\n
// e o rollback devolve tudo como era.
func TestUpdateCRLF(t *testing.T) {
	_, _, root := updateProject(t)
	for _, rel := range []string{"Dockerfile", "velho.txt", "ola.txt"} {
		writeFile(t, root, rel, strings.ReplaceAll(readFile(t, root, rel), "\n", "\r\n"))
	}
	// Uma mudança de verdade, além do fim das linhas.
	writeFile(t, root, "ola.txt", "meu\r\n")
	before := readTree(t, root)
	got := runUpdate(t, "--dry-run")
	if len(got.Conflicts) != 1 || got.Conflicts[0].Path != "ola.txt" {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	got = runUpdate(t, "--force")
	if !slices.Contains(got.Removed, "velho.txt") {
		t.Errorf("velho.txt, só com outro fim de linha, não saiu: %+v", got)
	}
	for rel, want := range map[string]string{"Dockerfile": "FROM python:3.14\n" + numbered, "ola.txt": "oi v3\n"} {
		if got := readFile(t, root, rel); got != strings.ReplaceAll(want, "\n", "\r\n") {
			t.Errorf("%s = %q", rel, got)
		}
	}
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
}

// O usuário roda o update de dentro de uma subpasta.
func TestUpdateFromSubdirectory(t *testing.T) {
	_, _, root := updateProject(t)
	t.Chdir(filepath.Join(root, "src"))
	if got := runUpdate(t); !strings.HasPrefix(got.To, "v3 (") {
		t.Errorf("update = %+v", got)
	}
	if !exists(root, "novo/loja.txt") || exists(filepath.Join(root, "src"), "novo") {
		t.Error("o update gravou na subpasta, não na raiz do projeto")
	}
	runUpdate(t, "rollback")
}

// Pedir a versão em que o projeto já está, por qualquer nome dela, não muda nada
// nem guarda um update vazio.
func TestUpdateToSameVersion(t *testing.T) {
	_, _, root := updateProject(t)
	before := readTree(t, root)
	commit := loadProject(t, root).Template.Commit
	for _, version := range []string{"v2", "2", commit, commit[:12]} {
		if got := runUpdate(t, version); !got.UpToDate {
			t.Errorf("update %s = %+v", version, got)
		}
	}
	assertSameTree(t, before, readTree(t, root))
	runFail(t, "nenhum update", "update", "rollback")
}

// A simulação não cria .crudding/updates nem apaga o update guardado.
func TestUpdateDryRunWritesNothing(t *testing.T) {
	_, _, root := updateProject(t)
	runUpdate(t, "--dry-run")
	if exists(root, ".crudding/updates") {
		t.Error("o --dry-run criou .crudding/updates")
	}
	runUpdate(t)
	after := readTree(t, root)
	runUpdate(t, "rollback", "--dry-run")
	assertSameTree(t, after, readTree(t, root))
}

// O que o usuário faz entre o update e o rollback (um comando novo) continua.
func TestRollbackKeepsLaterCommands(t *testing.T) {
	_, _, root := updateProject(t)
	runUpdate(t)
	mustAdd(t, root, "hello")
	runUpdate(t, "rollback")
	m := loadProject(t, root)
	if !m.Has("hello") || m.Has("extra") || m.Template.Ref != "v2" {
		t.Errorf("project.crud = %+v", m)
	}
	if got := readFile(t, root, "hello.txt"); got != "v3" {
		t.Errorf("hello.txt = %q", got)
	}
	if exists(root, "novo/loja.txt") {
		t.Error("o arquivo do update ficou")
	}
	mustRemove(t, root, "hello")
	if exists(root, "hello.txt") {
		t.Error("hello.txt ficou depois do remove")
	}
}

// Comando que o update trouxe e o usuário removeu não volta no rollback.
func TestRollbackAfterRemovingUpdatedCommand(t *testing.T) {
	_, _, root := updateProject(t)
	runUpdate(t)
	mustRemove(t, root, "extra")
	runUpdate(t, "rollback")
	if m := loadProject(t, root); m.Has("extra") || m.Template.Ref != "v2" {
		t.Errorf("project.crud = %+v", m)
	}
	if exists(root, "novo/loja.txt") {
		t.Error("novo/loja.txt voltou")
	}
}

// Os dois lados fizeram a mesma mudança: não é conflito nem mudança.
func TestUpdateSameChangeBothSides(t *testing.T) {
	_, _, root := updateProject(t)
	writeFile(t, root, "Dockerfile", "FROM python:3.14\n"+numbered)
	writeFile(t, root, "novo/loja.txt", "loja\n")
	got := runUpdate(t)
	if len(got.Conflicts) != 0 || slices.Contains(got.Modified, "Dockerfile") || slices.Contains(got.Created, "novo/loja.txt") {
		t.Errorf("update = %+v", got)
	}
}

// O projeto criou um arquivo que a nova versão do template também cria.
func TestUpdateFileCreatedOnBothSides(t *testing.T) {
	_, _, root := updateProject(t)
	writeFile(t, root, "novo/loja.txt", "meu\n")
	failUpdate(t, root, "novo/loja.txt")
	got := runUpdate(t, "--dry-run")
	want := []template.Conflict{{Path: "novo/loja.txt", Project: "meu\n", Template: "loja\n"}}
	if !slices.Equal(got.Conflicts, want) {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
	runUpdate(t, "--force")
	if got := readFile(t, root, "novo/loja.txt"); got != "loja\n" {
		t.Errorf("novo/loja.txt = %q", got)
	}
	runUpdate(t, "rollback")
	if got := readFile(t, root, "novo/loja.txt"); got != "meu\n" {
		t.Errorf("depois do rollback, novo/loja.txt = %q", got)
	}
}

// O usuário rodou, antes do update, o mesmo comando que a nova versão traz.
func TestUpdateCommandRunOnBothSides(t *testing.T) {
	_, _, root := updateProject(t)
	mustAdd(t, root, "extra")
	got := runUpdate(t)
	if len(got.Conflicts) != 0 {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
	m := loadProject(t, root)
	count := 0
	for _, run := range m.Commands {
		if run.Key() == "extra" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("extra aparece %d vezes: %+v", count, m.Commands)
	}
	mustRemove(t, root, "extra")
	if exists(root, "novo/loja.txt") {
		t.Error("novo/loja.txt ficou")
	}
}

// Sem o .crudding/lock.json (apagado, ou fora do git), o update funciona.
func TestUpdateWithoutLock(t *testing.T) {
	_, _, root := updateProject(t)
	mustAdd(t, root, "hello")
	if err := os.Remove(filepath.Join(root, ".crudding", "lock.json")); err != nil {
		t.Fatal(err)
	}
	runUpdate(t)
	if !exists(root, "novo/loja.txt") || !loadProject(t, root).Has("hello") {
		t.Error("update sem o lock")
	}
	mustRemove(t, root, "hello")
}

// A nova versão tira uma receita que o projeto usou: o comando continua podendo
// ser removido, e o usuário fica sabendo.
func TestUpdateDropsUsedRecipe(t *testing.T) {
	repo, commit, root := updateProject(t)
	mustAdd(t, root, "hello")
	release(t, repo, commit, "v5", nil, ".crudding/commands/hello.crud", ".crudding/commands/hello")
	got := runUpdate(t, "v5")
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "hello") }) {
		t.Errorf("sem aviso sobre a receita de hello: %+v", got)
	}
	runOK(t, "info")
	mustRemove(t, root, "hello")
	if exists(root, "hello.txt") {
		t.Error("hello.txt ficou")
	}
}

// A tag em que o projeto está foi movida e o commit antigo sumiu do repositório
// (push forçado). O erro diz o que fazer, e --from resolve.
func TestUpdateAfterHistoryRewrite(t *testing.T) {
	repo, _, root := updateProject(t)
	old := loadProject(t, root).Template.Commit
	gitIn(t, repo, "checkout", "-q", "v2")
	gitIn(t, repo, "commit", "-q", "--amend", "-m", "reescrito")
	gitIn(t, repo, "tag", "-f", "v2")
	gitIn(t, repo, "checkout", "-q", "-B", "main")
	gitIn(t, repo, "cherry-pick", "v3")
	gitIn(t, repo, "tag", "-f", "v3")
	gitIn(t, repo, "tag", "-d", "v4.0.0-rc.1")
	gitIn(t, repo, "reflog", "expire", "--expire=now", "--all")
	gitIn(t, repo, "gc", "-q", "--prune=now")
	if out, err := exec.Command("git", "-C", repo, "cat-file", "-e", old).CombinedOutput(); err == nil {
		t.Skipf("o commit antigo continua no repositório: %s", out)
	}
	failUpdate(t, root, "--from")
	runUpdate(t, "--from", "v2")
	if got := readFile(t, root, "Dockerfile"); !strings.HasPrefix(got, "FROM python:3.14") {
		t.Errorf("Dockerfile = %q", got)
	}
	runUpdate(t, "rollback")
}

// O repositório do template sumiu (ou a rede caiu).
func TestUpdateRepositoryGone(t *testing.T) {
	repo, _, root := updateProject(t)
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	failUpdate(t, root, "clonar")
	runFail(t, "clonar", "update", "list")
}

// O template trocou um arquivo por uma pasta, mas o projeto mexeu no arquivo: o
// update avisa e não deixa nada pela metade.
func TestUpdateFileBecameDirectoryButWasEdited(t *testing.T) {
	_, _, root := updateProject(t)
	writeFile(t, root, "troca", "meu\n")
	before := readTree(t, root)
	code, _, stderr := runCLI("update")
	if code == 0 {
		if got := readFile(t, root, "troca"); got != "meu\n" {
			t.Errorf("troca = %q", got)
		}
		return
	}
	if !strings.Contains(stderr, "troca") {
		t.Errorf("o erro não diz qual arquivo: %s", stderr)
	}
	assertSameTree(t, before, readTree(t, root))
}

// O projeto tem uma pasta, com arquivos, onde o template agora põe um arquivo.
func TestUpdateDirectoryWhereTemplateAddsFile(t *testing.T) {
	repo, commit, root := updateProject(t)
	writeFile(t, root, "config/a.txt", "meu\n")
	release(t, repo, commit, "v5", map[string]string{"config": "arquivo\n"})
	failUpdate(t, root, "config", "v5")
}

// Um link no lugar de um arquivo do template.
func TestUpdateSymlinkInProject(t *testing.T) {
	_, _, root := updateProject(t)
	writeFile(t, root, "outro", "FROM x\n")
	if err := os.Remove(filepath.Join(root, "Dockerfile")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("outro", filepath.Join(root, "Dockerfile")); err != nil {
		t.Skipf("symlink indisponível: %v", err)
	}
	failUpdate(t, root, "Dockerfile")
	if got := readFile(t, root, "outro"); got != "FROM x\n" {
		t.Errorf("o alvo do link mudou: %q", got)
	}
}

// Uma falha de permissão no meio do caminho desfaz o que já tinha sido gravado.
func TestUpdatePermissionFailureRollsBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root grava em qualquer pasta")
	}
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"src/base_api/novo.py": "x\n", "Dockerfile": "FROM python:3.15\n" + numbered})
	dir := filepath.Join(root, "src", "loja")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	failUpdate(t, root, "", "v5")
	if exists(root, ".crudding/updates") {
		t.Error("sobrou .crudding/updates")
	}
}

// Uma versão que não muda nenhum arquivo (só o commit) ainda é um update que o
// rollback desfaz byte a byte.
func TestUpdateEmptyRelease(t *testing.T) {
	repo, _, root := updateProject(t)
	runUpdate(t)
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "nada")
	gitTag(t, repo, "v3.0.1")
	before := readTree(t, root)
	got := runUpdate(t)
	if !strings.HasPrefix(got.To, "v3.0.1 (") || len(got.Created)+len(got.Removed) != 0 || !slices.Equal(got.Modified, []string{"project.crud"}) {
		t.Errorf("update = %+v", got)
	}
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
}

// Os updates guardados são numerados em ordem, e o rollback tira só o último.
func TestUpdateSnapshotsStack(t *testing.T) {
	_, _, root := updateProject(t)
	writeFile(t, root, ".crudding/updates/LEIA.md", "meu\n")
	runUpdate(t, "v3")
	runUpdate(t, "v2")
	runUpdate(t, "v3")
	for _, name := range []string{"0001.json", "0002.json", "0003.json"} {
		if !exists(root, ".crudding/updates/"+name) {
			t.Errorf("faltou %s", name)
		}
	}
	runUpdate(t, "rollback")
	if exists(root, ".crudding/updates/0003.json") || !exists(root, ".crudding/updates/0002.json") {
		t.Error("o rollback não tirou só o último")
	}
	if m := loadProject(t, root); m.Template.Ref != "v2" {
		t.Errorf("ref = %s", m.Template.Ref)
	}
	runUpdate(t, "v3")
	if !exists(root, ".crudding/updates/0003.json") {
		t.Error("o número não foi reaproveitado")
	}
	if got := readFile(t, root, ".crudding/updates/LEIA.md"); got != "meu\n" {
		t.Errorf("LEIA.md = %q", got)
	}
}

// Um update guardado corrompido (merge do git, edição à mão).
func TestRollbackCorruptSnapshot(t *testing.T) {
	_, _, root := updateProject(t)
	runUpdate(t)
	writeFile(t, root, ".crudding/updates/0001.json", "<<<<<<< HEAD\n{}\n")
	failUpdate(t, root, "0001.json", "rollback")
}

// O texto de um conflito vem do template, que pode ser de terceiros: sem
// sequências de controle no terminal.
func TestUpdateConflictTextIsSanitized(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"Dockerfile": "FROM \x1b]0;titulo\x07\x1b[31mpython:3.14\n" + numbered})
	writeFile(t, root, "Dockerfile", "FROM python:3.13-slim\n"+numbered)
	code, stdout, stderr := runCLI("update", "v5")
	if code == 0 {
		t.Fatal("o conflito não parou o update")
	}
	if strings.ContainsAny(stderr+stdout, "\x1b\x07") {
		t.Errorf("sequência de controle na saída: %q", stderr)
	}
}

// Conflitos grandes são cortados na saída, mas vêm inteiros no --json.
func TestUpdateLongConflict(t *testing.T) {
	repo, commit, root := updateProject(t)
	var mine, theirs strings.Builder
	for i := range 30 {
		mine.WriteString("meu " + string(rune('a'+i%26)) + "\n")
		theirs.WriteString("deles " + string(rune('a'+i%26)) + "\n")
	}
	release(t, repo, commit, "v5", map[string]string{"Dockerfile": theirs.String() + numbered})
	writeFile(t, root, "Dockerfile", mine.String()+numbered)
	runFail(t, "... (mais 20)", "update", "v5")
	got := runUpdate(t, "v5", "--dry-run")
	if len(got.Conflicts) != 1 || got.Conflicts[0].Template != theirs.String() {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
}

// Num projeto que ninguém mexeu, o update dá o mesmo que criar o projeto de novo
// na versão nova: os mesmos nomes (com hífen, espaço e acento), o mesmo
// project.crud e o mesmo lock.
func TestUpdateEqualsFreshProject(t *testing.T) {
	repo, commit, root := updateProjectNamed(t, "minha-loja")
	release(t, repo, commit, "v5", map[string]string{
		"docs/guia de uso.md":       "base-api base_api\n",
		"src/base_api/ação.py":      "import base_api\n",
		"src/base_api/base_api.txt": "x\n",
	})
	runUpdate(t, "v5")
	updated := readTree(t, root)
	for rel := range updated {
		if strings.HasPrefix(rel, ".crudding/updates/") {
			delete(updated, rel)
		}
	}

	t.Setenv(template.DirEnv, t.TempDir())
	runOK(t, "template", "pull", "file://"+repo, "modelo", "--ref", "v5")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "modelo", "minha-loja")
	assertSameTree(t, readTree(t, filepath.Join(work, "minha-loja")), updated)
	if exists(root, "src/base_api") {
		t.Error("o nome do template ficou num caminho")
	}
}

// O executável do projeto continua quando o template só muda o conteúdo.
func TestUpdateKeepsProjectExecBit(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"velho.txt": "velho\nnovo\n"}, "troca")
	if err := os.Chmod(filepath.Join(root, "velho.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	runUpdate(t, "v5")
	info, err := os.Stat(filepath.Join(root, "velho.txt"))
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("velho.txt deixou de ser executável (%v)", err)
	}
	if got := readFile(t, root, "velho.txt"); got != "velho\nnovo\n" {
		t.Errorf("velho.txt = %q", got)
	}
}

// O projeto e o template mudaram a mesma chave do layout: fica a do projeto, com
// aviso.
func TestUpdateLayoutConflict(t *testing.T) {
	_, _, root := updateProject(t)
	m := loadProject(t, root)
	m.Layout["b"] = "meu-b"
	if err := manifest.Write(root, m); err != nil {
		t.Fatal(err)
	}
	got := runUpdate(t)
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "layout.b") }) {
		t.Errorf("avisos = %v", got.Warnings)
	}
	if m := loadProject(t, root); m.Layout["b"] != "meu-b" {
		t.Errorf("layout = %v", m.Layout)
	}
}

// Linhas novas no fim do arquivo, nos dois lados: ficam as dos dois, com aviso.
func TestUpdateBothAppendAtEnd(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"Dockerfile": "FROM python:3.13\n" + numbered + "CMD template\n"})
	writeFile(t, root, "Dockerfile", "FROM python:3.13\n"+numbered+"CMD meu\n")
	got := runUpdate(t, "v5")
	if len(got.Conflicts) != 0 || len(got.Warnings) != 1 || !strings.HasPrefix(got.Warnings[0], "Dockerfile: ") {
		t.Errorf("update = %+v", got)
	}
	if got := readFile(t, root, "Dockerfile"); got != "FROM python:3.13\n"+numbered+"CMD template\nCMD meu\n" {
		t.Errorf("Dockerfile = %q", got)
	}
}

// Arquivo sem quebra de linha no fim, mudado nos dois lados em pontos distantes.
func TestUpdateNoTrailingNewline(t *testing.T) {
	repo, commit, root := updateProject(t)
	text := strings.TrimSuffix(numbered, "\n")
	release(t, repo, commit, "v5", map[string]string{"velho.txt": text})
	runUpdate(t, "v5")
	writeFile(t, root, "velho.txt", "UM"+strings.TrimPrefix(text, "um"))
	release(t, repo, commit, "v6", map[string]string{"velho.txt": strings.TrimSuffix(text, "oito") + "OITO"})
	runUpdate(t, "v6")
	if got, want := readFile(t, root, "velho.txt"), "UM"+strings.TrimPrefix(strings.TrimSuffix(text, "oito"), "um")+"OITO"; got != want {
		t.Errorf("velho.txt = %q, esperado %q", got, want)
	}
}

// A nova versão do template só sobe versões: a imagem do Docker e um pacote. O
// projeto rodou comandos, que puseram pacotes logo depois dos do template, e
// acrescentou um à mão. O update sobe os do template e mantém os do projeto, sem
// conflito.
func TestUpdateKeepsProjectPackages(t *testing.T) {
	for _, c := range []struct {
		config  command.Config
		deps    string
		pattern string
		bumped  string
		manual  string
	}{
		{goLayered, "go.mod", `github.com/gin-gonic/gin v[0-9.]+`, "github.com/gin-gonic/gin v9.9.9", ""},
		{pythonLayered, "requirements.txt", `fastapi>=[0-9.]+`, "fastapi>=9.9", "meu-pacote>=1.0\n"},
		{nodeLayered, "package.json", `"express": "[^"]+"`, `"express": "^9.0.0"`, ""},
	} {
		t.Run(c.config.Language, func(t *testing.T) {
			templatesDir(t)
			source := newProject(t, c.config, "")
			files := readTree(t, source)
			maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
			files["Dockerfile"] = "FROM imagem:1\nWORKDIR /app\nCOPY . .\n"
			repo, commit := gitRepo(t, files)
			gitTag(t, repo, "v1")
			pattern := regexp.MustCompile(c.pattern)
			if !pattern.MatchString(files[c.deps]) {
				t.Fatalf("%s sem %s:\n%s", c.deps, c.pattern, files[c.deps])
			}
			release(t, repo, commit, "v2", map[string]string{
				c.deps:       pattern.ReplaceAllString(files[c.deps], c.bumped),
				"Dockerfile": "FROM imagem:2\nWORKDIR /app\nCOPY . .\n",
			})

			runOK(t, "template", "pull", repo, "api-base-modelo", "--ref", "v1")
			work := t.TempDir()
			t.Chdir(work)
			runOK(t, "template", "use", "api-base-modelo", "api-loja-xpto", "--", "db", "postgres", "--", "auth", "--", "crud", "product", "name:str")
			root := filepath.Join(work, "api-loja-xpto")
			t.Chdir(root)
			writeFile(t, root, c.deps, readFile(t, root, c.deps)+c.manual)
			writeFile(t, root, "Dockerfile", "FROM imagem:1\nWORKDIR /app\nRUN echo meu\nCOPY . .\n")
			deps := readFile(t, root, c.deps)

			got := runUpdate(t)
			if len(got.Conflicts) != 0 {
				t.Fatalf("conflitos = %+v", got.Conflicts)
			}
			if got, want := readFile(t, root, c.deps), pattern.ReplaceAllString(deps, c.bumped); got != want {
				t.Errorf("%s:\n%s\nesperado:\n%s", c.deps, got, want)
			}
			if got := readFile(t, root, "Dockerfile"); got != "FROM imagem:2\nWORKDIR /app\nRUN echo meu\nCOPY . .\n" {
				t.Errorf("Dockerfile = %q", got)
			}
			runUpdate(t, "rollback")
			if got := readFile(t, root, c.deps); got != deps {
				t.Errorf("depois do rollback, %s:\n%s", c.deps, got)
			}
		})
	}
}

// As linhas acrescentadas ao lado de uma mudança do outro lado não são conflito,
// no começo ou no fim do trecho. Quando os dois lados acrescentam no mesmo ponto,
// ficam as linhas dos dois, com um aviso. Quando mudam a mesma linha, é conflito.
func TestUpdateAdjacentChanges(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"velho.txt": "a\nB\nc\nD\ne\n", "mudado.txt": "um\ndois\nnovo\n", "fim.txt": "x\n"})
	release(t, repo, commit, "v6", map[string]string{"velho.txt": "a\nB2\nc\nD2\ne\n", "mudado.txt": "um\ndois\ndo template\n", "fim.txt": "x\ndo template\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "velho.txt", "a\nantes\nB\nc\nD\ndepois\ne\n")
	writeFile(t, root, "mudado.txt", "um\ndois\nNOVO\n")
	writeFile(t, root, "fim.txt", "x\nmeu\n")
	got := runUpdate(t, "v6", "--dry-run")
	want := []template.Conflict{{Path: "mudado.txt", Project: "NOVO\n", Template: "do template\n"}}
	if !slices.Equal(got.Conflicts, want) {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, "fim.txt: ") }) {
		t.Errorf("avisos = %v", got.Warnings)
	}
	writeFile(t, root, "mudado.txt", "um\ndois\nnovo\n")
	runUpdate(t, "v6")
	for rel, want := range map[string]string{"velho.txt": "a\nantes\nB2\nc\nD2\ndepois\ne\n", "fim.txt": "x\ndo template\nmeu\n"} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
}

// O template e o projeto rodaram comandos diferentes, que inserem nos mesmos
// markers, criam migrações e acrescentam pacotes: o update traz os do template e
// mantém os do projeto, sem conflito. As migrações do template ganham números
// depois das do projeto.
func TestUpdateBothSidesAddCommands(t *testing.T) {
	for _, config := range []command.Config{goLayered, pythonLayered, nodeLayered} {
		t.Run(config.Language, func(t *testing.T) {
			templatesDir(t)
			source := newProject(t, config, "db postgres")
			files := readTree(t, source)
			maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
			repo, commit := gitRepo(t, files)
			gitTag(t, repo, "v1")
			mustAdd(t, repo, "crud category name:str -- auth")
			commit()
			gitTag(t, repo, "v2")

			runOK(t, "template", "pull", repo, "api-base-modelo", "--ref", "v1")
			work := t.TempDir()
			t.Chdir(work)
			runOK(t, "template", "use", "api-base-modelo", "api-loja-xpto", "--", "crud", "product", "name:str")
			root := filepath.Join(work, "api-loja-xpto")
			t.Chdir(root)
			before := readTree(t, root)

			got := runUpdate(t)
			if len(got.Conflicts) != 0 {
				t.Fatalf("conflitos = %+v", got.Conflicts)
			}
			migrations, err := os.ReadDir(filepath.Join(root, "migrations"))
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range migrations {
				names = append(names, entry.Name())
			}
			want := []string{
				"000001_create_product.down.sql", "000001_create_product.up.sql",
				"000002_create_category.down.sql", "000002_create_category.up.sql",
				"000003_create_auth.down.sql", "000003_create_auth.up.sql",
			}
			if !slices.Equal(names, want) {
				t.Errorf("migrações = %v", names)
			}
			if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "000002_create_category") }) {
				t.Errorf("sem aviso da migração renumerada: %v", got.Warnings)
			}
			tree := readTree(t, root)
			runUpdate(t, "rollback")
			assertSameTree(t, before, readTree(t, root))
			runUpdate(t)
			assertSameTree(t, tree, readTree(t, root))
			for _, name := range []string{"product", "category"} {
				found := false
				for rel, content := range tree {
					if !strings.HasPrefix(rel, "migrations/") && !strings.HasPrefix(rel, "tests/") && !strings.Contains(rel, name) && strings.Contains(content, name) {
						found = true
					}
				}
				if !found {
					t.Errorf("nenhum arquivo comum liga %s", name)
				}
			}
			// O lock conhece os arquivos novos: os dois saem por inteiro.
			for _, key := range []string{"crud category", "crud product"} {
				mustRemove(t, root, key)
			}
			for rel := range tree {
				if strings.Contains(rel, "category") && !strings.HasPrefix(rel, "migrations/") && exists(root, rel) {
					t.Errorf("%s ficou depois do remove", rel)
				}
			}
			mustAdd(t, root, "crud product name:str")
		})
	}
}

// Com --force, a linha que os dois lados mudaram fica como no template, mas as
// que o projeto só acrescentou continuam.
func TestUpdateForceKeepsAddedLines(t *testing.T) {
	_, _, root := updateProject(t)
	writeFile(t, root, "Dockerfile", "FROM python:3.13-slim\nRUN meu\n"+strings.Replace(numbered, "quatro\n", "QUATRO\nmeu 2\n", 1))
	got := runUpdate(t, "--dry-run")
	if len(got.Conflicts) != 1 || got.Conflicts[0].Path != "Dockerfile" {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	runUpdate(t, "--force")
	if got, want := readFile(t, root, "Dockerfile"), "FROM python:3.14\nRUN meu\n"+strings.Replace(numbered, "quatro\n", "QUATRO\nmeu 2\n", 1); got != want {
		t.Errorf("Dockerfile = %q, esperado %q", got, want)
	}
}

// Lockfiles são gerados por ferramentas: mudados dos dois lados, fica o do projeto,
// com o aviso de gerar de novo.
func TestUpdateLockfiles(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"go.sum": "a 1\nc 1\n", "front/package-lock.json": "{\n  \"a\": 1\n}\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "go.sum", "a 1\nb 1\nc 1\n")
	writeFile(t, root, "front/package-lock.json", "{\n  \"a\": 1,\n  \"b\": 1\n}\n")
	before := readTree(t, root)
	release(t, repo, commit, "v6", map[string]string{"go.sum": "a 2\nc 2\n", "front/package-lock.json": "{\n  \"a\": 2\n}\n"})
	got := runUpdate(t, "v6")
	if len(got.Conflicts) != 0 {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
	for _, rel := range []string{"go.sum", "front/package-lock.json"} {
		if readFile(t, root, rel) != before[rel] {
			t.Errorf("%s mudou", rel)
		}
	}
	for _, want := range []string{"go.sum: ", "go mod tidy", "front/package-lock.json: ", "npm install"} {
		if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, want) }) {
			t.Errorf("sem %q nos avisos: %v", want, got.Warnings)
		}
	}
}
