package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"unicode"

	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/project"
)

// NameValue é o valor de um argumento do tipo name: {{.name}} imprime o
// snake_case e {{.name.Pascal}}, a forma pedida.
type NameValue struct {
	Snake, Kebab, Pascal, Camel string
}

func (n NameValue) String() string { return n.Snake }

func newNameValue(snake string) NameValue {
	var pascal strings.Builder
	for _, part := range strings.Split(snake, "_") {
		pascal.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	value := NameValue{Snake: snake, Kebab: strings.ReplaceAll(snake, "_", "-"), Pascal: pascal.String()}
	value.Camel = strings.ToLower(value.Pascal[:1]) + value.Pascal[1:]
	return value
}

// List é o valor de um argumento do tipo list; {{.roles}} imprime "a,b".
type List []string

func (l List) String() string { return strings.Join(l, ",") }

// Place é uma entrada do layout do project.crud já renderizada.
type Place struct {
	Path    string // internal/models/product.go
	Dir     string // internal/models
	Base    string // product.go
	Stem    string // product
	Package string // pacote Go da pasta: models ("main" na raiz)
	Module  string // módulo Python: src.app.models.product
}

func (p Place) String() string { return p.Path }

// Sibling é o arquivo name na mesma pasta e com a mesma extensão: de
// internal/config/config.go, Sibling "postgres" dá internal/config/postgres.go.
func (p Place) Sibling(name any) Place {
	return newPlace(path.Join(p.Dir, fmt.Sprint(name)+path.Ext(p.Path)))
}

func newPlace(rel string) Place {
	base := path.Base(rel)
	place := Place{
		Path:    rel,
		Dir:     path.Dir(rel),
		Base:    base,
		Stem:    strings.TrimSuffix(base, path.Ext(base)),
		Package: "main",
	}
	if place.Dir != "." {
		place.Package = strings.ReplaceAll(path.Base(place.Dir), "-", "_")
	}
	place.Module = strings.ReplaceAll(strings.TrimSuffix(rel, ".py"), "/", ".")
	return place
}

// Layout diz onde fica cada tipo de arquivo, conforme o project.crud.
type Layout map[string]Place

func (l Layout) Has(key string) bool { _, ok := l[key]; return ok }

// scope são os dados e as funções disponíveis na receita e nos templates.
type scope struct {
	recipe Recipe
	data   map[string]any
	funcs  template.FuncMap
	base   *template.Template // os partials já lidos; ver parse
}

// newScope monta os dados: os argumentos no nível de cima ({{.name.Pascal}}), o
// projeto em .Project (com os vars dos outros comandos), .Layout e .Migration, o
// número da próxima migração.
func newScope(root string, m manifest.Manifest, catalog *Catalog, recipe Recipe, values map[string]string) (*scope, error) {
	slug := project.Slug(m.Name)
	projectData := map[string]string{
		"Name":         m.Name,
		"Slug":         slug,
		"Snake":        toSnake(slug),
		"Pascal":       toPascal(slug),
		"Camel":        toCamel(slug),
		"Language":     m.Language,
		"Runtime":      m.Runtime,
		"Framework":    m.Framework,
		"Architecture": m.Architecture,
		"Database":     "",
		"ORM":          "",
	}
	for key, value := range m.Vars() {
		projectData[key] = value
	}
	if m.Language == "go" {
		if projectData["GoModule"] = goModule(root); projectData["GoModule"] == "" {
			projectData["GoModule"] = "example.com/" + projectData["Slug"]
		}
	}
	s := &scope{recipe: recipe, data: map[string]any{"Project": projectData, "Migration": nextMigration(root, MigrationsDirFor(catalog, m))}}
	for _, arg := range recipe.Args {
		value := values[arg.Name]
		switch arg.Type {
		case TypeName:
			s.data[arg.Name] = newNameValue(value)
		case TypeFlag:
			s.data[arg.Name] = value == "true"
		case TypeList:
			var list List
			for _, item := range strings.Split(value, ",") {
				if item = strings.TrimSpace(item); item != "" {
					list = append(list, item)
				}
			}
			s.data[arg.Name] = list
		case TypeFields:
			if value == "" {
				s.data[arg.Name] = FieldsValue{}
				continue
			}
			fieldsValue, err := newFieldsValue(catalog, m, recipe.runName(values), value)
			if err != nil {
				return nil, err
			}
			s.data[arg.Name] = fieldsValue
		default:
			s.data[arg.Name] = value
		}
	}

	layout := Layout{}
	s.funcs = templateFuncs(root, m, layout, projectData["GoModule"])
	// As entradas do layout usam sempre .name, qualquer que seja o nome do
	// argumento na receita. Sem argumento name, as que dependem dele ficam fora.
	layoutData := map[string]any{"Project": projectData}
	if name := recipe.runName(values); name != "" {
		layoutData["name"] = newNameValue(name)
	}
	for _, key := range sortedKeys(m.Layout) {
		if layoutData["name"] == nil && strings.Contains(m.Layout[key], ".name") {
			continue
		}
		label := fmt.Sprintf("layout.%s do %s", key, manifest.FileName)
		rel, err := s.text(label, m.Layout[key], layoutData)
		if err != nil {
			return nil, err
		}
		if err := checkPath(rel); err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		layout[key] = newPlace(rel)
	}
	s.data["Layout"] = layout
	return s, nil
}

func templateFuncs(root string, m manifest.Manifest, layout Layout, module string) template.FuncMap {
	return template.FuncMap{
		"replace":    strings.ReplaceAll,
		"split":      strings.Split,
		"join":       strings.Join,
		"hasPrefix":  strings.HasPrefix,
		"hasSuffix":  strings.HasSuffix,
		"contains":   strings.Contains,
		"trimPrefix": strings.TrimPrefix,
		"trimSuffix": strings.TrimSuffix,
		"trimSpace":  strings.TrimSpace,
		"upper":      func(v any) string { return strings.ToUpper(fmt.Sprint(v)) },
		"lower":      func(v any) string { return strings.ToLower(fmt.Sprint(v)) },
		"snake":      func(v any) string { return toSnake(fmt.Sprint(v)) },
		"kebab":      func(v any) string { return toKebab(fmt.Sprint(v)) },
		"pascal":     func(v any) string { return toPascal(fmt.Sprint(v)) },
		"camel":      func(v any) string { return toCamel(fmt.Sprint(v)) },
		// default devolve value quando não está vazio/zero, senão fallback.
		"default": func(fallback, value any) any {
			if value == nil {
				return fallback
			}
			rv := reflect.ValueOf(value)
			switch rv.Kind() {
			case reflect.String, reflect.Slice, reflect.Map, reflect.Array:
				if rv.Len() == 0 {
					return fallback
				}
			default:
				if rv.IsZero() {
					return fallback
				}
			}
			return value
		},
		// json serializa v em JSON compacto (sem escapar HTML).
		"json": func(v any) (string, error) {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(v); err != nil {
				return "", err
			}
			return strings.TrimSuffix(b.String(), "\n"), nil
		},
		// quoted imprime uma lista como "a", "b".
		"quoted": func(list []string) string {
			items := make([]string, len(list))
			for index, item := range list {
				items[index] = strconv.Quote(item)
			}
			return strings.Join(items, ", ")
		},
		// dict monta um mapa para passar vários valores a um {{template}}.
		"dict": func(pairs ...any) (map[string]any, error) {
			values := map[string]any{}
			for index := 0; index+1 < len(pairs); index += 2 {
				key, ok := pairs[index].(string)
				if !ok {
					return nil, fmt.Errorf("dict: chave %v não é string", pairs[index])
				}
				values[key] = pairs[index+1]
			}
			return values, nil
		},
		// fail recusa a execução com uma mensagem para o usuário.
		"fail": func(message string) (string, error) { return "", failure(message) },
		// installed lista os nomes com que um comando já foi executado.
		"installed": func(command string) []string { return m.Names(command) },
		// exists diz se um arquivo do projeto existe.
		"exists": func(rel any) (bool, error) {
			name := fmt.Sprint(rel)
			if err := checkPath(name); err != nil {
				return false, err
			}
			_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
			return err == nil, nil
		},
		// glob lista os arquivos do projeto que casam com pattern (path.Match), em
		// ordem; só dentro do projeto.
		"glob": func(pattern string) ([]string, error) {
			if err := checkPath(pattern); err != nil {
				return nil, err
			}
			if _, err := path.Match(pattern, ""); err != nil {
				return nil, fmt.Errorf("glob %q: %w", pattern, err)
			}
			matches, err := fs.Glob(os.DirFS(root), pattern)
			if err != nil {
				return nil, err
			}
			return matches, nil
		},
		// imports lista os pacotes Go das entradas keys vistos do arquivo from,
		// sem repetir e sem o próprio pacote de from.
		"imports": func(from string, keys ...string) []string {
			var found []string
			for _, key := range keys {
				place, ok := layout[key]
				if !ok || place.Dir == layout[from].Dir {
					continue
				}
				if path := module + "/" + place.Dir; !slices.Contains(found, path) {
					found = append(found, path)
				}
			}
			slices.Sort(found)
			return found
		},
		// importPath é o caminho, num import de JS ou TS, do arquivo to visto do
		// arquivo from: "../models/product.js" (também em TS, como o ESM exige).
		"importPath": func(from, to any) (string, error) {
			rel, err := filepath.Rel(path.Dir(fmt.Sprint(from)), fmt.Sprint(to))
			if err != nil {
				return "", err
			}
			if rel = filepath.ToSlash(rel); !strings.HasPrefix(rel, "../") {
				rel = "./" + rel
			}
			return strings.TrimSuffix(strings.TrimSuffix(rel, ".ts"), ".js") + ".js", nil
		},
		// pkg é o qualificador Go de key visto de from: "models." ou "".
		"pkg": func(from, key string) string {
			if layout[key].Dir == layout[from].Dir {
				return ""
			}
			return layout[key].Package + "."
		},
		// slot marca o ponto de um template preenchido por comandos que declaram slots.
		"slot": func(name string) string { return slotSentinel(name) },
	}
}

// parse prepara um template com os {{define}} dos partials da linguagem e a
// função include, que devolve a saída de um deles como texto.
func (s *scope) parse(label, text string) (*template.Template, error) {
	if s.base == nil {
		base := template.New("").Option("missingkey=error").Funcs(s.funcs).Funcs(template.FuncMap{
			"include": func(string, any) (string, error) { return "", nil }, // trocada em cada cópia
		})
		for _, partials := range s.recipe.partials {
			if _, err := base.ParseFS(partials, "*.tmpl"); err != nil {
				return nil, fmt.Errorf("ler partials: %w", err)
			}
		}
		s.base = base
	}
	parsed, err := s.base.Clone()
	if err != nil {
		return nil, err
	}
	parsed.Funcs(template.FuncMap{"include": func(name string, data any) (string, error) {
		var output strings.Builder
		err := parsed.ExecuteTemplate(&output, name, data)
		return output.String(), err
	}})
	return parsed.New(label).Parse(text)
}

func (s *scope) text(label, text string, data any) (string, error) {
	if !strings.Contains(text, "{{") {
		return text, nil
	}
	parsed, err := s.parse(label, text)
	if err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	var output strings.Builder
	if err := parsed.ExecuteTemplate(&output, label, data); err != nil {
		if failed := failure(""); errors.As(err, &failed) {
			return "", failed
		}
		if strings.Contains(err.Error(), ".Layout.") && strings.Contains(err.Error(), "no entry for key") {
			return "", fmt.Errorf("%s: %w; acrescente a chave em \"layout\" no %s", label, err, manifest.FileName)
		}
		return "", fmt.Errorf("%s: %w", label, err)
	}
	return output.String(), nil
}

// failure é o erro da função fail: chega ao usuário sem a posição no template.
type failure string

func (f failure) Error() string { return string(f) }

// render renderiza um texto da receita.
func (s *scope) render(label, text string) (string, error) { return s.text(label, text, s.data) }

// renderAll renderiza uma lista, sem os textos que ficarem vazios.
func (s *scope) renderAll(label string, texts []string) ([]string, error) {
	var rendered []string
	for index, text := range texts {
		value, err := s.render(fmt.Sprintf("%s[%d]", label, index), text)
		if err != nil {
			return nil, err
		}
		if value = strings.TrimSpace(value); value != "" {
			rendered = append(rendered, value)
		}
	}
	return rendered, nil
}

// when avalia uma condição: vazia é verdadeira; renderizada, "" e "false" são
// falsas.
func (s *scope) when(label, condition string) (bool, error) {
	if condition == "" {
		return true, nil
	}
	value, err := s.render(label+".when", condition)
	value = strings.TrimSpace(value)
	return value != "" && value != "false", err
}

// path renderiza um caminho do projeto.
func (s *scope) path(label, text string) (string, error) {
	rel, err := s.render(label, text)
	if err != nil {
		return "", err
	}
	if err := checkPath(rel); err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	return rel, nil
}

// checkPath confere que um caminho fica dentro do projeto, fora do project.crud
// e da pasta dos comandos. As receitas podem vir de terceiros.
func checkPath(rel string) error {
	if !fs.ValidPath(rel) || rel == "." || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return fmt.Errorf("caminho %q inválido: use um caminho relativo dentro do projeto, sem \"..\"", rel)
	}
	for _, reserved := range []string{manifest.FileName, manifest.LockFile, manifest.CommandsDir, manifest.RunsDir, manifest.UpdatesDir} {
		if rel == reserved || strings.HasPrefix(rel, reserved+"/") {
			return fmt.Errorf("%s não pode ser alterado por um comando", rel)
		}
	}
	return nil
}

// file renderiza um template da pasta da receita.
func (s *scope) file(from string) ([]byte, error) {
	content, err := s.raw(from)
	if err != nil {
		return nil, err
	}
	text, err := s.render(from, string(content))
	return []byte(text), err
}

func (s *scope) raw(from string) ([]byte, error) {
	if !fs.ValidPath(from) {
		return nil, fmt.Errorf("from %q inválido: use um caminho relativo à pasta do comando, sem \"..\"", from)
	}
	content, err := fs.ReadFile(s.recipe.templates, from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("o comando %s não tem o arquivo %s", s.recipe.Name, from)
	}
	return content, err
}

// lines devolve as linhas de um slot/append: o template from ou as inline.
func (s *scope) lines(label, from string, inline []string) ([]string, error) {
	if from != "" {
		from, err := s.render(label+".from", from)
		if err != nil {
			return nil, err
		}
		content, err := s.file(from)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		text := strings.TrimSuffix(string(bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))), "\n")
		if strings.TrimSpace(text) == "" {
			return nil, nil
		}
		return strings.Split(text, "\n"), nil
	}
	var lines []string
	for index, line := range inline {
		rendered, err := s.render(fmt.Sprintf("%s.lines[%d]", label, index), line)
		if err != nil {
			return nil, err
		}
		lines = append(lines, strings.Split(rendered, "\n")...)
	}
	return lines, nil
}

// value renderiza os textos de um valor JSON.
func (s *scope) value(label string, value any) (any, error) {
	switch typed := value.(type) {
	case string:
		return s.render(label, typed)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			renderedKey, err := s.render(label, key)
			if err != nil {
				return nil, err
			}
			if out[renderedKey], err = s.value(label+"."+key, item); err != nil {
				return nil, err
			}
		}
		return out, nil
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			var err error
			if out[index], err = s.value(fmt.Sprintf("%s[%d]", label, index), item); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return value, nil
}

// nextMigration é o número seguinte ao da última migração do projeto ("000003").
// Reconhece tanto "000001_nome.sql" quanto o prefixo Flyway "V000001__nome.sql".
func nextMigration(root, migDir string) string {
	entries, _ := os.ReadDir(filepath.Join(root, filepath.FromSlash(migDir)))
	last := 0
	for _, entry := range entries {
		number, _, _ := strings.Cut(entry.Name(), "_")
		number = strings.TrimPrefix(number, "V")
		if n, err := strconv.Atoi(number); err == nil {
			last = max(last, n)
		}
	}
	return fmt.Sprintf("%06d", last+1)
}

// splitWords separa identificadores em palavras minúsculas, tratando
// separadores (_, -, espaço, /, .) e fronteiras camelCase/PascalCase.
func splitWords(text string) []string {
	runes := []rune(text)
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

func toSnake(text string) string { return strings.Join(splitWords(text), "_") }
func toKebab(text string) string { return strings.Join(splitWords(text), "-") }

func toPascal(text string) string {
	var b strings.Builder
	for _, word := range splitWords(text) {
		runes := []rune(word)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}

func toCamel(text string) string {
	words := splitWords(text)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(words[0])
	for _, word := range words[1:] {
		runes := []rune(word)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}
