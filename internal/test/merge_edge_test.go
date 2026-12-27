package test

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/template"
)

// Casos de borda do merge de três vias: JSON chave por chave e texto, como o
// update os faz.

func TestMergeJSONEdgeCases(t *testing.T) {
	type conflict = command.JSONConflict
	for _, c := range []struct {
		name                     string
		base, ours, theirs, want string
		conflicts                []conflict
	}{
		{
			name: "o template tira uma chave que o projeto não mexeu",
			base: "{\n  \"a\": 1,\n  \"b\": 2\n}\n", ours: "{\n  \"a\": 1,\n  \"b\": 2\n}\n", theirs: "{\n  \"a\": 1\n}\n",
			want: "{\n  \"a\": 1\n}\n",
		},
		{
			name: "o template tira uma chave que o projeto mudou",
			base: "{\n  \"a\": 1,\n  \"b\": 2\n}\n", ours: "{\n  \"a\": 1,\n  \"b\": 3\n}\n", theirs: "{\n  \"a\": 1\n}\n",
			want:      "{\n  \"a\": 1\n}\n",
			conflicts: []conflict{{Path: "b", Ours: "3"}},
		},
		{
			name: "o projeto tirou uma chave que o template mudou",
			base: "{\n  \"a\": 1,\n  \"b\": 2\n}\n", ours: "{\n  \"a\": 1\n}\n", theirs: "{\n  \"a\": 1,\n  \"b\": 3\n}\n",
			want:      "{\n  \"a\": 1,\n  \"b\": 3\n}\n",
			conflicts: []conflict{{Path: "b", Theirs: "3"}},
		},
		{
			name: "os dois tiram a mesma chave",
			base: "{\n  \"a\": 1,\n  \"b\": 2\n}\n", ours: "{\n  \"a\": 1\n}\n", theirs: "{\n  \"a\": 1\n}\n",
			want: "{\n  \"a\": 1\n}\n",
		},
		{
			name: "os dois acrescentam a mesma chave, com o mesmo valor",
			base: "{\n  \"a\": 1\n}\n", ours: "{\n  \"a\": 1,\n  \"c\": 1\n}\n", theirs: "{\n  \"a\": 1,\n  \"c\": 1\n}\n",
			want: "{\n  \"a\": 1,\n  \"c\": 1\n}\n",
		},
		{
			name: "os dois acrescentam a mesma chave, com valores diferentes",
			base: "{\n  \"a\": 1\n}\n", ours: "{\n  \"a\": 1,\n  \"c\": 1\n}\n", theirs: "{\n  \"a\": 1,\n  \"c\": 2\n}\n",
			want:      "{\n  \"a\": 1,\n  \"c\": 2\n}\n",
			conflicts: []conflict{{Path: "c", Ours: "1", Theirs: "2"}},
		},
		{
			name: "objetos aninhados são juntados em qualquer profundidade",
			base: `{"a": {"b": {"c": 1, "d": 1}}}`, ours: `{"a": {"b": {"c": 2, "d": 1}}}`, theirs: `{"a": {"b": {"c": 1, "d": 2}}}`,
			want: `{"a": {"b": {"c": 2, "d": 2}}}`,
		},
		{
			name: "o caminho do conflito usa as chaves, mesmo com ponto",
			base: `{"a.b": {"x": 1}}`, ours: `{"a.b": {"x": 2, "y": 1}}`, theirs: `{"a.b": {"x": 3}}`,
			want:      `{"a.b": {"x": 3, "y": 1}}`,
			conflicts: []conflict{{Path: "a.b.x", Ours: "2", Theirs: "3"}},
		},
		{
			name: "listas mudadas dos dois lados são um conflito",
			base: "{\n  \"files\": [\"a\"]\n}\n", ours: "{\n  \"files\": [\"a\", \"meu\"]\n}\n", theirs: "{\n  \"files\": [\"a\", \"tpl\"]\n}\n",
			want:      "{\n  \"files\": [\"a\", \"tpl\"]\n}\n",
			conflicts: []conflict{{Path: "files", Ours: `["a", "meu"]`, Theirs: `["a", "tpl"]`}},
		},
		{
			name: "um objeto que virou outro tipo no template",
			base: `{"a": {"x": 1}}`, ours: `{"a": {"x": 2}}`, theirs: `{"a": "s"}`,
			want:      `{"a": "s"}`,
			conflicts: []conflict{{Path: "a", Ours: `{"x": 2}`, Theirs: `"s"`}},
		},
		{
			name: "o mesmo número escrito de outro jeito não é mudança",
			base: `{"a": 1}`, ours: `{"a": 1.0}`, theirs: `{"a": 1}`,
			want: `{"a": 1.0}`,
		},
		{
			name: "criado dos dois lados",
			base: "", ours: "{\n  \"a\": 1\n}\n", theirs: "{\n  \"b\": 1\n}\n",
			want: "{\n  \"b\": 1,\n  \"a\": 1\n}\n",
		},
		{
			name: "chave nova no começo, num objeto fora de ordem",
			base: "{\n  \"z\": 1,\n  \"a\": 1\n}\n", ours: "{\n  \"z\": 1,\n  \"a\": 1,\n  \"m\": 1\n}\n", theirs: "{\n  \"first\": 1,\n  \"z\": 1,\n  \"a\": 1\n}\n",
			want: "{\n  \"first\": 1,\n  \"z\": 1,\n  \"a\": 1,\n  \"m\": 1\n}\n",
		},
		{
			name: "objeto numa linha só continua numa linha",
			base: "{\n  \"scripts\": {\"a\": \"1\"}\n}\n", ours: "{\n  \"scripts\": {\"a\": \"1\", \"b\": \"2\"}\n}\n", theirs: "{\n  \"scripts\": {\"a\": \"1\", \"c\": \"3\"}\n}\n",
			want: "{\n  \"scripts\": {\"a\": \"1\", \"b\": \"2\", \"c\": \"3\"}\n}\n",
		},
		{
			name: "o template só trocou a ordem das chaves",
			base: "{\n  \"a\": 1,\n  \"b\": 1\n}\n", ours: "{\n  \"a\": 1,\n  \"b\": 1,\n  \"c\": 1\n}\n", theirs: "{\n  \"b\": 1,\n  \"a\": 1\n}\n",
			want: "{\n  \"a\": 1,\n  \"b\": 1,\n  \"c\": 1\n}\n",
		},
		{
			name: "caracteres de HTML não são escapados",
			base: `{"s": "a"}`, ours: `{"s": "a", "t": "<b>&"}`, theirs: `{"s": "b"}`,
			want: `{"s": "b", "t": "<b>&"}`,
		},
		{
			// Windows sem core.autocrlf: o arquivo inteiro com \r\n.
			name: "fim de linha \\r\\n nos três",
			base: "{\r\n  \"a\": 1\r\n}\r\n", ours: "{\r\n  \"a\": 1,\r\n  \"m\": 1\r\n}\r\n", theirs: "{\r\n  \"a\": 2,\r\n  \"engines\": {\r\n    \"node\": \">=22\"\r\n  }\r\n}\r\n",
			want: "{\r\n  \"a\": 2,\r\n  \"engines\": {\r\n    \"node\": \">=22\"\r\n  },\r\n  \"m\": 1\r\n}\r\n",
		},
		{
			// O valor novo vem do template, indentado com espaços: no projeto, com tab.
			name: "valor novo segue a indentação do projeto",
			base: "{\n  \"a\": 1\n}\n", ours: "{\n\t\"a\": 2\n}\n", theirs: "{\n  \"a\": 1,\n  \"engines\": {\n    \"node\": \">=22\",\n    \"npm\": \">=10\"\n  }\n}\n",
			want: "{\n\t\"a\": 2,\n\t\"engines\": {\n\t\t\"node\": \">=22\",\n\t\t\"npm\": \">=10\"\n\t}\n}\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, conflicts, err := command.MergeJSON([]byte(c.base), []byte(c.ours), []byte(c.theirs))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("merge = %q, esperado %q", got, c.want)
			}
			if !slices.Equal(conflicts, c.conflicts) {
				t.Errorf("conflitos = %+v, esperado %+v", conflicts, c.conflicts)
			}
		})
	}
}

// Sem mudança no template, o arquivo do projeto volta igual, byte a byte, mesmo
// com formatação que o merge não escreveria.
func TestMergeJSONUnchangedKeepsBytes(t *testing.T) {
	ours := []byte("{ \"b\":1,\n\t\"a\" :  [1,2] }  \n")
	got, conflicts, err := command.MergeJSON([]byte(`{"a": [1, 2], "b": 1}`), ours, []byte(`{"b": 1, "a": [1,2]}`))
	if err != nil || len(conflicts) != 0 || !bytes.Equal(got, ours) {
		t.Errorf("merge = %q, %v, %v", got, conflicts, err)
	}
}

// O que não é um objeto JSON é recusado, e o update usa o merge de texto.
func TestMergeJSONRefusesNonObjects(t *testing.T) {
	for name, content := range map[string]string{
		"lista":        `[1, 2]`,
		"comentário":   "{\n  // x\n  \"a\": 1\n}\n",
		"BOM":          "\ufeff{\"a\": 1}",
		"dois objetos": `{"a": 1} {"b": 2}`,
		"vírgula":      `{"a": 1,}`,
	} {
		if _, _, err := command.MergeJSON([]byte(`{"a": 1}`), []byte(content), []byte(`{"a": 2}`)); err == nil {
			t.Errorf("%s: sem erro", name)
		}
	}
}

// Um comando que mescla no package.json de um projeto com \r\n não deixa linhas
// com \n sozinho, e o remove devolve o arquivo como era.
func TestMergeKeepsCRLF(t *testing.T) {
	root := newProject(t, nodeLayered, "")
	crlf := strings.ReplaceAll(readFile(t, root, "package.json"), "\n", "\r\n")
	writeFile(t, root, "package.json", crlf)
	mustAdd(t, root, "db postgres")
	got := readFile(t, root, "package.json")
	if !strings.Contains(got, `"pg"`) {
		t.Fatalf("package.json sem o pg:\n%s", got)
	}
	if lone := strings.Count(got, "\n") - strings.Count(got, "\r\n"); lone > 0 {
		t.Errorf("package.json com %d linhas sem \\r:\n%q", lone, got)
	}
	mustRemove(t, root, "db postgres")
	if got := readFile(t, root, "package.json"); got != crlf {
		t.Errorf("depois do remove:\n%q\nesperado:\n%q", got, crlf)
	}
}

// Um lado apagou uma linha e o outro a mudou, e os dois fizeram a mesma mudança
// na linha vizinha: é um conflito, não a versão de quem manteve a linha.
func TestUpdateDeleteVersusEdit(t *testing.T) {
	const dockerfile = "FROM python:3.13\nRUN apt-get install -y vim\nCOPY . .\n"
	for _, c := range []struct {
		name, ours, theirs string
	}{
		{"o projeto apagou", "FROM python:3.14\nCOPY . .\n", "FROM python:3.14\nRUN apt-get install -y vim curl\nCOPY . .\n"},
		{"o template apagou", "FROM python:3.14\nRUN apt-get install -y vim curl\nCOPY . .\n", "FROM python:3.14\nCOPY . .\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, commit, root := updateProject(t)
			release(t, repo, commit, "v5", map[string]string{"Dockerfile": dockerfile})
			runUpdate(t, "v5")
			writeFile(t, root, "Dockerfile", c.ours)
			release(t, repo, commit, "v6", map[string]string{"Dockerfile": c.theirs})
			got := runUpdate(t, "v6", "--dry-run")
			if !slices.ContainsFunc(got.Conflicts, func(conflict template.Conflict) bool { return conflict.Path == "Dockerfile" }) {
				t.Errorf("sem conflito no Dockerfile: %+v", got)
			}
		})
	}
}

// Um arquivo sem quebra de linha no fim continua sem ela depois de um conflito
// na última linha ou de uma linha acrescentada por um dos lados.
func TestUpdateKeepsMissingFinalNewline(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"velho.txt": "a\nb", "mudado.txt": "a\nb"})
	runUpdate(t, "v5")
	writeFile(t, root, "velho.txt", "a\nB")
	writeFile(t, root, "mudado.txt", "a\nb\nmeu")
	release(t, repo, commit, "v6", map[string]string{"velho.txt": "a\nC", "mudado.txt": "a\nB"})
	got := runUpdate(t, "v6", "--force")
	if len(got.Conflicts) != 1 || got.Conflicts[0].Path != "velho.txt" {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
	for rel, want := range map[string]string{"velho.txt": "a\nC", "mudado.txt": "a\nB\nmeu"} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
}

// Dois arquivos que só têm em comum o boilerplate (package, imports, chaves e
// linhas em branco, que outros arquivos também têm) não são um renome: o
// template apagou um e criou outro, e o arquivo que o projeto mudou fica onde
// está, com o aviso.
func TestUpdateRenameNeedsRealSimilarity(t *testing.T) {
	repo, commit, root := updateProject(t)
	handler := func(name, body string) string {
		return "package handlers\n\nimport (\n\t\"encoding/json\"\n\t\"net/http\"\n\t\"time\"\n)\n\nfunc " + name + "(w http.ResponseWriter, r *http.Request) {\n\t" + body + "\n}\n"
	}
	health := handler("Health", "w.WriteHeader(http.StatusOK)")
	metrics := handler("Metrics", `json.NewEncoder(w).Encode(time.Now())`)
	release(t, repo, commit, "v5", map[string]string{
		"internal/handlers/health.go": health,
		"internal/handlers/users.go":  handler("Users", `json.NewEncoder(w).Encode([]string{})`),
	})
	runUpdate(t, "v5")
	mine := strings.Replace(health, "\tw.WriteHeader", "\tw.Header().Set(\"X-Meu\", \"1\")\n\tw.WriteHeader", 1)
	writeFile(t, root, "internal/handlers/health.go", mine)
	release(t, repo, commit, "v6", map[string]string{"internal/handlers/metrics.go": metrics}, "internal/handlers/health.go")

	got := runUpdate(t, "v6")
	if len(got.Conflicts) != 0 {
		t.Errorf("conflitos = %+v", got.Conflicts)
	}
	if !exists(root, "internal/handlers/health.go") || readFile(t, root, "internal/handlers/health.go") != mine {
		t.Errorf("health.go mudou ou saiu: %+v", got)
	}
	if got := readFile(t, root, "internal/handlers/metrics.go"); got != metrics {
		t.Errorf("metrics.go = %q", got)
	}
	if !slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.HasPrefix(w, "internal/handlers/health.go: saiu do template") }) {
		t.Errorf("avisos = %v", got.Warnings)
	}
}

// Um comando cuja receita é só do projeto (não veio do template) não roda nas
// versões do template: o código dele fica como está, sem aviso nem conflito.
func TestUpdateKeepsProjectOwnRecipe(t *testing.T) {
	repo, commit, root := updateProject(t)
	writeFile(t, root, ".crudding/commands/minha.crud", `{"args": [{"name": "name", "type": "name"}], "files": [{"from": "a.tmpl", "to": "minha/{{.name}}.txt"}]}`)
	writeFile(t, root, ".crudding/commands/minha/a.tmpl", "{{.name}}\n")
	mustAdd(t, root, "minha coisa")
	writeFile(t, root, "minha/coisa.txt", "coisa\nmudada\n")
	before := readTree(t, root)
	release(t, repo, commit, "v5", map[string]string{"Dockerfile": "FROM python:3.15\n" + numbered})

	got := runUpdate(t, "v5")
	if len(got.Conflicts) != 0 || slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "minha") }) {
		t.Errorf("update = %+v", got)
	}
	for _, rel := range []string{".crudding/commands/minha.crud", ".crudding/commands/minha/a.tmpl", "minha/coisa.txt"} {
		if readFile(t, root, rel) != before[rel] {
			t.Errorf("%s mudou", rel)
		}
	}
	mustRemove(t, root, "minha coisa")
}

// O projeto pôs um item no fim de uma lista, e o template mudou o que era o
// último: os dois ficam, com a vírgula entre eles, sem conflito.
func TestUpdateListItemAfterChangedLast(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"pyproject.toml": "dependencies = [\n  \"fastapi>=0.115\",\n  \"uvicorn>=0.30\"\n]\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "pyproject.toml", "dependencies = [\n  \"fastapi>=0.115\",\n  \"uvicorn>=0.30\",\n  \"redis>=5\"\n]\n")
	release(t, repo, commit, "v6", map[string]string{"pyproject.toml": "dependencies = [\n  \"fastapi>=0.115\",\n  \"uvicorn>=0.32\"\n]\n"})
	if got := runUpdate(t, "v6"); len(got.Conflicts) != 0 {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	if got, want := readFile(t, root, "pyproject.toml"), "dependencies = [\n  \"fastapi>=0.115\",\n  \"uvicorn>=0.32\",\n  \"redis>=5\"\n]\n"; got != want {
		t.Errorf("pyproject.toml = %q, esperado %q", got, want)
	}
}

// Com --force, a linha que os dois mudaram fica como no template, e a vírgula
// que o projeto pôs nela para acrescentar um item continua.
func TestUpdateForceKeepsListComma(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"src/app.ts": "app.use(\n  cors(),\n  json()\n);\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "src/app.ts", "app.use(\n  cors(),\n  json({ limit: \"1mb\" }),\n  helmet()\n);\n")
	release(t, repo, commit, "v6", map[string]string{"src/app.ts": "app.use(\n  cors(),\n  json({ limit: \"5mb\" })\n);\n"})
	if got := runUpdate(t, "v6", "--dry-run"); len(got.Conflicts) != 1 {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	runUpdate(t, "v6", "--force")
	if got, want := readFile(t, root, "src/app.ts"), "app.use(\n  cors(),\n  json({ limit: \"5mb\" }),\n  helmet()\n);\n"; got != want {
		t.Errorf("app.ts = %q, esperado %q", got, want)
	}
}

// O projeto subiu as mesmas versões que o template (go get -u), e o template
// ainda pôs um pacote entre elas: fica o do template, sem conflito.
func TestUpdateSameBumpPlusTemplateInsert(t *testing.T) {
	repo, commit, root := updateProject(t)
	gomod := "require (\n\tgithub.com/gin-gonic/gin v1.10.0\n\tgithub.com/lib/pq v1.10.9\n)\n"
	release(t, repo, commit, "v5", map[string]string{"go.mod": gomod})
	runUpdate(t, "v5")
	bumped := strings.NewReplacer("v1.10.0", "v1.11.0", "v1.10.9", "v1.11.1").Replace(gomod)
	writeFile(t, root, "go.mod", bumped)
	want := strings.Replace(bumped, "v1.11.0\n", "v1.11.0\n\tgithub.com/google/uuid v1.6.0\n", 1)
	release(t, repo, commit, "v6", map[string]string{"go.mod": want})
	if got := runUpdate(t, "v6"); len(got.Conflicts) != 0 {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	if got := readFile(t, root, "go.mod"); got != want {
		t.Errorf("go.mod = %q, esperado %q", got, want)
	}
}

// O template trocou o fim das linhas de um arquivo (\n para \r\n e o contrário),
// e o projeto acrescentou linhas nele: o merge não vê conflito em cada linha, e o
// arquivo fica todo com o fim de linha novo do template.
func TestUpdateTemplateChangesLineEndings(t *testing.T) {
	repo, commit, root := updateProject(t)
	release(t, repo, commit, "v5", map[string]string{"lf.txt": "a\nb\nc\n", "crlf.txt": "a\r\nb\r\nc\r\n"})
	runUpdate(t, "v5")
	writeFile(t, root, "lf.txt", "a\nb\nc\nmeu\n")
	writeFile(t, root, "crlf.txt", "a\r\nb\r\nmeu\r\nc\r\n")
	release(t, repo, commit, "v6", map[string]string{"lf.txt": "a\r\nB\r\nc\r\n", "crlf.txt": "A\nb\nc\n"})
	if got := runUpdate(t, "v6"); len(got.Conflicts) != 0 {
		t.Fatalf("conflitos = %+v", got.Conflicts)
	}
	for rel, want := range map[string]string{"lf.txt": "a\r\nB\r\nc\r\nmeu\r\n", "crlf.txt": "A\nb\nmeu\nc\n"} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, esperado %q", rel, got, want)
		}
	}
}

// Um JSON que o template renomeou e mudou leva as chaves que o projeto mudou,
// juntado chave por chave; com \r\n no projeto, o novo também fica com \r\n.
func TestUpdateRenamedJSON(t *testing.T) {
	repo, commit, root := updateProject(t)
	config := "{\n  \"port\": 8080,\n  \"log\": \"info\",\n  \"cors\": [\"*\"],\n  \"timeout\": 30\n}\n"
	release(t, repo, commit, "v5", map[string]string{"config/app.json": config})
	runUpdate(t, "v5")
	writeFile(t, root, "config/app.json", strings.ReplaceAll(strings.Replace(config, `"log": "info"`, `"log": "debug"`, 1), "\n", "\r\n"))
	release(t, repo, commit, "v6", map[string]string{"config/settings.json": strings.Replace(config, `"timeout": 30`, `"timeout": 60`, 1)}, "config/app.json")
	got := runUpdate(t, "v6")
	if len(got.Conflicts) != 0 || !slices.Contains(got.Removed, "config/app.json") {
		t.Fatalf("update = %+v", got)
	}
	want := strings.ReplaceAll("{\n  \"port\": 8080,\n  \"log\": \"debug\",\n  \"cors\": [\"*\"],\n  \"timeout\": 60\n}\n", "\n", "\r\n")
	if got := readFile(t, root, "config/settings.json"); got != want {
		t.Errorf("settings.json = %q, esperado %q", got, want)
	}
}

// Dois updates seguidos e dois rollbacks devolvem o projeto como era.
func TestRollbackTwoUpdates(t *testing.T) {
	repo, commit, root := updateProject(t)
	writeFile(t, root, "Dockerfile", readFile(t, root, "Dockerfile")+"CMD meu\n")
	release(t, repo, commit, "v5", map[string]string{"novo.txt": "v5\n"})
	before := readTree(t, root)
	runUpdate(t, "v3")
	middle := readTree(t, root)
	runUpdate(t, "v5")
	runUpdate(t, "rollback")
	assertSameTree(t, middle, readTree(t, root))
	runUpdate(t, "rollback")
	assertSameTree(t, before, readTree(t, root))
}

// Uma migração do template renumerada no projeto continua lá nos updates
// seguidos: não volta com o número do template nem some.
func TestUpdateRenumberedMigrationStays(t *testing.T) {
	templatesDir(t)
	source := newProject(t, goLayered, "db postgres")
	files := readTree(t, source)
	maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasSuffix(name, "/") })
	repo, commit := gitRepo(t, files)
	gitTag(t, repo, "v1")
	mustAdd(t, repo, "migration audit at:datetime")
	commit()
	gitTag(t, repo, "v2")
	writeFile(t, repo, "README.md", readFile(t, repo, "README.md")+"\nv3\n")
	commit()
	gitTag(t, repo, "v3")

	runOK(t, "template", "pull", repo, "api", "--ref", "v1")
	work := t.TempDir()
	t.Chdir(work)
	runOK(t, "template", "use", "api", "loja", "--", "crud", "product", "name:str")
	root := filepath.Join(work, "loja")
	t.Chdir(root)
	runUpdate(t, "v2")
	listMigrations := func() []string {
		entries, err := os.ReadDir(filepath.Join(root, "migrations"))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return names
	}
	want := []string{"000001_create_product.down.sql", "000001_create_product.up.sql", "000002_create_audit.down.sql", "000002_create_audit.up.sql"}
	if got := listMigrations(); !slices.Equal(got, want) {
		t.Fatalf("migrações depois da v2 = %v", got)
	}
	got := runUpdate(t, "v3")
	if len(got.Conflicts) != 0 || len(got.Created) != 0 || len(got.Removed) != 0 {
		t.Errorf("update = %+v", got)
	}
	if got := listMigrations(); !slices.Equal(got, want) {
		t.Errorf("migrações depois da v3 = %v", got)
	}
	mustRemove(t, root, "migration audit")
	mustAdd(t, root, "crud order total:decimal")
}
