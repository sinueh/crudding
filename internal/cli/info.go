package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding"
	"github.com/sinueh/crudding/internal/command"
	"github.com/sinueh/crudding/internal/manifest"
)

// executedCommand é uma execução na saída de "crudding info --json".
type executedCommand struct {
	Command string            `json:"command"`
	Name    string            `json:"name"`
	Args    map[string]string `json:"args"`
}

func runInfo(args []string, stdout io.Writer) error {
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if len(args) > 0 {
		return fmt.Errorf("argumentos inesperados: %s", strings.Join(args, " "))
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	root, m, err := manifest.Find(dir)
	if err == nil {
		m, err = command.Load(root)
	}
	if err != nil {
		return err
	}
	executed, routes := []executedCommand{}, []string{}
	used := map[string]bool{}
	for _, run := range m.Commands {
		item := executedCommand{Command: run.Command, Name: run.Name, Args: run.Args}
		if item.Args == nil {
			item.Args = map[string]string{}
		}
		executed = append(executed, item)
		routes = append(routes, run.Routes...)
		for _, key := range run.Uses {
			used[key] = true
		}
	}
	if asJSON {
		return writeJSON(stdout, struct {
			Name         string             `json:"name"`
			Project      string             `json:"project"`
			Language     string             `json:"language"`
			Runtime      string             `json:"runtime,omitempty"`
			Framework    string             `json:"framework"`
			Architecture string             `json:"architecture"`
			Vars         map[string]string  `json:"vars"`
			Layout       map[string]string            `json:"layout"`
			Template     *manifest.Template           `json:"template,omitempty"`
			Packs        map[string]manifest.Template `json:"packs,omitempty"`
			Commands     []executedCommand            `json:"commands"`
			Routes       []string                     `json:"routes"`
		}{m.Name, root, m.Language, m.Runtime, m.Framework, m.Architecture, m.Vars(), m.Layout, m.Template, m.Packs, executed, routes})
	}

	fmt.Fprintf(stdout, "%s (%s)\n%s\n", m.Name, root, m.Stack())
	if m.Template != nil {
		fmt.Fprintf(stdout, "template: %s %s\n", m.Template.Name, m.Template.Version())
	}
	for _, name := range slices.Sorted(maps.Keys(m.Packs)) {
		pack := m.Packs[name]
		fmt.Fprintf(stdout, "pacote: %s %s\n", pack.Name, pack.Version())
	}
	if run := m.Vars()["Run"]; run != "" {
		fmt.Fprintf(stdout, "rodar: %s\n", run)
	}
	fmt.Fprintln(stdout, "\ncomandos executados:")
	if len(m.Commands) == 0 {
		fmt.Fprintln(stdout, "  nenhum")
	}
	for _, run := range m.Commands {
		if used[run.Key()] {
			continue // aparece dentro de quem o executou
		}
		if run.Err != nil {
			fmt.Fprintf(stdout, "  %s (a receita não pôde ser lida: %v)\n", run.Line, run.Err)
			continue
		}
		fmt.Fprintf(stdout, "  %s%s\n", run.Key(), describeArgs(run.Args))
		if len(run.Uses) > 0 {
			fmt.Fprintf(stdout, "    %s\n", strings.Join(run.Uses, ", "))
		}
	}
	if len(routes) > 0 {
		fmt.Fprintf(stdout, "\nrotas:\n  %s\n", strings.Join(compressRoutes(routes), "\n  "))
	}
	return nil
}

func describeArgs(args map[string]string) string {
	var parts []string
	for key, value := range args {
		if key != "fields" {
			value = key + ":" + value
		}
		parts = append(parts, value)
	}
	slices.Sort(parts)
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}

func runStacks(args []string, stdout io.Writer) error {
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if len(args) > 0 {
		return fmt.Errorf("argumentos inesperados: %s", strings.Join(args, " "))
	}
	root := ""
	if dir, err := os.Getwd(); err == nil {
		if found, _, err := manifest.Find(dir); err == nil {
			root = found
		} else if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(manifest.CommandsDir))); err == nil && info.IsDir() {
			root = dir
		}
	}
	catalog, err := command.OpenCatalog(root)
	if err != nil {
		return err
	}
	defer catalog.Close()
	stacks := catalog.Stacks()
	if len(stacks) == 0 && catalog.DefaultErr() != nil {
		return catalog.DefaultErr()
	}
	type stack struct {
		Language      string   `json:"language"`
		Runtimes      []string `json:"runtimes"`
		Frameworks    []string `json:"frameworks"`
		Architectures []string `json:"architectures"`
		ORMs          []string `json:"orms"`
	}
	list := []stack{}
	for _, s := range stacks {
		list = append(list, stack{s.Name, s.Runtimes, s.Frameworks, s.Architectures(), s.ORMs})
	}
	if asJSON {
		return writeJSON(stdout, list)
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "nenhuma stack disponível")
		return nil
	}
	for index, s := range list {
		if index > 0 {
			fmt.Fprintln(stdout)
		}
		fmt.Fprintf(stdout, "%s\n", s.Language)
		for _, row := range []struct {
			label  string
			values []string
		}{{"runtimes", s.Runtimes}, {"frameworks", s.Frameworks}, {"arquiteturas", s.Architectures}, {"orms", s.ORMs}} {
			if len(row.values) > 0 {
				fmt.Fprintf(stdout, "  %-13s %s\n", row.label, strings.Join(row.values, ", "))
			}
		}
	}
	return nil
}

// skillRoot é a pasta da skill dentro de crudding.Skill e também o destino,
// relativo ao diretório atual.
const skillRoot = ".agents/skills/crudding"

// runSkill copia a skill embutida, por cima da que já existir.
func runSkill(args []string, stdout io.Writer) error {
	args, asJSON, err := splitJSONFlag(args)
	if err != nil {
		return err
	}
	if len(args) > 0 {
		return fmt.Errorf("argumentos inesperados: %s", strings.Join(args, " "))
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	// Arquivos de uma versão anterior da skill que não existem mais nesta.
	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(skillRoot), "references")); err != nil {
		return fmt.Errorf("limpar a skill anterior: %w", err)
	}
	var installed []string
	err = fs.WalkDir(crudding.Skill, skillRoot, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(crudding.Skill, name)
		if err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(target), 0o755), os.WriteFile(target, content, 0o644)); err != nil {
			return err
		}
		installed = append(installed, name)
		if !asJSON {
			fmt.Fprintf(stdout, "  %s\n", name)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("instalar a skill: %w", err)
	}
	dest := filepath.Join(root, filepath.FromSlash(skillRoot))
	if asJSON {
		return writeJSON(stdout, map[string]any{"command": "skill", "path": dest, "files": installed})
	}
	fmt.Fprintf(stdout, "Skill do crudding instalada em %s\n", dest)
	return nil
}
