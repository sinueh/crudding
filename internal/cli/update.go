package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/template"
)

func updateUsage() string {
	return `Leva o projeto atual para outra versão do template de que ele veio, mais nova ou
mais antiga. Só o que mudou no template entre as duas versões é aplicado; o que
você mudou ou acrescentou no projeto continua.

uso:
  crudding update [latest]          vai para a versão mais nova
  crudding update <versão>          vai para uma tag, branch ou commit (v3 também como 3)
  crudding update list              lista as versões; mostra a atual e a mais nova
  crudding update rollback          desfaz o último update (repita para desfazer os anteriores)

opções:
  --dry-run               mostra o que mudaria, sem gravar nada (update e rollback)
  --from <versão>         a versão em que o projeto está, se o project.crud não disser
  --template <template>   o template, baixado com crudding template pull, idem

As versões são as tags do repositório git do template (v2, v3.1). latest é a maior,
sem contar pré-lançamentos (v4.0.0-rc.1); sem tags, é o topo da branch padrão. Um
projeto que segue uma branch vai para o topo dela.

Se você e o template mudaram o mesmo trecho, os dois ficam no arquivo entre
<<<<<<< e >>>>>>>, para você escolher. Arquivos criados por comandos (crudding add)
não são gerados de novo.

exemplos:
  crudding update --dry-run
  crudding update v3
  crudding update rollback
  crudding update v3 --template api --from v2     projeto criado antes de existir o update
`
}

func runUpdate(args []string, stdout io.Writer) error {
	if slices.ContainsFunc(args, isHelpFlag) {
		fmt.Fprint(stdout, updateUsage())
		return nil
	}
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	var options template.UpdateOptions
	args, err = splitFlags(args, map[string]*string{"--from": &options.From, "--template": &options.Template})
	if err != nil {
		return err
	}
	args = slices.DeleteFunc(args, func(arg string) bool {
		options.DryRun = options.DryRun || arg == "--dry-run"
		return arg == "--dry-run"
	})
	if len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("argumentos inesperados: %s; veja: crudding update --help", strings.Join(args, " "))
	}
	if len(args) == 1 {
		options.Version = args[0]
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	root, _, err := manifest.Find(dir)
	if err != nil {
		return err
	}

	switch options.Version {
	case "list":
		if options.DryRun || options.From != "" {
			return errors.New("uso: crudding update list [--template <template>]")
		}
		return listVersions(root, options.Template, stdout, asJSON)
	case "rollback":
		if options.From != "" || options.Template != "" {
			return errors.New("uso: crudding update rollback [--dry-run]")
		}
		update, err := template.RollbackProject(root, options.DryRun)
		if err != nil {
			return err
		}
		return writeUpdate("update rollback", root, update, options.DryRun, stdout, asJSON)
	}
	update, err := template.UpdateProject(root, options)
	if err != nil {
		return err
	}
	return writeUpdate("update", root, update, options.DryRun, stdout, asJSON)
}

// updateSummary é a saída de "crudding update --json".
type updateSummary struct {
	summary
	Template  string   `json:"template"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	UpToDate  bool     `json:"up_to_date"`
	DryRun    bool     `json:"dry_run"`
	Conflicts []string `json:"conflicts"`
}

func writeUpdate(name, root string, update template.ProjectUpdate, dryRun bool, stdout io.Writer, asJSON bool) error {
	for _, rel := range update.Conflicts {
		update.Edit = append(update.Edit, command.Edit{Path: rel, Reason: "conflito: escolha entre <<<<<<< e >>>>>>>"})
	}
	s := newSummary(name, root, update.Result)
	if asJSON {
		return writeJSON(stdout, updateSummary{s, update.Template, update.From, update.To, update.UpToDate, dryRun, append([]string{}, update.Conflicts...)})
	}
	if update.UpToDate {
		fmt.Fprintf(stdout, "%s: já está na versão mais nova ou na pedida, %s; nada mudou\n", update.Template, update.To)
		return nil
	}
	if dryRun {
		fmt.Fprintln(stdout, "Simulação: nada foi gravado.")
	}
	fmt.Fprintf(stdout, "%s: %s -> %s\n", update.Template, update.From, update.To)
	fmt.Fprint(stdout, s.text())
	if !dryRun && name == "update" {
		fmt.Fprintln(stdout, "\nConfira as mudanças e rode os testes. Para desfazer: crudding update rollback")
	}
	return nil
}

func listVersions(root, name string, stdout io.Writer, asJSON bool) error {
	current, versions, err := template.Versions(root, name)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, map[string]any{"template": current.Name, "url": current.URL, "current": current.Commit, "versions": versions})
	}
	fmt.Fprintf(stdout, "%s (%s)\n", current.Name, current.URL)
	width := 0
	for _, version := range versions {
		width = max(width, len([]rune(version.Name)))
	}
	for _, version := range versions {
		var notes []string
		if version.Current {
			notes = append(notes, "atual")
		}
		if version.Latest {
			notes = append(notes, "mais nova")
		}
		line := fmt.Sprintf("  %-*s  %.8s  %s", width, version.Name, version.Commit, strings.Join(notes, ", "))
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
	}
	fmt.Fprintln(stdout, "\npara mudar de versão: crudding update <versão>")
	return nil
}
