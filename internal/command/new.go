package command

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/project"
)

// BaseCommand é o comando que cria o esqueleto do projeto: o servidor sem
// nenhuma funcionalidade, só com os slots em que os outros se encaixam.
const BaseCommand = "base"

// Config é a stack escolhida em "crudding new" e "crudding init".
type Config struct {
	Name, Language, Runtime, Framework, Architecture string
}

// complete escolhe o runtime quando a stack só tem um.
func (c *Config) complete(catalog *Catalog) {
	if stack, ok := catalog.LookupStack(c.Language); ok && c.Runtime == "" && len(stack.Runtimes) == 1 {
		c.Runtime = stack.Runtimes[0]
	}
}

// checkRuntime recusa um projeto cujo runtime a stack não tem mais (ex.: Node em
// JavaScript): as receitas gerariam código que não serve para ele.
func checkRuntime(catalog *Catalog, m manifest.Manifest) error {
	stack, ok := catalog.LookupStack(m.Language)
	if !ok || m.Runtime == "" || len(stack.Runtimes) == 0 || slices.Contains(stack.Runtimes, m.Runtime) {
		return nil
	}
	return fmt.Errorf("%s: o runtime %q não é mais suportado em %s (opções: %s); converta o projeto e troque o runtime no %s", manifest.FileName, m.Runtime, stack.Label, strings.Join(stack.Runtimes, ", "), manifest.FileName)
}

// Validate confere a stack no catálogo (carregando sob demanda só a linguagem) e
// devolve o layout da arquitetura.
func (c Config) Validate() (map[string]string, error) {
	catalog, err := OpenCatalogFor("", c.Language)
	if err != nil {
		return nil, err
	}
	defer catalog.Close()
	return c.validateWith(catalog)
}

// validateWith confere a stack usando catalog e devolve o layout da arquitetura.
func (c Config) validateWith(catalog *Catalog) (map[string]string, error) {
	stack, ok := catalog.LookupStack(c.Language)
	if !ok {
		if catalog.DefaultErr() != nil {
			return nil, fmt.Errorf("linguagem não suportada: %q (o pacote padrão também não pôde ser baixado: %v)", c.Language, catalog.DefaultErr())
		}
		return nil, fmt.Errorf("linguagem não suportada: %q", c.Language)
	}
	check := func(label, value string, options []string) error {
		if !slices.Contains(options, value) {
			return fmt.Errorf("%s %s não suportado(a): %q (opções: %s)", label, stack.Label, value, strings.Join(options, ", "))
		}
		return nil
	}
	if len(stack.Runtimes) > 0 {
		if err := check("runtime", c.Runtime, stack.Runtimes); err != nil {
			return nil, err
		}
	} else if c.Runtime != "" {
		return nil, fmt.Errorf("%s não tem opção de runtime", stack.Label)
	}
	if err := check("framework", c.Framework, stack.Frameworks); err != nil {
		return nil, err
	}
	if err := check("arquitetura", c.Architecture, stack.Architectures()); err != nil {
		return nil, err
	}
	return stack.Layouts[c.Architecture], nil
}

func (c Config) manifest(layout map[string]string) manifest.Manifest {
	return manifest.Manifest{
		Version: manifest.Version, Name: c.Name, Language: c.Language, Runtime: c.Runtime,
		Framework: c.Framework, Architecture: c.Architecture, Layout: layout,
	}
}

// New cria a pasta destination com o comando base seguido de steps. Nunca
// sobrescreve uma pasta existente e, se algo falhar, apaga a que criou.
func New(destination string, config Config, catalog *Catalog, steps []Step) (result Result, err error) {
	if err := project.ValidateName(config.Name); err != nil {
		return Result{}, err
	}
	config.complete(catalog)
	layout, err := config.validateWith(catalog)
	if err != nil {
		return Result{}, err
	}
	if err := os.Mkdir(destination, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return Result{}, fmt.Errorf("%s já existe", destination)
		}
		return Result{}, fmt.Errorf("criar projeto: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(destination)
		}
	}()
	if err := manifest.Write(destination, config.manifest(layout)); err != nil {
		return Result{}, err
	}
	result, err = Add(destination, catalog, append([]Step{{Command: BaseCommand}}, steps...))
	if err != nil {
		return Result{}, err
	}
	result.Modified = nil
	result.Created = append(result.Created, manifest.FileName)
	return result, nil
}

// Init grava um project.crud num projeto que não tem, para usar comandos nele. A
// stack é opcional: se a linguagem existir no catálogo com a arquitetura pedida,
// o layout vem preenchido; para qualquer outra linguagem (ex.: java, rust), o
// project.crud é criado com layout vazio para ser preenchido.
func Init(root string, config Config) (manifest.Manifest, error) {
	target := filepath.Join(root, manifest.FileName)
	if _, err := os.Lstat(target); err == nil {
		return manifest.Manifest{}, fmt.Errorf("%s já existe", target)
	}
	var layout map[string]string
	if config.Language != "" {
		if !namePattern.MatchString(config.Language) {
			return manifest.Manifest{}, fmt.Errorf("linguagem inválida %q: use letras minúsculas, números e hífens (ex.: go, java, rust)", config.Language)
		}
		catalog, err := OpenCatalogFor(root, config.Language)
		if err != nil {
			return manifest.Manifest{}, err
		}
		defer catalog.Close()
		if stack, ok := catalog.LookupStack(config.Language); ok {
			config.complete(catalog)
			if config.Architecture != "" {
				if layout, ok = stack.Layouts[config.Architecture]; !ok {
					return manifest.Manifest{}, fmt.Errorf("arquitetura não suportada: %q (opções: %s)", config.Architecture, strings.Join(stack.Architectures(), ", "))
				}
			}
		}
	}
	m := config.manifest(layout)
	return m, manifest.Write(root, m)
}
