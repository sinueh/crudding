package test

import (
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/fields"
)

func TestFieldsParse(t *testing.T) {
	list, err := fields.Parse([]string{"name:str", "price:decimal?", "category:ref", "author:owner"})
	if err != nil {
		t.Fatal(err)
	}
	if got := fields.Spec(list); got != "name:str price:decimal? category:ref author:owner" {
		t.Errorf("Spec() = %q", got)
	}
	if list[2].Column() != "category_id" || list[2].Table() != "category" || list[3].Table() != "users" || fields.Owner(list).Name != "author" {
		t.Errorf("campos = %+v", list)
	}
	for spec, want := range map[string]string{
		"name":                 "use nome:tipo",
		"name:strr":            "desconhecido",
		"Name:str":             "nome inválido",
		"id:int":               "gerado automaticamente",
		"class:str":            "palavra reservada",
		"model_x:str":          "palavra reservada",
		"category_id:ref":      "use category:ref",
		"user_id:owner":        "use user:owner",
		"user:owner?":          "não pode ser opcional",
		"a:owner b:owner":      "só um campo",
		"a:str a:int":          "já é usada",
		"cart:ref cart_id:int": "já é usada",
	} {
		if _, err := fields.Parse(strings.Fields(spec), "class", "model_*"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v, esperado algo com %q", spec, err, want)
		}
	}
}

func TestCreateTable(t *testing.T) {
	list, err := fields.Parse([]string{"name:str", "price:decimal?", "category:ref"})
	if err != nil {
		t.Fatal(err)
	}
	for dialect, wants := range map[fields.Dialect][]string{
		fields.Postgres: {`"name" VARCHAR(255) NOT NULL`, `"price" NUMERIC(12, 2)`, `REFERENCES "category"`},
		fields.MySQL:    {"`name` VARCHAR(255) NOT NULL", "`price` DECIMAL(12, 2)", "REFERENCES `category`", "utf8mb4"},
	} {
		sql := fields.CreateTable(dialect, "product", list)
		for _, want := range wants {
			if !strings.Contains(sql, want) {
				t.Errorf("%s: faltou %q em\n%s", dialect, want, sql)
			}
		}
	}
}
