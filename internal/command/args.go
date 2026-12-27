package command

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/sinueh/crudding/internal/fields"
	"github.com/sinueh/crudding/internal/manifest"
)

// parseArgs lê os argumentos da linha de comando: <arg>:<valor>, --<arg> <valor>
// ou --<arg>=<valor> preenchem pelo nome; campos (nome:tipo) vão para o argumento
// fields; o resto são posicionais, que preenchem os obrigatórios na ordem
// declarada. Os opcionais só pelo nome, para uma palavra a mais ser um erro.
func (r Recipe) parseArgs(tokens []string) (map[string]string, error) {
	values := map[string]string{}
	find := func(name string) (Arg, bool) {
		index := slices.IndexFunc(r.Args, func(arg Arg) bool { return arg.Name == name })
		if index < 0 {
			return Arg{}, false
		}
		return r.Args[index], true
	}
	set := func(name, value string) error {
		if _, dup := values[name]; dup {
			return fmt.Errorf("argumento %s informado mais de uma vez", name)
		}
		// roles: vazio seria o mesmo que não informar, e a rota sairia sem a restrição pedida.
		if arg, _ := find(name); arg.Type != TypeFlag && strings.TrimSpace(value) == "" {
			return fmt.Errorf("argumento %s sem valor (%s); para não usá-lo, não o informe", name, arg.describe())
		}
		values[name] = value
		return nil
	}
	fieldsArg, hasFields := r.argOf(TypeFields)
	var specs, positional []string
	for index := 0; index < len(tokens); index++ {
		token := tokens[index]
		if flag, ok := strings.CutPrefix(token, "--"); ok {
			name, value, hasValue := strings.Cut(flag, "=")
			arg, known := find(name)
			if !known {
				return nil, fmt.Errorf("opção desconhecida %q (o comando %s aceita: %s)", token, r.Name, r.argNames())
			}
			if !hasValue && arg.Type == TypeFlag {
				value = "true"
			} else if !hasValue {
				if index+1 == len(tokens) {
					return nil, fmt.Errorf("falta o valor de %s", token)
				}
				index++
				value = tokens[index]
			}
			if err := set(name, value); err != nil {
				return nil, err
			}
			continue
		}
		// name:str é um campo mesmo que o comando tenha um argumento name.
		if hasFields && fields.IsSpec(token) {
			specs = append(specs, token)
			continue
		}
		key, value, ok := strings.Cut(token, ":")
		if arg, known := find(key); known && (ok || arg.Type == TypeFlag) &&
			!(hasFields && arg.Type == TypeName && len(positional) > 0) { // product name:strr: campo com o tipo errado
			if !ok {
				value = "true"
			}
			if err := set(key, value); err != nil {
				return nil, err
			}
			continue
		}
		if ok && hasFields {
			specs = append(specs, token) // tipo desconhecido: o erro sai da leitura dos campos
			continue
		}
		if ok && argNamePattern.MatchString(key) && !strings.Contains(value, "/") {
			return nil, fmt.Errorf("argumento desconhecido %q (o comando %s aceita: %s)", key, r.Name, r.argNames())
		}
		positional = append(positional, token)
	}
	if len(specs) > 0 {
		if err := set(fieldsArg.Name, strings.Join(specs, " ")); err != nil {
			return nil, err
		}
	}
	for _, arg := range r.Args {
		if len(positional) == 0 {
			break
		}
		if _, ok := values[arg.Name]; !ok && arg.Required && arg.Type != TypeFlag && arg.Type != TypeFields {
			values[arg.Name], positional = positional[0], positional[1:]
		}
	}
	if len(positional) > 0 {
		hint := ""
		if hasFields {
			hint = " (campos são nome:tipo, ex.: price:decimal)"
		}
		return nil, fmt.Errorf("argumentos inesperados: %s%s", strings.Join(positional, " "), hint)
	}
	return values, nil
}

// complete aplica heranças e defaults e valida tipos, choices e obrigatórios.
func (r Recipe) complete(values map[string]string, m manifest.Manifest) (map[string]string, error) {
	complete := map[string]string{}
	for key := range values {
		if !slices.ContainsFunc(r.Args, func(arg Arg) bool { return arg.Name == key }) {
			return nil, fmt.Errorf("o comando %s não tem o argumento %q (aceita: %s)", r.Name, key, r.argNames())
		}
	}
	for _, arg := range r.Args {
		value := strings.TrimSpace(values[arg.Name])
		if arg.Inherit != "" {
			if index := m.Find(manifest.Key(arg.Inherit, r.runName(values))); index >= 0 {
				inherited := m.Commands[index].Args[arg.Name]
				if value != "" && value != inherited {
					return nil, fmt.Errorf("argumento %s: já definido em %s (%q); não o informe de novo", arg.Name, m.Commands[index].Key(), inherited)
				}
				value = inherited
			}
		}
		if value == "" {
			value = arg.Default
		}
		if value == "" {
			if arg.Required && arg.Inherit != "" {
				return nil, fmt.Errorf("falta o argumento %s (%s): ele vem de %s, que ainda não foi executado; rode antes crudding add %s, ou informe-o aqui", arg.Name, arg.describe(), manifest.Key(arg.Inherit, r.runName(values)), manifest.Key(arg.Inherit, r.runName(values)))
			}
			if arg.Required {
				return nil, fmt.Errorf("falta o argumento %s (%s)", arg.Name, arg.describe())
			}
			complete[arg.Name] = ""
			continue
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("argumento %s: o valor não pode ter quebras de linha", arg.Name)
		}
		if len(arg.Choices) > 0 && !slices.Contains(arg.Choices, value) {
			return nil, fmt.Errorf("argumento %s: valor %q inválido (use %s)", arg.Name, value, strings.Join(arg.Choices, ", "))
		}
		switch arg.Type {
		case TypeName:
			if !snakePattern.MatchString(value) {
				return nil, fmt.Errorf("argumento %s: %q inválido: use snake_case com letras minúsculas, números e sublinhados, começando por letra", arg.Name, value)
			}
			if _, hasFields := r.argOf(TypeFields); hasFields && slices.Contains(fields.Tables, value) {
				return nil, fmt.Errorf("argumento %s: a tabela %q já é usada pelo auth ou pelas migrações (%s); use outro nome (ex.: member, account)", arg.Name, value, strings.Join(fields.Tables, ", "))
			}
			if lang, ok := languages[m.Language]; ok {
				if slices.Contains(lang.keywords(), value) {
					return nil, fmt.Errorf("argumento %s: %q é uma palavra reservada em %s", arg.Name, value, m.Language)
				}
				if _, hasFields := r.argOf(TypeFields); hasFields && lang.clashes(value) {
					return nil, fmt.Errorf("argumento %s: um model chamado %q quebraria o código gerado em %s; use outro nome (ex.: %s_item)", arg.Name, value, m.Language, value)
				}
			}
		case TypeFlag:
			switch value {
			case "true":
			case "false":
				value = ""
			default:
				return nil, fmt.Errorf("argumento %s: valor %q inválido (use true ou false)", arg.Name, value)
			}
		case TypeList:
			var items []string
			for _, item := range strings.Split(value, ",") {
				if item = strings.TrimSpace(item); item != "" {
					items = append(items, item)
				}
			}
			if len(items) == 0 {
				return nil, fmt.Errorf("argumento %s: %q não tem nenhum item (%s)", arg.Name, value, arg.describe())
			}
			// Os itens são palavras (papéis): um espaço é um erro de digitação, que
			// geraria um papel que ninguém tem.
			if index := slices.IndexFunc(items, func(item string) bool { return strings.ContainsFunc(item, unicode.IsSpace) }); index >= 0 {
				return nil, fmt.Errorf("argumento %s: o item %q tem espaços; separe os itens só por vírgula", arg.Name, items[index])
			}
			value = strings.Join(items, ",")
		case TypeFields:
			list, err := parseFields(m, value)
			if err != nil {
				return nil, err
			}
			value = fields.Spec(list)
		}
		complete[arg.Name] = value
	}
	return complete, nil
}

func (r Recipe) argNames() string {
	if len(r.Args) == 0 {
		return "nenhum argumento"
	}
	names := make([]string, len(r.Args))
	for index, arg := range r.Args {
		names[index] = arg.Name
	}
	return strings.Join(names, ", ")
}

func (a Arg) describe() string {
	switch {
	case a.Help != "":
		return a.Help
	case a.Type == TypeName:
		return "nome em snake_case"
	case a.Type == TypeFields:
		return "campos nome:tipo"
	}
	return "texto"
}

// Synopsis mostra como passar os argumentos: "<name> <campo:tipo>... [--protected]".
func (r Recipe) Synopsis() string {
	var parts []string
	for _, arg := range r.Args {
		switch {
		case arg.Inherit != "" && !arg.Required: // vem do outro comando
		case arg.Type == TypeFlag:
			parts = append(parts, "[--"+arg.Name+"]")
		case arg.Type == TypeFields:
			parts = append(parts, "<campo:tipo>...")
		case arg.Required && arg.Default == "":
			parts = append(parts, "<"+arg.Name+">")
		default:
			parts = append(parts, "["+arg.Name+":<valor>]")
		}
	}
	return strings.Join(parts, " ")
}

// Usage é a ajuda de "crudding add <comando> --help".
func (r Recipe) Usage() string {
	var b strings.Builder
	if r.Summary != "" {
		fmt.Fprintf(&b, "%s\n\n", r.Summary)
	}
	nameArg := ""
	if arg, ok := r.NameArg(); ok {
		nameArg = " <" + arg.Name + ">"
	}
	fmt.Fprintf(&b, "uso:\n  %s\n  crudding remove %s%s\n", strings.TrimSpace("crudding add "+r.Name+" "+r.Synopsis()), r.Name, nameArg)
	if len(r.Args) > 0 {
		b.WriteString("\nargumentos (<argumento>:<valor> ou --<argumento> <valor>; os obrigatórios também posicionais, nesta ordem):\n")
		width := 0
		// Os que só vêm de outro comando não são para passar.
		args := slices.DeleteFunc(slices.Clone(r.Args), func(arg Arg) bool { return arg.Inherit != "" && !arg.Required })
		for _, arg := range args {
			width = max(width, len(arg.Name))
		}
		for _, arg := range args {
			var details []string
			if arg.Inherit != "" {
				details = append(details, "vem de "+arg.Inherit+", se já foi executado")
			} else if arg.Required && arg.Default == "" {
				details = append(details, "obrigatório")
			}
			if arg.Default != "" {
				details = append(details, "padrão: "+arg.Default)
			}
			if len(arg.Choices) > 0 {
				details = append(details, "opções: "+strings.Join(arg.Choices, ", "))
			}
			if arg.Type == TypeFields {
				details = append(details, "tipos: "+strings.Join(fields.Types, ", "), "? no fim torna o campo opcional; :min=N e :unique limitam o valor")
			}
			line := arg.Help
			if len(details) > 0 {
				line = strings.TrimSpace(line + " (" + strings.Join(details, "; ") + ")")
			}
			fmt.Fprintf(&b, "  %-*s  %s\n", width, arg.Name, line)
		}
	}
	if len(r.Use) > 0 {
		var used []string
		for _, use := range r.Use {
			used = append(used, use.Command)
		}
		fmt.Fprintf(&b, "\nexecuta: %s\n", strings.Join(used, ", "))
	}
	return b.String()
}
