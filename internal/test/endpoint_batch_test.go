package test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/cli"
	"github.com/sinueh/crudding/internal/generator"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/project"
)

// listDirs devolve as pastas de root, para conferir que um rollback também
// apaga as pastas criadas.
func listDirs(t *testing.T, root string) []string {
	t.Helper()
	var dirs []string
	err := filepath.WalkDir(root, func(target string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			rel, _ := filepath.Rel(root, target)
			dirs = append(dirs, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

func TestAddTypedEndpointsOrdersByRefs(t *testing.T) {
	root, m := generateProject(t, project.Config{ProjectName: "Sample", Language: "go", Framework: "gin", Architecture: "hexagonal", Database: "postgres"})
	batch := []generator.EndpointOptions{
		{Name: "cart_item", Specs: cartItemFields},
		{Name: "cart", Specs: []string{"customer:str"}},
		{Name: "product", Specs: []string{"store:ref", "name:str"}},
		{Name: "store", Specs: []string{"name:str"}},
	}
	result, err := generator.AddTypedEndpoints(root, m, batch, templates)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cart", "store", "product", "cart_item"}; !slices.Equal(result.Names, want) {
		t.Errorf("Names = %v, want %v", result.Names, want)
	}
	assertFilesExist(t, root,
		"migrations/000002_create_cart.up.sql",
		"migrations/000003_create_store.up.sql",
		"migrations/000004_create_product.up.sql",
		"migrations/000005_create_cart_item.up.sql",
	)
	for _, path := range result.Modified {
		if slices.Contains(result.Created, path) {
			t.Errorf("%s aparece em Created e em Modified", path)
		}
	}
	updated, err := manifest.Read(filepath.Join(root, manifest.FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, opts := range batch {
		if !updated.HasEndpoint(opts.Name) {
			t.Errorf("project.crud sem o endpoint %s", opts.Name)
		}
	}
}

func TestAddTypedEndpointsRollsBack(t *testing.T) {
	root, m := generateProject(t, project.Config{ProjectName: "Sample", Language: "python", Framework: "fastapi", Architecture: "modular", Database: "postgres"})
	files, dirs := readTree(t, root), listDirs(t, root)
	for _, testCase := range []struct {
		batch []generator.EndpointOptions
		want  string
	}{
		// coupon e order são criados antes de template falhar: tudo é desfeito.
		{[]generator.EndpointOptions{
			{Name: "coupon", Specs: []string{"code:str"}},
			{Name: "order", Specs: []string{"coupon:ref", "total:decimal"}},
			{Name: "template", Specs: []string{"name:str"}},
		}, "endpoint template: "},
		{[]generator.EndpointOptions{
			{Name: "a", Specs: []string{"b:ref"}},
			{Name: "b", Specs: []string{"a:ref"}},
		}, "ref circular no lote: a → b → a"},
		{[]generator.EndpointOptions{
			{Name: "coupon", Specs: []string{"code:str"}},
			{Name: "coupon", Specs: []string{"code:str"}},
		}, `"coupon" repetido no lote`},
	} {
		if _, err := generator.AddTypedEndpoints(root, m, testCase.batch, templates); err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("AddTypedEndpoints(%+v) err = %v, want contendo %q", testCase.batch, err, testCase.want)
		}
		if !maps.Equal(readTree(t, root), files) || !slices.Equal(listDirs(t, root), dirs) {
			t.Fatalf("AddTypedEndpoints(%+v) recusado alterou o projeto", testCase.batch)
		}
	}
}

func TestCLIAddEndpointBatch(t *testing.T) {
	tmp := t.TempDir()
	chdirTemp(t, tmp)
	var stdout, stderr bytes.Buffer
	if code := cli.Run([]string{"new", "n:loja", "l:go", "f:gin", "a:layered", "d:postgres"}, &stdout, &stderr); code != 0 {
		t.Fatalf("new: %s", stderr.String())
	}
	chdirTemp(t, filepath.Join(tmp, "loja"))

	stdout.Reset()
	args := []string{"add", "endpoint", "product", "store:ref", "name:str", "--", "store", "name:str", "--json"}
	if code := cli.Run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("Run(%v) = %d, stderr = %q", args, code, stderr.String())
	}
	var report struct {
		Routes  []string `json:"routes"`
		Created []string `json:"created"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("saída --json inválida: %v\n%s", err, stdout.String())
	}
	if len(report.Routes) < 2 || !strings.Contains(report.Routes[0], "/store") || !strings.Contains(report.Routes[len(report.Routes)-1], "/product") {
		t.Errorf("routes = %v, want store antes de product", report.Routes)
	}
	if !slices.Contains(report.Created, "migrations/000002_create_store.up.sql") || !slices.Contains(report.Created, "migrations/000003_create_product.up.sql") {
		t.Errorf("created = %v", report.Created)
	}

	for _, testCase := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "endpoint", "coupon", "code:str", "--", "--protected"}, "falta o nome do endpoint"},
		{[]string{"add", "endpoint", "coupon", "code:str", "--", "order", "total:money"}, "order total:money: "},
	} {
		stderr.Reset()
		if code := cli.Run(testCase.args, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), testCase.want) {
			t.Errorf("Run(%v) = %d, stderr = %q, want contendo %q", testCase.args, code, stderr.String(), testCase.want)
		}
	}
}
