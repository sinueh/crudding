package command

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/fields"
)

type goLanguage struct{}

var (
	goTypes = map[string]string{
		"str": "string", "text": "string", "int": "int", "float": "float64", "decimal": "json.Number", "bool": "bool",
		"date": "string", "datetime": "time.Time", "uuid": "string", "ref": "uint",
	}
	goInitialisms = map[string]string{
		"id": "ID", "url": "URL", "uri": "URI", "uuid": "UUID", "api": "API", "http": "HTTP", "json": "JSON",
		"xml": "XML", "sql": "SQL", "ip": "IP", "html": "HTML", "css": "CSS", "sku": "SKU",
	}
)

func (goLanguage) keywords() []string {
	return []string{
		"break", "case", "chan", "const", "continue", "default", "defer", "else", "fallthrough", "for",
		"func", "go", "goto", "if", "import", "interface", "map", "package", "range", "return",
		"select", "struct", "switch", "type", "var",
	}
}

// clashes: no modular o model vira um pacote importado em routes.go, junto com os
// de lá. E <nome>.go com _test ou um sistema/arquitetura no fim (item_linux.go)
// fica fora do build.
func (goLanguage) clashes(name string) bool {
	if slices.Contains([]string{"main", "config", "api", "r", "app", "mux", "health", "http", "sql", "gin", "fiber", "chi"}, name) {
		return true
	}
	index := strings.LastIndex(name, "_")
	return index >= 0 && slices.Contains([]string{
		"test",
		"aix", "android", "darwin", "dragonfly", "freebsd", "illumos", "ios", "js", "linux", "netbsd", "openbsd",
		"plan9", "solaris", "wasip1", "windows",
		"386", "amd64", "arm", "arm64", "loong64", "mips", "mips64", "mips64le", "mipsle", "ppc64", "ppc64le",
		"riscv64", "s390x", "wasm",
	}, name[index+1:])
}

func (goLanguage) reservedFields() []string { return nil }
func (goLanguage) dateAsText() bool         { return true }
func (goLanguage) literal(s string) string  { return goString(s) }

func (goLanguage) fieldName(f fields.Field) string {
	var b strings.Builder
	for _, part := range strings.Split(f.Column(), "_") {
		if initialism, ok := goInitialisms[part]; ok {
			b.WriteString(initialism)
		} else {
			b.WriteString(strings.ToUpper(part[:1]) + part[1:])
		}
	}
	return b.String()
}

func (goLanguage) typeOf(f fields.Field) string {
	if f.IsUser() {
		return "string"
	}
	return goTypes[f.Type]
}

func (goLanguage) placeholder(d fields.Dialect, index int) string {
	if d == fields.MySQL {
		return "?"
	}
	return fmt.Sprintf("$%d", index)
}

func (goLanguage) completeField(field fields.Field, view *FieldView) {
	modelType := view.Type
	if field.Nullable {
		modelType = "*" + modelType
	}
	tag := fmt.Sprintf("`json:\"%s\"`", view.Column)
	view.Decl = fmt.Sprintf("%s %s %s", view.Name, modelType, tag)
	view.OutDecl = view.Decl
	// Ponteiro para distinguir "não veio no corpo" do valor zero.
	view.InDecl = fmt.Sprintf("%s *%s %s", view.Name, view.Type, tag)
	view.PatchDecl = view.InDecl
}

func (goLanguage) complete(value *FieldsValue, list []fields.Field) {
	model, types := map[string]bool{"errors": true}, map[string]bool{}
	for _, field := range list {
		// O Validate só tem o que conferir nestes casos.
		if field.Type != "owner" && (!field.Nullable || field.Min != "" || slices.Contains([]string{"str", "text", "int", "decimal", "date", "uuid", "ref"}, field.Type)) {
			types["errors"] = true
		}
		switch field.Type {
		case "str", "text":
			types["strings"] = true
		case "decimal":
			model["encoding/json"], types["encoding/json"], types["strings"] = true, true, true
		case "date":
			types["time"] = true
		case "datetime":
			model["time"], types["time"] = true, true
		case "uuid":
			types["strings"] = true
		}
	}
	value.ModelImports, value.TypesImports = sortedKeys(model), sortedKeys(types)
	sample, update := value.payloads()
	sampleBody, _ := json.Marshal(sample)
	updateBody, _ := json.Marshal(update)
	value.SamplePayload, value.UpdatePayload = goString(string(sampleBody)), goString(string(updateBody))
}

// goString devolve text como literal de string Go: entre crases quando possível.
func goString(text string) string {
	if !strings.Contains(text, "`") {
		return "`" + text + "`"
	}
	encoded, _ := json.Marshal(text)
	return string(encoded)
}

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
