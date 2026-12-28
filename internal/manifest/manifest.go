// Package manifest lê e grava o project.crud, que fica na raiz de cada projeto
// e registra a stack, onde cada tipo de arquivo mora (layout) e os comandos já
// executados.
package manifest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/patch"
)

const (
	FileName = "project.crud"
	// Version 3: os comandos ficam como foram digitados. Na 2, cada um trazia o
	// registro do que fez; ela é lida, e convertida ao gravar. A 1 (endpoints,
	// template_endpoint, files...) é de antes de o projeto ser descrito só pelos
	// comandos executados.
	Version = 3
	// CommandsDir é a pasta, relativa à raiz, das receitas do projeto.
	CommandsDir = ".crudding/commands"
	// LockFile diz o que cada comando criou e onde inseriu código, para o remove.
	LockFile = ".crudding/lock.json"
	// RunsDir guardou, por pouco tempo, o que hoje está no LockFile. É lida e apagada
	// ao gravar.
	RunsDir = ".crudding/runs"
	// UpdatesDir guarda o que o "crudding update" mudou, para o rollback. Fica fora
	// do git e dos templates.
	UpdatesDir = ".crudding/updates"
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
	// Template é de onde o projeto veio, para o "crudding update".
	Template *Template `json:"template,omitempty"`
	// Packs são os pacotes de comandos (crudding commands pull) usados pelo projeto,
	// pelo nome do pacote, para o "crudding update --pack".
	Packs map[string]Template `json:"packs,omitempty"`
	// Commands são as execuções de "crudding add", na ordem, incluindo as disparadas
	// por use. No project.crud, só as linhas (ver store.go).
	Commands []Run `json:"-"`
	// Lock são os registros lidos do LockFile, pela chave. command.Load os passa
	// para Commands.
	Lock map[string]Run `json:"-"`
	// Legacy diz que Commands já veio com os registros, de um projeto antigo.
	Legacy bool `json:"-"`
}

// Template é a versão do template, num repositório git, que o projeto segue.
type Template struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Path   string `json:"path,omitempty"` // subpasta do repositório
	Ref    string `json:"ref,omitempty"`  // tag ou branch; vazio = branch padrão
	Commit string `json:"commit"`
}

// Version é a versão para mostrar, ex.: "v2 (1a2b3c4d)".
func (t Template) Version() string {
	if t.Ref == "" {
		return fmt.Sprintf("%.8s", t.Commit)
	}
	return fmt.Sprintf("%s (%.8s)", t.Ref, t.Commit)
}

// Run é uma execução de "crudding add <command>": o que ela criou e mudou, para
// o "crudding remove" desfazer.
type Run struct {
	// Line é o comando como o usuário o digitou; vazia se outro o executou por use.
	Line string `json:"-"`
	// Err diz por que a receita não pôde ser usada (ex.: foi apagada).
	Err error `json:"-"`
	// Lost é quando, além disso, o LockFile não tem o comando: não há como saber o
	// que ele fez.
	Lost bool `json:"-"`
	// Replayed diz que o "crudding update" executou o comando de novo, numa versão
	// do template, porque o projeto o executou por conta própria.
	Replayed bool `json:"-"`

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
	Shared  []Shared `json:"-"`
	Inserts []Insert `json:"-"`
	// Merges são os valores acrescentados por merge em arquivos JSON.
	Merges []Merge `json:"merges,omitempty"`
	// Merged são os JSON em que algum valor foi trocado, que o remove não desfaz.
	Merged []string `json:"merged,omitempty"`
	Routes []string `json:"routes,omitempty"`
}

type Shared struct {
	Path string
	Mark string // do conteúdo inicial (ver NewShared)
}

// NewShared anota que rel nasceu com content.
func NewShared(rel, content string) Shared { return Shared{rel, contentMark(content)} }

// IsInitial diz se content é o conteúdo inicial do arquivo.
func (s Shared) IsInitial(content string) bool { return s.Mark == contentMark(content) }

func contentMark(content string) string {
	return patch.Mark(strings.Split(strings.TrimSpace(content), "\n")...)
}

// Insert são linhas colocadas em Path: Count linhas seguidas com o código Mark
// (patch.Mark). Com Each, é uma linha que vale sozinha (ex.: import, dependência) e
// pode ter mais de um dono.
type Insert struct {
	Path  string
	Count int
	Mark  string
	Each  bool
}

// NewInserts anota as linhas colocadas em rel: um bloco só ou, com each, uma a uma.
func NewInserts(rel string, lines []string, each bool) []Insert {
	if !each {
		return []Insert{{Path: rel, Count: len(lines), Mark: patch.Mark(lines...)}}
	}
	var inserts []Insert
	for _, line := range lines {
		inserts = append(inserts, Insert{Path: rel, Count: 1, Mark: patch.Mark(line), Each: true})
	}
	return inserts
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
			m, err := Read(dir)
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
