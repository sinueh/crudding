// Package fields lê os campos tipados dos comandos ("name:str price:decimal")
// e gera o DDL e as queries SQL por dialeto (postgres e mysql).
package fields

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Types são os tipos aceitos em "nome:tipo". ref é uma chave estrangeira para
// o id da tabela <nome>, gravada na coluna <nome>_id. owner é uma chave
// estrangeira para users preenchida com o usuário autenticado, que só enxerga
// os próprios registros.
var Types = []string{"str", "text", "int", "float", "decimal", "bool", "date", "datetime", "uuid", "ref", "owner"}

// usersTable é a tabela criada pelo comando auth.
const usersTable = "users"

// Tables são as tabelas que já têm dono: as do auth e a que guarda as migrações
// aplicadas. Um model com um desses nomes usaria a tabela de outro comando (o
// CREATE TABLE IF NOT EXISTS não faz nada, e as rotas dele leriam e apagariam os
// usuários), então ele é recusado.
var Tables = []string{usersTable, "refresh_tokens", "schema_migrations"}

// Field é um campo: Name em snake_case, Type um de Types e
// Nullable quando o tipo termina em "?" (campo opcional, coluna NULL).
type Field struct {
	Name     string
	Type     string
	Nullable bool
	Min      string // menor valor aceito, em int, float e decimal ("" = sem limite)
	Unique   bool   // não se repete na tabela ou, se ela tem owner, entre os registros do dono
}

var (
	namePattern   = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	numberPattern = regexp.MustCompile(`^-?[0-9]{1,9}(\.[0-9]{1,4})?$`)
	// minTypes e uniqueTypes são os tipos que aceitam cada regra.
	minTypes    = []string{"int", "float", "decimal"}
	uniqueTypes = []string{"str", "int", "date", "uuid", "ref", "owner"}
)

// Parse lê os campos na sintaxe "nome:tipo[?][:min=N][:unique]". Recusa nomes
// fora de snake_case, reservados na linguagem (reserved, aceitando prefixos
// terminados em "*"), "id" e repetidos (contando a coluna <nome>_id de ref).
func Parse(specs []string, reserved ...string) ([]Field, error) {
	var result []Field
	columns := map[string]string{}
	for _, spec := range specs {
		spec = strings.TrimSpace(spec)
		name, kind, ok := strings.Cut(spec, ":")
		if !ok || name == "" || kind == "" {
			return nil, fmt.Errorf("campo %q inválido: use nome:tipo (ex.: price:decimal, image_url:str?, cart:ref)", spec)
		}
		kind, rules, hasRules := strings.Cut(kind, ":")
		field := Field{Name: name, Type: strings.TrimSuffix(kind, "?"), Nullable: strings.HasSuffix(kind, "?")}
		if !slices.Contains(Types, field.Type) {
			return nil, fmt.Errorf("campo %q: tipo %q desconhecido (tipos: %s)", spec, field.Type, strings.Join(Types, ", "))
		}
		if hasRules {
			if err := field.addRules(strings.Split(rules, ":")); err != nil {
				return nil, fmt.Errorf("campo %q: %w", spec, err)
			}
		}
		if !namePattern.MatchString(name) {
			return nil, fmt.Errorf("campo %q: nome inválido %q; use snake_case com letras minúsculas, números e sublinhados, começando por letra", spec, name)
		}
		if name == "id" || field.Column() == "id" {
			return nil, fmt.Errorf("campo %q: id é gerado automaticamente e não pode ser declarado", spec)
		}
		if base, ok := strings.CutSuffix(name, "_id"); ok && field.IsRef() {
			return nil, fmt.Errorf("campo %q: o _id já entra sozinho na coluna; use %s:%s", spec, base, kind)
		}
		if isReserved(name, reserved) {
			return nil, fmt.Errorf("campo %q: %q é uma palavra reservada", spec, name)
		}
		if previous, ok := columns[field.Column()]; ok {
			return nil, fmt.Errorf("campo %q: a coluna %q já é usada por %q", spec, field.Column(), previous)
		}
		if field.Type == "owner" {
			if field.Nullable {
				return nil, fmt.Errorf("campo %q: owner não pode ser opcional", spec)
			}
			if Owner(result) != nil {
				return nil, fmt.Errorf("campo %q: só um campo pode ser do tipo owner", spec)
			}
		}
		columns[field.Column()] = spec
		result = append(result, field)
	}
	return result, nil
}

func (f *Field) addRules(rules []string) error {
	seen := map[string]bool{}
	for _, rule := range rules {
		min, isMin := strings.CutPrefix(rule, "min=")
		kind, _, _ := strings.Cut(rule, "=")
		if seen[kind] {
			return fmt.Errorf("a regra %s aparece mais de uma vez", kind)
		}
		seen[kind] = true
		switch {
		case isMin && !slices.Contains(minTypes, f.Type):
			return fmt.Errorf("min só vale para %s", strings.Join(minTypes, ", "))
		case isMin && (!numberPattern.MatchString(min) || f.Type == "int" && strings.Contains(min, ".")):
			return fmt.Errorf("min=%s não é um número válido para %s", min, f.Type)
		case isMin:
			f.Min = min
		case rule == "unique" && !slices.Contains(uniqueTypes, f.Type):
			return fmt.Errorf("unique só vale para %s", strings.Join(uniqueTypes, ", "))
		case rule == "unique":
			f.Unique = true
		default:
			return fmt.Errorf("regra %q desconhecida (use min=N ou unique)", rule)
		}
	}
	return nil
}

func isReserved(name string, reserved []string) bool {
	for _, word := range reserved {
		if prefix, ok := strings.CutSuffix(word, "*"); ok {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		} else if name == word {
			return true
		}
	}
	return false
}

// String devolve o campo na sintaxe da linha de comando ("stock:int?:min=0").
func (f Field) String() string {
	spec := f.Name + ":" + f.Type
	if f.Nullable {
		spec += "?"
	}
	if f.Min != "" {
		spec += ":min=" + f.Min
	}
	if f.Unique {
		spec += ":unique"
	}
	return spec
}

// Spec junta os campos na sintaxe da linha de comando.
func Spec(list []Field) string {
	specs := make([]string, len(list))
	for index, field := range list {
		specs[index] = field.String()
	}
	return strings.Join(specs, " ")
}

// IsSpec diz se token parece um campo com um tipo conhecido ("price:decimal").
func IsSpec(token string) bool {
	name, kind, ok := strings.Cut(token, ":")
	kind, _, _ = strings.Cut(kind, ":")
	return ok && name != "" && slices.Contains(Types, strings.TrimSuffix(kind, "?"))
}

// IsRef diz se o campo é uma chave estrangeira (ref ou owner).
func (f Field) IsRef() bool { return f.Type == "ref" || f.Type == "owner" }

// IsUser diz se o campo aponta para a tabela de usuários do comando auth, cujo
// id é um UUID em texto.
func (f Field) IsUser() bool {
	return f.Type == "owner" || f.Type == "ref" && (f.Name == "user" || f.Name == usersTable)
}

// Range é a faixa que a coluna de um tipo aceita. Fora dela o banco recusa o
// valor, e a API responderia 500, ou, nas casas decimais a mais, arredonda e
// guarda outro número: o código gerado confere antes de gravar.
type Range struct {
	Low, High     string
	Digits, Scale int // só em decimal: dígitos ao todo e casas depois do ponto
}

// Range devolve a faixa do campo, se o tipo tem uma (int, decimal e ref para
// outra tabela, cujo id é BIGINT).
func (f Field) Range() (Range, bool) {
	switch {
	case f.Type == "int":
		return Range{Low: "-2147483648", High: "2147483647"}, true
	case f.Type == "decimal":
		return Range{Low: "-9999999999.99", High: "9999999999.99", Digits: 12, Scale: 2}, true
	case f.IsRef() && !f.IsUser():
		return Range{Low: "1", High: "9223372036854775807"}, true
	}
	return Range{}, false
}

// Column é o nome da coluna e da chave JSON: o nome, ou <nome>_id em ref.
func (f Field) Column() string {
	if f.IsRef() {
		return f.Name + "_id"
	}
	return f.Name
}

// Table é a tabela referenciada por um campo ref ou owner ("" nos demais).
func (f Field) Table() string {
	switch {
	case f.IsUser():
		return usersTable
	case f.IsRef():
		return f.Name
	}
	return ""
}

// Owner devolve o campo do tipo owner, ou nil.
func Owner(list []Field) *Field {
	index := slices.IndexFunc(list, func(field Field) bool { return field.Type == "owner" })
	if index < 0 {
		return nil
	}
	return &list[index]
}
