package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/template"
)

func updateUsage() string {
	return `Leva o projeto atual para outra versão do template de que ele veio (ou de um
pacote de comandos instalado com crudding commands pull), mais nova ou mais
antiga. Só o que mudou entre as duas versões é aplicado; o que você mudou ou
acrescentou no projeto continua.

uso:
  crudding update [latest]              vai para a versão mais nova do template
  crudding update <versão>              vai para uma tag, branch ou commit (v3 também como 3)
  crudding update --pack <pacote> [<versão>]
                                        atualiza um pacote de comandos usado pelo projeto (ex.: IaC)
  crudding update --all                 atualiza o template e todos os pacotes registrados no projeto
  crudding update list [--pack <pacote>]
                                        lista as versões; mostra a atual e a mais nova
  crudding update rollback              desfaz o último update (repita para desfazer os anteriores)

opções:
  --dry-run               mostra o que mudaria, sem gravar nada (update e rollback)
  --force                 nas linhas que os dois lados mudaram, fica a do template ou pacote
                          (no rollback, a de antes do update); as que você acrescentou ficam
  --from <versão>         a versão em que o projeto está, se o project.crud não disser
  --template <template>   o template, baixado com crudding template pull, idem
  --pack <pacote>         atualiza ou lista um pacote de comandos (crudding commands pull)
  --all                   atualiza o template e todos os pacotes registrados no project.crud

As versões são as tags do repositório git do template ou pacote (v2, v3.1). latest
é a maior, sem contar pré-lançamentos (v4.0.0-rc.1); sem tags, é o topo da branch
padrão. Um projeto que segue uma branch vai para o topo dela.

O que não veio do template continua como está:
  - linhas que você acrescentou ficam, mesmo ao lado de uma que o template mudou
    (ex.: seus pacotes logo abaixo de um que subiu de versão), entre linhas que ele
    trocou ou no mesmo ponto em que ele acrescentou outras (ex.: rotas no mesmo marker);
  - arquivos .json (package.json) são juntados chave por chave;
  - um arquivo que o template renomeou leva junto o que você mudou nele;
  - arquivos que você criou não são tocados;
  - migrações novas do template ganham números depois das suas;
  - lockfiles (go.sum, package-lock.json...) mudados dos dois lados ficam como no
    projeto: gere-os de novo depois (go mod tidy, npm install).

O código dos comandos que você executou (crudding add) acompanha a versão nova:
eles são executados de novo nas duas versões, e só a diferença é aplicada, com o
que você mudou neles. As migrações deles não mudam. Um comando que não roda na
versão nova fica como está, com um aviso.

Se você e o template mudaram a mesma linha, o update mostra os dois lados e para,
com erro e sem gravar nada. Com --force, nessas linhas fica a do template; as que
você só acrescentou continuam.

exemplos:
  crudding update --dry-run
  crudding update v3
  crudding update v3 --force
  crudding update --pack iac --dry-run
  crudding update --pack iac v2
  crudding update --all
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
	all := false
	args, err = splitFlags(args, map[string]*string{"--from": &options.From, "--template": &options.Template, "--pack": &options.Pack})
	if err != nil {
		return err
	}
	args = slices.DeleteFunc(args, func(arg string) bool {
		options.DryRun = options.DryRun || arg == "--dry-run"
		options.Force = options.Force || arg == "--force"
		all = all || arg == "--all"
		return arg == "--dry-run" || arg == "--force" || arg == "--all"
	})
	if options.Template != "" && options.Pack != "" {
		return errors.New("não use --template e --pack juntos")
	}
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
	root, m, err := manifest.Find(dir)
	if err != nil {
		return err
	}

	if all {
		if options.Version != "" || options.From != "" || options.Template != "" || options.Pack != "" {
			return errors.New("uso: crudding update --all [--dry-run] [--force]")
		}
		return runUpdateAll(root, m, options, stdout, asJSON)
	}

	switch options.Version {
	case "list":
		if options.DryRun || options.Force || options.From != "" {
			return errors.New("uso: crudding update list [--template <template> | --pack <pacote>]")
		}
		return listVersions(root, options.Template, options.Pack, stdout, asJSON)
	case "rollback":
		if options.From != "" || options.Template != "" || options.Pack != "" {
			return errors.New("uso: crudding update rollback [--dry-run] [--force]")
		}
		update, err := template.RollbackProject(root, options.DryRun, options.Force)
		if err != nil {
			return updateFailed("update rollback", root, err, update, options, stdout, asJSON)
		}
		return writeUpdate("update rollback", root, update, options, stdout, asJSON)
	}
	update, err := template.UpdateProject(root, options)
	if err != nil {
		return updateFailed("update", root, err, update, options, stdout, asJSON)
	}
	return writeUpdate("update", root, update, options, stdout, asJSON)
}

func runUpdateAll(root string, m manifest.Manifest, base template.UpdateOptions, stdout io.Writer, asJSON bool) error {
	var targets []template.UpdateOptions
	if m.Template != nil {
		targets = append(targets, base)
	}
	for _, name := range slices.Sorted(maps.Keys(m.Packs)) {
		opt := base
		opt.Pack = name
		targets = append(targets, opt)
	}
	if len(targets) == 0 {
		return errors.New("este projeto não tem template nem pacotes registrados no project.crud para atualizar")
	}
	var results []updateSummary
	for index, opt := range targets {
		update, err := template.UpdateProject(root, opt)
		if err != nil {
			return updateFailed("update", root, err, update, opt, stdout, asJSON)
		}
		if asJSON {
			edited := conflictEdits("update", update, opt)
			s := newSummary("update", root, edited.Result)
			results = append(results, updateSummary{s, edited.Template, edited.Pack, edited.From, edited.To, edited.UpToDate, opt.DryRun, append([]template.Conflict{}, edited.Conflicts...), ""})
			continue
		}
		if index > 0 {
			fmt.Fprintln(stdout)
		}
		if err := writeUpdate("update", root, update, opt, stdout, false); err != nil {
			return err
		}
	}
	if asJSON {
		return writeJSON(stdout, map[string]any{"command": "update", "updates": results})
	}
	return nil
}

// updateFailed é o erro de um update. Parado por conflitos, com --json, o resumo
// sai como num --dry-run, com o erro e os trechos, para quem lê o stdout.
func updateFailed(name, root string, err error, update template.ProjectUpdate, options template.UpdateOptions, stdout io.Writer, asJSON bool) error {
	if !asJSON || !errors.Is(err, template.ErrConflicts) {
		return updateError(name, err, update)
	}
	failure := fmt.Sprintf("%v; nada foi gravado. Para ficar com o lado %q nesses trechos, repita o comando com --force", err, otherSide(name))
	if werr := writeUpdateJSON(name, root, update, options, stdout, failure); werr != nil {
		return werr
	}
	return reportedError{updateError(name, err, update)}
}

// updateError completa o erro de um update parado por conflitos com os trechos e o
// que fazer.
func updateError(name string, err error, update template.ProjectUpdate) error {
	if !errors.Is(err, template.ErrConflicts) {
		return err
	}
	return fmt.Errorf("%w; nada foi gravado\n\n%s\nPara ficar com o lado %q nesses trechos, repita o comando com --force. O resto do\nque você mudou continua; depois, refaça neles o que ainda precisar",
		err, conflictsText(name, update.Conflicts), otherSide(name))
}

// otherSide é o lado que não é o do projeto, nos conflitos do comando name.
func otherSide(name string) string {
	if name == "update rollback" {
		return "antes"
	}
	return "template"
}

// conflictLines limita as linhas mostradas de cada lado de um conflito.
const conflictLines = 10

// conflictsText mostra os dois lados de cada conflito.
func conflictsText(name string, conflicts []template.Conflict) string {
	var b strings.Builder
	side := func(label, text string) {
		// O texto do template pode ser de terceiros: sem sequências de controle no terminal.
		text = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				return -1
			}
			return r
		}, text)
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		if text == "" {
			lines = []string{"(sem o trecho)"}
		}
		if extra := len(lines) - conflictLines; extra > 0 {
			lines = append(lines[:conflictLines], fmt.Sprintf("... (mais %d)", extra))
		}
		for _, line := range lines {
			fmt.Fprintf(&b, "  %-*s%s\n", summaryLabelWidth, label, line)
			label = ""
		}
	}
	last := ""
	for _, conflict := range conflicts {
		if conflict.Path != last {
			fmt.Fprintln(&b, conflict.Path)
		} else {
			fmt.Fprintln(&b, "  --")
		}
		last = conflict.Path
		if conflict.Binary {
			fmt.Fprintln(&b, "  binário, mudou nos dois lados")
			continue
		}
		side("projeto:", conflict.Project)
		side(otherSide(name)+":", conflict.Template)
	}
	return b.String()
}

// updateSummary é a saída de "crudding update --json".
type updateSummary struct {
	summary
	Template  string              `json:"template"`
	Pack      string              `json:"pack,omitempty"`
	From      string              `json:"from"`
	To        string              `json:"to"`
	UpToDate  bool                `json:"up_to_date"`
	DryRun    bool                `json:"dry_run"`
	Conflicts []template.Conflict `json:"conflicts"`
	Error     string              `json:"error,omitempty"`
}

// conflictEdits põe os arquivos com conflitos em Edit, para o usuário conferir.
func conflictEdits(name string, update template.ProjectUpdate, options template.UpdateOptions) template.ProjectUpdate {
	update.Edit = slices.Clone(update.Edit)
	for _, conflict := range update.Conflicts {
		edit := command.Edit{Path: conflict.Path, Reason: "conflito"}
		if options.Force {
			edit.Reason = fmt.Sprintf("conflito: ficou o lado %q; confira", otherSide(name))
		}
		if !slices.Contains(update.Edit, edit) {
			update.Edit = append(update.Edit, edit)
		}
	}
	return update
}

// writeUpdateJSON imprime o resultado em JSON; failure é o erro, se o update parou.
func writeUpdateJSON(name, root string, update template.ProjectUpdate, options template.UpdateOptions, stdout io.Writer, failure string) error {
	update = conflictEdits(name, update, options)
	s := newSummary(name, root, update.Result)
	return writeJSON(stdout, updateSummary{s, update.Template, update.Pack, update.From, update.To, update.UpToDate, options.DryRun, append([]template.Conflict{}, update.Conflicts...), failure})
}

func writeUpdate(name, root string, update template.ProjectUpdate, options template.UpdateOptions, stdout io.Writer, asJSON bool) error {
	if asJSON {
		return writeUpdateJSON(name, root, update, options, stdout, "")
	}
	update = conflictEdits(name, update, options)
	s := newSummary(name, root, update.Result)
	if update.UpToDate {
		fmt.Fprintf(stdout, "%s: já está na versão mais nova ou na pedida, %s; nada mudou\n", update.Template, update.To)
		return nil
	}
	if options.DryRun {
		fmt.Fprintln(stdout, "Simulação: nada foi gravado.")
	}
	fmt.Fprintf(stdout, "%s: %s -> %s\n", update.Template, update.From, update.To)
	fmt.Fprint(stdout, s.text())
	if len(update.Conflicts) > 0 {
		fmt.Fprintf(stdout, "\nMudaram nos dois lados:\n\n%s", conflictsText(name, update.Conflicts))
		if !options.Force {
			fmt.Fprintln(stdout, "\nPor causa desses trechos, sem --force o comando para e não grava nada.")
		}
	}
	if !options.DryRun && name == "update" {
		fmt.Fprintln(stdout, "\nConfira as mudanças e rode os testes. Para desfazer: crudding update rollback")
	}
	return nil
}

func listVersions(root, templateName, packName string, stdout io.Writer, asJSON bool) error {
	var current manifest.Template
	var versions []template.ListedVersion
	var err error
	if packName != "" {
		current, versions, err = template.PackVersions(root, packName)
	} else {
		current, versions, err = template.Versions(root, templateName)
	}
	if err != nil {
		return err
	}
	if asJSON {
		out := map[string]any{"template": current.Name, "url": current.URL, "current": current.Commit, "versions": versions}
		if packName != "" {
			out["pack"] = current.Name
		}
		return writeJSON(stdout, out)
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
	if packName != "" {
		fmt.Fprintf(stdout, "\npara mudar de versão: crudding update --pack %s <versão>\n", packName)
	} else {
		fmt.Fprintln(stdout, "\npara mudar de versão: crudding update <versão>")
	}
	return nil
}
