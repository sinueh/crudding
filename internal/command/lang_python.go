package command

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/fields"
)

type pythonLanguage struct{}

var pythonTypes = map[string]string{
	"str": "str", "text": "str", "int": "int", "float": "float", "decimal": "Decimal", "bool": "bool",
	"date": "date", "datetime": "datetime", "uuid": "UUID", "ref": "int",
}

func (pythonLanguage) keywords() []string {
	return []string{
		"and", "as", "assert", "async", "await", "break", "class", "continue", "def", "del", "elif", "else",
		"except", "false", "finally", "for", "from", "global", "if", "import", "in", "is", "lambda", "none",
		"nonlocal", "not", "or", "pass", "raise", "return", "true", "try", "while", "with", "yield",
	}
}

// clashes: no modular o model vira uma pasta ao lado do main.py e do auth/, e a
// classe dele (Decimal, Field) esconderia a importada no mesmo arquivo.
func (pythonLanguage) clashes(name string) bool {
	return slices.Contains([]string{"main", "auth", "decimal", "field", "base_model"}, name)
}

// reservedFields são atributos do BaseModel do Pydantic.
func (pythonLanguage) reservedFields() []string {
	return []string{
		"copy", "dict", "json", "schema", "schema_json", "construct", "validate", "fields",
		"parse_obj", "parse_raw", "parse_file", "from_orm", "update_forward_refs", "metadata", "registry",
		"model_*",
	}
}
func (pythonLanguage) dateAsText() bool                       { return false }
func (pythonLanguage) fieldName(f fields.Field) string        { return f.Column() }
func (pythonLanguage) placeholder(fields.Dialect, int) string { return "%s" }

// literal devolve text como literal de string Python entre aspas simples.
func (pythonLanguage) literal(text string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`).Replace(text) + "'"
}

func (pythonLanguage) typeOf(f fields.Field) string {
	if f.IsUser() {
		return "str"
	}
	return pythonTypes[f.Type]
}

func (pythonLanguage) completeField(field fields.Field, view *FieldView) {
	var constraint []string
	switch {
	case view.MaxLen > 0:
		constraint = append(constraint, fmt.Sprintf("max_length=%d", view.MaxLen))
	case view.IsRef && !view.IsUser:
		constraint = append(constraint, "gt=0")
	case view.Min != "":
		constraint = append(constraint, "ge="+view.Min)
	}
	declare := func(optional bool) string {
		annotation, args := view.Type, slices.Clone(constraint)
		if optional {
			annotation += " | None"
			if len(args) == 0 {
				return fmt.Sprintf("%s: %s = None", view.Column, annotation)
			}
			args = slices.Insert(args, 0, "default=None")
		}
		if len(args) == 0 {
			return fmt.Sprintf("%s: %s", view.Column, annotation)
		}
		return fmt.Sprintf("%s: %s = Field(%s)", view.Column, annotation, strings.Join(args, ", "))
	}
	view.InDecl, view.PatchDecl = declare(field.Nullable), declare(true)
	view.OutDecl = fmt.Sprintf("%s: %s", view.Column, view.Type)
	if field.Nullable {
		view.OutDecl += " | None = None"
	}
	view.Decl = view.OutDecl
}

func (pythonLanguage) complete(value *FieldsValue, list []fields.Field) {
	imports := map[string]bool{}
	var datetimes []string
	pydantic := []string{"BaseModel"}
	for index, field := range list {
		view := value.List[index]
		switch field.Type {
		case "decimal":
			imports["from decimal import Decimal"] = true
		case "date", "datetime":
			if !slices.Contains(datetimes, field.Type) {
				datetimes = append(datetimes, field.Type)
			}
		case "uuid":
			imports["from uuid import UUID"] = true
		}
		if !view.IsOwner && strings.Contains(view.PatchDecl, "Field(") && !slices.Contains(pydantic, "Field") {
			pydantic = append(pydantic, "Field")
		}
	}
	if len(datetimes) > 0 {
		slices.Sort(datetimes)
		imports["from datetime import "+strings.Join(datetimes, ", ")] = true
	}
	if value.HasRequired {
		pydantic = append(pydantic, "field_validator")
	}
	imports["from pydantic import "+strings.Join(pydantic, ", ")] = true
	value.ModelImports = sortedKeys(imports)
	sample, update := value.payloads()
	value.SamplePayload, value.UpdatePayload = pythonDict(sample), pythonDict(update)
}

func pythonDict(values map[string]json.RawMessage) string {
	var items []string
	for _, key := range sortedKeys(values) {
		value := string(values[key])
		switch value {
		case "true":
			value = "True"
		case "false":
			value = "False"
		}
		items = append(items, fmt.Sprintf("%q: %s", key, value))
	}
	return "{" + strings.Join(items, ", ") + "}"
}
