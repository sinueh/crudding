package test

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/cli"
	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/template"
)

var (
	goLayered     = command.Config{Language: "go", Framework: "gin", Architecture: "layered"}
	pythonLayered = command.Config{Language: "python", Framework: "fastapi", Architecture: "layered"}
	nodeLayered   = command.Config{Language: "node", Runtime: "ts", Framework: "express", Architecture: "layered"}
)

// TestMain isola os testes dos pacotes de comandos e dos templates do usuário,
// apontando o pacote padrão para a pasta commands/ local (sem acesso à rede).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "crudding-packs-")
	if err != nil {
		panic(err)
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("não foi possível localizar internal/test/helpers_test.go")
	}
	commandsDir := filepath.Join(filepath.Dir(file), "..", "..", "commands")
	os.Setenv(command.UserDirEnv, filepath.Join(dir, "commands"))
	os.Setenv(command.DefaultDirEnv, commandsDir)
	os.Setenv(template.DirEnv, filepath.Join(dir, "templates"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func exists(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// readTree lê o projeto inteiro: pastas valem "" e arquivos, o conteúdo.
func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, name)
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			tree[rel+"/"] = ""
			return nil
		}
		content, err := os.ReadFile(name)
		tree[rel] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func assertSameTree(t *testing.T, want, got map[string]string) {
	t.Helper()
	keys := slices.Collect(maps.Keys(want))
	for key := range got {
		if _, ok := want[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		before, had := want[key]
		after, has := got[key]
		switch {
		case !has:
			t.Errorf("%s sumiu", key)
		case !had:
			t.Errorf("%s sobrou:\n%s", key, after)
		case before != after:
			t.Errorf("%s mudou:\n--- antes\n%s\n--- depois\n%s", key, before, after)
		}
	}
}

// parseSteps lê "db postgres -- auth" como na linha de comando.
func parseSteps(t *testing.T, line string) []command.Step {
	t.Helper()
	steps, err := cli.ParseSteps(strings.Fields(line))
	if err != nil {
		t.Fatal(err)
	}
	return steps
}

func newProject(t *testing.T, config command.Config, steps string) string {
	t.Helper()
	config.Name = "demo"
	catalog, err := command.OpenCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	root := filepath.Join(t.TempDir(), "demo")
	if _, err := command.New(root, config, catalog, parseSteps(t, steps)); err != nil {
		t.Fatalf("New(%+v, %q): %v", config, steps, err)
	}
	return root
}

func add(root, line string) (command.Result, error) {
	steps, err := cli.ParseSteps(strings.Fields(line))
	if err != nil {
		return command.Result{}, err
	}
	catalog, err := command.OpenCatalog(root)
	if err != nil {
		return command.Result{}, err
	}
	defer catalog.Close()
	return command.Add(root, catalog, steps)
}

func mustAdd(t *testing.T, root, line string) command.Result {
	t.Helper()
	result, err := add(root, line)
	if err != nil {
		t.Fatalf("add %s: %v", line, err)
	}
	return result
}

// failAdd confere que o comando falha com want na mensagem e sem mexer no projeto.
func failAdd(t *testing.T, root, line, want string) {
	t.Helper()
	before := readTree(t, root)
	_, err := add(root, line)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("add %s: err = %v, esperado algo com %q", line, err, want)
	}
	assertSameTree(t, before, readTree(t, root))
}

func mustRemove(t *testing.T, root, line string) command.Result {
	t.Helper()
	name, arg, _ := strings.Cut(line, " ")
	result, err := command.Remove(root, name, arg)
	if err != nil {
		t.Fatalf("remove %s: %v", line, err)
	}
	return result
}

// customProject é um projeto sem stack, só com as receitas dadas.
func customProject(t *testing.T, recipes map[string]string) string {
	t.Helper()
	root := t.TempDir()
	if _, err := command.Init(root, command.Config{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	for rel, content := range recipes {
		writeFile(t, root, ".crudding/commands/"+rel, content)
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
		t.Fatalf("crudding %s: código %d\n%s", strings.Join(args, " "), code, stderr)
	}
	return stdout
}

func runFail(t *testing.T, want string, args ...string) {
	t.Helper()
	code, _, stderr := runCLI(args...)
	if code == 0 || !strings.Contains(stderr, want) {
		t.Fatalf("crudding %s: código %d, stderr %q, esperado algo com %q", strings.Join(args, " "), code, stderr, want)
	}
}
