package command

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/sinueh/crudding/internal/fields"
	"github.com/sinueh/crudding/internal/manifest"
)

// FieldsValue é o valor de um argumento do tipo fields nos templates: os campos
// já parseados e traduzidos via stack.json (ou valores padrão), mais o que
// depende do conjunto (SQL, exemplos para os testes). {{.fields}} imprime os
// campos como na linha de comando, para repassá-los a outro comando em "use".
type FieldsValue struct {
	List        []FieldView
	HasRequired bool
	// HasRequiredRef: criar um registro exige outro já existente.
	HasRequiredRef bool
	HasUnique      bool
	// Owner é o campo do tipo owner, ou nil.
	Owner *FieldView
	// Store é "sql" quando o projeto tem postgres ou mysql, senão "memory".
	Store                  string
	Dialect                string // "postgres", "mysql" ou ""
	SQL                    fields.Queries
	CreateTable, DropTable string
	RequiredColumns        string            // colunas obrigatórias entre aspas: "a", "b"
	SamplePayload          string            // corpo JSON de criação
	UpdatePayload          string            // corpo JSON de alteração
	SampleValues           map[string]string // coluna -> valor JSON de exemplo para criação
	UpdateValues           map[string]string // coluna -> valor JSON de exemplo para alteração

	spec string
}

func (f FieldsValue) String() string { return f.spec }

// FieldView é um campo pronto para os templates.
type FieldView struct {
	Name      string // identificador na linguagem (image_url, ImageURL, imageUrl)
	Snake     string // coluna em snake_case (image_url, category_id)
	Kebab     string // coluna em kebab-case (image-url, category-id)
	Pascal    string // coluna em PascalCase (ImageUrl, CategoryId)
	Camel     string // coluna em camelCase (imageUrl, categoryId)
	Column    string // coluna e chave JSON (<nome>_id em ref)
	Kind      string // tipo no crudding (str, decimal, ref...)
	Type      string // tipo na linguagem
	RefTable  string // tabela referenciada em ref/owner ("" nos demais)
	Decl      string // declaração padrão ("nome: tipo")
	InDecl    string // declaração de entrada
	PatchDecl string // declaração de alteração parcial
	OutDecl   string // declaração de saída
	Sample    string // valor de exemplo em JSON para criação
	Update    string // valor de exemplo em JSON para alteração
	Nullable  bool
	Required  bool
	IsRef     bool
	IsUser    bool   // ref para users: o id é texto (UUID)
	IsOwner   bool   // vem do usuário autenticado, não do corpo
	MaxLen    int    // tamanho máximo de str (0 = sem limite)
	Min       string // menor valor aceito ("" = sem limite)
	// Low e High são a faixa que a coluna aceita (int, decimal e ref; "" nos
	// demais), Digits e Scale, os dígitos e as casas de um decimal, e Step, o
	// menor incremento decimal (ex.: "0.01"). Min, se houver, fica sempre dentro dela.
	Low, High     string
	Digits, Scale int
	Step          string
	Text          bool // str ou text: o Postgres recusa o caractere NUL
	Unique        bool // não se repete (por dono, se houver owner)
}

// fieldProfile aplica as regras declarativas de "fields" do stack.json de
// qualquer linguagem (ou padrões agnósticos quando ausente).
type fieldProfile struct {
	config *FieldsConfig
}

func profileFor(catalog *Catalog, langName string) fieldProfile {
	var cfg *FieldsConfig
	if catalog != nil && langName != "" {
		if stack, ok := catalog.LookupStack(langName); ok {
			cfg = stack.Fields
		}
	}
	return fieldProfile{config: cfg}
}

func (p fieldProfile) keywords() []string {
	if p.config == nil {
		return nil
	}
	return p.config.Keywords
}

func (p fieldProfile) reservedFields() []string {
	if p.config == nil {
		return nil
	}
	return p.config.ReservedFields
}

func (p fieldProfile) clashes(name string) bool {
	if p.config == nil {
		return false
	}
	for _, pattern := range p.config.Clashes {
		if matchWildcard(name, pattern) {
			return true
		}
	}
	return false
}

func matchWildcard(name, pattern string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(name, prefix)
	}
	if suffix, ok := strings.CutPrefix(pattern, "*"); ok {
		return strings.HasSuffix(name, suffix)
	}
	return name == pattern
}

func (p fieldProfile) fieldName(f fields.Field) string {
	col := f.Column()
	if p.config == nil {
		return col
	}
	switch strings.ToLower(strings.TrimSpace(p.config.FieldCase)) {
	case "pascal":
		var b strings.Builder
		for _, part := range strings.Split(col, "_") {
			if init, ok := p.config.Initialisms[part]; ok {
				b.WriteString(init)
			} else if part != "" {
				b.WriteString(strings.ToUpper(part[:1]) + part[1:])
			}
		}
		return b.String()
	case "camel":
		var b strings.Builder
		for i, part := range strings.Split(col, "_") {
			if part == "" {
				continue
			}
			if i == 0 {
				b.WriteString(part)
			} else if init, ok := p.config.Initialisms[part]; ok {
				b.WriteString(init)
			} else {
				b.WriteString(strings.ToUpper(part[:1]) + part[1:])
			}
		}
		return b.String()
	default:
		return col
	}
}

func (p fieldProfile) typeOf(f fields.Field) string {
	if p.config != nil {
		if f.IsUser() {
			if p.config.UserType != "" {
				return p.config.UserType
			}
			if t := p.config.Types["user"]; t != "" {
				return t
			}
			if t := p.config.Types["str"]; t != "" {
				return t
			}
		}
		if t := p.config.Types[f.Type]; t != "" {
			return t
		}
	}
	if f.IsUser() {
		return "str"
	}
	return f.Type
}

func (p fieldProfile) placeholder(d fields.Dialect, index int) string {
	if p.config != nil && len(p.config.Placeholder) > 0 {
		pattern := p.config.Placeholder[string(d)]
		if pattern == "" {
			pattern = p.config.Placeholder["default"]
		}
		if pattern != "" {
			return strings.ReplaceAll(pattern, "%d", strconv.Itoa(index))
		}
	}
	if d == fields.MySQL {
		return "?"
	}
	return fmt.Sprintf("$%d", index)
}

func (p fieldProfile) literal(text string) string {
	style := ""
	if p.config != nil {
		style = strings.ToLower(strings.TrimSpace(p.config.StringLiteral))
	}
	switch style {
	case "backtick":
		if !strings.Contains(text, "`") {
			return "`" + text + "`"
		}
		return strconv.Quote(text)
	case "single":
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`).Replace(text) + "'"
	case "auto":
		if !strings.Contains(text, `"`) {
			return strconv.Quote(text)
		}
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`).Replace(text) + "'"
	default:
		return strconv.Quote(text)
	}
}

func (p fieldProfile) dateAsText() bool {
	return p.config != nil && p.config.DateAsText
}

// samples são valores de exemplo em JSON: para criar e para alterar.
var samples = map[string][2]string{
	"str": {`"sample %s"`, `"updated %s"`}, "text": {`"sample %s"`, `"updated %s"`},
	"int": {"1", "2"}, "float": {"1.5", "2.5"}, "decimal": {"9.99", "19.99"}, "bool": {"true", "false"},
	"date": {`"2024-01-02"`, `"2024-02-03"`}, "datetime": {`"2024-01-02T03:04:05Z"`, `"2024-02-03T04:05:06Z"`},
	"uuid": {`"123e4567-e89b-12d3-a456-426614174000"`, `"223e4567-e89b-12d3-a456-426614174000"`},
	"ref":  {"1", "1"},
}

func parseFields(catalog *Catalog, m manifest.Manifest, spec string) ([]fields.Field, error) {
	profile := profileFor(catalog, m.Language)
	return fields.Parse(strings.Fields(spec), slices.Concat(profile.keywords(), profile.reservedFields())...)
}

// newFieldsValue monta o valor de um argumento fields para a tabela table.
func newFieldsValue(catalog *Catalog, m manifest.Manifest, table, spec string) (FieldsValue, error) {
	list, err := parseFields(catalog, m, spec)
	if err != nil {
		return FieldsValue{}, err
	}
	profile := profileFor(catalog, m.Language)
	value := FieldsValue{Store: "memory", spec: fields.Spec(list)}
	var required []string
	for _, field := range list {
		view := newFieldView(profile, field)
		value.List = append(value.List, view)
		value.HasUnique = value.HasUnique || view.Unique
		if view.Required && !view.IsOwner {
			value.HasRequired = true
			value.HasRequiredRef = value.HasRequiredRef || view.IsRef
			required = append(required, fmt.Sprintf("%q", view.Column))
		}
	}
	if index := slices.IndexFunc(value.List, func(view FieldView) bool { return view.IsOwner }); index >= 0 {
		value.Owner = &value.List[index]
	}
	value.RequiredColumns = strings.Join(required, ", ")

	sample, update := value.payloads()
	value.SampleValues = make(map[string]string, len(sample))
	for k, v := range sample {
		value.SampleValues[k] = string(v)
	}
	value.UpdateValues = make(map[string]string, len(update))
	for k, v := range update {
		value.UpdateValues[k] = string(v)
	}
	sampleBody, _ := json.Marshal(sample)
	updateBody, _ := json.Marshal(update)
	value.SamplePayload = string(sampleBody)
	value.UpdatePayload = string(updateBody)

	if dialect, ok := fields.DialectFor(m.Vars()["Database"]); ok {
		if err := fields.CheckNames(dialect, table, list); err != nil {
			return FieldsValue{}, err
		}
		value.Store, value.Dialect = "sql", string(dialect)
		value.CreateTable, value.DropTable = fields.CreateTable(dialect, table, list), fields.DropTable(dialect, table)
		queries := fields.BuildQueries(dialect, table, list, func(index int) string { return profile.placeholder(dialect, index) }, profile.dateAsText())
		for _, query := range []*string{&queries.Select, &queries.SelectOne, &queries.Insert, &queries.Update, &queries.Delete} {
			*query = profile.literal(*query)
		}
		value.SQL = queries
	}
	return value, nil
}

func newFieldView(profile fieldProfile, field fields.Field) FieldView {
	sample := samples[field.Type]
	if field.IsUser() {
		sample = [2]string{samples["uuid"][0], samples["uuid"][0]}
	}
	for index := range sample {
		if strings.Contains(sample[index], "%s") {
			sample[index] = fmt.Sprintf(sample[index], field.Name)
		}
	}
	if limit, err := strconv.ParseFloat(field.Min, 64); err == nil {
		for index := range sample { // os exemplos respeitam o mínimo
			if number, _ := strconv.ParseFloat(sample[index], 64); number < limit {
				sample[index] = field.Min
			}
		}
	}
	col := newNameValue(field.Column())
	name := profile.fieldName(field)
	typ := profile.typeOf(field)
	decl := fmt.Sprintf("%s: %s", name, typ)
	if field.Nullable {
		decl += "?"
	}
	view := FieldView{
		Name:      name,
		Snake:     col.Snake,
		Kebab:     col.Kebab,
		Pascal:    col.Pascal,
		Camel:     col.Camel,
		Column:    field.Column(),
		Kind:      field.Type,
		Type:      typ,
		RefTable:  field.Table(),
		Decl:      decl,
		InDecl:    decl,
		PatchDecl: decl,
		OutDecl:   decl,
		Sample:    sample[0],
		Update:    sample[1],
		Nullable:  field.Nullable,
		Required:  !field.Nullable,
		IsRef:     field.IsRef(),
		IsUser:    field.IsUser(),
		IsOwner:   field.Type == "owner",
		Min:       field.Min,
		Unique:    field.Unique,
	}
	if field.Type == "str" {
		view.MaxLen = 255
	}
	if limits, ok := field.Range(); ok {
		view.Low, view.High, view.Digits, view.Scale = limits.Low, limits.High, limits.Digits, limits.Scale
		if limits.Scale > 0 {
			view.Step = fmt.Sprintf("%g", math.Pow10(-limits.Scale))
		}
	}
	view.Text = field.Type == "str" || field.Type == "text"
	return view
}

// payloads monta os corpos JSON de exemplo: o de criação com tudo o que dá para
// preencher (refs opcionais ficam de fora) e o de alteração com um campo só.
func (f FieldsValue) payloads() (sample, update map[string]json.RawMessage) {
	sample, update = map[string]json.RawMessage{}, map[string]json.RawMessage{}
	for _, view := range f.List {
		if !view.IsOwner && (view.Required || !view.IsRef) {
			sample[view.Column] = json.RawMessage(view.Sample)
		}
		if !view.IsRef && len(update) == 0 {
			update[view.Column] = json.RawMessage(view.Update)
		}
	}
	return sample, update
}

func sortedKeys[V any](set map[string]V) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
