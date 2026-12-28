package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/sinueh/crudding/internal/patch"
)

// Em disco, o project.crud guarda só os comandos como o usuário os digitou, e o
// LockFile, o que cada um criou e mudou.

// Files são os arquivos que guardam um manifesto, pelo caminho relativo à raiz: o
// project.crud, o LockFile e, num projeto ainda não convertido, os de RunsDir.
type Files map[string][]byte

// Equal diz se os dois têm os mesmos arquivos, byte a byte.
func (f Files) Equal(other Files) bool { return maps.EqualFunc(f, other, bytes.Equal) }

// stored é o project.crud como fica no disco.
type stored struct {
	plain
	Commands []string `json:"commands"`
}

type plain Manifest // sem os métodos

// Encode devolve os arquivos que guardam m.
func Encode(m Manifest) (Files, error) {
	m.Version = Version
	if m.Layout == nil {
		m.Layout = map[string]string{}
	}
	saved := stored{plain: plain(m), Commands: []string{}}
	var known []Run
	for _, run := range m.Commands {
		if run.Line != "" {
			saved.Commands = append(saved.Commands, run.Line)
		}
		if run.Command != "" && !run.Lost {
			known = append(known, run)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(m.Lock)) { // lido e não resolvido
		if !slices.ContainsFunc(known, func(run Run) bool { return run.Key() == key }) {
			known = append(known, m.Lock[key])
		}
	}
	var content bytes.Buffer
	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(saved); err != nil {
		return nil, fmt.Errorf("codificar %s: %w", FileName, err)
	}
	files := Files{FileName: content.Bytes()}
	if lock := encodeLock(known); lock != nil {
		files[LockFile] = lock
	}
	return files, nil
}

// Decode lê um manifesto a partir dos arquivos dele. As execuções vêm só com Line,
// menos num projeto ainda não convertido (Legacy), que traz os registros prontos.
func Decode(files Files) (Manifest, error) {
	content, ok := files[FileName]
	if !ok {
		return Manifest{}, fmt.Errorf("falta o %s", FileName)
	}
	for rel := range files {
		if rel != FileName && rel != LockFile && !isRunFile(rel) {
			return Manifest{}, fmt.Errorf("%s não faz parte do registro do projeto", rel)
		}
	}
	invalid := func(rel string, err error) error { return fmt.Errorf("%s inválido: %w", rel, err) }
	var version struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(content, &version); err != nil {
		return Manifest{}, invalid(FileName, err)
	}
	switch version.Version {
	case Version:
	case 2: // os registros ficavam dentro do project.crud
		var old struct {
			plain
			Commands []oldRun `json:"commands"`
		}
		if err := json.Unmarshal(content, &old); err != nil {
			return Manifest{}, invalid(FileName, err)
		}
		m := Manifest(old.plain)
		m.Version = Version
		m.setRecords(old.Commands)
		return m, nil
	case 1:
		return Manifest{}, fmt.Errorf("%s: %w; converta com: crudding init", FileName, ErrOld)
	default:
		return Manifest{}, fmt.Errorf("%s: versão %d não suportada (esperado %d)", FileName, version.Version, Version)
	}

	var saved stored
	if err := json.Unmarshal(content, &saved); err != nil {
		return Manifest{}, invalid(FileName, err)
	}
	m := Manifest(saved.plain)
	if !slices.ContainsFunc(slices.Collect(maps.Keys(files)), isRunFile) {
		for _, line := range saved.Commands {
			m.Commands = append(m.Commands, Run{Line: line})
		}
		var err error
		m.Lock, err = decodeLock(files[LockFile])
		return m, err
	}
	// Por pouco tempo, os registros ficaram em RunsDir, um arquivo por comando:
	// "crud product" em crud.product.json.
	var order []string
	for _, key := range saved.Commands {
		if rel := RunsDir + "/" + strings.ReplaceAll(key, " ", ".") + ".json"; files[rel] != nil {
			order = append(order, rel)
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		if rel != FileName && !slices.Contains(order, rel) {
			order = append(order, rel)
		}
	}
	var runs []oldRun
	for _, rel := range order {
		var group []oldRun
		if err := json.Unmarshal(files[rel], &group); err != nil {
			return Manifest{}, invalid(rel, err)
		}
		for _, run := range group {
			if !slices.ContainsFunc(runs, func(other oldRun) bool { return other.Key() == run.Key() }) {
				runs = append(runs, run)
			}
		}
	}
	m.setRecords(runs)
	return m, nil
}

// setRecords põe em m os registros prontos de um projeto ainda não convertido, com
// a linha dos que o usuário rodou: os que nenhum outro usa.
func (m *Manifest) setRecords(old []oldRun) {
	runs := make([]Run, len(old))
	for index, record := range old {
		runs[index] = record.Run
		for _, shared := range record.Shared {
			runs[index].Shared = append(runs[index].Shared, NewShared(shared.Path, shared.Content))
		}
		for _, lines := range record.Inserts {
			runs[index].Inserts = append(runs[index].Inserts, NewInserts(lines.Path, lines.Lines, lines.Each)...)
		}
	}
	m.Legacy, m.Commands = true, runs
	for index := range runs {
		if !slices.ContainsFunc(runs, func(run Run) bool { return slices.Contains(run.Uses, runs[index].Key()) }) {
			runs[index].Line = LineOf(runs[index])
		}
	}
}

// oldRun é um registro das versões antigas, que copiava o código inserido.
type oldRun struct {
	Run
	Shared []struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"shared"`
	Inserts []OldLines `json:"inserts"`
}

// OldLines são linhas inseridas por um comando, num registro antigo.
type OldLines struct {
	Path  string   `json:"path"`
	Lines []string `json:"lines"`
	Each  bool     `json:"each"`
}

// LineOf escreve a linha de comando que daria em run.
func LineOf(run Run) string {
	tokens := []string{run.Command}
	if run.Name != "" {
		tokens = append(tokens, run.Name)
	}
	tokens = append(tokens, strings.Fields(run.Args["fields"])...)
	for _, name := range slices.Sorted(maps.Keys(run.Args)) {
		switch value := run.Args[name]; {
		case name == "fields" || value == "":
		case value == "true":
			tokens = append(tokens, "--"+name)
		default:
			tokens = append(tokens, name+":"+value)
		}
	}
	return JoinLine(tokens)
}

// JoinLine junta os argumentos de um comando numa linha, com aspas nos que têm
// espaços. SplitLine desfaz.
func JoinLine(tokens []string) string {
	quoted := make([]string, len(tokens))
	for index, token := range tokens {
		if quoted[index] = token; token == "" || strings.ContainsAny(token, "\"\\ \t\r\n") {
			quoted[index] = strconv.Quote(token)
		}
	}
	return strings.Join(quoted, " ")
}

func SplitLine(line string) ([]string, error) {
	var tokens []string
	for rest := strings.TrimSpace(line); rest != ""; rest = strings.TrimSpace(rest) {
		if rest[0] != '"' {
			token, after, _ := strings.Cut(rest, " ")
			tokens, rest = append(tokens, token), after
			continue
		}
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil, fmt.Errorf("aspas sem fechar em %q", line)
		}
		token, err := strconv.Unquote(quoted)
		if err != nil {
			return nil, fmt.Errorf("aspas inválidas em %q", line)
		}
		tokens, rest = append(tokens, token), rest[len(quoted):]
	}
	if len(tokens) == 0 {
		return nil, errors.New("linha vazia")
	}
	return tokens, nil
}

func isRunFile(rel string) bool {
	return path.Dir(rel) == RunsDir && strings.HasSuffix(rel, ".json") && fs.ValidPath(rel)
}

// Load lê os arquivos do manifesto do projeto em root, sem interpretá-los.
func Load(root string) (Files, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("ler %s: %w", FileName, err)
	}
	defer dir.Close()
	files := Files{}
	if files[FileName], err = dir.ReadFile(FileName); err != nil {
		return nil, fmt.Errorf("ler %s: %w", FileName, err)
	}
	if content, err := dir.ReadFile(LockFile); err == nil {
		files[LockFile] = content
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ler %s: %w", LockFile, err)
	}
	entries, err := fs.ReadDir(dir.FS(), RunsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ler %s: %w", RunsDir, err)
	}
	for _, entry := range entries {
		rel := RunsDir + "/" + entry.Name()
		if entry.IsDir() || !isRunFile(rel) {
			continue
		}
		if files[rel], err = dir.ReadFile(rel); err != nil {
			return nil, fmt.Errorf("ler %s: %w", rel, err)
		}
	}
	return files, nil
}

// Read lê o manifesto do projeto em root. Commands vem só com as linhas; para ter
// as execuções completas, command.Load.
func Read(root string) (Manifest, error) {
	files, err := Load(root)
	if err != nil {
		return Manifest{}, err
	}
	m, err := Decode(files)
	if err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", root, err)
	}
	return m, nil
}

// Save grava m no projeto em root. O que mudar fica no journal.
func Save(root string, m Manifest, journal *patch.Journal) (patch.Result, error) {
	next, err := Encode(m)
	if err != nil {
		return patch.Result{}, err
	}
	current, err := Load(root)
	if errors.Is(err, fs.ErrNotExist) {
		current, err = Files{}, nil
	}
	if err != nil {
		return patch.Result{}, err
	}
	var p patch.Patch
	for _, rel := range slices.Sorted(maps.Keys(next)) {
		if _, ok := current[rel]; ok {
			p.Rewrites = append(p.Rewrites, patch.Rewrite{Path: rel, Edit: func([]byte) ([]byte, error) { return next[rel], nil }})
		} else {
			p.Files = append(p.Files, patch.File{Path: rel, Content: next[rel]})
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(current)) {
		if _, ok := next[rel]; !ok {
			p.Deletes = append(p.Deletes, rel)
		}
	}
	return patch.Apply(root, p, journal)
}

// Write é o Save para quem não precisa desfazer depois. Se falhar, nada muda.
func Write(root string, m Manifest) error {
	var journal patch.Journal
	if _, err := Save(root, m, &journal); err != nil {
		return errors.Join(err, journal.Rollback())
	}
	return nil
}
