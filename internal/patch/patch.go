// Package patch altera um projeto em disco: cria arquivos, insere linhas em
// markers, reescreve e apaga, sempre validando antes de gravar e guardando num
// Journal o que é preciso para desfazer.
package patch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// File é um arquivo novo. Path é relativo à raiz do projeto, com "/".
type File struct {
	Path    string
	Content []byte
	Exec    bool // executável
}

// Insert coloca Lines logo antes da linha que contém apenas Marker. As linhas
// herdam a indentação do marker, que continua no arquivo.
type Insert struct {
	Path   string
	Marker string
	Lines  []string
}

// Rewrite reescreve um arquivo: Edit recebe o conteúdo atual (já com as
// Inserts) e devolve o novo. Mode, se não for zero, troca as permissões.
type Rewrite struct {
	Path string
	Edit func(content []byte) ([]byte, error)
	Mode fs.FileMode
}

// Patch descreve as alterações de um comando. Inserts e Rewrites também valem
// para os arquivos criados por Files.
type Patch struct {
	Files    []File
	Inserts  []Insert
	Rewrites []Rewrite
	// Deletes são arquivos a apagar (ausentes são ignorados), junto com as pastas
	// que ficarem vazias.
	Deletes []string
}

// Result lista os caminhos, relativos à raiz, que Apply mudou.
type Result struct {
	Created, Modified, Removed []string
}

// Journal guarda o que vários Apply gravaram, para o Rollback desfazer tudo.
type Journal struct {
	originals map[string]original // caminho absoluto -> como era antes da primeira alteração
	touched   []string
	created   []string // arquivos e pastas, na ordem de criação
}

type original struct {
	content []byte
	mode    fs.FileMode
}

// Keep guarda o conteúdo atual de target (absoluto) para o Rollback.
func (j *Journal) Keep(target string) error {
	if _, ok := j.originals[target]; ok || slices.Contains(j.created, target) {
		return nil
	}
	content, err := os.ReadFile(target)
	if err != nil {
		return fmt.Errorf("ler %s: %w", target, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("ler %s: %w", target, err)
	}
	if j.originals == nil {
		j.originals = map[string]original{}
	}
	j.originals[target] = original{content, info.Mode().Perm()}
	j.touched = append(j.touched, target)
	return nil
}

// Rollback apaga o que foi criado (as pastas, só se ficarem vazias) e devolve
// o conteúdo original ao que foi alterado ou apagado.
func (j *Journal) Rollback() error {
	var errs []error
	for _, target := range slices.Backward(j.created) {
		if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("apagar %s: %w", target, err))
		}
	}
	for _, target := range j.touched {
		before := j.originals[target]
		if current, err := os.ReadFile(target); err == nil && string(current) == string(before.content) {
			if err := os.Chmod(target, before.mode); err != nil {
				errs = append(errs, fmt.Errorf("restaurar %s: %w", target, err))
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := errors.Join(os.WriteFile(target, before.content, before.mode), os.Chmod(target, before.mode)); err != nil {
			errs = append(errs, fmt.Errorf("restaurar %s: %w", target, err))
		}
	}
	return errors.Join(errs...)
}

// Apply valida o patch inteiro antes de gravar: nenhum arquivo novo pode
// existir, todo marker aparece uma única vez e todas as reescritas funcionam.
// O que for gravado fica no journal; num erro, quem chamou faz o Rollback.
func Apply(root string, p Patch, journal *Journal) (Result, error) {
	abs := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }

	creates := map[string][]byte{}
	executable, modes := map[string]bool{}, map[string]fs.FileMode{}
	var createOrder []string
	for _, file := range p.Files {
		if _, ok := creates[file.Path]; ok {
			return Result{}, fmt.Errorf("%s seria criado mais de uma vez", file.Path)
		}
		if _, err := os.Lstat(abs(file.Path)); err == nil {
			return Result{}, fmt.Errorf("%s já existe", file.Path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return Result{}, fmt.Errorf("verificar %s: %w", file.Path, err)
		}
		creates[file.Path], executable[file.Path] = file.Content, file.Exec
		createOrder = append(createOrder, file.Path)
	}

	originals, edits := map[string][]byte{}, map[string][]byte{}
	var editOrder []string
	edit := func(rel string, change func([]byte) ([]byte, error)) error {
		target := edits
		if _, ok := creates[rel]; ok {
			target = creates
		} else if _, ok := edits[rel]; !ok {
			content, err := os.ReadFile(abs(rel))
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s não existe; crie o arquivo ou acerte o layout no project.crud", rel)
			} else if err != nil {
				return fmt.Errorf("ler %s: %w", rel, err)
			}
			originals[rel], edits[rel] = content, content
			editOrder = append(editOrder, rel)
		}
		changed, err := change(target[rel])
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		target[rel] = changed
		return nil
	}
	for _, insert := range p.Inserts {
		if err := edit(insert.Path, func(content []byte) ([]byte, error) { return insertBefore(content, insert) }); err != nil {
			return Result{}, err
		}
	}
	for _, rewrite := range p.Rewrites {
		if err := edit(rewrite.Path, rewrite.Edit); err != nil {
			return Result{}, err
		}
		if rewrite.Mode != 0 {
			modes[rewrite.Path] = rewrite.Mode
		}
	}

	var result Result
	for _, rel := range createOrder {
		if err := mkdirAll(root, path.Dir(rel), journal); err != nil {
			return Result{}, err
		}
		if err := writeNew(abs(rel), creates[rel], executable[rel]); err != nil {
			return Result{}, fmt.Errorf("gravar %s: %w", rel, err)
		}
		journal.created = append(journal.created, abs(rel))
		result.Created = append(result.Created, rel)
	}
	for _, rel := range editOrder {
		if string(edits[rel]) == string(originals[rel]) && modes[rel] == 0 {
			continue
		}
		if err := journal.Keep(abs(rel)); err != nil {
			return Result{}, err
		}
		if err := os.WriteFile(abs(rel), edits[rel], 0o644); err != nil {
			return Result{}, fmt.Errorf("gravar %s: %w", rel, err)
		}
		if modes[rel] != 0 {
			if err := os.Chmod(abs(rel), modes[rel]); err != nil {
				return Result{}, fmt.Errorf("gravar %s: %w", rel, err)
			}
		}
		result.Modified = append(result.Modified, rel)
	}
	for _, rel := range p.Deletes {
		if _, err := os.Lstat(abs(rel)); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := journal.Keep(abs(rel)); err != nil {
			return Result{}, err
		}
		if err := os.Remove(abs(rel)); err != nil {
			return Result{}, fmt.Errorf("apagar %s: %w", rel, err)
		}
		result.Removed = append(result.Removed, rel)
	}
	// As mais fundas primeiro. Pastas com conteúdo do usuário continuam.
	for _, rel := range p.Deletes {
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			removeIfEmpty(abs(dir))
		}
	}
	return result, nil
}

// removeIfEmpty apaga a pasta dir se ela estiver vazia, sem contar o cache do
// Python.
func removeIfEmpty(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 1 || len(entries) == 1 && entries[0].Name() != "__pycache__" {
		return
	}
	_ = os.RemoveAll(filepath.Join(dir, "__pycache__"))
	_ = os.Remove(dir)
}

func insertBefore(content []byte, insert Insert) ([]byte, error) {
	lines := strings.Split(string(content), "\n")
	position := -1
	for index, line := range lines {
		if strings.TrimSpace(line) != insert.Marker {
			continue
		}
		if position >= 0 {
			return nil, fmt.Errorf("marker %q aparece mais de uma vez", insert.Marker)
		}
		position = index
	}
	if position < 0 {
		return nil, fmt.Errorf("marker %q não encontrado; ponha essa linha onde o código deve entrar", insert.Marker)
	}
	marker := lines[position]
	indent := marker[:len(marker)-len(strings.TrimLeft(marker, " \t"))]
	added := make([]string, len(insert.Lines))
	for index, line := range insert.Lines {
		if line != "" {
			line = indent + line
		}
		added[index] = line
	}
	return []byte(strings.Join(slices.Insert(lines, position, added...), "\n")), nil
}

// mkdirAll cria rel e seus ancestrais, registrando só o que não existia.
func mkdirAll(root, rel string, journal *Journal) error {
	if rel == "." || rel == "" {
		return nil
	}
	current := root
	for _, part := range strings.Split(rel, "/") {
		current = filepath.Join(current, part)
		err := os.Mkdir(current, 0o755)
		if err == nil {
			journal.created = append(journal.created, current)
		} else if !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("criar pasta %s: %w", current, err)
		}
	}
	return nil
}

// writeNew grava content em um arquivo que ainda não pode existir.
func writeNew(target string, content []byte, executable bool) error {
	mode := fs.FileMode(0o644)
	if executable {
		mode = 0o755
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// SameLine compara linhas ignorando todo espaço em branco, para um bloco
// realinhado por um formatador (gofmt, black) continuar reconhecível.
func SameLine(a, b string) bool { return squeeze(a) == squeeze(b) }

func squeeze(line string) string { return strings.Join(strings.Fields(line), "") }

// HasLine diz se content tem uma linha igual a line (ver SameLine).
func HasLine(content []byte, line string) bool {
	return slices.ContainsFunc(strings.Split(string(content), "\n"), func(current string) bool { return SameLine(current, line) })
}

// Mark resume linhas seguidas num código curto, para achá-las depois sem guardar
// uma cópia. Como em SameLine, o espaço em branco não conta.
func Mark(lines ...string) string {
	hash := sha256.New()
	for _, line := range lines {
		hash.Write([]byte(squeeze(line) + "\n"))
	}
	return hex.EncodeToString(hash.Sum(nil))[:8]
}

// FindMarked acha em content a primeira sequência de count linhas com o código
// mark. Devolve as linhas e onde começam; -1 se não achou.
func FindMarked(content []byte, count int, mark string) ([]string, int) {
	lines := strings.Split(string(content), "\n")
	for start := 0; count > 0 && start+count <= len(lines); start++ {
		if block := lines[start : start+count]; Mark(block...) == mark {
			return block, start
		}
	}
	return nil, -1
}

// RemoveMarked tira de content as linhas que FindMarked acha e diz se achou.
func RemoveMarked(content []byte, count int, mark string) ([]byte, bool) {
	_, start := FindMarked(content, count, mark)
	if start < 0 {
		return content, false
	}
	return []byte(strings.Join(slices.Delete(strings.Split(string(content), "\n"), start, start+count), "\n")), true
}
