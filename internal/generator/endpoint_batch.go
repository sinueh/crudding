package generator

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/generator/common"
	"github.com/sinueh/crudding/internal/generator/fields"
	"github.com/sinueh/crudding/internal/manifest"
)

// BatchResult é o resultado de AddTypedEndpoints.
type BatchResult struct {
	common.Result
	Names []string // endpoints na ordem em que foram criados
	Notes []string // avisos para o usuário, sem repetição
}

// AddTypedEndpoints cria todos os endpoints de batch numa operação só:
// recusa nomes repetidos, cria primeiro os endpoints citados em ref por outros
// do lote e, se qualquer um falhar, desfaz os que já tinham sido criados,
// deixando o projeto (arquivos, migrações e project.crud) como estava.
func AddTypedEndpoints(root string, m manifest.Manifest, batch []EndpointOptions, templates fs.FS) (BatchResult, error) {
	ordered, err := orderByRefs(batch)
	if err != nil {
		return BatchResult{}, err
	}

	var journal common.Journal
	if err := journal.Keep(filepath.Join(root, manifest.FileName)); err != nil {
		return BatchResult{}, err
	}
	var total BatchResult
	for _, opts := range ordered {
		result, notes, err := addTypedEndpoint(root, m, opts, templates, &journal)
		if err != nil {
			if len(ordered) > 1 {
				err = fmt.Errorf("endpoint %s: %w (nenhum endpoint do lote foi criado)", opts.Name, err)
			}
			if rollbackErr := journal.Rollback(); rollbackErr != nil {
				err = errors.Join(err, fmt.Errorf("desfazer o lote: %w", rollbackErr))
			}
			return BatchResult{}, err
		}
		total.Names = append(total.Names, opts.Name)
		total.Created = append(total.Created, result.Created...)
		for _, path := range result.Modified {
			if !slices.Contains(total.Modified, path) {
				total.Modified = append(total.Modified, path)
			}
		}
		for _, note := range notes {
			if !slices.Contains(total.Notes, note) {
				total.Notes = append(total.Notes, note)
			}
		}
	}
	// Um arquivo criado por um endpoint do lote e alterado por outro (ex.: a
	// linha de dependência) é só criado.
	total.Modified = slices.DeleteFunc(total.Modified, func(path string) bool { return slices.Contains(total.Created, path) })
	return total, nil
}

// orderByRefs devolve batch numa ordem em que todo endpoint vem depois dos
// endpoints do lote que ele cita em ref, mantendo a ordem original no resto.
func orderByRefs(batch []EndpointOptions) ([]EndpointOptions, error) {
	index := make(map[string]int, len(batch))
	for i, opts := range batch {
		if _, ok := index[opts.Name]; ok {
			return nil, fmt.Errorf("endpoint %q repetido no lote", opts.Name)
		}
		index[opts.Name] = i
	}
	deps := make([][]int, len(batch))
	for i, opts := range batch {
		list, err := fields.Parse(opts.Specs)
		if err != nil {
			return nil, fmt.Errorf("endpoint %s: %w", opts.Name, err)
		}
		for _, ref := range fields.Refs(list) {
			if j, ok := index[ref]; ok && j != i {
				deps[i] = append(deps[i], j)
			}
		}
	}

	const (
		pending = iota
		visiting
		done
	)
	state := make([]int, len(batch))
	ordered := make([]EndpointOptions, 0, len(batch))
	var path []string
	var visit func(i int) error
	visit = func(i int) error {
		switch state[i] {
		case done:
			return nil
		case visiting:
			start := slices.Index(path, batch[i].Name)
			cycle := append(slices.Clone(path[start:]), batch[i].Name)
			return fmt.Errorf("ref circular no lote: %s; crie um dos endpoints sem o ref e adicione a coluna depois", strings.Join(cycle, " → "))
		}
		state[i] = visiting
		path = append(path, batch[i].Name)
		for _, j := range deps[i] {
			if err := visit(j); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[i] = done
		ordered = append(ordered, batch[i])
		return nil
	}
	for i := range batch {
		if err := visit(i); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}
