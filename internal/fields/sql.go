package fields

import (
	"fmt"
	"strings"
)

// Dialect é o banco SQL de destino das migrações e das queries geradas.
type Dialect string

const (
	Postgres Dialect = "postgres"
	MySQL    Dialect = "mysql"
)

// DialectFor devolve o dialeto SQL do banco do project.crud; ok é false para
// bancos sem SQL (mongo) ou projeto sem banco.
func DialectFor(database string) (Dialect, bool) {
	switch database {
	case "postgres":
		return Postgres, true
	case "mysql":
		return MySQL, true
	}
	return "", false
}

// Quote cerca o identificador com aspas do dialeto, para nomes como "order"
// ou "user" não colidirem com palavras reservadas do SQL.
func (d Dialect) Quote(identifier string) string {
	if d == MySQL {
		return "`" + identifier + "`"
	}
	return `"` + identifier + `"`
}

// ColumnType é o tipo da coluna de f no dialeto.
func (d Dialect) ColumnType(f Field) string {
	if f.IsUser() {
		return "VARCHAR(36)"
	}
	postgres := map[string]string{
		"str": "VARCHAR(255)", "text": "TEXT", "int": "INTEGER", "float": "DOUBLE PRECISION",
		"decimal": "NUMERIC(12, 2)", "bool": "BOOLEAN", "date": "DATE", "datetime": "TIMESTAMPTZ",
		"uuid": "UUID", "ref": "BIGINT",
	}
	mysql := map[string]string{
		"str": "VARCHAR(255)", "text": "TEXT", "int": "INT", "float": "DOUBLE",
		"decimal": "DECIMAL(12, 2)", "bool": "BOOLEAN", "date": "DATE", "datetime": "DATETIME(6)",
		"uuid": "CHAR(36)", "ref": "BIGINT",
	}
	if d == MySQL {
		return mysql[f.Type]
	}
	return postgres[f.Type]
}

// CreateTable é a migração .up.sql da tabela: id autoincremento, uma coluna
// por campo (NOT NULL quando obrigatório), uma FOREIGN KEY por ref e as regras
// min (CHECK) e unique.
func CreateTable(d Dialect, table string, list []Field) string {
	q := d.Quote
	idType := "BIGSERIAL PRIMARY KEY"
	if d == MySQL {
		idType = "BIGINT AUTO_INCREMENT PRIMARY KEY"
	}
	lines := []string{fmt.Sprintf("%s %s", q("id"), idType)}
	var constraints, indexes []string
	owner := Owner(list)
	for _, field := range list {
		line := fmt.Sprintf("%s %s", q(field.Column()), d.ColumnType(field))
		if !field.Nullable {
			line += " NOT NULL"
		}
		lines = append(lines, line)
		if field.Min != "" {
			constraints = append(constraints, fmt.Sprintf("CONSTRAINT %s CHECK (%s >= %s)", q("ck_"+table+"_"+field.Column()), q(field.Column()), field.Min))
		}
		if field.Unique {
			columns := q(field.Column())
			if owner != nil && owner.Name != field.Name {
				columns = q(owner.Column()) + ", " + columns
			}
			constraints = append(constraints, fmt.Sprintf("CONSTRAINT %s UNIQUE (%s)", q("uq_"+table+"_"+field.Column()), columns))
		}
		if refTable := field.Table(); refTable != "" {
			name := "fk_" + table + "_" + field.Column()
			constraints = append(constraints, fmt.Sprintf("CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s)", q(name), q(field.Column()), q(refTable), q("id")))
			if d == Postgres {
				// O MySQL indexa as chaves estrangeiras sozinho; o Postgres não.
				indexes = append(indexes, fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s);", q("idx_"+table+"_"+field.Column()), q(table), q(field.Column())))
			}
		}
	}
	lines = append(lines, constraints...)
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE IF NOT EXISTS %s (\n    %s\n)", q(table), strings.Join(lines, ",\n    "))
	if d == MySQL {
		b.WriteString(" ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci")
	}
	b.WriteString(";\n")
	for _, index := range indexes {
		b.WriteString(index + "\n")
	}
	return b.String()
}

// MaxName é o tamanho máximo de um identificador: o MySQL recusa um maior, e o
// Postgres o corta, e dois nomes cortados podem virar o mesmo.
func (d Dialect) MaxName() int {
	if d == MySQL {
		return 64
	}
	return 63
}

// CheckNames recusa a tabela se a migração dela teria um identificador (tabela,
// coluna, constraint, índice) maior que d aceita: ela só falharia ao subir a
// aplicação, e com ela todas as migrações seguintes. Os nomes são os da própria
// CreateTable, entre as aspas do dialeto.
func CheckNames(d Dialect, table string, list []Field) error {
	quote := d.Quote("")[:1]
	parts := strings.Split(CreateTable(d, table, list), quote)
	for index := 1; index < len(parts); index += 2 {
		if name := parts[index]; len(name) > d.MaxName() {
			return fmt.Errorf("o nome %q, da migração de %s, tem %d caracteres, e o %s aceita até %d: use um nome mais curto para o model ou para o campo", name, table, len(name), d, d.MaxName())
		}
	}
	return nil
}

// DropTable é a migração .down.sql da tabela.
func DropTable(d Dialect, table string) string {
	return fmt.Sprintf("DROP TABLE IF EXISTS %s;\n", d.Quote(table))
}

// Queries são as instruções SQL do CRUD de uma tabela, com os placeholders
// fornecidos pela linguagem: "%s", "$1", "?" ou "@p1".
type Queries struct {
	Select    string // todas as linhas, ordenadas por id
	SelectOne string // uma linha por id
	Insert    string // com RETURNING id no postgres
	Update    string // todos os campos, com o id por último
	Delete    string
	Returning bool // Insert devolve o id (postgres); senão use lastrowid
}

// BuildQueries monta as instruções SQL do CRUD da tabela usando a função de
// placeholder da linguagem. Com dateAsText, colunas date voltam como texto
// AAAA-MM-DD no SELECT (para linguagens que leem date em string). Com um campo
// owner, tudo é filtrado pelo dono, que entra como último parâmetro.
func BuildQueries(d Dialect, table string, list []Field, placeholder func(int) string, dateAsText bool) Queries {
	ownerColumn := ""
	if owner := Owner(list); owner != nil {
		ownerColumn = owner.Column()
	}
	q := d.Quote
	selectColumn := func(field Field) string {
		column := q(field.Column())
		if !dateAsText || field.Type != "date" {
			return column
		}
		if d == MySQL {
			return fmt.Sprintf("DATE_FORMAT(%s, '%%Y-%%m-%%d')", column)
		}
		return fmt.Sprintf("to_char(%s, 'YYYY-MM-DD')", column)
	}
	selected := []string{q("id")}
	var columns, values, sets []string
	for index, field := range list {
		selected = append(selected, selectColumn(field))
		columns = append(columns, q(field.Column()))
		values = append(values, placeholder(index+1))
		sets = append(sets, fmt.Sprintf("%s = %s", q(field.Column()), placeholder(index+1)))
	}
	queries := Queries{
		Insert: fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", q(table), strings.Join(columns, ", "), strings.Join(values, ", ")),
	}
	if ownerColumn != "" {
		queries.Select = fmt.Sprintf("SELECT %s FROM %s WHERE %s = %s ORDER BY %s", strings.Join(selected, ", "), q(table), q(ownerColumn), placeholder(1), q("id"))
		queries.SelectOne = fmt.Sprintf("SELECT %s FROM %s WHERE %s = %s AND %s = %s", strings.Join(selected, ", "), q(table), q("id"), placeholder(1), q(ownerColumn), placeholder(2))
		queries.Update = fmt.Sprintf("UPDATE %s SET %s WHERE %s = %s AND %s = %s", q(table), strings.Join(sets, ", "), q("id"), placeholder(len(list)+1), q(ownerColumn), placeholder(len(list)+2))
		queries.Delete = fmt.Sprintf("DELETE FROM %s WHERE %s = %s AND %s = %s", q(table), q("id"), placeholder(1), q(ownerColumn), placeholder(2))
	} else {
		queries.Select = fmt.Sprintf("SELECT %s FROM %s ORDER BY %s", strings.Join(selected, ", "), q(table), q("id"))
		queries.SelectOne = fmt.Sprintf("SELECT %s FROM %s WHERE %s = %s", strings.Join(selected, ", "), q(table), q("id"), placeholder(1))
		queries.Update = fmt.Sprintf("UPDATE %s SET %s WHERE %s = %s", q(table), strings.Join(sets, ", "), q("id"), placeholder(len(list)+1))
		queries.Delete = fmt.Sprintf("DELETE FROM %s WHERE %s = %s", q(table), q("id"), placeholder(1))
	}
	if d == Postgres {
		queries.Insert += " RETURNING " + q("id")
		queries.Returning = true
	}
	return queries
}
