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
	const rules = "stock:int:min=0 price:decimal?:min=0.5 sku:str:unique code:int:min=1:unique"
	if list, err = fields.Parse(strings.Fields(rules)); err != nil || fields.Spec(list) != rules {
		t.Errorf("Spec() = %q, %v", fields.Spec(list), err)
	}
	for spec, want := range map[string]string{
		"name:str:min=1":       "min só vale para",
		"stock:int:min=0.5":    "não é um número válido",
		"stock:int:min=0);--":  "não é um número válido",
		"body:text:unique":     "unique só vale para",
		"stock:int:max=3":      "regra \"max=3\" desconhecida",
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
	list, err := fields.Parse([]string{"name:str:unique", "price:decimal?:min=0", "category:ref"})
	if err != nil {
		t.Fatal(err)
	}
	for dialect, wants := range map[fields.Dialect][]string{
		fields.Postgres: {`"name" VARCHAR(255) NOT NULL`, `"price" NUMERIC(12, 2)`, `REFERENCES "category"`, `CHECK ("price" >= 0)`, `UNIQUE ("name")`},
		fields.MySQL:    {"`name` VARCHAR(255) NOT NULL", "`price` DECIMAL(12, 2)", "REFERENCES `category`", "utf8mb4"},
	} {
		sql := fields.CreateTable(dialect, "product", list)
		for _, want := range wants {
			if !strings.Contains(sql, want) {
				t.Errorf("%s: faltou %q em\n%s", dialect, want, sql)
			}
		}
	}

	// Com owner, unique vale entre os registros do mesmo dono.
	list, err = fields.Parse([]string{"product:ref:unique", "buyer:owner"})
	if err != nil {
		t.Fatal(err)
	}
	if sql := fields.CreateTable(fields.Postgres, "cart_item", list); !strings.Contains(sql, `UNIQUE ("buyer_id", "product_id")`) {
		t.Errorf("unique com owner:\n%s", sql)
	}
}
