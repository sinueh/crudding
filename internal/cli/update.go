package cli

import (
	"bytes"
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
    trocou ou no mesmo ponto em que ele acrescentou outras (ex.: rotas e dependências);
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

	// Sem --dry-run e sem --force, simula todos os alvos primeiro para detectar
	// conflitos em qualquer um deles antes de gravar algo no disco.
	if !base.DryRun && !base.Force {
		var previews []template.ProjectUpdate
		hasConflicts := false
		for _, opt := range targets {
			dry := opt
			dry.DryRun = true
			preview, err := template.UpdateProject(root, dry)
			if err != nil {
				return updateFailed("update", root, err, preview, opt, stdout, asJSON)
			}
			if len(preview.Conflicts) > 0 {
				hasConflicts = true
			}
			previews = append(previews, preview)
		}
		if hasConflicts {
			return updateAllConflicts(root, previews, targets, stdout, asJSON)
		}
	}

	var results []updateSummary
	var textOut bytes.Buffer
	applied := 0
	rollbackApplied := func() error {
		var errs []error
		for ; applied > 0; applied-- {
			if _, err := template.RollbackProject(root, false, true); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	for index, opt := range targets {
		update, err := template.UpdateProject(root, opt)
		if err != nil {
			if rbErr := rollbackApplied(); rbErr != nil {
				err = errors.Join(err, fmt.Errorf("desfazer updates anteriores do lote: %w", rbErr))
			}
			if errors.Is(err, template.ErrConflicts) {
				// Coleta também o status dos alvos restantes em dry-run para o resumo.
				previews := make([]template.ProjectUpdate, 0, len(targets))
				for _, prev := range targets[:index] {
					dry := prev
					dry.DryRun = true
					p, _ := template.UpdateProject(root, dry)
					previews = append(previews, p)
				}
				previews = append(previews, update)
				for _, nextOpt := range targets[index+1:] {
					dry := nextOpt
					dry.DryRun = true
					p, _ := template.UpdateProject(root, dry)
					previews = append(previews, p)
				}
				return updateAllConflicts(root, previews, targets, stdout, asJSON)
			}
			return updateFailed("update", root, err, update, opt, stdout, asJSON)
		}
		if !base.DryRun && !update.UpToDate {
			applied++
		}
		if asJSON {
			results = append(results, buildUpdateSummary("update", root, update, opt, ""))
			continue
		}
		if index > 0 {
			fmt.Fprintln(&textOut)
		}
		if err := writeUpdate("update", root, update, opt, &textOut, false); err != nil {
			return err
		}
	}
	if asJSON {
		return writeJSON(stdout, map[string]any{"command": "update", "updates": results})
	}
	_, err := stdout.Write(textOut.Bytes())
	return err
}

func updateAllConflicts(root string, previews []template.ProjectUpdate, targets []template.UpdateOptions, stdout io.Writer, asJSON bool) error {
	var allConflicts []template.Conflict
	var results []updateSummary
	for i, preview := range previews {
		allConflicts = append(allConflicts, preview.Conflicts...)
		failure := ""
		if len(preview.Conflicts) > 0 {
			failure = conflictFailureMessage("update", template.ErrConflicts, preview.Conflicts)
		}
		s := buildUpdateSummary("update", root, preview, targets[i], failure)
		// Nada foi gravado no disco.
		s.Created, s.Modified, s.Removed = []string{}, []string{}, []string{}
		results = append(results, s)
	}
	err := updateError("update", template.ErrConflicts, template.ProjectUpdate{Conflicts: allConflicts})
	if !asJSON {
		return err
	}
	failure := conflictFailureMessage("update", template.ErrConflicts, allConflicts)
	if werr := writeJSON(stdout, map[string]any{"command": "update", "updates": results, "error": failure}); werr != nil {
		return werr
	}
	return reportedError{err}
}

func conflictFailureMessage(name string, err error, conflicts []template.Conflict) string {
	if name != "update rollback" && len(conflicts) > 0 && allMigrationConflicts(conflicts) {
		return fmt.Sprintf("%v; nada foi gravado. Para continuar mesmo assim, repita o comando com --force (as migrações continuam as do projeto; crie uma migração nova com o que mudou na tabela)", err)
	}
	note := ""
	if name != "update rollback" && hasMigrationConflict(conflicts) {
		note = " (migrações continuam as do projeto mesmo com --force)"
	}
	return fmt.Sprintf("%v; nada foi gravado. Para ficar com o lado %q nesses trechos, repita o comando com --force%s", err, otherSide(name), note)
}

func allMigrationConflicts(conflicts []template.Conflict) bool {
	for _, c := range conflicts {
		if !c.Migration && !template.IsMigration(c.Path) {
			return false
		}
	}
	return len(conflicts) > 0
}

func hasMigrationConflict(conflicts []template.Conflict) bool {
	for _, c := range conflicts {
		if c.Migration || template.IsMigration(c.Path) {
			return true
		}
	}
	return false
}

// updateFailed é o erro de um update. Parado por conflitos, com --json, o resumo
// sai como num --dry-run, com o erro e os trechos, para quem lê o stdout.
func updateFailed(name, root string, err error, update template.ProjectUpdate, options template.UpdateOptions, stdout io.Writer, asJSON bool) error {
	if !asJSON || !errors.Is(err, template.ErrConflicts) {
		return updateError(name, err, update)
	}
	failure := conflictFailureMessage(name, err, update.Conflicts)
	update.Created, update.Modified, update.Removed = nil, nil, nil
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
	if name != "update rollback" && allMigrationConflicts(update.Conflicts) {
		return fmt.Errorf("%w; nada foi gravado\n\n%s\nPara continuar mesmo assim, repita o comando com --force. As migrações continuam as\ndo projeto; crie uma migração nova com o que mudou na tabela",
			err, conflictsText(name, update.Conflicts))
	}
	note := ""
	if name != "update rollback" && hasMigrationConflict(update.Conflicts) {
		note = " (migrações continuam as do projeto mesmo com --force)"
	}
	return fmt.Errorf("%w; nada foi gravado\n\n%s\nPara ficar com o lado %q nesses trechos, repita o comando com --force%s. O resto do\nque você mudou continua; depois, refaça neles o que ainda precisar",
		err, conflictsText(name, update.Conflicts), otherSide(name), note)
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
	Template  string              `json:"template,omitempty"`
	Pack      string              `json:"pack,omitempty"`
	From      string              `json:"from"`
	To        string              `json:"to"`
	UpToDate  bool                `json:"up_to_date"`
	DryRun    bool                `json:"dry_run"`
	Conflicts []template.Conflict `json:"conflicts"`
	Error     string              `json:"error,omitempty"`
}

func buildUpdateSummary(name, root string, update template.ProjectUpdate, options template.UpdateOptions, failure string) updateSummary {
	edited := conflictEdits(name, update, options)
	s := newSummary(name, root, edited.Result)
	tpl := edited.Template
	if edited.Pack != "" {
		tpl = ""
	}
	return updateSummary{s, tpl, edited.Pack, edited.From, edited.To, edited.UpToDate, options.DryRun, append([]template.Conflict{}, edited.Conflicts...), failure}
}

// conflictEdits põe os arquivos com conflitos em Edit, para o usuário conferir.
func conflictEdits(name string, update template.ProjectUpdate, options template.UpdateOptions) template.ProjectUpdate {
	update.Edit = slices.Clone(update.Edit)
	for _, conflict := range update.Conflicts {
		edit := command.Edit{Path: conflict.Path, Reason: "conflito"}
		if options.Force {
			if name != "update rollback" && (conflict.Migration || template.IsMigration(conflict.Path)) {
				edit.Reason = "conflito em migração: ficou a do projeto; crie uma migração nova com o que mudou"
			} else {
				edit.Reason = fmt.Sprintf("conflito: ficou o lado %q; confira", otherSide(name))
			}
		}
		if !slices.Contains(update.Edit, edit) {
			update.Edit = append(update.Edit, edit)
		}
	}
	return update
}

// writeUpdateJSON imprime o resultado em JSON; failure é o erro, se o update parou.
func writeUpdateJSON(name, root string, update template.ProjectUpdate, options template.UpdateOptions, stdout io.Writer, failure string) error {
	return writeJSON(stdout, buildUpdateSummary(name, root, update, options, failure))
}

func writeUpdate(name, root string, update template.ProjectUpdate, options template.UpdateOptions, stdout io.Writer, asJSON bool) error {
	if asJSON {
		return writeUpdateJSON(name, root, update, options, stdout, "")
	}
	update = conflictEdits(name, update, options)
	s := newSummary(name, root, update.Result)
	label := update.Template
	if update.Pack != "" {
		label = update.Pack
	}
	if update.UpToDate {
		fmt.Fprintf(stdout, "%s: já está na versão mais nova ou na pedida, %s; nada mudou\n", label, update.To)
		return nil
	}
	if options.DryRun {
		fmt.Fprintln(stdout, "Simulação: nada foi gravado.")
	}
	fmt.Fprintf(stdout, "%s: %s -> %s\n", label, update.From, update.To)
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
		out := map[string]any{"url": current.URL, "current": current.Commit, "versions": versions}
		if packName != "" {
			out["pack"] = current.Name
		} else {
			out["template"] = current.Name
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
