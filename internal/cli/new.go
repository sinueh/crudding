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
	"github.com/sinueh/crudding/internal/project"
	"github.com/sinueh/crudding/internal/tui"
)

// none é a opção de não usar banco ou ORM.
const none = "nenhum"

var databases = []string{"postgres", "mysql", "mongo"}

// newOptions são os argumentos de "crudding new" e "crudding init".
type newOptions struct {
	config        command.Config
	database, orm string
	steps         []command.Step
}

// allSteps põe o banco pedido com db:/orm: antes dos outros comandos.
func (o newOptions) allSteps() ([]command.Step, error) {
	if o.database == "" {
		if o.orm != "" {
			return nil, errors.New("orm precisa de um banco: informe também db:<banco>")
		}
		return o.steps, nil
	}
	step := command.Step{Command: "db", Args: []string{o.database}}
	if o.orm != "" {
		step.Args = append(step.Args, "orm:"+o.orm)
	}
	return append([]command.Step{step}, o.steps...), nil
}

// stackKeys são os argumentos chave:valor, com o nome longo primeiro.
var stackKeys = [][]string{
	{"name", "n"}, {"lang", "l"}, {"runtime", "r"}, {"framework", "f"}, {"arch", "a"}, {"db", "d", "database"}, {"orm", "o"},
}

// parseStackArgs lê os pares chave:valor até o primeiro "--" e os comandos
// depois dele. inspect são as chaves sem valor, que pedem a lista de opções.
func parseStackArgs(args []string) (options newOptions, inspect []string, err error) {
	if index := slices.Index(args, "--"); index >= 0 {
		if options.steps, err = ParseSteps(args[index+1:]); err != nil {
			return newOptions{}, nil, err
		}
		if len(options.steps) == 0 {
			return newOptions{}, nil, errors.New(`falta o comando depois de "--"`)
		}
		args = args[:index]
	}
	for _, token := range args {
		key, value, _ := strings.Cut(strings.TrimLeft(token, "-"), ":")
		if strings.HasPrefix(token, "-") && value == "" {
			key, value, _ = strings.Cut(key, "=") // --lang=go
		}
		value = strings.TrimSpace(value)
		index := slices.IndexFunc(stackKeys, func(names []string) bool { return slices.Contains(names, key) })
		if index < 0 {
			return newOptions{}, nil, fmt.Errorf("argumento desconhecido: %s", token)
		}
		long := stackKeys[index][0]
		if value == "" {
			if long == "name" {
				return newOptions{}, nil, errors.New("nenhum nome de projeto informado")
			}
			inspect = append(inspect, long)
			continue
		}
		if (long == "db" || long == "orm") && (value == "none" || value == none) {
			continue
		}
		target := map[string]*string{
			"name": &options.config.Name, "lang": &options.config.Language, "runtime": &options.config.Runtime,
			"framework": &options.config.Framework, "arch": &options.config.Architecture, "db": &options.database, "orm": &options.orm,
		}[long]
		*target = value
	}
	return options, inspect, nil
}

// optionsFor lista os valores de uma chave, só da linguagem dada se houver uma.
func optionsFor(key, language string) []string {
	var values []string
	add := func(list ...string) {
		for _, value := range list {
			if !slices.Contains(values, value) {
				values = append(values, value)
			}
		}
	}
	for _, stack := range command.Stacks() {
		if language != "" && stack.Name != language {
			continue
		}
		switch key {
		case "lang":
			add(stack.Name)
		case "runtime":
			add(stack.Runtimes...)
		case "framework":
			add(stack.Frameworks...)
		case "arch":
			add(stack.Architectures()...)
		case "db":
			add(databases...)
		case "orm":
			add(stack.ORMs...)
		}
	}
	return values
}

// NewUsage é a ajuda de "crudding new".
func NewUsage() string {
	var b strings.Builder
	b.WriteString(`Cria um projeto numa pasta nova: o esqueleto da stack (comando base) e, depois de
"--", os comandos que você quiser, tudo ou nada. Para o menu, rode só "crudding".

uso:
  crudding new name:<nome> lang:<linguagem> framework:<framework> arch:<arquitetura> [runtime:<runtime>] [db:<banco>] [orm:<orm>] [-- <comando> [args]]...

As chaves aceitam a inicial (n: l: f: a: r: d: o:). Uma chave sem valor lista as
opções: crudding new f, ou crudding new l:python f.

exemplos:
  crudding new n:loja l:go f:gin a:hexagonal
  crudding new n:loja l:python f:fastapi a:layered d:postgres -- auth -- crud product name:str price:decimal

opções:
`)
	for _, key := range []string{"lang", "runtime", "framework", "arch", "db", "orm"} {
		fmt.Fprintf(&b, "  %-10s %s\n", key, strings.Join(optionsFor(key, ""), ", "))
	}
	return b.String()
}

func runNew(args []string, stdout io.Writer) error {
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New(`nenhum argumento informado; execute "crudding new --help" para ver o uso`)
	}
	options, inspect, err := parseStackArgs(args)
	if err != nil {
		return err
	}
	if len(inspect) > 0 {
		for _, key := range inspect {
			fmt.Fprintf(stdout, "%s:\n  %s\n", key, strings.Join(optionsFor(key, options.config.Language), "\n  "))
		}
		return nil
	}
	var missing []string
	config := options.config
	stack, known := command.LookupStack(config.Language)
	for key, value := range map[string]string{"name": config.Name, "lang": config.Language, "framework": config.Framework, "arch": config.Architecture, "runtime": config.Runtime} {
		if value == "" && (key != "runtime" || known && len(stack.Runtimes) > 0) {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("argumentos obrigatórios ausentes: %s (veja: crudding new --help)", strings.Join(missing, ", "))
	}
	return createProject(options, stdout, asJSON)
}

func createProject(options newOptions, stdout io.Writer, asJSON bool) error {
	steps, err := options.allSteps()
	if err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	catalog, err := command.OpenCatalog("")
	if err != nil {
		return err
	}
	defer catalog.Close()
	root := filepath.Join(dir, options.config.Name)
	result, err := command.New(root, options.config, catalog, steps)
	if err != nil {
		return err
	}
	result.Next = append([]string{"cd " + quoteName(options.config.Name)}, result.Next...)
	return writeProject("new", root, result, stdout, asJSON)
}

// writeProject resume um projeto criado e termina com o que o põe para rodar.
func writeProject(name, root string, result command.Result, stdout io.Writer, asJSON bool) error {
	m, err := manifest.Read(filepath.Join(root, manifest.FileName))
	if err != nil {
		return err
	}
	if run := m.Vars()["Run"]; run != "" {
		result.Next = append(result.Next, run)
	}
	if !asJSON {
		fmt.Fprintf(stdout, "Projeto criado em %s\n", root)
	}
	return newSummary(name, root, result).write(stdout, asJSON)
}

// quoteName põe aspas num nome com espaços, para o comando sugerido funcionar.
func quoteName(name string) string {
	if strings.Contains(name, " ") {
		return fmt.Sprintf("%q", name)
	}
	return name
}

func choose(title string, options []string) (string, error) {
	if len(options) == 0 {
		return "", nil
	}
	choice, confirmed, err := tui.ChooseOption(title, options)
	if err == nil && !confirmed {
		err = errCancelled
	}
	return choice, err
}

func runInteractive(_ []string, stdout io.Writer) error {
	var options newOptions
	config := &options.config
	var err error
	if config.Language, err = choose("escolha a linguagem", optionsFor("lang", "")); err != nil {
		return err
	}
	for _, question := range []struct {
		title, key string
		target     *string
	}{
		{"escolha o runtime", "runtime", &config.Runtime},
		{"escolha o framework", "framework", &config.Framework},
		{"escolha a arquitetura", "arch", &config.Architecture},
	} {
		if *question.target, err = choose(question.title, optionsFor(question.key, config.Language)); err != nil {
			return err
		}
	}
	if options.database, err = choose("escolha o banco de dados", append([]string{none}, databases...)); err != nil {
		return err
	}
	if orms := optionsFor("orm", config.Language); len(orms) > 0 && options.database != none && options.database != "mongo" {
		if options.orm, err = choose("escolha o ORM", append([]string{none}, orms...)); err != nil {
			return err
		}
	}
	for _, choice := range []*string{&options.database, &options.orm} {
		if *choice == none {
			*choice = ""
		}
	}
	if config.Name, err = project.ReadName(os.Stdin, stdout); err != nil {
		return err
	}
	return createProject(options, stdout, false)
}
