package cli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/generator"
	"github.com/sinueh/crudding/internal/manifest"
)

// CommandsUsage gera o texto de ajuda do comando "crudding commands".
func CommandsUsage() string {
	var b strings.Builder
	b.WriteString("como funciona:\n")
	b.WriteString("  Lista os comandos próprios do projeto atual: cada " + generator.CommandsDir + "/<comando>" + generator.CommandExt + "\n")
	b.WriteString("  vira \"crudding add <comando>\" (e \"crudding remove <comando>\" desfaz uma execução).\n")
	b.WriteString("  Os comandos embutidos (endpoint, db, auth, template, skill) têm prioridade.\n\n")
	b.WriteString("uso:\n")
	b.WriteString("  crudding commands\n")
	return b.String()
}

// ProjectCommandUsage gera a ajuda de "crudding add <comando>" a partir da receita.
func ProjectCommandUsage(command generator.ProjectCommand) string {
	var b strings.Builder
	b.WriteString("como funciona:\n")
	if command.Summary != "" {
		fmt.Fprintf(&b, "  %s\n", command.Summary)
	}
	fmt.Fprintf(&b, "  Comando do projeto, definido em %s/%s%s.\n", generator.CommandsDir, command.Name, generator.CommandExt)
	if command.Once {
		b.WriteString("  Só pode ser executado uma vez (até ser desfeito com remove).\n")
	}
	b.WriteString("\nuso:\n")
	fmt.Fprintf(&b, "  crudding add %s%s [--json]\n", command.Name, argsSynopsis(command))
	removeArgs := ""
	if arg, ok := command.NameArg(); ok {
		removeArgs = " <" + arg.Name + ">"
	}
	fmt.Fprintf(&b, "  crudding remove %s%s [--json]\n", command.Name, removeArgs)
	if len(command.Args) > 0 {
		b.WriteString("\nargumentos (posicionais na ordem abaixo, ou <argumento>:<valor>):\n")
		width := 0
		for _, arg := range command.Args {
			width = max(width, len(arg.Name))
		}
		for _, arg := range command.Args {
			var details []string
			if arg.Required && arg.Default == "" {
				details = append(details, "obrigatório")
			}
			if arg.Type == generator.ArgName {
				details = append(details, "snake_case")
			}
			if arg.Default != "" {
				details = append(details, "padrão: "+arg.Default)
			}
			if len(arg.Choices) > 0 {
				details = append(details, "opções: "+strings.Join(arg.Choices, ", "))
			}
			line := arg.Help
			if len(details) > 0 {
				line = strings.TrimSpace(line + " (" + strings.Join(details, "; ") + ")")
			}
			fmt.Fprintf(&b, "  %-*s  %s\n", width, arg.Name, line)
		}
	}
	b.WriteString("\nflags:\n")
	b.WriteString(jsonFlagUsage)
	return b.String()
}

func argsSynopsis(command generator.ProjectCommand) string {
	var b strings.Builder
	for _, arg := range command.Args {
		if arg.Required && arg.Default == "" {
			fmt.Fprintf(&b, " <%s>", arg.Name)
		} else {
			fmt.Fprintf(&b, " [%s:<valor>]", arg.Name)
		}
	}
	return b.String()
}

// runProjectCommandArgs trata "add <comando>" e "remove <comando>" que não são
// embutidos: procura a receita no projeto atual. handled é false quando não há
// projeto ou comando com esse nome, para o Run cair em "comando desconhecido".
func runProjectCommandArgs(args []string, stdout, stderr io.Writer) (handled bool, code int) {
	if len(args) < 2 || (args[0] != "add" && args[0] != "remove") {
		return false, 0
	}
	workingDirectory, err := os.Getwd()
	if err != nil {
		return false, 0
	}
	root, m, err := manifest.Find(workingDirectory)
	if err != nil {
		return false, 0
	}
	name := args[1]
	recorded := slices.ContainsFunc(m.Commands, func(run manifest.CommandRun) bool { return run.Command == name })
	if !generator.HasProjectCommand(root, name) && !(args[0] == "remove" && recorded) {
		return false, 0
	}
	run := runProjectAdd
	if args[0] == "remove" {
		run = runProjectRemove
	}
	return true, execute(Command{Run: func(rest []string, stdout, _ io.Writer) error {
		return run(root, m, name, rest, stdout)
	}}, args[2:], stdout, stderr)
}

func runProjectAdd(root string, m manifest.Manifest, name string, args []string, stdout io.Writer) error {
	command, err := generator.LoadProjectCommand(root, name)
	if err != nil {
		return err
	}
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(args, func(token string) bool { return slices.Contains(helpFlags, token) }) {
		fmt.Fprint(stdout, ProjectCommandUsage(command))
		return nil
	}
	values, err := command.Bind(args)
	if err != nil {
		return fmt.Errorf("%w\n\n%s", err, ProjectCommandUsage(command))
	}
	if !asJSON {
		fmt.Fprintf(stdout, "Projeto %s: %s\n", root, m.Stack())
	}
	result, err := generator.RunProjectCommand(root, m, command, values)
	if err != nil {
		return err
	}
	if !asJSON {
		label := command.Name
		if arg, ok := command.NameArg(); ok {
			label += " " + values[arg.Name]
		}
		fmt.Fprintf(stdout, "\n%s executado.\n", label)
	}
	report := summary{
		Command:  "add " + command.Name,
		Project:  root,
		Created:  result.Created,
		Modified: appendManifest(result.Modified),
		Next:     result.Next,
	}
	return report.write(stdout, asJSON)
}

func runProjectRemove(root string, m manifest.Manifest, name string, args []string, stdout io.Writer) error {
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(args, func(token string) bool { return slices.Contains(helpFlags, token) }) {
		if command, loadErr := generator.LoadProjectCommand(root, name); loadErr == nil {
			fmt.Fprint(stdout, ProjectCommandUsage(command))
			return nil
		}
		fmt.Fprintf(stdout, "uso:\n  crudding remove %s [<nome>] [--json]\n", name)
		return nil
	}
	runName := ""
	switch len(args) {
	case 0:
	case 1:
		runName = args[0]
		if _, value, ok := strings.Cut(runName, ":"); ok {
			runName = value
		}
	default:
		return fmt.Errorf("argumentos inesperados: %s", strings.Join(args[1:], " "))
	}
	if !asJSON {
		fmt.Fprintf(stdout, "Projeto %s: %s\n", root, m.Stack())
	}
	result, notes, err := generator.RemoveProjectCommand(root, m, name, runName)
	if err != nil {
		return err
	}
	if !asJSON {
		fmt.Fprintf(stdout, "\n%s desfeito.\n", strings.TrimSpace(name+" "+runName))
	}
	report := summary{
		Command:  "remove " + name,
		Project:  root,
		Removed:  result.Removed,
		Modified: appendManifest(result.Modified),
		Warnings: notes,
	}
	if err := report.write(stdout, asJSON); err != nil {
		return err
	}
	if !asJSON {
		for _, note := range notes {
			fmt.Fprintf(stdout, "  aviso      %s\n", note)
		}
	}
	return nil
}

func runCommands(args []string, stdout, _ io.Writer) error {
	if slices.ContainsFunc(args, func(token string) bool { return slices.Contains(helpFlags, token) }) {
		fmt.Fprint(stdout, CommandsUsage())
		return nil
	}
	if len(args) > 0 {
		return fmt.Errorf("argumentos inesperados: %s", strings.Join(args, " "))
	}
	workingDirectory, err := os.Getwd()
	if err != nil {
		return err
	}
	root, m, err := manifest.Find(workingDirectory)
	if err != nil {
		return err
	}
	names, err := generator.ProjectCommandNames(root)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		fmt.Fprintf(stdout, "O projeto não tem comandos próprios.\n\nPara criar um, grave uma receita em %s/<comando>%s.\n", generator.CommandsDir, generator.CommandExt)
		return nil
	}
	fmt.Fprintf(stdout, "Comandos do projeto em %s (%d):\n\n", generator.CommandsDir, len(names))
	for _, name := range names {
		if builtinAdd(name) {
			fmt.Fprintf(stdout, "  - %-16s ignorado: \"add %s\" é um comando embutido\n", name, name)
			continue
		}
		command, err := generator.LoadProjectCommand(root, name)
		if err != nil {
			fmt.Fprintf(stdout, "  - %-16s inválido: %v\n", name, err)
			continue
		}
		fmt.Fprintf(stdout, "  - crudding add %s%s\n", name, argsSynopsis(command))
		if command.Summary != "" {
			fmt.Fprintf(stdout, "      %s\n", command.Summary)
		}
		var runs []string
		for _, run := range m.Commands {
			if run.Command == name {
				runs = append(runs, cmpOr(run.Name, "(sem nome)"))
			}
		}
		if len(runs) > 0 {
			fmt.Fprintf(stdout, "      executado: %s\n", strings.Join(runs, ", "))
		}
	}
	fmt.Fprint(stdout, "\nAjuda de um comando: crudding add <comando> --help\n")
	return nil
}

// builtinAdds são os comandos embutidos "add <nome>", que têm prioridade
// sobre as receitas do projeto. Preenchido em init porque commands referencia
// runCommands (ler commands daqui seria um ciclo de inicialização).
var builtinAdds []string

func init() {
	for _, cmd := range commands {
		if name, ok := strings.CutPrefix(cmd.Args, "add "); ok {
			builtinAdds = append(builtinAdds, name)
		}
	}
}

func builtinAdd(name string) bool {
	return slices.Contains(builtinAdds, name)
}

func cmpOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
