package command

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/sinueh/crudding/internal/fields"
	"github.com/sinueh/crudding/internal/manifest"
)

// FieldsValue é o valor de um argumento do tipo fields nos templates: os campos
// já traduzidos para a linguagem do projeto, mais o que depende do conjunto
// (imports, SQL, exemplos para os testes). {{.fields}} imprime os campos como na
// linha de comando, para repassá-los a outro comando em "use".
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
	ModelImports           []string // imports do arquivo de model
	TypesImports           []string // imports do arquivo de types (Go)
	RequiredColumns        string   // colunas obrigatórias entre aspas: "a", "b"
	SamplePayload          string   // corpo de criação (literal da linguagem)
	UpdatePayload          string   // corpo de alteração (literal da linguagem)

	spec string
}

func (f FieldsValue) String() string { return f.spec }

// FieldView é um campo pronto para os templates.
type FieldView struct {
	Name      string // identificador na linguagem (image_url, ImageURL)
	Column    string // coluna e chave JSON (<nome>_id em ref)
	Kind      string // tipo no crudding (str, decimal, ref...)
	Type      string // tipo na linguagem
	Decl      string // declaração no model
	InDecl    string // declaração no corpo de criação
	PatchDecl string // declaração no corpo de alteração parcial
	OutDecl   string // declaração na resposta
	Nullable  bool
	Required  bool
	IsRef     bool
	IsUser    bool   // ref para users: o id é texto (UUID)
	IsOwner   bool   // vem do usuário autenticado, não do corpo
	MaxLen    int    // tamanho máximo de str (0 = sem limite)
	Min       string // menor valor aceito ("" = sem limite)
	// Low e High são a faixa que a coluna aceita (int, decimal e ref; "" nos
	// demais), e Digits e Scale, os dígitos e as casas de um decimal. Min, se
	// houver, fica sempre dentro dela.
	Low, High     string
	Digits, Scale int
	Text          bool // str ou text: o Postgres recusa o caractere NUL
	Unique        bool // não se repete (por dono, se houver owner)

	sample, update string // valores de exemplo em JSON
}

// language traduz os campos tipados para uma linguagem. Sem uma implementação
// aqui, os comandos da linguagem não podem ter argumentos do tipo fields.
type language interface {
	// keywords são as palavras que não servem de nome, nem de campo.
	keywords() []string
	// clashes diz se um model com esse nome (snake_case) quebraria o projeto, por
	// coincidir com algo do código gerado ou com uma regra da linguagem.
	clashes(name string) bool
	// reservedFields são nomes proibidos só para campos (aceita prefixo*).
	reservedFields() []string
	fieldName(f fields.Field) string
	typeOf(f fields.Field) string
	placeholder(d fields.Dialect, index int) string
	literal(text string) string
	// dateAsText diz se colunas date são lidas como texto.
	dateAsText() bool
	completeField(f fields.Field, view *FieldView)
	complete(value *FieldsValue, list []fields.Field)
}

var languages = map[string]language{"go": goLanguage{}, "node": nodeLanguage{}, "python": pythonLanguage{}}

// samples são valores de exemplo em JSON: para criar e para alterar.
var samples = map[string][2]string{
	"str": {`"sample %s"`, `"updated %s"`}, "text": {`"sample %s"`, `"updated %s"`},
	"int": {"1", "2"}, "float": {"1.5", "2.5"}, "decimal": {"9.99", "19.99"}, "bool": {"true", "false"},
	"date": {`"2024-01-02"`, `"2024-02-03"`}, "datetime": {`"2024-01-02T03:04:05Z"`, `"2024-02-03T04:05:06Z"`},
	"uuid": {`"123e4567-e89b-12d3-a456-426614174000"`, `"223e4567-e89b-12d3-a456-426614174000"`},
	"ref":  {"1", "1"},
}

func parseFields(m manifest.Manifest, spec string) ([]fields.Field, error) {
	lang, ok := languages[m.Language]
	if !ok {
		return nil, fmt.Errorf("campos tipados ainda não são suportados em projetos %q (só em %s)", m.Language, strings.Join(sortedKeys(languages), ", "))
	}
	return fields.Parse(strings.Fields(spec), append(lang.keywords(), lang.reservedFields()...)...)
}

// newFieldsValue monta o valor de um argumento fields para a tabela table.
func newFieldsValue(m manifest.Manifest, table, spec string) (FieldsValue, error) {
	list, err := parseFields(m, spec)
	if err != nil {
		return FieldsValue{}, err
	}
	lang := languages[m.Language]
	value := FieldsValue{Store: "memory", spec: fields.Spec(list)}
	var required []string
	for _, field := range list {
		view := newFieldView(lang, field)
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
	lang.complete(&value, list)

	if dialect, ok := fields.DialectFor(m.Vars()["Database"]); ok {
		if err := fields.CheckNames(dialect, table, list); err != nil {
			return FieldsValue{}, err
		}
		value.Store, value.Dialect = "sql", string(dialect)
		value.CreateTable, value.DropTable = fields.CreateTable(dialect, table, list), fields.DropTable(dialect, table)
		queries := fields.BuildQueries(dialect, table, list, func(index int) string { return lang.placeholder(dialect, index) }, lang.dateAsText())
		for _, query := range []*string{&queries.Select, &queries.SelectOne, &queries.Insert, &queries.Update, &queries.Delete} {
			*query = lang.literal(*query)
		}
		value.SQL = queries
	}
	return value, nil
}

func newFieldView(lang language, field fields.Field) FieldView {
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
	view := FieldView{
		Name:     lang.fieldName(field),
		Column:   field.Column(),
		Kind:     field.Type,
		Type:     lang.typeOf(field),
		Nullable: field.Nullable,
		Required: !field.Nullable,
		IsRef:    field.IsRef(),
		IsUser:   field.IsUser(),
		IsOwner:  field.Type == "owner",
		Min:      field.Min,
		Unique:   field.Unique,
		sample:   sample[0],
		update:   sample[1],
	}
	if field.Type == "str" {
		view.MaxLen = 255
	}
	if limits, ok := field.Range(); ok {
		view.Low, view.High, view.Digits, view.Scale = limits.Low, limits.High, limits.Digits, limits.Scale
	}
	view.Text = field.Type == "str" || field.Type == "text"
	lang.completeField(field, &view)
	return view
}

// payloads monta os corpos JSON de exemplo: o de criação com tudo o que dá para
// preencher (refs opcionais ficam de fora) e o de alteração com um campo só.
func (f FieldsValue) payloads() (sample, update map[string]json.RawMessage) {
	sample, update = map[string]json.RawMessage{}, map[string]json.RawMessage{}
	for _, view := range f.List {
		if !view.IsOwner && (view.Required || !view.IsRef) {
			sample[view.Column] = json.RawMessage(view.sample)
		}
		if !view.IsRef && len(update) == 0 {
			update[view.Column] = json.RawMessage(view.update)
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
