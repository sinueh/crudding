package command

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/fields"
)

// nodeLanguage gera TypeScript: os corpos são validados com zod, que também dá
// os tipos.
type nodeLanguage struct{}

var (
	nodeTypes = map[string]string{
		"str": "string", "text": "string", "int": "number", "float": "number", "decimal": "number", "bool": "boolean",
		"date": "string", "datetime": "Date", "uuid": "string", "ref": "number",
	}
	nodeSchemas = map[string]string{
		"str": "z.string().max(255)", "text": "z.string()", "int": "z.int32()", "float": "z.number()",
		"decimal": "z.number()", "bool": "z.boolean()", "date": "z.iso.date()",
		"datetime": "z.iso.datetime({ offset: true }).transform((value) => new Date(value))",
		"uuid":     "z.uuid()", "ref": "z.int().positive()",
	}
)

// keywords são as palavras que nunca servem de identificador em JS.
func (nodeLanguage) keywords() []string {
	return []string{
		"await", "break", "case", "catch", "class", "const", "continue", "debugger", "default", "delete", "do",
		"else", "enum", "export", "extends", "false", "finally", "for", "function", "if", "import", "in",
		"instanceof", "new", "null", "return", "super", "switch", "this", "throw", "true", "try", "typeof", "var",
		"void", "while", "with",
	}
}

// clashes: as rotas /auth e /health já existem, e a classe do model esconderia a de
// mesmo nome que o código gerado usa (Date, Map...).
func (nodeLanguage) clashes(name string) bool {
	return slices.Contains([]string{
		"auth", "health",
		"array", "boolean", "date", "error", "map", "number", "object", "omit", "partial", "promise", "string",
	}, name)
}

// reservedFields: um objeto com a chave constructor não passa pelo zod como um comum.
func (nodeLanguage) reservedFields() []string        { return []string{"constructor"} }
func (nodeLanguage) dateAsText() bool                { return false } // o driver já devolve texto
func (nodeLanguage) fieldName(f fields.Field) string { return f.Column() }

func (nodeLanguage) typeOf(f fields.Field) string {
	if f.IsUser() {
		return "string"
	}
	return nodeTypes[f.Type]
}

func (nodeLanguage) placeholder(d fields.Dialect, index int) string {
	if d == fields.MySQL {
		return "?"
	}
	return fmt.Sprintf("$%d", index)
}

// literal usa as aspas que o texto não tem: o SQL do postgres tem duplas e o do
// mysql, crases.
func (nodeLanguage) literal(text string) string {
	if !strings.Contains(text, `"`) {
		return string(encodeJSON(text))
	}
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`).Replace(text) + "'"
}

func (nodeLanguage) completeField(field fields.Field, view *FieldView) {
	schema := nodeSchemas[field.Type]
	if view.IsUser {
		schema = "z.string().max(36)"
	}
	if view.Text { // o Postgres recusa o caractere NUL
		schema += `.regex(/^[^\0]*$/, "não pode ter o caractere NUL")`
	}
	if view.Min != "" {
		schema += fmt.Sprintf(".min(%s)", view.Min)
	}
	if field.Type == "decimal" { // a faixa e as casas de NUMERIC(12, 2)
		if view.Min == "" {
			schema += ".min(" + view.Low + ")"
		}
		schema += ".max(" + view.High + fmt.Sprintf(").multipleOf(%g)", math.Pow10(-view.Scale))
	}
	create, patch := schema, schema+".optional()"
	view.Decl = fmt.Sprintf("%s: %s", view.Column, view.Type)
	if field.Nullable {
		create, patch = schema+".nullable().default(null)", schema+".nullable().optional()"
		view.Decl += " | null"
	}
	view.OutDecl = view.Decl
	view.InDecl = fmt.Sprintf("%s: %s", view.Column, create)
	view.PatchDecl = fmt.Sprintf("%s: %s", view.Column, patch)
}

func (nodeLanguage) complete(value *FieldsValue, _ []fields.Field) {
	sample, update := value.payloads()
	value.SamplePayload, value.UpdatePayload = nodeObject(sample), nodeObject(update)
}

func nodeObject(values map[string]json.RawMessage) string {
	if len(values) == 0 {
		return "{}"
	}
	var items []string
	for _, key := range sortedKeys(values) {
		items = append(items, key+": "+string(values[key]))
	}
	return "{ " + strings.Join(items, ", ") + " }"
}
