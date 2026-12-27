package cli

import (
	"slices"
	"testing"
)

func TestCompressPaths(t *testing.T) {
	cases := []struct {
		name  string
		paths []string
		want  []string
	}{
		{"vazio", nil, nil},
		{"um arquivo", []string{"src/app/main.py"}, []string{"src/app/main.py"}},
		{
			"mesma pasta e extensão",
			[]string{"src/app/product/service.py", "src/app/product/controller.py", "src/app/product/models.py"},
			[]string{"src/app/product/{controller,models,service}.py"},
		},
		{
			"mesmo nome em pastas irmãs",
			[]string{"internal/models/product.go", "internal/types/product.go", "internal/service/product.go", "internal/handlers/product.go"},
			[]string{"internal/{handlers,models,service,types}/product.go"},
		},
		{
			"prefixo e sufixo comuns",
			[]string{"user_handler.go", "user_model.go", "user_service.go"},
			[]string{"user_{handler,model,service}.go"},
		},
		{
			"sufixo comum",
			[]string{"uc/create_invoice.py", "uc/delete_invoice.py"},
			[]string{"uc/{create,delete}_invoice.py"},
		},
		{
			"extensões diferentes na raiz",
			[]string{"README.md", ".gitignore", "go.mod"},
			[]string{"{.gitignore,README.md,go.mod}"},
		},
		{
			"nome contido em outro",
			[]string{"internal/domain/invoice.go", "internal/domain/invoice_types.go"},
			[]string{"internal/domain/{invoice,invoice_types}.go"},
		},
		{
			"pastas mistas",
			[]string{"src/app/main.py", "project.crud", "src/app/order/models.py", "src/app/order/service.py"},
			[]string{"project.crud", "src/app/main.py", "src/app/order/{models,service}.py"},
		},
		{"duplicados", []string{"a.go", "a.go"}, []string{"a.go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := compressPaths(tc.paths); !slices.Equal(got, tc.want) {
				t.Errorf("compressPaths(%q) = %q, want %q", tc.paths, got, tc.want)
			}
		})
	}
}
