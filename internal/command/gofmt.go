package command

import (
	"bytes"
	"go/format"
	"os"
	"path/filepath"
	"strings"
)

// goModule lê o nome do módulo no go.mod do projeto ("" se não houver).
func goModule(root string) string {
	content, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(content), "\n") {
		if module, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(module)
		}
	}
	return ""
}

// formatGo aplica o gofmt. Código que não compila fica como está, para o erro
// aparecer no go build.
func formatGo(content []byte) []byte {
	if formatted, err := format.Source(content); err == nil {
		return formatted
	}
	return content
}

// isFormattedGo evita reformatar um arquivo do usuário que não segue o gofmt.
func isFormattedGo(content []byte) bool {
	formatted, err := format.Source(content)
	return err == nil && bytes.Equal(formatted, content)
}
