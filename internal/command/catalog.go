package command

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/remote"
)

const (
	partialsDir = "_partials"
	// UserDirEnv troca a pasta dos pacotes de comandos do usuário.
	UserDirEnv = "CRUDDING_COMMANDS_DIR"
	// DefaultPackPrefix é o prefixo dos pacotes oficiais por linguagem
	// (crudding-go, crudding-python, crudding-node...).
	DefaultPackPrefix = "crudding-"
	// BuiltinLabel é a origem usada quando DefaultDirEnv aponta para uma pasta
	// local unificada (formato commands/).
	BuiltinLabel = "crudding"
	// DefaultRepoBaseURL é o prefixo dos repositórios git oficiais:
	// <base>-go.git, <base>-python.git, <base>-node.git.
	DefaultRepoBaseURL = "https://github.com/crudding/crudding-web"
	// DefaultRepoBaseEnv troca o prefixo dos repositórios oficiais (use "off"
	// para desabilitar o download automático).
	DefaultRepoBaseEnv = "CRUDDING_COMMANDS_REPO_BASE"
	// DefaultReposEnv aceita um JSON mapeando linguagem ou nome de pacote
	// ("go", "crudding-go", "rust"...) para URL ou {"url","ref","path"}.
	DefaultReposEnv = "CRUDDING_COMMANDS_REPOS"
	// DefaultRefEnv troca a branch ou tag usada ao baixar repositórios oficiais.
	DefaultRefEnv = "CRUDDING_COMMANDS_REF"
	// DefaultDirEnv aponta diretamente para uma pasta local no formato commands/
	// (sem git clone), útil em desenvolvimento, testes e uso offline.
	DefaultDirEnv = "CRUDDING_DEFAULT_COMMANDS_DIR"
	// ProjectLabel é a origem dos comandos em .crudding/commands.
	ProjectLabel = "projeto"
)

// allLanguages pede todas as linguagens oficiais ao abrir o catálogo.
const allLanguages = "*"

var (
	defaultLanguages = []string{"go", "node", "python"}
	defaultPackMu    sync.Mutex
)

// ErrUnknown marca os erros de comando que não existe em nenhuma origem.
var ErrUnknown = errors.New("comando não encontrado")

// source é uma pasta de comandos. Quando language != "", a raiz inteira da pasta
// pertence só àquela linguagem (ex.: crudding-go com stack.json e base.crud na
// raiz); senão, <comando>.crud vale para qualquer linguagem e
// <linguagem>/<comando>.crud, para a linguagem indicada.
type source struct {
	label    string
	language string
	files    fs.FS
}

// Catalog são as origens dos comandos, da maior para a menor prioridade: o
// projeto, os pacotes do usuário e o pacote oficial da linguagem
// (crudding-<lang>, autocontido). Um comando de prioridade maior substitui o de
// menor prioridade, inclusive quando outro comando o usa.
type Catalog struct {
	sources    []source
	close      []func() error
	stacks     []Stack
	defaultErr error
}

// OfficialPackName devolve o nome do pacote oficial de language ("crudding-<lang>"),
// ou "" se language estiver vazio.
func OfficialPackName(language string) string {
	language = strings.TrimSpace(language)
	if language == "" {
		return ""
	}
	if strings.HasPrefix(language, DefaultPackPrefix) {
		return language
	}
	return DefaultPackPrefix + language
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

func autoPullDisabled() bool {
	v := strings.TrimSpace(os.Getenv(DefaultRepoBaseEnv))
	return strings.EqualFold(v, "off") || strings.EqualFold(v, "none")
}

// officialRepos resolve o registro de pacotes oficiais (nome -> Remote) e a
// lista ordenada de linguagens conhecidas a partir dos padrões e das env vars.
func officialRepos() (map[string]remote.Remote, []string, error) {
	repos := map[string]remote.Remote{}
	langSet := map[string]bool{}
	ref := strings.TrimSpace(os.Getenv(DefaultRefEnv))

	if !autoPullDisabled() {
		base := strings.TrimRight(strings.TrimSpace(os.Getenv(DefaultRepoBaseEnv)), "/")
		if base == "" {
			base = DefaultRepoBaseURL
		}
		for _, lang := range defaultLanguages {
			repos[OfficialPackName(lang)] = remote.Remote{URL: buildOfficialRepoURL(base, lang), Ref: ref}
			langSet[lang] = true
		}
	}

	if raw := strings.TrimSpace(os.Getenv(DefaultReposEnv)); raw != "" {
		var entries map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &entries); err != nil {
			return nil, nil, fmt.Errorf("%s inválido: %w", DefaultReposEnv, err)
		}
		for key, payload := range entries {
			packName, lang, err := parseOfficialRepoKey(key)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", DefaultReposEnv, err)
			}
			origin, err := parseOfficialRepoValue(payload, ref)
			if err != nil {
				return nil, nil, fmt.Errorf("%s[%q]: %w", DefaultReposEnv, key, err)
			}
			if origin.URL == "" {
				delete(repos, packName)
				if lang != "" {
					delete(langSet, lang)
				}
				continue
			}
			repos[packName] = origin
			if lang != "" {
				langSet[lang] = true
			}
		}
	}

	langs := sortedKeys(langSet)
	return repos, langs, nil
}

func buildOfficialRepoURL(base, suffix string) string {
	base = strings.TrimSuffix(base, ".git")
	candidate := base + "-" + suffix
	// Para repositórios locais (caminho ou file://), aceita a pasta sem ".git"
	// quando ela existe assim no disco.
	if local, ok := strings.CutPrefix(candidate, "file://"); ok {
		if isDir(local) && !isDir(local+".git") {
			return candidate
		}
	} else if !strings.Contains(base, "://") && !strings.Contains(base, "@") {
		if isDir(candidate) && !isDir(candidate+".git") {
			return candidate
		}
	}
	return candidate + ".git"
}

func parseOfficialRepoKey(key string) (packName, lang string, err error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", errors.New("chave vazia")
	}
	lang = strings.TrimPrefix(key, DefaultPackPrefix)
	if !namePattern.MatchString(lang) {
		return "", "", fmt.Errorf("linguagem/pacote inválido %q", key)
	}
	return DefaultPackPrefix + lang, lang, nil
}

func parseOfficialRepoValue(payload json.RawMessage, defaultRef string) (remote.Remote, error) {
	var url string
	if err := json.Unmarshal(payload, &url); err == nil {
		return remote.Remote{URL: strings.TrimSpace(url), Ref: defaultRef}, nil
	}
	var spec struct {
		URL  string `json:"url"`
		Ref  string `json:"ref"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(payload, &spec); err != nil {
		return remote.Remote{}, fmt.Errorf("esperada URL string ou objeto {url, ref, path}: %w", err)
	}
	ref := strings.TrimSpace(spec.Ref)
	if ref == "" {
		ref = defaultRef
	}
	return remote.Remote{URL: strings.TrimSpace(spec.URL), Ref: ref, Path: strings.TrimSpace(spec.Path)}, nil
}

// IsOfficialPack diz se label é o pacote local padrão ou um dos pacotes oficiais
// por linguagem (crudding-go, crudding-python, crudding-node, etc.).
func IsOfficialPack(label string) bool {
	if label == BuiltinLabel {
		return true
	}
	repos, _, err := officialRepos()
	if err == nil {
		if _, ok := repos[label]; ok {
			return true
		}
	}
	if lang, ok := strings.CutPrefix(label, DefaultPackPrefix); ok && slices.Contains(defaultLanguages, lang) {
		return true
	}
	return false
}

// KnownLanguages lista as linguagens conhecidas (oficiais registradas e stacks
// já presentes em disco) sem disparar nenhum download.
func KnownLanguages() []string {
	seen := map[string]bool{}
	if _, langs, err := officialRepos(); err == nil {
		for _, lang := range langs {
			seen[lang] = true
		}
	}
	for lang := range diskStacks() {
		seen[lang] = true
	}
	return sortedKeys(seen)
}

func ensureOfficialPack(userDir, name string, origin remote.Remote) (string, error) {
	target := filepath.Join(userDir, name)
	if isDir(target) {
		return target, nil
	}
	defaultPackMu.Lock()
	defer defaultPackMu.Unlock()
	if isDir(target) {
		return target, nil
	}
	if _, err := Pull(origin, name); err != nil {
		return "", fmt.Errorf("baixar pacote oficial %s (%s): %w (configure %s, %s ou %s)", name, origin.Public(), err, DefaultRepoBaseEnv, DefaultReposEnv, DefaultDirEnv)
	}
	return target, nil
}

// OpenCatalog abre as origens para o projeto em root ("" fora de um projeto).
// Dentro de um projeto, baixa sob demanda apenas o pacote oficial da linguagem
// do projeto. Fora de um projeto, carrega todas as linguagens oficiais.
func OpenCatalog(root string) (*Catalog, error) {
	return OpenCatalogWithPacks(root, nil)
}

// OpenCatalogFor abre o catálogo sob demanda para a linguagem indicada ("" não
// baixa nenhum pacote oficial; "*" carrega todas as linguagens oficiais).
func OpenCatalogFor(root, language string) (*Catalog, error) {
	return OpenCatalogForWithPacks(root, language, nil)
}

// OpenInstalledCatalog abre o projeto e todos os pacotes já presentes em disco
// (incluindo DefaultDirEnv), sem disparar nenhum download remoto.
func OpenInstalledCatalog(root string) (*Catalog, error) {
	return openCatalog(root, "", nil, false)
}

// OpenCatalogWithPacks é o OpenCatalog substituindo (ou acrescentando) as pastas
// dos pacotes citados em overrides (nome -> pasta, ou pasta com .crudding/commands).
func OpenCatalogWithPacks(root string, overrides map[string]string) (*Catalog, error) {
	language := allLanguages
	if root != "" {
		if m, err := manifest.Read(root); err == nil {
			language = m.Language
		}
	}
	return OpenCatalogForWithPacks(root, language, overrides)
}

// OpenCatalogForWithPacks é o OpenCatalogWithPacks restrito à linguagem indicada
// (evitando baixar pacotes oficiais de outras linguagens).
func OpenCatalogForWithPacks(root, language string, overrides map[string]string) (*Catalog, error) {
	return openCatalog(root, language, overrides, true)
}

func openCatalog(root, language string, overrides map[string]string, allowAutoPull bool) (_ *Catalog, err error) {
	catalog := &Catalog{}
	defer func() {
		if err != nil {
			catalog.Close()
		}
	}()
	add := func(label, dir string) error {
		opened, err := os.OpenRoot(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("abrir %s: %w", dir, err)
		}
		src := source{label: label, files: opened.FS()}
		if label != ProjectLabel {
			src.language = detectSourceLanguage(src.files, label)
		}
		catalog.sources = append(catalog.sources, src)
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
	repos, langs, err := officialRepos()
	if err != nil {
		return nil, err
	}
	isOfficial := func(name string) bool {
		if name == BuiltinLabel {
			return true
		}
		if _, ok := repos[name]; ok {
			return true
		}
		if lang, ok := strings.CutPrefix(name, DefaultPackPrefix); ok && slices.Contains(defaultLanguages, lang) {
			return true
		}
		return false
	}

	packs, err := os.ReadDir(userDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ler %s: %w", userDir, err)
	}

	// 1. Pacotes do usuário (sempre acima dos pacotes oficiais).
	seen := map[string]bool{}
	var installedOfficialLangs []string
	for _, pack := range packs {
		name := pack.Name()
		if !pack.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if isOfficial(name) {
			if name != BuiltinLabel {
				installedOfficialLangs = append(installedOfficialLangs, name)
			}
			continue
		}
		dir := filepath.Join(userDir, name)
		if override, ok := overrides[name]; ok {
			dir = packDir(override)
		}
		if err := add(name, dir); err != nil {
			return nil, err
		}
		seen[name] = true
	}
	for _, name := range sortedKeys(overrides) {
		if isOfficial(name) || seen[name] {
			continue
		}
		if err := add(name, packDir(overrides[name])); err != nil {
			return nil, err
		}
	}

	// 2. Pacotes oficiais: pasta local unificada (DefaultDirEnv) ou pacotes
	// remotos autocontidos por linguagem (crudding-<lang>).
	hasOfficialOverride := false
	for name := range overrides {
		if isOfficial(name) {
			hasOfficialOverride = true
			break
		}
	}
	if override, ok := overrides[BuiltinLabel]; ok {
		if err := add(BuiltinLabel, packDir(override)); err != nil {
			return nil, err
		}
	} else if dir := strings.TrimSpace(os.Getenv(DefaultDirEnv)); dir != "" && !hasOfficialOverride {
		if !isDir(dir) {
			return nil, fmt.Errorf("%s=%q não é uma pasta existente", DefaultDirEnv, dir)
		}
		if err := add(BuiltinLabel, packDir(dir)); err != nil {
			return nil, err
		}
	} else {
		var wantedLangPacks []string
		addWanted := func(name string) {
			if name != "" && !slices.Contains(wantedLangPacks, name) {
				wantedLangPacks = append(wantedLangPacks, name)
			}
		}
		switch {
		case !allowAutoPull:
			for _, name := range installedOfficialLangs {
				addWanted(name)
			}
		case language == allLanguages:
			for _, lang := range langs {
				addWanted(OfficialPackName(lang))
			}
			for _, name := range installedOfficialLangs {
				addWanted(name)
			}
		case language != "":
			addWanted(OfficialPackName(language))
		}
		for _, name := range sortedKeys(overrides) {
			if isOfficial(name) && name != BuiltinLabel {
				addWanted(name)
			}
		}
		slices.Sort(wantedLangPacks)

		var pullErrs []error
		loadOfficial := func(packName string) error {
			if override, ok := overrides[packName]; ok {
				return add(packName, packDir(override))
			}
			localDir := filepath.Join(userDir, packName)
			if isDir(localDir) {
				return add(packName, packDir(localDir))
			}
			if !allowAutoPull {
				return nil
			}
			origin, ok := repos[packName]
			if !ok {
				return nil
			}
			pulledDir, pullErr := ensureOfficialPack(userDir, packName, origin)
			if pullErr != nil {
				pullErrs = append(pullErrs, pullErr)
				return nil
			}
			return add(packName, packDir(pulledDir))
		}

		for _, packName := range wantedLangPacks {
			if err := loadOfficial(packName); err != nil {
				return nil, err
			}
		}
		if len(pullErrs) > 0 {
			joined := errors.Join(pullErrs...)
			if len(catalog.sources) == 0 {
				return nil, joined
			}
			catalog.defaultErr = joined
		}
	}

	stacks, err := loadStacksFrom(catalog.sources)
	if err != nil {
		return nil, err
	}
	catalog.stacks = stacks
	return catalog, nil
}

// detectSourceLanguage identifica se a fonte é um pacote de linguagem única
// (possui stack.json na raiz). Nesse caso, os comandos na raiz da fonte valem
// apenas para essa linguagem.
func detectSourceLanguage(files fs.FS, label string) string {
	content, err := fs.ReadFile(files, "stack.json")
	if err != nil {
		return ""
	}
	var stack Stack
	if err := json.Unmarshal(content, &stack); err != nil {
		return ""
	}
	return resolveRootStackName(stack, label)
}

func resolveRootStackName(stack Stack, label string) string {
	if name := strings.TrimSpace(stack.Name); namePattern.MatchString(name) {
		return name
	}
	if lang, ok := strings.CutPrefix(label, DefaultPackPrefix); ok && namePattern.MatchString(lang) {
		return lang
	}
	if lower := strings.ToLower(strings.TrimSpace(stack.Label)); namePattern.MatchString(lower) {
		return lower
	}
	return ""
}

// DefaultErr devolve o erro de download de pacotes oficiais quando o catálogo
// pôde abrir com outras fontes locais (projeto ou outros pacotes).
func (c *Catalog) DefaultErr() error { return c.defaultErr }

func (c *Catalog) Close() {
	for _, closeSource := range c.close {
		_ = closeSource()
	}
}

// sourceDirs devolve as subpastas de src aplicáveis à linguagem pedida, ou nil
// quando src é de outra linguagem específica.
func sourceDirs(src source, language string) []string {
	if src.language != "" {
		if language != src.language {
			return nil
		}
		return []string{"."}
	}
	return languageDirs(language)
}

// find devolve a origem e o caminho (sem extensão) da receita name compatível
// com language. Uma receita de prioridade maior com "languages" incompatível é
// pulada para não sombrear outra fonte (ex.: oficial) da linguagem do projeto.
func (c *Catalog) find(language, name string) (source, string, bool) {
	var fallbackSrc source
	var fallbackBase string
	for _, src := range c.sources {
		for _, dir := range sourceDirs(src, language) {
			base := path.Join(dir, name)
			if info, err := fs.Stat(src.files, base+Ext); err != nil || info.IsDir() {
				continue
			}
			if content, err := fs.ReadFile(src.files, base+Ext); err == nil {
				if recipe, err := parseRecipe(name, content); err == nil && len(recipe.Languages) > 0 && !slices.Contains(recipe.Languages, language) {
					if fallbackBase == "" {
						fallbackSrc, fallbackBase = src, base
					}
					continue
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

// SourceOf devolve o nome da origem de name (ProjectLabel, nome do pacote
// oficial ou nome do pacote do usuário), se existir.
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
	if len(recipe.Languages) > 0 && !slices.Contains(recipe.Languages, language) {
		return Recipe{}, errOtherLanguage{name, language, recipe.Languages}
	}
	if recipe.templates, err = fs.Sub(src.files, base); err != nil {
		return Recipe{}, err
	}
	for _, other := range slices.Backward(c.sources) {
		dirs := sourceDirs(other, language)
		for _, dir := range slices.Backward(dirs) {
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
	for _, stack := range c.Stacks() {
		if _, _, ok := c.find(stack.Name, name); ok {
			others = append(others, stack.Name)
		}
	}
	if len(others) > 0 {
		return errOtherLanguage{name, language, others}
	}
	if c.defaultErr != nil {
		return fmt.Errorf("%w: %s (o pacote padrão também não pôde ser baixado: %v)", ErrUnknown, name, c.defaultErr)
	}
	return fmt.Errorf("%w: %s; veja os disponíveis com: crudding commands", ErrUnknown, name)
}

// errOtherLanguage é um comando que só existe para outras linguagens.
type errOtherLanguage struct {
	name, language string
	others         []string
}

func (e errOtherLanguage) Error() string {
	if e.language == "" {
		return fmt.Sprintf("o comando %q exige uma linguagem definida no project.crud (disponível para: %s)", e.name, strings.Join(e.others, ", "))
	}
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
		for _, dir := range sourceDirs(src, language) {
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
	Name          string            `json:"name,omitempty"`
	Label         string            `json:"label"`
	Runtimes      []string          `json:"runtimes"`
	Frameworks    []string          `json:"frameworks"`
	ORMs          []string          `json:"orms"`
	Databases     []string          `json:"databases,omitempty"`
	MigrationsDir string            `json:"migrations_dir,omitempty"`
	Lockfiles     map[string]string `json:"lockfiles,omitempty"`
	Ignore        []string          `json:"ignore,omitempty"`
	ReservedNames []string          `json:"reserved_names,omitempty"`
	// Layouts são as arquiteturas: onde cada comando grava seus arquivos.
	Layouts map[string]map[string]string `json:"layouts"`
	// Fields permite configurar campos tipados (tipos, case, palavras
	// reservadas e placeholders SQL) declarativamente para qualquer linguagem.
	Fields *FieldsConfig `json:"fields,omitempty"`
}

// DefaultMigrationsDir é a pasta padrão das migrações SQL.
const DefaultMigrationsDir = "migrations"

// MigrationsDirFor devolve a pasta de migrações do projeto: a chave "migrations"
// do layout (quando definida), senão "migrations_dir" do stack.json, senão "migrations".
func MigrationsDirFor(catalog *Catalog, m manifest.Manifest) string {
	if raw := strings.TrimSpace(m.Layout["migrations"]); raw != "" {
		dir := raw
		if strings.Contains(dir, "{{") {
			dir = path.Dir(dir)
		}
		dir = strings.TrimSuffix(path.Clean(filepath.ToSlash(dir)), "/")
		if dir != "" && dir != "." && !strings.HasPrefix(dir, "/") && !strings.HasPrefix(dir, "..") {
			return dir
		}
	}
	if catalog != nil && m.Language != "" {
		if stack, ok := catalog.LookupStack(m.Language); ok && stack.MigrationsDir != "" {
			return stack.MigrationsDir
		}
	}
	return DefaultMigrationsDir
}

// StackFor carrega a definição de stack de language instalada em root ou nos
// pacotes locais, sem disparar downloads remotos.
func StackFor(root, language string) (Stack, bool) {
	if language == "" {
		return Stack{}, false
	}
	catalog, err := OpenInstalledCatalog(root)
	if err != nil {
		return Stack{}, false
	}
	defer catalog.Close()
	return catalog.LookupStack(language)
}

// FieldsConfig configura o suporte a argumentos do tipo "fields" em um
// stack.json, dispensando código Go específico da linguagem no binário.
type FieldsConfig struct {
	Types          map[string]string `json:"types,omitempty"`
	UserType       string            `json:"user_type,omitempty"`
	FieldCase      string            `json:"field_case,omitempty"`
	Initialisms    map[string]string `json:"initialisms,omitempty"`
	Keywords       []string          `json:"keywords,omitempty"`
	ReservedFields []string          `json:"reserved_fields,omitempty"`
	Clashes        []string          `json:"clashes,omitempty"`
	Placeholder    map[string]string `json:"placeholder,omitempty"`
	StringLiteral  string            `json:"string_literal,omitempty"`
	DateAsText     bool              `json:"date_as_text,omitempty"`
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

func parseStack(content []byte) (Stack, error) {
	var stack Stack
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&stack); err != nil {
		if strings.Contains(err.Error(), `unknown field "language"`) {
			return Stack{}, fmt.Errorf("campo desconhecido \"language\"; use \"name\" para identificar a linguagem (ex.: \"name\": \"java\")")
		}
		return Stack{}, err
	}
	if stack.Name != "" && !namePattern.MatchString(stack.Name) {
		return Stack{}, fmt.Errorf("nome de linguagem inválido %q (use letras minúsculas, números e hífens)", stack.Name)
	}
	if stack.MigrationsDir != "" {
		cleaned := strings.TrimSuffix(path.Clean(filepath.ToSlash(strings.TrimSpace(stack.MigrationsDir))), "/")
		if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "..") {
			return Stack{}, fmt.Errorf("migrations_dir inválido %q (informe um caminho relativo dentro do projeto)", stack.MigrationsDir)
		}
		stack.MigrationsDir = cleaned
	}
	if err := validateFieldsConfig(stack.Fields); err != nil {
		return Stack{}, err
	}
	return stack, nil
}

func loadStacksFrom(sources []source) ([]Stack, error) {
	seen := map[string]bool{}
	var loaded []Stack
	addStack := func(file, lang string, content []byte, label string) error {
		stack, err := parseStack(content)
		if err != nil {
			return fmt.Errorf("%s (%s): %w", file, label, err)
		}
		if lang == "" {
			lang = resolveRootStackName(stack, label)
		} else if stack.Name != "" && namePattern.MatchString(stack.Name) {
			lang = stack.Name
		}
		if lang == "" || !namePattern.MatchString(lang) {
			return fmt.Errorf("%s (%s): falta \"name\" (nome da linguagem, ex.: \"java\")", file, label)
		}
		if seen[lang] {
			return nil
		}
		stack.Name = lang
		if stack.Label == "" {
			stack.Label = stack.Name
		}
		seen[lang] = true
		loaded = append(loaded, stack)
		return nil
	}
	for _, src := range sources {
		if content, err := fs.ReadFile(src.files, "stack.json"); err == nil {
			if err := addStack("stack.json", src.language, content, src.label); err != nil {
				return nil, err
			}
		}
		files, err := fs.Glob(src.files, "*/stack.json")
		if err != nil {
			continue
		}
		for _, file := range files {
			lang := path.Dir(file)
			if !namePattern.MatchString(lang) {
				continue
			}
			content, err := fs.ReadFile(src.files, file)
			if err != nil {
				continue
			}
			if err := addStack(file, lang, content, src.label); err != nil {
				return nil, err
			}
		}
	}
	slices.SortFunc(loaded, func(a, b Stack) int { return cmp.Compare(a.Name, b.Name) })
	return loaded, nil
}

// Stacks devolve as linguagens carregadas neste catálogo, em ordem alfabética.
func (c *Catalog) Stacks() []Stack { return slices.Clone(c.stacks) }

// Languages devolve todas as linguagens presentes no catálogo (stacks, pacotes
// de linguagem única, subpastas <lang>/*.crud e receitas com "languages").
func (c *Catalog) Languages() []string {
	seen := map[string]bool{}
	for _, s := range c.stacks {
		seen[s.Name] = true
	}
	for _, src := range c.sources {
		if src.language != "" {
			seen[src.language] = true
		}
		if files, err := fs.Glob(src.files, "*"+Ext); err == nil {
			for _, file := range files {
				content, err := fs.ReadFile(src.files, file)
				if err != nil {
					continue
				}
				name := strings.TrimSuffix(path.Base(file), Ext)
				if recipe, err := parseRecipe(name, content); err == nil {
					for _, lang := range recipe.Languages {
						if namePattern.MatchString(lang) {
							seen[lang] = true
						}
					}
				}
			}
		}
		if files, err := fs.Glob(src.files, "*/*"+Ext); err == nil {
			for _, file := range files {
				if dir := path.Dir(file); namePattern.MatchString(dir) {
					seen[dir] = true
				}
			}
		}
	}
	return sortedKeys(seen)
}

// LookupStack procura a definição de stack da linguagem name neste catálogo.
func (c *Catalog) LookupStack(name string) (Stack, bool) {
	index := slices.IndexFunc(c.stacks, func(stack Stack) bool { return stack.Name == name })
	if index < 0 {
		return Stack{}, false
	}
	return c.stacks[index], true
}

// Combinations são todas as stacks que "crudding new" aceita neste catálogo.
func (c *Catalog) Combinations() []Config {
	var all []Config
	for _, stack := range c.stacks {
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

// Stacks devolve as linguagens disponíveis no catálogo global, em ordem alfabética.
func Stacks() []Stack {
	catalog, err := OpenCatalog("")
	if err != nil {
		return nil
	}
	defer catalog.Close()
	return catalog.Stacks()
}

// LookupStack procura a stack de name (carregando sob demanda apenas essa linguagem).
func LookupStack(name string) (Stack, bool) {
	catalog, err := OpenCatalogFor("", name)
	if err != nil {
		return Stack{}, false
	}
	defer catalog.Close()
	return catalog.LookupStack(name)
}

// Combinations são todas as stacks que "crudding new" aceita, sem nome.
func Combinations() []Config {
	catalog, err := OpenCatalog("")
	if err != nil {
		return nil
	}
	defer catalog.Close()
	return catalog.Combinations()
}

// diskStacks encontra as linguagens cujos stack.json já existem em disco (em
// DefaultDirEnv ou em pacotes já instalados em UserDir), sem acessar a rede.
func diskStacks() map[string]bool {
	found := map[string]bool{}
	scanDir := func(label, dir string) {
		if content, err := os.ReadFile(filepath.Join(dir, "stack.json")); err == nil {
			var stack Stack
			if json.Unmarshal(content, &stack) == nil {
				if lang := resolveRootStackName(stack, label); lang != "" {
					found[lang] = true
				}
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if !entry.IsDir() || !namePattern.MatchString(entry.Name()) {
				continue
			}
			if info, err := os.Lstat(filepath.Join(dir, entry.Name(), "stack.json")); err == nil && info.Mode().IsRegular() {
				found[entry.Name()] = true
			}
		}
	}
	if dir := strings.TrimSpace(os.Getenv(DefaultDirEnv)); dir != "" {
		scanDir(BuiltinLabel, dir)
	}
	if userDir, err := UserDir(); err == nil {
		if packs, err := os.ReadDir(userDir); err == nil {
			for _, pack := range packs {
				if !pack.IsDir() || strings.HasPrefix(pack.Name(), ".") {
					continue
				}
				dir := filepath.Join(userDir, pack.Name())
				if inner := filepath.Join(dir, filepath.FromSlash(manifest.CommandsDir)); isDir(inner) {
					dir = inner
				}
				scanDir(pack.Name(), dir)
			}
		}
	}
	return found
}

// installedStacks lista as linguagens já presentes em disco (sem disparar
// download automático), somadas às linguagens oficiais conhecidas.
func installedStacks() map[string]bool {
	known := diskStacks()
	for _, lang := range KnownLanguages() {
		known[lang] = true
	}
	return known
}
