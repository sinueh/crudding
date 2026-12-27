package command

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// outline resume os arquivos de s.toShow. Um que não dá para ler ou não tem o que
// mostrar fica de fora: o resumo é só uma ajuda.
func (s *session) outline() map[string][]string {
	outlines := map[string][]string{}
	for _, rel := range s.toShow {
		if checkPath(rel) != nil {
			continue
		}
		content, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		var lines []string
		switch filepath.Ext(rel) {
		case ".go":
			lines = outlineGo(content, strings.HasSuffix(rel, "_test.go"))
		case ".py":
			lines = outlinePython(string(content))
		case ".js", ".ts":
			lines = outlineNode(string(content))
		}
		if len(lines) > 0 {
			outlines[rel] = lines
		}
	}
	return outlines
}

// outlineGo lista, uma por linha, as structs com os campos, as interfaces e as
// assinaturas das funções e dos métodos exportados (com private, de todos).
func outlineGo(content []byte, private bool) []string {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "", content, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	show := func(name string) bool { return name != "init" && (private || ast.IsExported(name)) }
	text := func(node any) string {
		var b bytes.Buffer
		if printer.Fprint(&b, files, node) != nil {
			return ""
		}
		return strings.Join(strings.Fields(b.String()), " ")
	}
	names := func(field *ast.Field) string {
		var shown []string
		for _, name := range field.Names {
			if show(name.Name) {
				shown = append(shown, name.Name)
			}
		}
		return strings.Join(shown, ", ")
	}
	var lines []string
	for _, declaration := range file.Decls {
		switch decl := declaration.(type) {
		case *ast.FuncDecl:
			if show(decl.Name.Name) {
				lines = append(lines, text(&ast.FuncDecl{Recv: decl.Recv, Name: decl.Name, Type: decl.Type}))
			}
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				typeSpec, ok := spec.(*ast.TypeSpec)
				if !ok || !show(typeSpec.Name.Name) {
					continue
				}
				var members []string
				switch kind := typeSpec.Type.(type) {
				case *ast.StructType:
					for _, field := range kind.Fields.List {
						if name := names(field); name != "" {
							members = append(members, name+" "+text(field.Type))
						}
					}
					if len(members) == 0 {
						continue
					}
					lines = append(lines, "type "+typeSpec.Name.Name+" struct{ "+strings.Join(members, "; ")+" }")
				case *ast.InterfaceType:
					for _, method := range kind.Methods.List {
						members = append(members, names(method)+strings.TrimPrefix(text(method.Type), "func"))
					}
					lines = append(lines, "type "+typeSpec.Name.Name+" interface{ "+strings.Join(members, "; ")+" }")
				}
			}
		}
	}
	return lines
}

var (
	pythonClass     = regexp.MustCompile(`^class ([A-Za-z]\w*)`)
	pythonAttribute = regexp.MustCompile(`^    ([a-z]\w*: [^=]+)`)
	pythonFunction  = regexp.MustCompile(`^(    )?def ([a-z]\w*)(\(.*):$`)
)

// outlinePython lista as classes com os atributos e as funções e os métodos
// públicos com a assinatura numa linha só.
func outlinePython(content string) []string {
	var lines []string
	class, open := "", false // open: a última linha é a da classe e ainda recebe atributos
	signature := ""          // def aberto numa linha anterior
	for _, line := range strings.Split(content, "\n") {
		if signature != "" || strings.HasPrefix(strings.TrimSpace(line), "def ") && !strings.HasSuffix(line, ":") {
			if signature == "" {
				signature = line
			} else {
				signature += " " + strings.TrimSpace(line)
			}
			if !strings.HasSuffix(line, ":") {
				continue
			}
			line = strings.NewReplacer("( ", "(", ", )", ")").Replace(signature)
			signature = ""
		}
		if match := pythonClass.FindStringSubmatch(line); match != nil {
			class, open = match[1], true
			lines = append(lines, "class "+class+":")
			continue
		}
		if line != "" && line[0] != ' ' {
			class, open = "", false
		}
		if match := pythonFunction.FindStringSubmatch(line); match != nil {
			name := match[2]
			if match[1] != "" {
				if class == "" {
					continue // função dentro de outra
				}
				name = class + "." + name
			}
			lines, open = append(lines, "def "+name+match[3]), false
			continue
		}
		if match := pythonAttribute.FindStringSubmatch(line); match != nil && open {
			separator := "; "
			if strings.HasSuffix(lines[len(lines)-1], ":") {
				separator = " "
			}
			lines[len(lines)-1] += separator + strings.TrimSpace(match[1])
		}
	}
	return lines
}

var (
	nodeFunction  = regexp.MustCompile(`^export ((?:async )?function \w+.*) \{$`)
	nodeClass     = regexp.MustCompile(`^(?:export )?(class \w+[^{]*) \{$`)
	nodeInterface = regexp.MustCompile(`^export interface (\w+[^{]*) \{$`)
	nodeMethod    = regexp.MustCompile(`^  (?:async )?([a-zA-Z]\w*\(.*) \{$`)
)

// outlineNode lista as funções, as interfaces e as classes exportadas de um módulo JS ou
// TS, com os métodos públicos. Conta com a formatação do código gerado: uma
// assinatura por linha e o corpo indentado com dois espaços.
func outlineNode(content string) []string {
	var lines, members []string
	header := "" // class ou interface aberta
	for _, line := range strings.Split(content, "\n") {
		if code, _, ok := strings.Cut(line, "; // "); ok {
			line = code + ";"
		}
		if line == "}" && header != "" {
			lines = append(lines, header+" { "+strings.Join(members, "; ")+" }")
			header, members = "", nil
			continue
		}
		if class := nodeClass.FindStringSubmatch(line); class != nil {
			header = class[1]
		} else if contract := nodeInterface.FindStringSubmatch(line); contract != nil {
			header = "interface " + contract[1]
		} else if method := nodeMethod.FindStringSubmatch(line); method != nil && strings.HasPrefix(header, "class ") {
			members = append(members, method[1])
		} else if member, ok := strings.CutSuffix(line, ";"); ok && strings.HasPrefix(header, "interface ") {
			members = append(members, strings.TrimSpace(member))
		} else if function := nodeFunction.FindStringSubmatch(line); function != nil {
			lines = append(lines, function[1])
		}
	}
	return lines
}
