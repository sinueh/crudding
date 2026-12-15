package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/generator/custom"
)

// TemplatePullUsage gera o texto de ajuda do comando "crudding template pull".
func TemplatePullUsage() string {
	var b strings.Builder
	b.WriteString("como funciona:\n")
	b.WriteString("  Clona um repositório git (git clone raso, com as credenciais do git da\n")
	b.WriteString("  máquina) e salva o projeto dele como template em ~/.crudding/templates/<nome>,\n")
	b.WriteString("  como o \"crudding add template\". A origem (URL, ref, subpasta e commit) fica em\n")
	b.WriteString("  ~/.crudding/templates/" + custom.RemotesFile + ", para \"crudding template update <nome>\".\n")
	b.WriteString("  - Sem o nome, usa o da subpasta ou o do repositório (sem .git).\n")
	b.WriteString("  - Nunca sobrescreve um template existente.\n")
	b.WriteString("  - Sem project.crud no repositório, o template vira architecture \"custom\".\n\n")
	b.WriteString("uso:\n")
	b.WriteString("  crudding template pull <url> [nome] [--ref <branch|tag>] [--path <subpasta>]\n\n")
	b.WriteString("flags:\n")
	b.WriteString("  --ref    branch ou tag a clonar (padrão: a branch padrão do remoto)\n")
	b.WriteString("  --path   subpasta do repositório que contém o template\n\n")
	b.WriteString("exemplos:\n")
	b.WriteString("  crudding template pull https://github.com/acme/api-base.git\n")
	b.WriteString("  crudding template pull git@gitlab.com:acme/templates.git go-api --path go/hexagonal --ref v2\n")
	return b.String()
}

// TemplateUpdateUsage gera o texto de ajuda do comando "crudding template update".
func TemplateUpdateUsage() string {
	var b strings.Builder
	b.WriteString("como funciona:\n")
	b.WriteString("  Baixa de novo um template trazido por \"crudding template pull\", do mesmo\n")
	b.WriteString("  repositório, ref e subpasta, e troca o template salvo pela versão nova.\n")
	b.WriteString("  - Se o commit do remoto não mudou, não altera nada.\n")
	b.WriteString("  - Se a troca falhar, o template antigo é restaurado.\n\n")
	b.WriteString("uso:\n")
	b.WriteString("  crudding template update <template>\n")
	return b.String()
}

func runTemplatePull(args []string, stdout, _ io.Writer) error {
	if slices.ContainsFunc(args, func(token string) bool { return slices.Contains(helpFlags, token) }) {
		fmt.Fprint(stdout, TemplatePullUsage())
		return nil
	}
	var opts custom.PullOptions
	var positional []string
	for i := 0; i < len(args); i++ {
		token := args[i]
		value, isFlag, err := flagValue(args, &i, "ref")
		if err != nil {
			return err
		}
		if isFlag {
			opts.Ref = value
			continue
		}
		if value, isFlag, err = flagValue(args, &i, "path"); err != nil {
			return err
		} else if isFlag {
			opts.Path = value
			continue
		}
		positional = append(positional, token)
	}
	if len(positional) == 0 {
		return fmt.Errorf("informe a URL do repositório git; uso: crudding template pull <url> [nome] [--ref <branch|tag>] [--path <subpasta>]")
	}
	if len(positional) > 2 {
		return fmt.Errorf("argumentos inesperados: %s", strings.Join(positional[2:], " "))
	}
	if len(positional) == 2 {
		opts.Name = positional[1]
		if key, value, ok := strings.Cut(opts.Name, ":"); ok && (key == "name" || key == "n") {
			opts.Name = value
		}
	}

	target, m, remote, err := custom.Pull(positional[0], opts)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Template %s baixado de %s (commit %s) em: %s\n", m.Name, remote.URL, shortCommit(remote.Commit), target)
	fmt.Fprintf(stdout, "Estrutura: %d pastas, %d arquivos (%s)\n\n", len(m.Directories), len(m.Files), stackOrCustom(m.Stack()))
	fmt.Fprintf(stdout, "Para gerar um projeto: crudding template use %s <nome-do-projeto>\n", m.Name)
	fmt.Fprintf(stdout, "Para atualizar depois: crudding template update %s\n", m.Name)
	return nil
}

func runTemplateUpdate(args []string, stdout, _ io.Writer) error {
	if slices.ContainsFunc(args, func(token string) bool { return slices.Contains(helpFlags, token) }) {
		fmt.Fprint(stdout, TemplateUpdateUsage())
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("nenhum template informado; uso: crudding template update <template>")
	}
	if len(args) > 1 {
		return fmt.Errorf("argumentos inesperados: %s", strings.Join(args[1:], " "))
	}
	name := strings.TrimSpace(args[0])
	target, m, remote, updated, err := custom.Update(name)
	if err != nil {
		return err
	}
	if !updated {
		fmt.Fprintf(stdout, "Template %s já está atualizado (commit %s de %s).\n", name, shortCommit(remote.Commit), remote.URL)
		return nil
	}
	fmt.Fprintf(stdout, "Template %s atualizado para o commit %s de %s em: %s\n", name, shortCommit(remote.Commit), remote.URL, target)
	fmt.Fprintf(stdout, "Estrutura: %d pastas, %d arquivos (%s)\n", len(m.Directories), len(m.Files), stackOrCustom(m.Stack()))
	return nil
}

// flagValue lê a flag name em args[*i] nos formatos --name valor, -name valor,
// --name=valor, -name=valor e name:valor, avançando *i quando o valor vem no
// argumento seguinte.
func flagValue(args []string, i *int, name string) (string, bool, error) {
	token := args[*i]
	for _, prefix := range []string{"--" + name + "=", "-" + name + "=", name + ":"} {
		if value, ok := strings.CutPrefix(token, prefix); ok {
			return value, true, nil
		}
	}
	if token != "--"+name && token != "-"+name {
		return "", false, nil
	}
	if *i+1 >= len(args) {
		return "", false, fmt.Errorf("a flag %s precisa de um valor", token)
	}
	*i++
	return args[*i], true, nil
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

func stackOrCustom(stack string) string {
	if stack == "" {
		return "personalizado"
	}
	return stack
}
