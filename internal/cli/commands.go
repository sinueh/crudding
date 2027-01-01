package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/remote"
)

func commandsUsage() string {
	return `Lista os comandos que "crudding add" executa no projeto atual (fora de um
projeto, os de todas as linguagens). Vêm de três lugares; os primeiros ganham:

  ` + manifest.CommandsDir + `/            do projeto, versionados com ele
  ~/.crudding/commands/<pacote>/  seus, para todos os projetos
  ~/.crudding/commands/crudding-<lang>/
                                  pacote oficial da linguagem, baixado sob demanda

uso:
  crudding commands                                  lista
  crudding commands copy <comando>                   copia um comando para o projeto, para editar
  crudding commands create <comando> <exemplo> <arquivo ou pasta>... [--register <arquivo>]...
                                                     cria um comando que faz cópias de um exemplo
  crudding commands pull <url> [nome] [--ref <branch|tag>] [--path <subpasta>]
                                                     baixa um pacote de um repositório git
  crudding commands update [pacote]                  atualiza um pacote (sem nome, atualiza os oficiais)

create transforma em comando algo que já existe no projeto. <exemplo> é o nome dele
em snake_case; a cópia troca esse nome em todas as formas (pedido_exemplo,
PedidoExemplo, pedidoExemplo, pedido-exemplo). --register são os arquivos
compartilhados (rotas, imports) cujas linhas sobre o exemplo também se repetem:

  crudding commands create tarefa tarefa_exemplo src/tarefas/tarefa_exemplo.py --register src/rotas.py
  crudding add tarefa enviar_email

Como escrever um comando: references/commands.md da skill (crudding skill).
`
}

func runCommands(args []string, stdout io.Writer) error {
	if slices.ContainsFunc(args, isHelpFlag) {
		fmt.Fprint(stdout, commandsUsage())
		return nil
	}
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return listCommands(stdout, asJSON)
	}
	switch args[0] {
	case "copy":
		return copyCommand(args[1:], stdout, asJSON)
	case "create":
		return createCommand(args[1:], stdout, asJSON)
	case "pull":
		return pullCommands(args[1:], stdout, asJSON)
	case "update":
		return updateCommands(args[1:], stdout, asJSON)
	}
	return fmt.Errorf("argumento desconhecido %q (use copy, create, pull ou update; a ajuda de um comando sai em crudding add <comando> --help)", args[0])
}

// listedCommand é um comando na saída de "crudding commands --json".
type listedCommand struct {
	Name     string   `json:"name"`
	Language string   `json:"language,omitempty"` // só fora de um projeto
	Args     string   `json:"args"`
	Summary  string   `json:"summary"`
	Source   string   `json:"source"`
	Executed []string `json:"executed"`
	Error    string   `json:"error,omitempty"`
}

func listCommands(stdout io.Writer, asJSON bool) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	root, m, findErr := manifest.Find(dir)
	if findErr == nil {
		m, err = command.Load(root)
		if err != nil {
			return err
		}
	} else {
		root = ""
	}
	catalog, err := command.OpenCatalog(root)
	if err != nil {
		return err
	}
	defer catalog.Close()

	languages := []string{m.Language}
	if findErr != nil {
		languages = catalog.Languages()
		if len(languages) == 0 {
			if catalog.DefaultErr() != nil {
				return catalog.DefaultErr()
			}
			languages = []string{""}
		}
	}

	listed := []listedCommand{}
	for _, language := range languages {
		entries, err := catalog.List(language)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			item := listedCommand{Name: entry.Name, Args: entry.Synopsis(), Summary: entry.Summary, Source: entry.Source, Executed: []string{}}
			if entry.Err != nil {
				item.Error = entry.Err.Error()
			}
			if root == "" {
				item.Language = language
			} else {
				item.Executed = append(item.Executed, executedKeys(m, entry.Name)...)
			}
			listed = append(listed, item)
		}
	}
	if asJSON {
		return writeJSON(stdout, listed)
	}
	if len(listed) == 0 {
		if root != "" {
			fmt.Fprintln(stdout, "nenhum comando disponível neste projeto (crie receitas em .crudding/commands/ ou baixe um pacote com: crudding commands pull <url>)")
		} else {
			fmt.Fprintln(stdout, "nenhum comando disponível")
		}
		return nil
	}

	width := 0
	for _, item := range listed {
		width = max(width, len([]rune(strings.TrimSpace(item.Name+" "+item.Args))))
	}
	width = min(width, 58)
	language := ""
	for _, item := range listed {
		if item.Language != language {
			if language != "" {
				fmt.Fprintln(stdout)
			}
			language = item.Language
			fmt.Fprintf(stdout, "%s:\n", language)
		}
		details := item.Summary
		if !command.IsOfficialPack(item.Source) {
			details += " [" + item.Source + "]"
		}
		if item.Error != "" {
			details = "ERRO: " + item.Error
		}
		if len(item.Executed) > 0 {
			details += " ✓ " + strings.Join(item.Executed, ", ")
		}
		fmt.Fprintf(stdout, "  %-*s  %s\n", width, strings.TrimSpace(item.Name+" "+item.Args), strings.TrimSpace(details))
	}
	fmt.Fprintln(stdout, "\ndetalhes: crudding add <comando> --help")
	return nil
}

// executedKeys são os nomes com que command já rodou ("sim" se não tem nome).
func executedKeys(m manifest.Manifest, name string) []string {
	names := slices.Clone(m.Names(name))
	for index := range names {
		if names[index] == "" {
			names[index] = "executado"
		}
	}
	return names
}

func copyCommand(args []string, stdout io.Writer, asJSON bool) error {
	if len(args) != 1 {
		return errors.New("uso: crudding commands copy <comando>")
	}
	current, err := openProject()
	if err != nil {
		return err
	}
	defer current.catalog.Close()
	created, err := current.catalog.Copy(current.root, current.m.Language, args[0])
	if err != nil {
		return err
	}
	return newSummary("commands copy", current.root, command.Result{
		Created: created,
		Edit:    []command.Edit{{Path: created[0], Reason: "a partir de agora o projeto usa esta versão"}},
	}).write(stdout, asJSON)
}

func createCommand(args []string, stdout io.Writer, asJSON bool) error {
	var positional, register []string
	for index := 0; index < len(args); index++ {
		value, hasValue := strings.CutPrefix(args[index], "--register=")
		if args[index] == "--register" {
			if index++; index == len(args) {
				return errors.New("falta o valor de --register")
			}
			value, hasValue = args[index], true
		}
		if hasValue {
			register = append(register, strings.Split(value, ",")...)
		} else {
			positional = append(positional, args[index])
		}
	}
	if len(positional) < 3 {
		return errors.New("uso: crudding commands create <comando> <exemplo> <arquivo ou pasta>... [--register <arquivo>]...")
	}
	current, err := openProject()
	if err != nil {
		return err
	}
	defer current.catalog.Close()
	files, err := projectFiles(current.root, positional[2:], true)
	if err != nil {
		return err
	}
	if register, err = projectFiles(current.root, register, false); err != nil {
		return err
	}
	name := positional[0]
	result, err := command.CreateFromExample(current.root, command.Example{Command: name, Name: positional[1], Files: files, Register: register})
	if err != nil {
		return err
	}
	recipe := path.Join(manifest.CommandsDir, name+command.Ext)
	result.Edit = append(result.Edit, command.Edit{Path: recipe, Reason: "confira o que o comando cria; os templates ficam na pasta ao lado"})
	result.Next = append(result.Next, "crudding add "+name+" <nome>")
	return newSummary("commands create", current.root, result).write(stdout, asJSON)
}

// projectFiles troca caminhos relativos ao diretório atual por caminhos relativos
// a root. Com expand, uma pasta vira os arquivos que estão nela.
func projectFiles(root string, names []string, expand bool) ([]string, error) {
	var files []string
	for _, name := range names {
		absolute, err := filepath.Abs(name)
		if err != nil {
			return nil, err
		}
		add := func(name string) error {
			rel, err := filepath.Rel(root, name)
			if err != nil || !filepath.IsLocal(rel) {
				return fmt.Errorf("%s fica fora do projeto", name)
			}
			if rel = filepath.ToSlash(rel); !slices.Contains(files, rel) {
				files = append(files, rel)
			}
			return nil
		}
		info, err := os.Stat(absolute)
		if err != nil {
			return nil, fmt.Errorf("%s não existe", name)
		}
		if !info.IsDir() {
			err = add(absolute)
		} else if !expand {
			err = fmt.Errorf("%s é uma pasta; informe o arquivo", name)
		} else {
			err = filepath.WalkDir(absolute, func(name string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() {
					if entry.Name() == "__pycache__" || entry.Name() == "node_modules" {
						return filepath.SkipDir
					}
					return nil
				}
				return add(name)
			})
		}
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// parseOrigin lê "<url> [nome] [--ref x] [--path y]" de prefix+" pull".
func parseOrigin(prefix string, args []string) (origin remote.Remote, name string, err error) {
	positional, err := splitFlags(args, map[string]*string{"--ref": &origin.Ref, "--path": &origin.Path})
	if err != nil {
		return origin, "", err
	}
	if len(positional) == 0 || len(positional) > 2 {
		return origin, "", fmt.Errorf("uso: %s pull <url> [nome] [--ref <branch|tag>] [--path <subpasta>]", prefix)
	}
	origin.URL = positional[0]
	if len(positional) == 2 {
		name = trimNameKey(positional[1])
	}
	return origin, name, nil
}

// splitFlags lê --flag <valor> e --flag=<valor> e devolve o que sobrou.
func splitFlags(args []string, flags map[string]*string) ([]string, error) {
	var positional []string
	for index := 0; index < len(args); index++ {
		flag, value, hasValue := strings.Cut(args[index], "=")
		target := flags[flag]
		if target == nil {
			positional = append(positional, args[index])
			continue
		}
		if !hasValue {
			if index++; index == len(args) {
				return nil, fmt.Errorf("falta o valor de %s", flag)
			}
			value = args[index]
		}
		*target = value
	}
	return positional, nil
}

func pullCommands(args []string, stdout io.Writer, asJSON bool) error {
	origin, name, err := parseOrigin("crudding commands", args)
	if err != nil {
		return err
	}
	pack, err := command.Pull(origin, name)
	if err != nil {
		return err
	}
	return writePack(pack, "baixado", stdout, asJSON)
}

func updateCommands(args []string, stdout io.Writer, asJSON bool) error {
	if len(args) > 1 {
		return errors.New("uso: crudding commands update [pacote]")
	}
	if len(args) == 0 {
		language := ""
		if dir, err := os.Getwd(); err == nil {
			if _, m, err := manifest.Find(dir); err == nil {
				language = m.Language
			}
		}
		packs, changed, err := command.UpdateOfficial(language)
		if err != nil {
			return err
		}
		if asJSON {
			items := make([]map[string]any, 0, len(packs))
			for i, pack := range packs {
				status := "atualizado"
				if !changed[i] {
					status = "já estava na versão mais nova"
				}
				items = append(items, map[string]any{
					"name": pack.Name, "dir": pack.Dir, "commands": append([]string{}, pack.Commands...), "url": pack.Remote.URL, "commit": pack.Remote.Commit, "status": status,
				})
			}
			return writeJSON(stdout, items)
		}
		for i, pack := range packs {
			status := "atualizado"
			if !changed[i] {
				status = "já estava na versão mais nova"
			}
			if err := writePack(pack, status, stdout, false); err != nil {
				return err
			}
		}
		return nil
	}
	pack, updated, err := command.Update(args[0])
	if err != nil {
		return err
	}
	if !updated {
		return writePack(pack, "já estava na versão mais nova", stdout, asJSON)
	}
	return writePack(pack, "atualizado", stdout, asJSON)
}

func writePack(pack command.Pack, status string, stdout io.Writer, asJSON bool) error {
	if asJSON {
		return writeJSON(stdout, map[string]any{
			"name": pack.Name, "dir": pack.Dir, "commands": append([]string{}, pack.Commands...), "url": pack.Remote.URL, "commit": pack.Remote.Commit, "status": status,
		})
	}
	fmt.Fprintf(stdout, "Pacote %s %s (commit %.8s) em %s\n", pack.Name, status, pack.Remote.Commit, pack.Dir)
	if len(pack.Commands) > 0 {
		fmt.Fprintf(stdout, "comandos: %s\n", strings.Join(pack.Commands, ", "))
	}
	return nil
}
