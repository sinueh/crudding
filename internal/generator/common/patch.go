package common

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Insert acrescenta Lines em um arquivo existente, logo antes da linha que
// contém apenas Marker (ex.: "# crudding:routes"). As linhas herdam a
// indentação do marker, que permanece no arquivo para inserções futuras.
type Insert struct {
	Path   string // relativo à raiz do projeto, com "/"
	Marker string
	Lines  []string
}

// RawFile é um arquivo novo com o conteúdo já pronto (sem template).
type RawFile struct {
	OutputPath string // relativo à raiz do projeto, com "/"
	Content    []byte
}

// Rewrite reescreve um arquivo existente: Edit recebe o conteúdo atual (já com
// as Inserts aplicadas) e devolve o novo.
type Rewrite struct {
	Path string // relativo à raiz do projeto, com "/"
	Edit func(content []byte) ([]byte, error)
}

// Patch descreve alterações em um projeto já gerado: arquivos novos a partir
// de templates ou com conteúdo pronto, pacotes Python a criar, inserções em
// markers e reescritas de arquivos existentes.
type Patch struct {
	Files    []File
	Raw      []RawFile
	Data     any
	Packages []string // diretórios que devem existir com __init__.py
	Inserts  []Insert
	Rewrites []Rewrite
}

// Result lista os caminhos (relativos à raiz) criados e alterados por Apply.
type Result struct {
	Created  []string
	Modified []string
}

// Apply valida o Patch inteiro antes de tocar no disco (nenhum arquivo novo pode
// existir, todo marker aparece uma única vez, todos os templates renderizam e
// todas as reescritas funcionam). Se a gravação falhar no meio, desfaz o que
// já tinha sido feito.
func Apply(root string, templates fs.FS, patch Patch) (Result, error) {
	return ApplyJournaled(root, templates, patch, nil)
}

// ApplyJournaled é o Apply que, se der certo, registra em journal (quando não
// for nil) os arquivos criados e o conteúdo anterior dos alterados, para que
// uma operação em lote possa desfazer vários Apply de uma vez.
func ApplyJournaled(root string, templates fs.FS, patch Patch, journal *Journal) (result Result, err error) {
	writes := make([]RawFile, 0, len(patch.Files)+len(patch.Raw))
	for _, file := range patch.Files {
		content, err := Render(templates, file.TemplatePath, patch.Data)
		if err != nil {
			return Result{}, err
		}
		writes = append(writes, RawFile{OutputPath: file.OutputPath, Content: content})
	}
	writes = append(writes, patch.Raw...)
	for _, file := range writes {
		if err := ensureAbsent(root, file.OutputPath); err != nil {
			return Result{}, err
		}
	}

	// Inserts e Rewrites também valem para os arquivos novos do Patch (ex.: um
	// docker-compose.yml criado a partir de uma base só com os markers).
	pending := map[string]int{}
	for index, file := range writes {
		pending[file.OutputPath] = index
	}
	originals := map[string][]byte{}
	edited := map[string][]byte{}
	var editOrder []string
	edit := func(rel string, change func([]byte) ([]byte, error)) error {
		if index, ok := pending[rel]; ok {
			changed, changeErr := change(writes[index].Content)
			if changeErr != nil {
				return changeErr
			}
			writes[index].Content = changed
			return nil
		}
		current, ok := edited[rel]
		if !ok {
			var readErr error
			if current, readErr = os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); readErr != nil {
				return fmt.Errorf("ler %s: %w", rel, readErr)
			}
			originals[rel] = current
			editOrder = append(editOrder, rel)
		}
		changed, changeErr := change(current)
		if changeErr != nil {
			return changeErr
		}
		edited[rel] = changed
		return nil
	}
	for _, insert := range patch.Inserts {
		if err := edit(insert.Path, func(content []byte) ([]byte, error) { return insertBefore(content, insert) }); err != nil {
			return Result{}, err
		}
	}
	for _, rewrite := range patch.Rewrites {
		if err := edit(rewrite.Path, rewrite.Edit); err != nil {
			return Result{}, err
		}
	}

	var created []string // caminhos absolutos, na ordem de criação
	defer func() {
		if err == nil {
			return
		}
		for _, rel := range editOrder {
			_ = os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), originals[rel], 0644)
		}
		for _, target := range slices.Backward(created) {
			_ = os.Remove(target)
		}
	}()

	if err = CreatePackages(root, patch.Packages, &created); err != nil {
		return Result{}, err
	}
	for _, file := range writes {
		if err = mkdirAll(root, path.Dir(file.OutputPath), &created); err != nil {
			return Result{}, err
		}
		target := filepath.Join(root, filepath.FromSlash(file.OutputPath))
		if err = writeNew(target, file.Content); err != nil {
			return Result{}, fmt.Errorf("gravar arquivo %s: %w", file.OutputPath, err)
		}
		created = append(created, target)
	}
	for _, rel := range editOrder {
		if err = os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), edited[rel], 0644); err != nil {
			return Result{}, fmt.Errorf("gravar arquivo %s: %w", rel, err)
		}
	}

	for _, target := range created {
		if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() {
			rel, _ := filepath.Rel(root, target)
			result.Created = append(result.Created, filepath.ToSlash(rel))
		}
	}
	result.Modified = editOrder
	if journal != nil {
		for _, rel := range editOrder {
			journal.keep(filepath.Join(root, filepath.FromSlash(rel)), originals[rel])
		}
		journal.created = append(journal.created, created...)
	}
	return result, nil
}

// Journal junta o que vários Apply (via ApplyJournaled) gravaram, para desfazer
// tudo de uma vez com Rollback quando uma operação em lote falha no meio.
type Journal struct {
	originals map[string][]byte // caminho absoluto -> conteúdo antes da primeira alteração
	edited    []string          // caminhos absolutos, na ordem da primeira alteração
	created   []string          // caminhos absolutos (arquivos e pastas), na ordem de criação
}

// Keep guarda o conteúdo atual de path (absoluto) para o Rollback. Use para
// arquivos gravados fora do Apply, como o project.crud.
func (j *Journal) Keep(path string) error {
	if _, ok := j.originals[path]; ok {
		return nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("ler %s: %w", path, err)
	}
	j.keep(path, content)
	return nil
}

func (j *Journal) keep(path string, content []byte) {
	if _, ok := j.originals[path]; ok {
		return
	}
	if j.originals == nil {
		j.originals = map[string][]byte{}
	}
	j.originals[path] = content
	j.edited = append(j.edited, path)
}

// Rollback restaura os arquivos alterados e apaga os criados (os mais novos
// primeiro; pastas só se ficarem vazias), devolvendo os erros que encontrar.
func (j *Journal) Rollback() error {
	var errs []error
	for _, path := range j.edited {
		if err := os.WriteFile(path, j.originals[path], 0644); err != nil {
			errs = append(errs, fmt.Errorf("restaurar %s: %w", path, err))
		}
	}
	for _, path := range slices.Backward(j.created) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("apagar %s: %w", path, err))
		}
	}
	return errors.Join(errs...)
}

func ensureAbsent(root, rel string) error {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	if err == nil {
		return fmt.Errorf("%s já existe", rel)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("verificar %s: %w", rel, err)
	}
	return nil
}

func insertBefore(content []byte, insert Insert) ([]byte, error) {
	lines := strings.Split(string(content), "\n")
	position := -1
	for index, line := range lines {
		if strings.TrimSpace(line) != insert.Marker {
			continue
		}
		if position >= 0 {
			return nil, fmt.Errorf("%s: marker %q aparece mais de uma vez", insert.Path, insert.Marker)
		}
		position = index
	}
	if position < 0 {
		return nil, fmt.Errorf("%s: marker %q não encontrado; adicione a linha %q no ponto onde o crudding deve registrar o código", insert.Path, insert.Marker, insert.Marker)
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
	lines = slices.Insert(lines, position, added...)
	return []byte(strings.Join(lines, "\n")), nil
}

// mkdirAll cria rel (relativo a root) e seus ancestrais, registrando em created
// apenas os diretórios que não existiam.
func mkdirAll(root, rel string, created *[]string) error {
	if rel == "." || rel == "" {
		return nil
	}
	current := root
	for _, part := range strings.Split(rel, "/") {
		current = filepath.Join(current, part)
		err := os.Mkdir(current, 0755)
		if err == nil {
			if created != nil {
				*created = append(*created, current)
			}
			continue
		}
		if !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("criar diretório %s: %w", current, err)
		}
	}
	return nil
}

// CreatePackages garante que cada diretório (e seus ancestrais) exista com um
// __init__.py. Arquivos já existentes são preservados; o que for criado é
// registrado em created (que pode ser nil).
func CreatePackages(root string, directories []string, created *[]string) error {
	for _, directory := range directories {
		parts := strings.Split(directory, "/")
		for index := range parts {
			rel := strings.Join(parts[:index+1], "/")
			if err := mkdirAll(root, rel, created); err != nil {
				return fmt.Errorf("criar pacote Python %s: %w", rel, err)
			}
			initFile := filepath.Join(root, filepath.FromSlash(rel), "__init__.py")
			err := writeNew(initFile, nil)
			if err == nil {
				if created != nil {
					*created = append(*created, initFile)
				}
				continue
			}
			if !errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("criar pacote Python %s: %w", rel, err)
			}
		}
	}
	return nil
}

// writeNew grava content em um arquivo que ainda não pode existir.
func writeNew(target string, content []byte) error {
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
