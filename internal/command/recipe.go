// Package command é o motor do crudding. Todo código gerado vem de um comando:
// uma receita <comando>.crud mais a pasta <comando>/ com os templates dela. Os
// comandos que vêm no binário usam o mesmo formato dos que o usuário escreve.
package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
)

// Ext é a extensão das receitas.
const Ext = ".crud"

// Tipos de argumento.
const (
	// TypeName identifica a execução (ex.: o nome do model): snake_case,
	// obrigatório, no máximo um por comando.
	TypeName = "name"
	// TypeString é um texto livre de uma linha (o padrão).
	TypeString = "string"
	// TypeFlag é um booleano: --protected, protected ou protected:true.
	TypeFlag = "flag"
	// TypeList são textos separados por vírgula.
	TypeList = "list"
	// TypeFields são os campos tipados: name:str price:decimal.
	TypeFields = "fields"
)

var (
	namePattern    = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	argNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	snakePattern   = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
)

// Recipe é uma receita. Todo texto dela (caminhos, linhas, condições) passa pelo
// text/template com os dados de newScope.
type Recipe struct {
	Name    string `json:"-"`
	Summary string `json:"summary"`
	// Languages restringe o comando a estas linguagens; vazio vale para todas.
	Languages []string `json:"languages"`
	Args      []Arg    `json:"args"`
	// Once impede uma segunda execução, com qualquer nome.
	Once bool `json:"once"`
	// Requires são execuções que já precisam existir ("base", "model {{.name}}").
	// Elas não podem ser removidas antes desta. Textos vazios são ignorados, como
	// em Conflicts, Next e Warnings.
	Requires []string `json:"requires"`
	// Conflicts são execuções que não podem existir.
	Conflicts []string `json:"conflicts"`
	// Use executa outros comandos antes deste, pulando os que já foram
	// executados com o mesmo nome.
	Use []Use `json:"use"`
	// Vars publica dados para os outros comandos, em .Project.
	Vars     map[string]string `json:"vars"`
	Files    []File            `json:"files"`
	Packages []string          `json:"packages"` // pastas Python que precisam de __init__.py
	Inserts  []Insert          `json:"inserts"`
	Slots    map[string]Slot   `json:"slots,omitempty"`
	Append   []Append          `json:"append"`
	Merge    []Merge           `json:"merge"`
	Edit     []Edit            `json:"edit"`
	// Outline são os arquivos de que o resumo mostra as assinaturas: o que o
	// código do usuário chama, para ele não precisar ler o que foi gerado.
	Outline  []string `json:"outline"`
	Routes   []string `json:"routes"`
	Next     []string `json:"next"`
	Warnings []string `json:"warnings"`

	source    string  // origem da receita (ProjectLabel, BuiltinLabel ou nome do pacote)
	templates fs.FS   // a pasta da receita
	partials  []fs.FS // pastas com {{define}} comuns, as de maior prioridade por último
}

type Arg struct {
	Name     string   `json:"name"`
	Type     string   `json:"type,omitempty"`
	Help     string   `json:"help,omitempty"`
	Default  string   `json:"default,omitempty"`
	Required bool     `json:"required,omitempty"`
	Choices  []string `json:"choices,omitempty"`
	// Inherit usa o valor que o comando indicado recebeu para o mesmo nome (ex.:
	// service product herda os campos de model product).
	Inherit string `json:"inherit,omitempty"`
	// Refs, num argumento fields, é o comando que precisa ter sido executado para
	// cada tabela citada em um campo ref.
	Refs string `json:"refs,omitempty"`
}

type Use struct {
	When    string            `json:"when"`
	Command string            `json:"command"`
	Args    map[string]string `json:"args"`
}

// File cria To a partir de From, relativo à pasta da receita. Se From é uma
// pasta, copia a árvore, renderizando só os .tmpl. Raw copia sem renderizar.
// Keep faz o remove deixar o arquivo no projeto (ex.: migrações).
type File struct {
	When string `json:"when"`
	From string `json:"from"`
	To   string `json:"to"`
	Raw  bool   `json:"raw"`
	Keep bool   `json:"keep"`
}

// Insert coloca linhas logo antes do marker. Sem Into, procura o único arquivo
// do projeto com o marker. Com Unique, pula as linhas que o arquivo já tem. Com
// Create, o arquivo é criado com esse conteúdo se não existir.
type Insert struct {
	When   string   `json:"when"`
	Into   string   `json:"into"`
	Marker string   `json:"marker"`
	Lines  []string `json:"lines"`
	From   string   `json:"from"`
	Unique bool     `json:"unique"`
	Create string   `json:"create"`
}

// Slot entrega linhas para um {{slot "<nome>"}} declarado em um template de
// outro comando (como base). Com Unique, linhas repetidas são ignoradas.
type Slot struct {
	When   string   `json:"when"`
	Lines  []string `json:"lines"`
	From   string   `json:"from"`
	Unique bool     `json:"unique"`
}

// Append acrescenta ao fim de Into as linhas que ele ainda não tem.
type Append struct {
	When  string   `json:"when"`
	Into  string   `json:"into"`
	Lines []string `json:"lines"`
	From  string   `json:"from"`
}

// Merge mescla um objeto no JSON de Into.
type Merge struct {
	When  string         `json:"when"`
	Into  string         `json:"into"`
	Value map[string]any `json:"value"`
	From  string         `json:"from"`
}

// Edit aponta um arquivo que o usuário deve completar.
type Edit struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

func parseRecipe(name string, content []byte) (Recipe, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var recipe Recipe
	if err := decoder.Decode(&recipe); err != nil {
		return Recipe{}, err
	}
	recipe.Name = name
	return recipe, recipe.validate()
}

func (r *Recipe) validate() error {
	if len(r.Use)+len(r.Files)+len(r.Inserts)+len(r.Slots)+len(r.Append)+len(r.Merge) == 0 {
		return errors.New("a receita não faz nada: preencha use, files, inserts, slots, append ou merge")
	}
	seen := map[string]bool{}
	types := map[string]bool{}
	for index := range r.Args {
		arg := &r.Args[index]
		if !argNamePattern.MatchString(arg.Name) || slices.Contains([]string{"Project", "Layout", "Migration"}, arg.Name) {
			return fmt.Errorf("args[%d]: nome %q inválido: use letras, números e _ (Project, Layout e Migration são reservados)", index, arg.Name)
		}
		if seen[arg.Name] {
			return fmt.Errorf("args: %q aparece mais de uma vez", arg.Name)
		}
		seen[arg.Name] = true
		switch arg.Type {
		case "":
			arg.Type = TypeString
		case TypeString, TypeFlag, TypeList:
		case TypeName, TypeFields:
			if types[arg.Type] {
				return fmt.Errorf("args: só um argumento pode ser do tipo %q", arg.Type)
			}
			types[arg.Type] = true
		default:
			return fmt.Errorf("args[%d]: tipo %q inválido (use name, string, flag, list ou fields)", index, arg.Type)
		}
		if arg.Type == TypeName {
			arg.Required = true
		}
		if arg.Default != "" && len(arg.Choices) > 0 && !slices.Contains(arg.Choices, arg.Default) {
			return fmt.Errorf("args[%d]: o default %q não está em choices", index, arg.Default)
		}
	}
	if types[TypeFields] && !types[TypeName] {
		return errors.New("args: um argumento fields precisa de um argumento name, que é o nome da tabela")
	}
	for index, use := range r.Use {
		if use.Command == "" {
			return fmt.Errorf("use[%d]: preencha command", index)
		}
	}
	for index, file := range r.Files {
		if file.From == "" || file.To == "" {
			return fmt.Errorf("files[%d]: preencha from (relativo à pasta %s) e to", index, r.Name)
		}
	}
	for index, insert := range r.Inserts {
		if strings.TrimSpace(insert.Marker) == "" {
			return fmt.Errorf("inserts[%d]: preencha marker", index)
		}
		if insert.Create != "" && insert.Into == "" {
			return fmt.Errorf("inserts[%d]: create precisa de into", index)
		}
		if err := oneSource(insert.From, insert.Lines != nil); err != nil {
			return fmt.Errorf("inserts[%d]: %w", index, err)
		}
	}
	for _, name := range sortedKeys(r.Slots) {
		slot := r.Slots[name]
		if strings.TrimSpace(name) == "" {
			return errors.New("slots: nome de slot vazio")
		}
		if err := oneSource(slot.From, slot.Lines != nil); err != nil {
			return fmt.Errorf("slots[%q]: %w", name, err)
		}
	}
	for index, edit := range r.Append {
		if edit.Into == "" {
			return fmt.Errorf("append[%d]: preencha into", index)
		}
		if err := oneSource(edit.From, edit.Lines != nil); err != nil {
			return fmt.Errorf("append[%d]: %w", index, err)
		}
	}
	for index, merge := range r.Merge {
		if merge.Into == "" {
			return fmt.Errorf("merge[%d]: preencha into", index)
		}
		if err := oneSource(merge.From, merge.Value != nil); err != nil {
			return fmt.Errorf("merge[%d]: %w", index, err)
		}
	}
	return nil
}

func oneSource(from string, inline bool) error {
	if (from == "") == !inline {
		return errors.New("use from (um template da pasta do comando) ou o conteúdo direto, um dos dois")
	}
	return nil
}

// NameArg devolve o argumento do tipo name, se houver.
func (r Recipe) NameArg() (Arg, bool) {
	return r.argOf(TypeName)
}

func (r Recipe) argOf(kind string) (Arg, bool) {
	index := slices.IndexFunc(r.Args, func(arg Arg) bool { return arg.Type == kind })
	if index < 0 {
		return Arg{}, false
	}
	return r.Args[index], true
}

// runName é o nome da execução com os valores dados.
func (r Recipe) runName(values map[string]string) string {
	if arg, ok := r.NameArg(); ok {
		return values[arg.Name]
	}
	return ""
}

func (r Recipe) key(values map[string]string) string {
	return manifest.Key(r.Name, r.runName(values))
}
