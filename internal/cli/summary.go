package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/command"
)

// summary é o resumo impresso ao fim dos comandos que geram ou alteram
// arquivos. Com --json vira um único objeto JSON no stdout, para agentes não
// precisarem ler os arquivos gerados.
type summary struct {
	Command  string   `json:"command"`
	Project  string   `json:"project"`
	Executed []string `json:"executed"`
	Created  []string `json:"created"`
	Modified []string `json:"modified"`
	Removed  []string `json:"removed"`
	// Edit são os arquivos que o usuário deve completar (no JSON, só o caminho).
	Edit []editTarget `json:"edit"`
	// Outline são as assinaturas do código gerado, por arquivo; só no JSON.
	Outline  map[string][]string `json:"outline,omitempty"`
	Routes   []string            `json:"routes"`
	Next     []string            `json:"next"`
	Warnings []string            `json:"warnings"`
}

type editTarget command.Edit

func (e editTarget) MarshalJSON() ([]byte, error) { return json.Marshal(e.Path) }

const (
	summaryLabelWidth = 10
	summaryLineWidth  = 100
)

func newSummary(name, root string, result command.Result) summary {
	s := summary{
		Command: name, Project: root, Executed: result.Keys, Created: result.Created, Modified: result.Modified,
		Removed: result.Removed, Edit: []editTarget{}, Outline: result.Outline, Routes: result.Routes, Next: result.Next, Warnings: result.Warnings,
	}
	for _, edit := range result.Edit {
		s.Edit = append(s.Edit, editTarget(edit))
	}
	for _, list := range []*[]string{&s.Executed, &s.Created, &s.Modified, &s.Removed, &s.Routes, &s.Next, &s.Warnings} {
		if *list == nil {
			*list = []string{}
		}
	}
	return s
}

// write imprime o resumo em texto compacto ou, com asJSON, como um objeto JSON.
func (s summary) write(stdout io.Writer, asJSON bool) error {
	if asJSON {
		return writeJSON(stdout, s)
	}
	fmt.Fprint(stdout, s.text())
	return nil
}

func writeJSON(stdout io.Writer, value any) error {
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func (s summary) text() string {
	var b strings.Builder
	writeEntries(&b, "criado:", compressPaths(s.Created))
	writeEntries(&b, "removido:", compressPaths(s.Removed))
	writeEntries(&b, "alterado:", compressPaths(s.Modified))
	var edits []string
	for _, edit := range s.Edit {
		edits = append(edits, fmt.Sprintf("%s (%s)", edit.Path, edit.Reason))
	}
	writeLines(&b, "editar:", edits)
	writeLines(&b, "rotas:", compressRoutes(s.Routes))
	writeLines(&b, "próximo:", s.Next)
	writeLines(&b, "aviso:", s.Warnings)
	return b.String()
}

// writeLines escreve uma entrada por linha, com label só na primeira.
func writeLines(b *strings.Builder, label string, lines []string) {
	for _, line := range lines {
		fmt.Fprintf(b, "%-*s%s\n", summaryLabelWidth, label, line)
		label = ""
	}
}

// compressRoutes junta os métodos da mesma rota: "GET, POST /api/v1/product".
func compressRoutes(routes []string) []string {
	var paths []string
	methods := map[string][]string{}
	for _, route := range routes {
		method, target, ok := strings.Cut(route, " ")
		if !ok {
			method, target = "", route
		}
		if _, seen := methods[target]; !seen {
			paths = append(paths, target)
		}
		methods[target] = append(methods[target], method)
	}
	lines := make([]string, len(paths))
	for index, target := range paths {
		lines[index] = strings.TrimSpace(strings.Join(methods[target], ", ") + " " + target)
	}
	return lines
}

// writeEntries escreve label e as entradas separadas por vírgula, quebrando a
// linha antes de summaryLineWidth com as continuações alinhadas.
func writeEntries(b *strings.Builder, label string, entries []string) {
	if len(entries) == 0 {
		return
	}
	line := fmt.Sprintf("%-*s", summaryLabelWidth, label)
	start := len([]rune(line))
	for index, entry := range entries {
		switch {
		case index == 0:
			line += entry
		case len([]rune(line))+2+len([]rune(entry)) > summaryLineWidth:
			b.WriteString(line + ",\n")
			line = strings.Repeat(" ", start) + entry
		default:
			line += ", " + entry
		}
	}
	b.WriteString(line + "\n")
}

// compressPaths agrupa caminhos com chaves para o resumo ficar curto:
// arquivos da mesma pasta viram "pasta/{a,b}.ext" e arquivos de mesmo nome em
// pastas irmãs viram "pai/{x,y}/nome".
func compressPaths(paths []string) []string {
	sorted := slices.Clone(paths)
	slices.SortStableFunc(sorted, func(a, b string) int {
		return cmp.Or(cmp.Compare(path.Dir(a), path.Dir(b)), cmp.Compare(path.Base(a), path.Base(b)))
	})
	sorted = slices.Compact(sorted)

	type group struct {
		dir   string
		names []string
	}
	var groups []group
	for _, file := range sorted {
		dir := path.Dir(file)
		if len(groups) > 0 && groups[len(groups)-1].dir == dir {
			groups[len(groups)-1].names = append(groups[len(groups)-1].names, path.Base(file))
			continue
		}
		groups = append(groups, group{dir: dir, names: []string{path.Base(file)}})
	}

	// Pastas com um único arquivo de mesmo nome sob o mesmo pai se juntam.
	type sibling struct{ parent, base string }
	merged := map[sibling][]string{}
	for _, g := range groups {
		if len(g.names) == 1 && g.dir != "." {
			key := sibling{path.Dir(g.dir), g.names[0]}
			merged[key] = append(merged[key], path.Base(g.dir))
		}
	}

	var entries []string
	for _, g := range groups {
		if len(g.names) == 1 && g.dir != "." {
			key := sibling{path.Dir(g.dir), g.names[0]}
			dirs, ok := merged[key]
			if !ok {
				continue // já incluído na entrada do primeiro irmão
			}
			delete(merged, key)
			if len(dirs) > 1 {
				entries = append(entries, joinPath(key.parent, "{"+strings.Join(dirs, ",")+"}/"+key.base))
				continue
			}
		}
		entries = append(entries, joinPath(g.dir, braceNames(g.names)))
	}
	return entries
}

// braceNames junta nomes da mesma pasta com o prefixo e o sufixo comuns fora
// das chaves, cortados em "_", "-" ou ".": "{a,b}.ext", "user_{model,service}.go".
func braceNames(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	prefix, suffix := names[0], names[0]
	for _, name := range names[1:] {
		for !strings.HasPrefix(name, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
		for !strings.HasSuffix(name, suffix) {
			suffix = suffix[1:]
		}
	}
	prefix = prefix[:strings.LastIndexAny(prefix, "_-.")+1]
	if cut := strings.IndexAny(suffix, "_-."); cut >= 0 {
		suffix = suffix[cut:]
	} else {
		suffix = ""
	}
	middles := make([]string, len(names))
	for index, name := range names {
		if len(name) <= len(prefix)+len(suffix) {
			return "{" + strings.Join(names, ",") + "}"
		}
		middles[index] = name[len(prefix) : len(name)-len(suffix)]
	}
	return prefix + "{" + strings.Join(middles, ",") + "}" + suffix
}

func joinPath(dir, name string) string {
	if dir == "." {
		return name
	}
	return dir + "/" + name
}

// splitJSONFlag tira de args a flag de saída JSON, aceita como --json, -json,
// --json=true|false ou json:true|false (o estilo chave:valor do "new"). Outro
// json:<valor> fica nos argumentos: é um campo chamado json (json:str).
func splitJSONFlag(args []string) ([]string, bool, error) {
	rest := make([]string, 0, len(args))
	asJSON := false
	for _, token := range args {
		var value string
		switch {
		case token == "--json" || token == "-json":
			asJSON = true
			continue
		case strings.HasPrefix(token, "--json="), strings.HasPrefix(token, "-json="):
			_, value, _ = strings.Cut(token, "=")
		case slices.Contains([]string{"json:", "json:true", "json:false"}, token):
			value = strings.TrimPrefix(token, "json:")
		default:
			rest = append(rest, token)
			continue
		}
		switch strings.TrimSpace(value) {
		case "true", "":
			asJSON = true
		case "false":
			asJSON = false
		default:
			return nil, false, fmt.Errorf("valor inválido para json: %q (use true ou false)", value)
		}
	}
	return rest, asJSON, nil
}
