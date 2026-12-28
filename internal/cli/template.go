package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/project"
	"github.com/sinueh/crudding/internal/template"
)

func templateUsage() string {
	return `Guarda projetos seus como modelo e cria outros a partir deles, com o nome trocado.
Ficam em ~/.crudding/templates/<nome>/. O que cada template sabe acrescentar depois
são os comandos que ele traz em .crudding/commands/ (veja: crudding commands --help).

uso:
  crudding add template <pasta> [nome]               salva o projeto de <pasta> como template
  crudding template list                             lista os templates
  crudding template use <template> [nome] [-- <comando> [args]]...
                                                     cria um projeto; sem o nome, pergunta
  crudding template export <template> [destino]      empacota num .zip (padrão: ./<template>.zip)
  crudding template import <arquivo.zip>             instala um .zip exportado
  crudding template pull <url> [nome] [--ref <branch|tag>] [--path <subpasta>]
                                                     baixa um template de um repositório git
  crudding template update <template>                atualiza um template baixado com pull; os
                                                     projetos já criados, com crudding update

Nada é sobrescrito. Não são copiados: .git, .env, node_modules, .venv, venv,
__pycache__ e o que estiver em "ignore" no project.crud (padrões como os do .gitignore).

exemplos:
  crudding add template ./minha-api api-padrao
  crudding template use api-padrao loja
`
}

func runTemplate(args []string, stdout io.Writer) error {
	if slices.ContainsFunc(args, isHelpFlag) {
		fmt.Fprint(stdout, templateUsage())
		return nil
	}
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return listTemplates(stdout, asJSON)
	}
	rest := args[1:]
	switch args[0] {
	case "list":
		if len(rest) > 0 {
			return errors.New("uso: crudding template list")
		}
		return listTemplates(stdout, asJSON)
	case "use", "new":
		return useTemplate(rest, stdout, asJSON)
	case "export":
		return exportTemplate(rest, stdout, asJSON)
	case "import":
		if len(rest) != 1 {
			return errors.New("uso: crudding template import <arquivo.zip>")
		}
		info, result, err := template.Import(rest[0])
		if err != nil {
			return err
		}
		return writeTemplate("template import", "importado", info, result, stdout, asJSON)
	case "pull":
		origin, name, err := parseOrigin("crudding template", rest)
		if err != nil {
			return err
		}
		info, result, err := template.Pull(origin, name)
		if err != nil {
			return err
		}
		return writeTemplate("template pull", fmt.Sprintf("baixado (commit %.8s)", info.Remote.Commit), info, result, stdout, asJSON)
	case "update":
		if len(rest) != 1 {
			return errors.New("uso: crudding template update <template>")
		}
		info, result, updated, err := template.Update(rest[0])
		if err != nil {
			return err
		}
		status := fmt.Sprintf("atualizado (commit %.8s)", info.Remote.Commit)
		if !updated {
			status = "já estava na versão mais nova"
		}
		return writeTemplate("template update", status, info, result, stdout, asJSON)
	}
	list, err := template.List()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(info template.Info) bool { return info.Name == args[0] }) { // template <t> <nome>
		return useTemplate(args, stdout, asJSON)
	}
	return fmt.Errorf("argumento desconhecido %q; veja: crudding template --help", args[0])
}

func saveTemplate(args []string, stdout io.Writer, asJSON bool) error {
	if len(args) == 0 || len(args) > 2 {
		return errors.New("uso: crudding add template <pasta> [nome]")
	}
	name := ""
	if len(args) == 2 {
		name = trimNameKey(args[1])
	}
	info, result, err := template.Save(args[0], name)
	if err != nil {
		return err
	}
	return writeTemplate("add template", "salvo", info, result, stdout, asJSON)
}

// writeTemplate resume um template salvo. Os arquivos dele não são listados.
func writeTemplate(name, status string, info template.Info, result command.Result, stdout io.Writer, asJSON bool) error {
	next := "crudding template use " + quoteName(info.Name) + " <nome-do-projeto>"
	if asJSON {
		return writeJSON(stdout, map[string]any{
			"command": name, "status": status, "template": listed(info), "next": []string{next}, "warnings": append([]string{}, result.Warnings...),
		})
	}
	fmt.Fprintf(stdout, "Template %s %s em %s\n", info.Name, status, info.Dir)
	fmt.Fprint(stdout, summary{Next: []string{next}, Warnings: result.Warnings}.text())
	return nil
}

// listedTemplate é um template na saída de "crudding template list --json".
type listedTemplate struct {
	Name     string   `json:"name"`
	Dir      string   `json:"dir"`
	Stack    string   `json:"stack"`
	Commands []string `json:"commands"`
	URL      string   `json:"url,omitempty"`
	Ref      string   `json:"ref,omitempty"`
	Path     string   `json:"path,omitempty"`
	Commit   string   `json:"commit,omitempty"`
	Error    string   `json:"error,omitempty"`
}

func listed(info template.Info) listedTemplate {
	item := listedTemplate{Name: info.Name, Dir: info.Dir, Stack: info.Stack, Commands: append([]string{}, info.Commands...)}
	if info.Remote != nil {
		item.URL, item.Ref, item.Path, item.Commit = info.Remote.URL, info.Remote.Ref, info.Remote.Path, info.Remote.Commit
	}
	if info.Err != nil {
		item.Error = info.Err.Error()
	}
	return item
}

func listTemplates(stdout io.Writer, asJSON bool) error {
	list, err := template.List()
	if err != nil {
		return err
	}
	items, width := []listedTemplate{}, 0
	for _, info := range list {
		items = append(items, listed(info))
		width = max(width, len([]rune(info.Name)))
	}
	if asJSON {
		return writeJSON(stdout, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "nenhum template salvo; para salvar um: crudding add template <pasta> [nome]")
		return nil
	}
	for _, item := range items {
		details := item.Stack
		if details == "" {
			details = "sem stack definida"
		}
		if len(item.Commands) > 0 {
			details += "; comandos: " + strings.Join(item.Commands, ", ")
		}
		if item.URL != "" {
			details += fmt.Sprintf(" [%s, commit %.8s]", item.URL, item.Commit)
		}
		if item.Error != "" {
			details = "ERRO: " + item.Error
		}
		fmt.Fprintf(stdout, "  %-*s  %s\n", width, item.Name, details)
	}
	fmt.Fprintln(stdout, "\npara criar um projeto: crudding template use <template> <nome-do-projeto>")
	return nil
}

func useTemplate(args []string, stdout io.Writer, asJSON bool) error {
	var steps []command.Step
	var err error
	if index := slices.Index(args, "--"); index >= 0 {
		if index == len(args)-1 {
			return errors.New(`falta o comando depois de "--"`)
		}
		if steps, err = ParseSteps(args[index+1:]); err != nil {
			return err
		}
		args = args[:index]
	}
	if len(args) == 0 || len(args) > 2 || asJSON && len(args) == 1 {
		return errors.New("uso: crudding template use <template> <nome-do-projeto> [-- <comando> [args]]...; os templates aparecem em crudding template list")
	}
	var name string
	if len(args) == 2 {
		name = trimNameKey(args[1])
	} else if name, err = project.ReadName(os.Stdin, stdout); err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	root := filepath.Join(dir, name)
	result, err := template.Use(args[0], root, name, steps)
	if err != nil {
		return err
	}
	result.Next = append([]string{"cd " + quoteName(name), "crudding commands"}, result.Next...)
	return writeProject("template use", root, result, stdout, asJSON)
}

func exportTemplate(args []string, stdout io.Writer, asJSON bool) error {
	if len(args) == 0 || len(args) > 2 {
		return errors.New("uso: crudding template export <template> [destino]")
	}
	dest := ""
	if len(args) == 2 {
		dest = args[1]
	}
	archive, err := template.Export(args[0], dest)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, map[string]string{"command": "template export", "template": args[0], "file": archive})
	}
	fmt.Fprintf(stdout, "Template %s exportado para %s\n%-*scrudding template import %s (na outra máquina)\n",
		args[0], archive, summaryLabelWidth, "próximo:", quoteName(filepath.Base(archive)))
	return nil
}
