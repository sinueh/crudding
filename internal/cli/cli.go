// Package cli lê a linha de comando. Os comandos fixos são poucos: o código
// gerado vem todo das receitas (internal/command), executadas por "add".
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
	"github.com/sinueh/crudding/internal/manifest"
)

// errCancelled sinaliza que o usuário saiu do menu; não é tratado como falha.
var errCancelled = errors.New("cancelado pelo usuário")

// verb é um comando fixo da CLI.
type verb struct {
	name    string // "" é o menu interativo
	args    string
	summary string
	usage   func() string // texto de --help; nil usa só a linha de uso
	run     func(args []string, stdout io.Writer) error
}

func verbs() []verb {
	return []verb{
		{"", "", "cria um projeto pelo menu interativo", nil, runInteractive},
		{"new", "name:<nome> lang:<l> framework:<f> arch:<a> [-- <comando>...]", "cria um projeto", NewUsage, runNew},
		{"init", "[lang:<l>] [framework:<f>] [arch:<a>]", "prepara um projeto existente para usar os comandos, ou converte um da versão antiga", initUsage, runInit},
		{"add", "<comando> [args] [-- <comando> [args]]...", "executa comandos no projeto atual", addUsage, runAdd},
		{"remove", "<comando> [nome]", "desfaz um comando", removeUsage, runRemove},
		{"commands", "[copy|create|pull|update]", "lista os comandos disponíveis, copia ou cria um no projeto, ou baixa pacotes", commandsUsage, runCommands},
		{"template", "[list|use|export|import|pull|update]", "guarda projetos como modelo (com crudding add template) e cria outros a partir deles", templateUsage, runTemplate},
		{"update", "[<versão>|latest|list|rollback]", "leva o projeto atual para outra versão do template dele, ou desfaz", updateUsage, runUpdate},
		{"info", "", "mostra a stack, os comandos executados e as rotas do projeto atual", nil, runInfo},
		{"stacks", "", "lista linguagens, frameworks e arquiteturas", nil, runStacks},
		{"skill", "", "instala o guia do crudding para agentes de IA em " + skillRoot, nil, runSkill},
	}
}

// Usage é a ajuda geral.
func Usage() string {
	var b strings.Builder
	b.WriteString("uso:\n")
	width := 0
	for _, v := range verbs() {
		width = max(width, len([]rune(v.label())))
	}
	for _, v := range verbs() {
		fmt.Fprintf(&b, "  %-*s  %s\n", width, v.label(), v.summary)
	}
	b.WriteString("\nAjuda de cada um: crudding <comando> --help. --json imprime o resultado em JSON.\n")
	b.WriteString("\nexemplo:\n")
	b.WriteString("  crudding new n:loja l:go f:gin a:layered -- db postgres -- auth -- crud product name:str price:decimal\n")
	return b.String()
}

func (v verb) label() string {
	label := strings.TrimSpace("crudding " + v.name)
	if v.name == "add" || v.name == "remove" || v.name == "commands" || v.name == "template" || v.name == "update" {
		label += " " + v.args
	}
	return label
}

// Run despacha os argumentos da linha de comando e devolve o código de saída.
func Run(args []string, stdout, stderr io.Writer) int {
	name := ""
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	if isHelp(name) {
		fmt.Fprint(stdout, Usage())
		return 0
	}
	all := verbs()
	index := slices.IndexFunc(all, func(v verb) bool { return v.name == name })
	if index < 0 {
		message := "comando desconhecido: " + name
		if strings.HasPrefix(name, "-") {
			message = "falta o comando, antes de " + name
		}
		if hint := removedCommands[name]; hint != "" {
			message += "; " + hint
		}
		fmt.Fprintf(stderr, "%s\n\n%s", message, Usage())
		if _, asJSON, _ := splitJSONFlag(append([]string{name}, args...)); asJSON {
			_ = writeJSON(stdout, struct {
				Command string `json:"command"`
				Error   string `json:"error"`
			}{name, message + "; veja: crudding --help"})
		}
		return 2
	}
	v := all[index]
	if len(args) == 1 && isHelp(args[0]) {
		if v.usage != nil {
			fmt.Fprint(stdout, v.usage())
		} else {
			fmt.Fprintf(stdout, "%s\n\nuso:\n  %s\n", v.summary, strings.TrimSpace("crudding "+v.name+" "+v.args))
		}
		return 0
	}
	if err := v.run(args, stdout); err != nil && !errors.Is(err, errCancelled) {
		fmt.Fprintf(stderr, "crudding: %v\n", err)
		// Com --json, quem lê o stdout também recebe o erro, num objeto.
		if _, asJSON, _ := splitJSONFlag(args); asJSON && !errors.As(err, new(reportedError)) {
			_ = writeJSON(stdout, struct {
				Command string `json:"command"`
				Error   string `json:"error"`
			}{name, err.Error()})
		}
		return 1
	}
	return 0
}

// reportedError é um erro que o comando já imprimiu no stdout, em JSON.
type reportedError struct{ error }

func (e reportedError) Unwrap() error { return e.error }

// removedCommands diz o que usar no lugar dos comandos de versões antigas.
var removedCommands = map[string]string{
	"endpoint": "num projeto feito de um template, o comando que copia o exemplo tem outro nome (veja crudding commands); senão, use crud (ex.: crudding add crud product name:str price:decimal)",
	"skill":    "use crudding skill",
}

func isHelp(token string) bool { return isHelpFlag(token) || token == "help" }

func isHelpFlag(token string) bool { return token == "-h" || token == "--help" }

// currentProject é o projeto do diretório atual e os comandos que ele enxerga.
type currentProject struct {
	root    string
	m       manifest.Manifest
	catalog *command.Catalog
}

func openProject() (currentProject, error) {
	dir, err := os.Getwd()
	if err != nil {
		return currentProject{}, err
	}
	root, m, err := manifest.Find(dir)
	if err != nil {
		return currentProject{}, err
	}
	if m, err = command.Load(root); err != nil {
		return currentProject{}, err
	}
	catalog, err := command.OpenCatalog(root)
	return currentProject{root, m, catalog}, err
}

func addUsage() string {
	return `Executa um ou mais comandos no projeto atual. Cada um acrescenta só o código dele.

uso:
  crudding add <comando> [args]
  crudding add <comando> [args] -- <comando> [args] ...
  crudding add <comando> --help     argumentos de um comando
  crudding add template <pasta> [nome]     salva um projeto como template (crudding template)

Com "--", os comandos rodam em ordem e é tudo ou nada: se um falhar, o projeto
fica como estava. A lista de comandos sai em crudding commands.

exemplos:
  crudding add db postgres
  crudding add crud category name:str -- crud product name:str price:decimal category:ref
  crudding add model invoice total:decimal     só o model, sem rota nem banco
`
}

func runAdd(args []string, stdout io.Writer) error {
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("informe o comando; veja os disponíveis com: crudding commands")
	}
	if args[0] == "template" { // salva um projeto; não é uma receita
		if slices.ContainsFunc(args, isHelpFlag) {
			fmt.Fprint(stdout, templateUsage())
			return nil
		}
		return saveTemplate(args[1:], stdout, asJSON)
	}
	current, err := openProject()
	if err != nil {
		// A ajuda de um comando embutido não depende de projeto.
		if len(args) == 2 && isHelp(args[1]) {
			return commandHelp(args[0], stdout)
		}
		return err
	}
	defer current.catalog.Close()
	if len(args) == 2 && isHelp(args[1]) {
		recipe, err := current.catalog.Load(current.m.Language, args[0])
		if err != nil {
			return withHint(args[0], err)
		}
		fmt.Fprint(stdout, recipe.Usage())
		return nil
	}
	steps, err := ParseSteps(args)
	if err != nil {
		return err
	}
	result, err := command.Add(current.root, current.catalog, steps)
	if err != nil {
		return withHint(steps[0].Command, err)
	}
	return newSummary("add", current.root, result).write(stdout, asJSON)
}

// commandHelp mostra a ajuda de um comando fora de um projeto, para cada
// linguagem que o tem.
func commandHelp(name string, stdout io.Writer) error {
	catalog, err := command.OpenCatalog("")
	if err != nil {
		return err
	}
	defer catalog.Close()
	printed := ""
	var lastErr error
	stacks := catalog.Stacks()
	if len(stacks) == 0 {
		recipe, err := catalog.Load("", name)
		if err != nil {
			return withHint(name, err)
		}
		fmt.Fprint(stdout, recipe.Usage())
		return nil
	}
	for _, stack := range stacks {
		recipe, err := catalog.Load(stack.Name, name)
		if err != nil {
			lastErr = err
			continue
		}
		if usage := recipe.Usage(); usage != printed {
			if printed != "" {
				fmt.Fprintf(stdout, "\nem %s:\n\n", stack.Label)
			}
			fmt.Fprint(stdout, usage)
			printed = usage
		}
	}
	if printed == "" {
		return withHint(name, lastErr)
	}
	return nil
}

func withHint(name string, err error) error {
	if hint := removedCommands[name]; hint != "" && errors.Is(err, command.ErrUnknown) {
		return fmt.Errorf("%w; %s", err, hint)
	}
	return err
}

func removeUsage() string {
	return `Desfaz um comando: apaga os arquivos que ele criou e as linhas que inseriu, e o
mesmo para os comandos que ele executou. Recusa se outro comando depende dele.
O que cada um criou está em .crudding/lock.json, então funciona mesmo que a receita
tenha mudado ou sido apagada. Linhas que você alterou ficam, com aviso.

uso:
  crudding remove <comando> [nome]

exemplos:
  crudding remove crud product
  crudding remove auth
`
}

func runRemove(args []string, stdout io.Writer) error {
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if len(args) == 0 || len(args) > 2 {
		return errors.New("uso: crudding remove <comando> [nome]; o que já foi executado aparece em crudding info")
	}
	name := ""
	if len(args) == 2 {
		name = trimNameKey(args[1])
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	root, _, err := manifest.Find(dir)
	if err != nil {
		return err
	}
	result, err := command.Remove(root, args[0], name)
	if err != nil {
		return err
	}
	return newSummary("remove", root, result).write(stdout, asJSON)
}

func initUsage() string {
	return `Grava um project.crud no diretório atual, para usar os comandos num projeto que
já existe. Com lang e arch, o layout (onde cada comando grava seus arquivos) vem
preenchido com o padrão da arquitetura; ajuste-o às pastas do projeto.

Os comandos ligam código novo através de templates com {{slot "..."}} (ex.: em
.crudding/commands/) ou criando novos arquivos conforme o layout.

Num projeto com project.crud da versão antiga, converte-o: o endpoint de exemplo
(template_endpoint), que "add endpoint" copiava, vira um comando do projeto.

uso:
  crudding init [name:<nome>] [lang:<linguagem>] [framework:<framework>] [arch:<arquitetura>]
`
}

func runInit(args []string, stdout io.Writer) error {
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	options, inspect, err := parseStackArgs(args)
	if err != nil {
		return err
	}
	if len(inspect) > 0 || len(options.steps) > 0 {
		return errors.New("uso: crudding init [name:<nome>] [lang:<l>] [framework:<f>] [arch:<a>]")
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if m, err := manifest.Read(root); errors.Is(err, manifest.ErrOld) {
		if options.config != (command.Config{}) {
			return errors.New("este projeto é da versão antiga e já tem a stack; converta com: crudding init")
		}
		result, err := command.Upgrade(root)
		if err != nil {
			return err
		}
		result.Next = append(result.Next, "crudding commands")
		return newSummary("init", root, result).write(stdout, asJSON)
	} else if err == nil && options.config == (command.Config{}) {
		// Sem argumentos não há o que mudar: nenhum arquivo precisa ser listado nele.
		if !asJSON {
			fmt.Fprintf(stdout, "O projeto %s já está pronto; nada mudou.\n", m.Name)
		}
		return newSummary("init", root, command.Result{Next: []string{"crudding commands"}}).write(stdout, asJSON)
	}
	if options.config.Name == "" {
		options.config.Name = filepath.Base(root)
	}
	if _, err := command.Init(root, options.config); err != nil {
		return err
	}
	return newSummary("init", root, command.Result{
		Created: []string{manifest.FileName},
		Edit:    []command.Edit{{Path: manifest.FileName, Reason: "layout: onde cada comando grava"}},
		Next:    []string{"crudding commands"},
	}).write(stdout, asJSON)
}

// trimNameKey aceita o nome também como name:<nome> e n:<nome>.
func trimNameKey(name string) string {
	for _, prefix := range []string{"name:", "n:"} {
		name = strings.TrimPrefix(name, prefix)
	}
	return strings.TrimSpace(name)
}
