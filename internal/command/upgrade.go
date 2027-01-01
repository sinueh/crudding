package command

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/patch"
	"github.com/sinueh/crudding/internal/project"
)

// Upgrade converte o projeto em root de um project.crud da versão 1 para a atual.
// O endpoint de exemplo (template_endpoint), que "crudding add endpoint" copiava,
// vira um comando do projeto, e os textos que citam o comando antigo são
// atualizados. Se algo falhar, nada muda.
func Upgrade(root string) (Result, error) {
	old, err := manifest.ReadV1(filepath.Join(root, manifest.FileName))
	if err != nil {
		return Result{}, err
	}
	m := manifest.Manifest{
		Version: manifest.Version, Name: old.Name, Language: old.Language, Runtime: old.Runtime,
		Framework: old.Framework, Architecture: old.Architecture, Ignore: old.Ignore,
	}
	if catalog, err := OpenCatalogFor(root, old.Language); err == nil {
		if stack, ok := catalog.LookupStack(old.Language); ok {
			m.Layout = stack.Layouts[old.Architecture]
		}
		catalog.Close()
	}
	for _, run := range old.Commands {
		converted := manifest.Run{
			Command: run.Command, Name: run.Name, Args: run.Args, Files: run.Files, Merged: run.Edited,
		}
		for _, lines := range run.Inserts {
			converted.Inserts = append(converted.Inserts, manifest.NewInserts(lines.Path, lines.Lines, lines.Each)...)
		}
		converted.Line = manifest.LineOf(converted)
		m.Commands = append(m.Commands, converted)
	}
	s := &session{root: root, m: m}
	return s.commit(func() error {
		if old.Database != "" || len(old.Databases) > 0 || len(old.Auth) > 0 && string(old.Auth) != "null" {
			appendNew(&s.result.Warnings, "o banco e o auth gerados pela versão antiga continuam no código, mas os comandos db, auth e crud não os reconhecem")
		}
		spec := old.TemplateEndpoint
		if spec.Name != "" && len(spec.Files) == 0 {
			appendNew(&s.result.Warnings, fmt.Sprintf("template_endpoint %q ignorado: faltou listar os arquivos em \"files\"", spec.Name))
			return nil
		}
		if spec.Name == "" || len(spec.Files) == 0 {
			return nil
		}
		name := s.exampleCommand(spec.Name)
		others := slices.DeleteFunc(slices.Clone(old.Endpoints), func(other string) bool { return !snakePattern.MatchString(other) })
		if err := s.createFromExample(Example{Command: name, Name: spec.Name, Files: spec.Files, Register: spec.Register}, others); err != nil {
			return fmt.Errorf("converter o endpoint de exemplo %s: %w", spec.Name, err)
		}
		// Um endpoint com campos também gerava um teste, que não vem do exemplo.
		for index := range s.m.Commands {
			run := &s.m.Commands[index]
			if run.Command != name || run.Name == spec.Name {
				continue
			}
			for _, test := range []string{"tests/test_" + run.Name + ".py", "internal/routes/" + run.Name + "_test.go", run.Name + "_routes_test.go"} {
				if s.exists(test) {
					appendNew(&run.Files, test)
				}
			}
		}
		if name != "endpoint" {
			appendNew(&s.result.Warnings, fmt.Sprintf("\"crudding add endpoint <nome>\" agora é \"crudding add %s <nome>\"", name))
		}
		return s.updateTexts(spec.Name, name)
	})
}

// exampleCommand escolhe o nome do comando feito do exemplo: tarefa_exemplo vira
// "tarefa". Se já houver um comando com esse nome, usa o nome inteiro.
func (s *session) exampleCommand(example string) string {
	if example == "template" { // o exemplo dos projetos gerados por versões antigas
		return "endpoint"
	}
	short := example
	for _, suffix := range []string{"_exemplo", "_example", "_template", "_modelo"} {
		short = strings.TrimSuffix(short, suffix)
	}
	short = strings.ReplaceAll(short, "_", "-")
	if catalog, err := OpenCatalog(s.root); err == nil {
		defer catalog.Close()
		if _, _, taken := catalog.find(s.m.Language, short); !taken {
			return short
		}
	}
	return "novo-" + short
}

// oldEndpointCommand é "add endpoint" ou "remove endpoint", mesmo quebrado entre
// duas linhas de um comentário.
var oldEndpointCommand = regexp.MustCompile(`\b(add|remove)([ \t]+|[ \t]*\n[ \t]*(?:(?:#|//|\*)[ \t]*)?)endpoint\b`)

// updateTexts troca, nos arquivos que falam do crudding, o comando antigo pelo
// novo e as menções aos moldes pelas da receita.
func (s *session) updateTexts(example, command string) error {
	recipe := manifest.CommandsDir + "/" + command
	molds := project.NewReplacer([][2]string{
		{".crudding/" + example + "/", recipe + "/"},
		{"template_endpoint.files", recipe + Ext}, {"template_endpoint.register", recipe + Ext}, {"template_endpoint", recipe + Ext},
	})
	var p patch.Patch
	err := filepath.WalkDir(s.root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if slices.Contains(skippedDirs, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return err
		}
		content, err := os.ReadFile(name)
		if err != nil || entry.Name() == manifest.FileName || isBinary(content) || !strings.Contains(string(content), "crudding") {
			return err
		}
		updated := molds.Replace(oldEndpointCommand.ReplaceAllString(string(content), "${1}${2}"+command))
		if updated == string(content) {
			return nil
		}
		rel, err := filepath.Rel(s.root, name)
		p.Rewrites = append(p.Rewrites, patch.Rewrite{Path: filepath.ToSlash(rel), Edit: func([]byte) ([]byte, error) { return []byte(updated), nil }})
		return err
	})
	if err != nil {
		return fmt.Errorf("procurar textos sobre o comando antigo: %w", err)
	}
	applied, err := patch.Apply(s.root, p, &s.journal)
	s.result.add(applied)
	return err
}
