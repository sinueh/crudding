package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding"
	"github.com/sinueh/crudding/internal/manifest"
)

const (
	partialsDir = "_partials"
	// UserDirEnv troca a pasta dos pacotes de comandos do usuário.
	UserDirEnv = "CRUDDING_COMMANDS_DIR"
	// BuiltinLabel é a origem dos comandos que vêm no binário.
	BuiltinLabel = "crudding"
	// ProjectLabel é a origem dos comandos em .crudding/commands.
	ProjectLabel = "projeto"
)

// ErrUnknown marca os erros de comando que não existe em nenhuma origem.
var ErrUnknown = errors.New("comando não encontrado")

// source é uma pasta de comandos: <comando>.crud vale para qualquer projeto e
// <linguagem>/<comando>.crud, para os da linguagem.
type source struct {
	label string
	files fs.FS
}

// Catalog são as origens dos comandos, da maior para a menor prioridade: o
// projeto, os pacotes do usuário e o binário. Um comando do projeto substitui o
// de mesmo nome do binário, inclusive quando outro comando o usa.
type Catalog struct {
	sources []source
	close   []func() error
}

// UserDir é a pasta dos pacotes do usuário: ~/.crudding/commands/<pacote>/.
func UserDir() (string, error) {
	if dir := os.Getenv(UserDirEnv); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("localizar a pasta do usuário: %w", err)
	}
	return filepath.Join(home, ".crudding", "commands"), nil
}

// OpenCatalog abre as origens para o projeto em root ("" fora de um projeto).
// As pastas em disco são lidas por um os.Root, então symlinks não saem delas.
func OpenCatalog(root string) (*Catalog, error) {
	return OpenCatalogWithPacks(root, nil)
}

// OpenCatalogWithPacks é o OpenCatalog substituindo (ou acrescentando) as pastas
// dos pacotes citados em overrides (nome -> pasta, ou pasta com .crudding/commands).
func OpenCatalogWithPacks(root string, overrides map[string]string) (*Catalog, error) {
	catalog := &Catalog{}
	add := func(label, dir string) error {
		opened, err := os.OpenRoot(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("abrir %s: %w", dir, err)
		}
		catalog.sources = append(catalog.sources, source{label: label, files: opened.FS()})
		catalog.close = append(catalog.close, opened.Close)
		return nil
	}
	packDir := func(dir string) string {
		if inner := filepath.Join(dir, filepath.FromSlash(manifest.CommandsDir)); isDir(inner) {
			return inner
		}
		return dir
	}
	if root != "" {
		if err := add(ProjectLabel, filepath.Join(root, filepath.FromSlash(manifest.CommandsDir))); err != nil {
			return nil, err
		}
	}
	userDir, err := UserDir()
	if err != nil {
		return nil, err
	}
	packs, err := os.ReadDir(userDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ler %s: %w", userDir, err)
	}
	seen := map[string]bool{}
	for _, pack := range packs {
		if pack.IsDir() && !strings.HasPrefix(pack.Name(), ".") {
			dir := filepath.Join(userDir, pack.Name())
			if override, ok := overrides[pack.Name()]; ok {
				dir = packDir(override)
			}
			if err := add(pack.Name(), dir); err != nil {
				return nil, err
			}
			seen[pack.Name()] = true
		}
	}
	for _, name := range sortedKeys(overrides) {
		if !seen[name] {
			if err := add(name, packDir(overrides[name])); err != nil {
				return nil, err
			}
		}
	}
	builtin, err := fs.Sub(crudding.Commands, "commands")
	if err != nil {
		return nil, err
	}
	catalog.sources = append(catalog.sources, source{label: BuiltinLabel, files: builtin})
	return catalog, nil
}

func (c *Catalog) Close() {
	for _, closeSource := range c.close {
		_ = closeSource()
	}
}

// find devolve a origem e o caminho (sem extensão) da receita name compatível
// com language. Uma receita de prioridade maior com "languages" incompatível é
// pulada para não sombrear outra fonte (ex.: builtin) da linguagem do projeto.
func (c *Catalog) find(language, name string) (source, string, bool) {
	var fallbackSrc source
	var fallbackBase string
	for _, src := range c.sources {
		for _, dir := range languageDirs(language) {
			base := path.Join(dir, name)
			if info, err := fs.Stat(src.files, base+Ext); err != nil || info.IsDir() {
				continue
			}
			if language != "" {
				if content, err := fs.ReadFile(src.files, base+Ext); err == nil {
					if recipe, err := parseRecipe(name, content); err == nil && len(recipe.Languages) > 0 && !slices.Contains(recipe.Languages, language) {
						if fallbackBase == "" {
							fallbackSrc, fallbackBase = src, base
						}
						continue
					}
				}
			}
			return src, base, true
		}
	}
	if fallbackBase != "" {
		return fallbackSrc, fallbackBase, true
	}
	return source{}, "", false
}

func languageDirs(language string) []string {
	if language == "" {
		return []string{"."}
	}
	return []string{language, "."}
}

// SourceOf devolve o nome da origem de name (ProjectLabel, BuiltinLabel ou o
// nome do pacote), se existir.
func (c *Catalog) SourceOf(language, name string) (string, bool) {
	src, _, ok := c.find(language, name)
	return src.label, ok
}

// Load lê e valida a receita name para a linguagem do projeto.
func (c *Catalog) Load(language, name string) (Recipe, error) {
	if !namePattern.MatchString(name) {
		return Recipe{}, fmt.Errorf("nome de comando inválido %q: use letras minúsculas, números e hífens (ex.: worker, cron-job)", name)
	}
	src, base, ok := c.find(language, name)
	if !ok {
		return Recipe{}, c.unknown(language, name)
	}
	label := fmt.Sprintf("%s%s (%s)", base, Ext, src.label)
	content, err := fs.ReadFile(src.files, base+Ext)
	if err != nil {
		return Recipe{}, fmt.Errorf("ler %s: %w", label, err)
	}
	recipe, err := parseRecipe(name, content)
	if err != nil {
		return Recipe{}, fmt.Errorf("%s: %w", label, err)
	}
	recipe.source = src.label
	if language != "" && len(recipe.Languages) > 0 && !slices.Contains(recipe.Languages, language) {
		return Recipe{}, errOtherLanguage{name, language, recipe.Languages}
	}
	if recipe.templates, err = fs.Sub(src.files, base); err != nil {
		return Recipe{}, err
	}
	for _, other := range slices.Backward(c.sources) {
		for _, dir := range slices.Backward(languageDirs(language)) {
			partials := path.Join(dir, partialsDir)
			if matches, _ := fs.Glob(other.files, path.Join(partials, "*.tmpl")); len(matches) > 0 {
				sub, err := fs.Sub(other.files, partials)
				if err != nil {
					return Recipe{}, err
				}
				recipe.partials = append(recipe.partials, sub)
			}
		}
	}
	return recipe, nil
}

// unknown explica por que name não existe: só em outra linguagem ou em nenhuma.
func (c *Catalog) unknown(language, name string) error {
	var others []string
	for _, stack := range Stacks() {
		if _, _, ok := c.find(stack.Name, name); ok {
			others = append(others, stack.Name)
		}
	}
	if len(others) > 0 && language != "" {
		return errOtherLanguage{name, language, others}
	}
	return fmt.Errorf("%w: %s; veja os disponíveis com: crudding commands", ErrUnknown, name)
}

// errOtherLanguage é um comando que só existe para outras linguagens.
type errOtherLanguage struct {
	name, language string
	others         []string
}

func (e errOtherLanguage) Error() string {
	return fmt.Sprintf("o comando %q não existe para %s (só para: %s)", e.name, e.language, strings.Join(e.others, ", "))
}

// Entry é um comando disponível, para a listagem. Err diz por que uma receita
// não pode ser usada.
type Entry struct {
	Recipe
	Source string
	Err    error
}

// List devolve os comandos disponíveis para a linguagem, em ordem alfabética.
func (c *Catalog) List(language string) ([]Entry, error) {
	found := map[string]bool{}
	for _, src := range c.sources {
		for _, dir := range languageDirs(language) {
			files, err := fs.Glob(src.files, path.Join(dir, "*"+Ext))
			if err != nil {
				return nil, err
			}
			for _, file := range files {
				found[strings.TrimSuffix(path.Base(file), Ext)] = true
			}
		}
	}
	var entries []Entry
	for _, name := range sortedKeys(found) {
		src, _, _ := c.find(language, name)
		recipe, err := c.Load(language, name)
		if errors.As(err, new(errOtherLanguage)) {
			continue
		}
		recipe.Name = name
		entries = append(entries, Entry{Recipe: recipe, Source: src.label, Err: err})
	}
	return entries, nil
}

// Copy copia a receita name e os templates dela para .crudding/commands do
// projeto em root, para ser editada. Devolve os caminhos criados.
func (c *Catalog) Copy(root, language, name string) ([]string, error) {
	src, base, ok := c.find(language, name)
	if !ok {
		return nil, c.unknown(language, name)
	}
	if src.label == ProjectLabel {
		return nil, fmt.Errorf("o comando %s já está em %s", name, manifest.CommandsDir)
	}
	dest := filepath.Join(root, filepath.FromSlash(manifest.CommandsDir))
	if _, err := os.Lstat(filepath.Join(dest, name)); err == nil {
		return nil, fmt.Errorf("%s/%s já existe", manifest.CommandsDir, name)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, fmt.Errorf("criar %s: %w", manifest.CommandsDir, err)
	}
	var created []string
	write := func(file, rel string) error {
		content, err := fs.ReadFile(src.files, file)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		created = append(created, path.Join(manifest.CommandsDir, rel))
		return os.WriteFile(target, content, 0o644)
	}
	if err := write(base+Ext, name+Ext); err != nil {
		return nil, fmt.Errorf("copiar %s: %w", name, err)
	}
	if _, err := fs.Stat(src.files, base); err != nil {
		return created, nil // receita sem templates
	}
	err := fs.WalkDir(src.files, base, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		return write(file, name+strings.TrimPrefix(file, base))
	})
	if err != nil {
		return nil, fmt.Errorf("copiar %s: %w", name, err)
	}
	return created, nil
}

// Stack descreve uma linguagem suportada por "crudding new", lida do stack.json
// dela: é a fonte das opções do menu, da validação e dos testes.
type Stack struct {
	Name       string   `json:"-"`
	Label      string   `json:"label"`
	Runtimes   []string `json:"runtimes"`
	Frameworks []string `json:"frameworks"`
	ORMs       []string `json:"orms"`
	// Layouts são as arquiteturas: onde cada comando grava seus arquivos.
	Layouts map[string]map[string]string `json:"layouts"`
}

// Architectures lista as arquiteturas, da mais simples para a mais elaborada.
func (s Stack) Architectures() []string {
	order := []string{"flat", "layered", "modular", "hexagonal", "clean_arch"}
	names := sortedKeys(s.Layouts)
	slices.SortStableFunc(names, func(a, b string) int {
		rank := func(name string) int {
			if index := slices.Index(order, name); index >= 0 {
				return index
			}
			return len(order)
		}
		return rank(a) - rank(b)
	})
	return names
}

var stacks = loadStacks()

func loadStacks() []Stack {
	files, err := fs.Glob(crudding.Commands, "commands/*/stack.json")
	if err != nil {
		panic(err)
	}
	var loaded []Stack
	for _, file := range files {
		content, err := crudding.Commands.ReadFile(file)
		if err != nil {
			panic(err)
		}
		stack := Stack{Name: path.Base(path.Dir(file))}
		if err := json.Unmarshal(content, &stack); err != nil {
			panic(fmt.Sprintf("%s: %v", file, err)) // arquivo embutido: erro de quem compilou
		}
		loaded = append(loaded, stack)
	}
	return loaded
}

// Stacks devolve as linguagens suportadas, em ordem alfabética.
func Stacks() []Stack { return slices.Clone(stacks) }

func LookupStack(name string) (Stack, bool) {
	index := slices.IndexFunc(stacks, func(stack Stack) bool { return stack.Name == name })
	if index < 0 {
		return Stack{}, false
	}
	return stacks[index], true
}

// Combinations são todas as stacks que "crudding new" aceita, sem nome.
func Combinations() []Config {
	var all []Config
	for _, stack := range stacks {
		runtimes := stack.Runtimes
		if len(runtimes) == 0 {
			runtimes = []string{""}
		}
		for _, runtime := range runtimes {
			for _, framework := range stack.Frameworks {
				for _, architecture := range stack.Architectures() {
					all = append(all, Config{Language: stack.Name, Runtime: runtime, Framework: framework, Architecture: architecture})
				}
			}
		}
	}
	return all
}
