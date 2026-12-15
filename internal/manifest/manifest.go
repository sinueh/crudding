// Package manifest lê e grava o project.crud, que registra na raiz de cada
// projeto gerado a combinação usada (linguagem, framework, arquitetura...) e
// os endpoints registrados.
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

	"github.com/sinueh/crudding/internal/project"
)

const (
	FileName = "project.crud"
	Version  = 1
	// CustomArchitecture marca projetos que não seguem uma arquitetura do
	// crudding (ex.: templates criados com "crudding init").
	CustomArchitecture = "custom"
	// CommandsDir é a pasta, relativa à raiz do projeto, dos comandos do
	// projeto: cada <comando>.crud é uma receita de "crudding add <comando>" e
	// a pasta <comando>/ ao lado guarda os templates dela.
	CommandsDir = ".crudding/commands"
)

type Manifest struct {
	Version      int      `json:"version"`
	Name         string   `json:"name"`
	Language     string   `json:"language"`
	Runtime      string   `json:"runtime,omitempty"`
	Framework    string   `json:"framework"`
	Architecture string   `json:"architecture"`
	Endpoints    []string `json:"endpoints"`
	// TemplateEndpoint, quando preenchido, define como "crudding add/remove endpoint"
	// cria e remove recursos neste projeto, no lugar do layout da arquitetura.
	TemplateEndpoint   EndpointSpec        `json:"template_endpoint"`
	Database           string              `json:"database,omitempty"`
	Databases          []string            `json:"databases,omitempty"`
	ORM                string              `json:"orm,omitempty"`
	Auth               *AuthSpec           `json:"auth,omitempty"`
	ProtectedEndpoints []string            `json:"protected_endpoints,omitempty"`
	OwnerEndpoints     []string            `json:"owner_endpoints,omitempty"`
	EndpointRoles      map[string][]string `json:"endpoint_roles,omitempty"`
	// Vars são os dados próprios da arquitetura usados ao renderizar os
	// templates (ex.: {{.Class}}). Só existem no project.crud.tmpl.
	Vars map[string]any `json:"vars,omitempty"`
	// Template é o name do projeto-template que gerou este projeto.
	Template string `json:"template,omitempty"`
	// Commands registra cada execução de um comando do projeto
	// (.crudding/commands/<comando>.crud), para o "crudding remove <comando>"
	// saber o que desfazer.
	Commands []CommandRun `json:"commands,omitempty"`
	// Ignore, Directories e Files descrevem a estrutura do projeto, usada por
	// "crudding template": a geração e o "crudding init" listam as pastas e os
	// arquivos, menos o ignore.
	Ignore      []string `json:"ignore"`
	Directories []string `json:"directories"`
	Files       []string `json:"files"`
	// FileMappings indica a origem de cada arquivo do template se diferente do destino.
	FileMappings []FileMapping `json:"-"`
}

// FileMapping descreve a origem e o destino de um arquivo no template.
type FileMapping struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (m *Manifest) UnmarshalJSON(data []byte) error {
	type alias Manifest
	var aux struct {
		alias
		RawFiles       []json.RawMessage `json:"files"`
		LegacyEndpoint *EndpointSpec     `json:"endpoint,omitempty"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*m = Manifest(aux.alias)
	if !m.TemplateEndpoint.Defined() && aux.LegacyEndpoint != nil && aux.LegacyEndpoint.Defined() {
		m.TemplateEndpoint = *aux.LegacyEndpoint
	}
	m.Files = make([]string, len(aux.RawFiles))
	m.FileMappings = make([]FileMapping, len(aux.RawFiles))
	for i, raw := range aux.RawFiles {
		var str string
		if err := json.Unmarshal(raw, &str); err == nil {
			m.Files[i] = str
			m.FileMappings[i] = FileMapping{From: str, To: str}
			continue
		}
		var mapping FileMapping
		if err := json.Unmarshal(raw, &mapping); err == nil && (mapping.From != "" || mapping.To != "") {
			if mapping.To == "" {
				mapping.To = mapping.From
			}
			m.Files[i] = mapping.To
			m.FileMappings[i] = mapping
			continue
		}
		return fmt.Errorf("files[%d]: formato inválido", i)
	}
	m.normalize()
	return nil
}

// EndpointSpec descreve um endpoint de exemplo que já existe no projeto. O
// "add endpoint <nome>" copia Files trocando Name pelo nome novo e, em cada
// arquivo de Register, duplica as linhas que mencionam Name; o "remove
// endpoint" desfaz as duas coisas.
type EndpointSpec struct {
	Name     string   `json:"name"`     // endpoint de exemplo, em snake_case
	Files    []string `json:"files"`    // arquivos do exemplo, copiados com o nome trocado
	Register []string `json:"register"` // arquivos compartilhados (rotas, imports)
}

// Defined diz se o campo template_endpoint foi preenchido.
func (e EndpointSpec) Defined() bool {
	return e.Name != "" || len(e.Files) > 0 || len(e.Register) > 0
}

// CommandRun é uma execução de "crudding add <comando>" com um comando do
// projeto: o que foi criado e as linhas inseridas em arquivos existentes.
type CommandRun struct {
	Command string `json:"command"`
	// Name é o valor do argumento do tipo name (vazio se o comando não tem um).
	Name string            `json:"name,omitempty"`
	Args map[string]string `json:"args,omitempty"`
	// Files são os arquivos criados e Directories, as pastas criadas para eles.
	Files       []string `json:"files"`
	Directories []string `json:"directories,omitempty"`
	// Inserts são os blocos de linhas inseridos em arquivos que já existiam.
	Inserts []InsertedLines `json:"inserts,omitempty"`
	// Edited são os arquivos alterados por append/merge, que o remove não desfaz.
	Edited []string `json:"edited,omitempty"`
}

// InsertedLines é um bloco de linhas consecutivas inserido em Path.
type InsertedLines struct {
	Path  string   `json:"path"`
	Lines []string `json:"lines"`
}

// FindCommandRun devolve o índice da execução de command com o name dado (""
// para comandos sem argumento name), ou -1.
func (m Manifest) FindCommandRun(command, name string) int {
	return slices.IndexFunc(m.Commands, func(run CommandRun) bool { return run.Command == command && run.Name == name })
}

// AuthSpec registra as configurações do módulo de autenticação gerado.
type AuthSpec struct {
	Strategy             string   `json:"strategy"`
	UserEntity           string   `json:"user_entity,omitempty"`
	Roles                []string `json:"roles,omitempty"`
	HasRefresh           bool     `json:"has_refresh,omitempty"`
	Hasher               string   `json:"hasher,omitempty"`
	MiddlewareIdentifier string   `json:"middleware_identifier,omitempty"`
}

// Defined diz se o módulo de autenticação foi configurado.
func (a *AuthSpec) Defined() bool {
	return a != nil && a.Strategy != ""
}

func New(config project.Config, endpoints ...string) Manifest {
	eps := slices.Clone(endpoints)
	if eps == nil {
		eps = []string{}
	}
	var dbs []string
	if config.Database != "" {
		dbs = []string{config.Database}
	}
	return Manifest{
		Version:      Version,
		Name:         config.ProjectName,
		Language:     config.Language,
		Runtime:      config.Runtime,
		Framework:    config.Framework,
		Architecture: config.Architecture,
		Endpoints:    eps,
		Database:     config.Database,
		Databases:    dbs,
		ORM:          config.ORM,
	}
}

func (m *Manifest) AddEndpoint(name string) {
	if !slices.Contains(m.Endpoints, name) {
		m.Endpoints = append(m.Endpoints, name)
	}
}

func (m *Manifest) RemoveEndpoint(name string) bool {
	delete(m.EndpointRoles, name)
	if len(m.EndpointRoles) == 0 {
		m.EndpointRoles = nil
	}
	m.ProtectedEndpoints = slices.DeleteFunc(m.ProtectedEndpoints, func(s string) bool { return s == name })
	if len(m.ProtectedEndpoints) == 0 {
		m.ProtectedEndpoints = nil
	}
	m.OwnerEndpoints = slices.DeleteFunc(m.OwnerEndpoints, func(s string) bool { return s == name })
	if len(m.OwnerEndpoints) == 0 {
		m.OwnerEndpoints = nil
	}
	idx := slices.Index(m.Endpoints, name)
	if idx < 0 {
		return false
	}
	m.Endpoints = slices.Delete(m.Endpoints, idx, idx+1)
	return true
}

// HasAuth informa se o projeto possui autenticação configurada.
func (m Manifest) HasAuth() bool {
	return m.Auth != nil && m.Auth.Strategy != ""
}

// SetAuth configura ou atualiza o módulo de autenticação.
func (m *Manifest) SetAuth(spec AuthSpec) {
	if spec.Roles == nil {
		spec.Roles = []string{}
	}
	m.Auth = &spec
}

// IsProtectedEndpoint informa se o endpoint exige autenticação.
func (m Manifest) IsProtectedEndpoint(name string) bool {
	return slices.Contains(m.ProtectedEndpoints, name)
}

// IsOwnerEndpoint informa se o endpoint é filtrado pelo proprietário.
func (m Manifest) IsOwnerEndpoint(name string) bool {
	return slices.Contains(m.OwnerEndpoints, name)
}

// SetEndpointAuth grava as opções de proteção e proprietário para um endpoint.
func (m *Manifest) SetEndpointAuth(name string, protected bool, roles []string, owner bool) {
	if protected || len(roles) > 0 || owner {
		if !slices.Contains(m.ProtectedEndpoints, name) {
			m.ProtectedEndpoints = append(m.ProtectedEndpoints, name)
		}
	}
	if len(roles) > 0 {
		if m.EndpointRoles == nil {
			m.EndpointRoles = map[string][]string{}
		}
		m.EndpointRoles[name] = slices.Clone(roles)
	}
	if owner {
		if !slices.Contains(m.OwnerEndpoints, name) {
			m.OwnerEndpoints = append(m.OwnerEndpoints, name)
		}
	}
}

func (m Manifest) HasEndpoint(name string) bool {
	return slices.Contains(m.Endpoints, name)
}

func (m Manifest) Config() project.Config {
	return project.Config{
		ProjectName:  m.Name,
		Language:     m.Language,
		Runtime:      m.Runtime,
		Framework:    m.Framework,
		Architecture: m.Architecture,
		Database:     m.Database,
		ORM:          m.ORM,
	}
}

func (m Manifest) HasDatabase(name string) bool {
	if m.Database == name {
		return true
	}
	return slices.Contains(m.Databases, name)
}

func (m *Manifest) AddDatabase(name string) {
	if m.Database == "" {
		m.Database = name
	}
	if !slices.Contains(m.Databases, name) {
		m.Databases = append(m.Databases, name)
	}
}

// Stack descreve a combinação de forma legível, ex.: "python + fastapi + modular".
// Partes vazias (comuns em projetos de arquitetura custom) são omitidas.
func (m Manifest) Stack() string {
	language := m.Language
	if m.Runtime != "" {
		language += "/" + m.Runtime
	}
	databases := strings.Join(m.Databases, ", ")
	if databases == "" {
		databases = m.Database
	}
	parts := slices.DeleteFunc([]string{language, m.Framework, m.Architecture, databases, m.ORM}, func(part string) bool { return part == "" })
	return strings.Join(parts, " + ")
}

func Write(root string, m Manifest) error {
	m.normalize()
	content, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("codificar %s: %w", FileName, err)
	}
	if err := os.WriteFile(filepath.Join(root, FileName), append(content, '\n'), 0644); err != nil {
		return fmt.Errorf("gravar %s: %w", FileName, err)
	}
	return nil
}

func Read(path string) (Manifest, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("ler %s: %w", path, err)
	}
	return parse(content, path)
}

// ReadFS lê o project.crud na raiz de fsys (ex.: a pasta de um template).
func ReadFS(fsys fs.FS) (Manifest, error) {
	content, err := fs.ReadFile(fsys, FileName)
	if err != nil {
		return Manifest{}, fmt.Errorf("ler %s: %w", FileName, err)
	}
	return parse(content, FileName)
}

func parse(content []byte, label string) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(content, &m); err != nil {
		return Manifest{}, fmt.Errorf("%s inválido: %w", label, err)
	}
	if m.Version != Version {
		return Manifest{}, fmt.Errorf("%s: versão %d não suportada (esperado %d)", label, m.Version, Version)
	}
	m.normalize()
	return m, nil
}

// Parse decodifica os bytes do JSON em um Manifest.
func Parse(content []byte, label string) (Manifest, error) {
	return parse(content, label)
}

// normalize troca listas nil por vazias, para o project.crud sempre ter as
// mesmas chaves ("endpoints": [] em vez de null).
func (m *Manifest) normalize() {
	for _, list := range []*[]string{&m.Endpoints, &m.TemplateEndpoint.Files, &m.TemplateEndpoint.Register, &m.Ignore, &m.Directories, &m.Files} {
		if *list == nil {
			*list = []string{}
		}
	}
	if m.Auth != nil && m.Auth.Roles == nil {
		m.Auth.Roles = []string{}
	}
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
			return "", Manifest{}, fmt.Errorf("nenhum %s encontrado; rode o comando dentro de um projeto gerado pelo crudding", FileName)
		}
		dir = parent
	}
}
