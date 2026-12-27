// Package manifest lê e grava o project.crud, que fica na raiz de cada projeto
// e registra a stack, onde cada tipo de arquivo mora (layout) e os comandos já
// executados.
package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	FileName = "project.crud"
	// Version 2: o projeto é descrito só pelos comandos executados. A versão 1
	// (endpoints, template_endpoint, files...) é de antes dessa mudança.
	Version = 2
	// CommandsDir é a pasta, relativa à raiz, das receitas do projeto.
	CommandsDir = ".crudding/commands"
)

// ErrOld é o erro de ler um project.crud da versão 1.
var ErrOld = errors.New("é da versão 1, de antes de o crudding funcionar só com comandos")

type Manifest struct {
	Version      int    `json:"version"`
	Name         string `json:"name"`
	Language     string `json:"language"`
	Runtime      string `json:"runtime,omitempty"`
	Framework    string `json:"framework,omitempty"`
	Architecture string `json:"architecture,omitempty"`
	// Layout diz onde cada comando grava seus arquivos (ex.: "model":
	// "internal/models/{{.name}}.go"). Vem da arquitetura e pode ser editado.
	Layout map[string]string `json:"layout"`
	// Ignore são os arquivos e pastas que não vão para um template feito deste
	// projeto, na sintaxe simples do .gitignore.
	Ignore []string `json:"ignore,omitempty"`
	// Commands são as execuções de "crudding add", na ordem.
	Commands []Run `json:"commands"`
}

// Run é uma execução de "crudding add <command>": o que ela criou e mudou, para
// o "crudding remove" desfazer sem precisar da receita.
type Run struct {
	Command string `json:"command"`
	// Name é o valor do argumento do tipo name (vazio se o comando não tem um).
	Name string            `json:"name,omitempty"`
	Args map[string]string `json:"args,omitempty"`
	// Vars são dados que o comando publica para os outros (ex.: Database).
	Vars map[string]string `json:"vars,omitempty"`
	// Uses são os comandos que este executou e Requires, os de que ele depende,
	// no formato de Key.
	Uses     []string `json:"uses,omitempty"`
	Requires []string `json:"requires,omitempty"`

	Files []string `json:"files,omitempty"`
	// Kept são arquivos criados que o remove não apaga (ex.: migrações).
	Kept []string `json:"kept,omitempty"`
	// Shared são arquivos que vários comandos usam (ex.: docker-compose.yml):
	// só são apagados quando voltam ao conteúdo inicial.
	Shared  []SharedFile `json:"shared,omitempty"`
	Inserts []Lines      `json:"inserts,omitempty"`
	// Merges são os valores acrescentados por merge em arquivos JSON.
	Merges []Merge `json:"merges,omitempty"`
	// Merged são os JSON em que algum valor foi trocado, que o remove não desfaz.
	Merged []string `json:"merged,omitempty"`
	Routes []string `json:"routes,omitempty"`
}

type SharedFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// Lines são linhas colocadas em Path. Com Each, cada linha vale sozinha (ex.:
// imports, dependências) e pode ter mais de um dono; sem, é um bloco contínuo.
type Lines struct {
	Path  string   `json:"path"`
	Lines []string `json:"lines"`
	Each  bool     `json:"each,omitempty"`
}

// Merge são os valores acrescentados ao JSON de Path. Como as linhas com Each, um
// valor pode ter mais de um dono.
type Merge struct {
	Path  string         `json:"path"`
	Value map[string]any `json:"value"`
}

// Key identifica uma execução: "db postgres", "auth".
func Key(command, name string) string { return strings.TrimSpace(command + " " + name) }

func (r Run) Key() string { return Key(r.Command, r.Name) }

// Find devolve o índice da execução com a chave key, ou -1.
func (m Manifest) Find(key string) int {
	return slices.IndexFunc(m.Commands, func(run Run) bool { return run.Key() == key })
}

func (m Manifest) Has(key string) bool { return m.Find(key) >= 0 }

// Names lista os nomes das execuções de command, na ordem.
func (m Manifest) Names(command string) []string {
	var names []string
	for _, run := range m.Commands {
		if run.Command == command {
			names = append(names, run.Name)
		}
	}
	return names
}

// Vars junta as variáveis publicadas pelos comandos; os mais novos ganham.
func (m Manifest) Vars() map[string]string {
	vars := map[string]string{}
	for _, run := range m.Commands {
		for key, value := range run.Vars {
			vars[key] = value
		}
	}
	return vars
}

// Stack descreve a combinação de forma legível, ex.: "python + fastapi + modular".
func (m Manifest) Stack() string {
	language := m.Language
	if m.Runtime != "" {
		language += "/" + m.Runtime
	}
	parts := []string{language, m.Framework, m.Architecture}
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), " + ")
}

func Write(root string, m Manifest) error {
	if m.Layout == nil {
		m.Layout = map[string]string{}
	}
	if m.Commands == nil {
		m.Commands = []Run{}
	}
	var content strings.Builder
	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(m); err != nil {
		return fmt.Errorf("codificar %s: %w", FileName, err)
	}
	if err := os.WriteFile(filepath.Join(root, FileName), []byte(content.String()), 0o644); err != nil {
		return fmt.Errorf("gravar %s: %w", FileName, err)
	}
	return nil
}

func Read(path string) (Manifest, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("ler %s: %w", path, err)
	}
	var version struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(content, &version); err != nil {
		return Manifest{}, fmt.Errorf("%s inválido: %w", path, err)
	}
	switch version.Version {
	case Version:
	case 1:
		return Manifest{}, fmt.Errorf("%s: %w; converta com: crudding init", path, ErrOld)
	default:
		return Manifest{}, fmt.Errorf("%s: versão %d não suportada (esperado %d)", path, version.Version, Version)
	}
	var m Manifest
	if err := json.Unmarshal(content, &m); err != nil {
		return Manifest{}, fmt.Errorf("%s inválido: %w", path, err)
	}
	return m, nil
}

// Find procura o project.crud em dir e nos diretórios acima dele, devolvendo a
// raiz do projeto e o manifesto lido.
func Find(dir string) (string, Manifest, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", Manifest{}, fmt.Errorf("resolver diretório: %w", err)
	}
	for {
		path := filepath.Join(dir, FileName)
		_, statErr := os.Stat(path)
		if statErr == nil {
			m, err := Read(path)
			return dir, m, err
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			return "", Manifest{}, fmt.Errorf("verificar %s: %w", path, statErr)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", Manifest{}, fmt.Errorf("nenhum %s encontrado; crie um projeto com crudding new ou rode crudding init num projeto existente", FileName)
		}
		dir = parent
	}
}
