package cli

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding"
)

// skillRoot é a pasta da skill dentro de crudding.Skill e também o destino,
// relativo ao diretório atual, onde "crudding add skill" a instala.
const skillRoot = ".agents/skills/crudding"

// AddSkillUsage gera o texto de ajuda do comando "crudding add skill".
func AddSkillUsage() string {
	var b strings.Builder
	b.WriteString("como funciona:\n")
	b.WriteString("  Instala o guia de uso do crudding para agentes de IA, na versão deste\n")
	b.WriteString("  binário, em .agents/skills/crudding/SKILL.md (mais references/) no diretório\n")
	b.WriteString("  atual. Sobrescreve os arquivos da skill que já existirem; não usa rede.\n\n")
	b.WriteString("uso:\n")
	b.WriteString("  crudding add skill\n")
	return b.String()
}

func runAddSkill(args []string, stdout, _ io.Writer) error {
	if slices.ContainsFunc(args, func(token string) bool { return slices.Contains(helpFlags, token) }) {
		fmt.Fprint(stdout, AddSkillUsage())
		return nil
	}
	if len(args) > 0 {
		return fmt.Errorf("argumentos inesperados: %s", strings.Join(args, " "))
	}

	workingDirectory, err := os.Getwd()
	if err != nil {
		return err
	}
	written, err := installSkill(crudding.Skill, workingDirectory)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Skill do crudding instalada em %s\n", filepath.Join(workingDirectory, filepath.FromSlash(skillRoot)))
	for _, rel := range written {
		fmt.Fprintf(stdout, "  %s\n", rel)
	}
	return nil
}

// installSkill copia os arquivos de skillRoot em skill para a mesma pasta sob
// dest e devolve os caminhos gravados, relativos a dest.
func installSkill(skill fs.FS, dest string) ([]string, error) {
	var written []string
	err := fs.WalkDir(skill, skillRoot, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(skill, name)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("criar diretório da skill: %w", err)
		}
		if err := os.WriteFile(target, content, 0o644); err != nil {
			return fmt.Errorf("gravar skill em %s: %w", target, err)
		}
		written = append(written, name)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("instalar skill: %w", err)
	}
	return written, nil
}
