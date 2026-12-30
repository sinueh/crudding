package command

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/patch"
)

// Remove desfaz a execução name de command, e as dos comandos que ela usou, com o
// que o lock diz que elas fizeram: a receita pode ter mudado ou nem existir mais. Com name vazio e uma única
// execução de command, remove essa. Um comando usado por mais de uma execução só
// sai com a última. Recusa se outra execução depende de alguma das que sairiam.
func Remove(root, command, name string) (Result, error) {
	catalog, err := OpenCatalog(root)
	if err != nil {
		return Result{}, err
	}
	defer catalog.Close()
	return RemoveWithCatalog(root, catalog, command, name)
}

// RemoveWithCatalog é o Remove usando um catálogo já aberto (ex.: com pacotes
// temporários durante o crudding update).
func RemoveWithCatalog(root string, catalog *Catalog, command, name string) (Result, error) {
	m, err := load(root, catalog)
	if err != nil {
		return Result{}, err
	}
	names := m.Names(command)
	if !slices.Contains(names, name) {
		switch {
		case len(names) == 0 || name != "":
			return Result{}, fmt.Errorf("%s não foi executado neste projeto", manifest.Key(command, name))
		case len(names) > 1:
			return Result{}, fmt.Errorf("%s foi executado mais de uma vez; informe qual remover: %s", command, strings.Join(names, ", "))
		}
		name = names[0]
	}

	targets := []string{}
	var collect func(key string)
	collect = func(key string) {
		index := m.Find(key)
		if index < 0 || slices.Contains(targets, key) {
			return
		}
		targets = append(targets, key)
		for _, used := range m.Commands[index].Uses {
			collect(used)
		}
	}
	target := manifest.Key(command, name)
	collect(target)
	// Fica o que uma execução que não vai sair também usa, e o que ele usa.
	for changed := true; changed; {
		changed = false
		var remaining []manifest.Run
		for _, run := range m.Commands {
			if !slices.Contains(targets, run.Key()) {
				remaining = append(remaining, run)
			}
		}
		targets = slices.DeleteFunc(targets, func(key string) bool {
			keep := key != target && usedBy(remaining, key)
			changed = changed || keep
			return keep
		})
	}
	for _, run := range m.Commands {
		if slices.Contains(targets, run.Key()) {
			continue
		}
		for _, required := range run.Requires {
			if slices.Contains(targets, required) {
				return Result{}, fmt.Errorf("%s é usado por %s; remova antes: crudding remove %s", required, run.Key(), dependent(m, run.Key()))
			}
		}
	}

	if run := m.Commands[m.Find(target)]; run.Lost {
		return Result{}, fmt.Errorf("não dá para saber o que %s criou: ele não está em %s, e a receita falhou: %w; apague à mão e tire a linha dele de commands, no %s", target, manifest.LockFile, run.Err, manifest.FileName)
	}

	s := &session{root: root, m: m, catalog: catalog, isRemove: true}
	s.collectRemovedExistingTargets(targets)
	return s.commit(func() error {
		// Na ordem inversa da execução.
		var removed []manifest.Run
		for index := len(s.m.Commands) - 1; index >= 0; index-- {
			run := s.m.Commands[index]
			if !slices.Contains(targets, run.Key()) {
				continue
			}
			s.m.Commands = slices.Delete(slices.Clone(s.m.Commands), index, index+1)
			removed = append(removed, run)
		}
		slottedPaths := s.activeSlottedPaths()
		for _, run := range removed {
			if err := s.undo(run, slottedPaths); err != nil {
				return fmt.Errorf("%s: %w", run.Key(), err)
			}
		}
		for index := range s.m.Commands {
			run := &s.m.Commands[index]
			run.Uses = slices.DeleteFunc(slices.Clone(run.Uses), func(key string) bool { return slices.Contains(targets, key) })
		}
		pruneUnusedPacks(&s.m, s.catalog)
		for _, run := range s.m.Commands {
			if run.Err != nil {
				appendNew(&s.result.Warnings, fmt.Sprintf("%s: a receita não pôde ser lida, então não deu para conferir se ele depende do que saiu", run.Key()))
			}
		}
		return nil
	})
}

// pruneUnusedPacks remove de m.Packs os pacotes que não têm mais nenhum comando
// em m.Commands. Se algum comando restante não pôde ser lido, mantém os pacotes
// por segurança, porque ele pode pertencer a um deles.
func pruneUnusedPacks(m *manifest.Manifest, catalog *Catalog) {
	if len(m.Packs) == 0 {
		return
	}
	used := map[string]bool{}
	for _, run := range m.Commands {
		if run.Err != nil {
			return
		}
		if src, ok := catalog.SourceOf(m.Language, run.Command); ok {
			used[src] = true
		} else {
			return
		}
	}
	for name := range m.Packs {
		if !used[name] {
			delete(m.Packs, name)
		}
	}
	if len(m.Packs) == 0 {
		m.Packs = nil
	}
}

// dependent é a execução que o usuário deve remover para tirar key: a que a usou
// (crud product, e não service product), se houver.
func dependent(m manifest.Manifest, key string) string {
	for _, run := range m.Commands {
		if slices.Contains(run.Uses, key) {
			return dependent(m, run.Key())
		}
	}
	return key
}

// undo desfaz uma execução já retirada de s.m.
func (s *session) undo(run manifest.Run, slottedPaths map[string]bool) error {
	paths := slices.Clone(run.Files)
	for _, shared := range run.Shared {
		paths = append(paths, shared.Path)
	}
	for _, insert := range run.Inserts {
		paths = append(paths, insert.Path)
	}
	for _, merge := range run.Merges {
		paths = append(paths, merge.Path)
	}
	for _, rel := range paths {
		if err := checkPath(rel); err != nil { // o lock pode ter sido editado à mão
			return fmt.Errorf("%s: %w", manifest.LockFile, err)
		}
	}
	warn := func(format string, args ...any) { appendNew(&s.result.Warnings, fmt.Sprintf(format, args...)) }

	if missing := slices.DeleteFunc(slices.Clone(run.Files), s.exists); len(missing) > 0 {
		warn("%s: não existe mais; se foi movido ou renomeado, apague à mão", strings.Join(missing, ", "))
	}
	p := patch.Patch{Deletes: slices.Clone(run.Files)}
	contents := map[string][]byte{}
	read := func(rel string) ([]byte, bool) {
		if content, ok := contents[rel]; ok {
			return content, true
		}
		content, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
		if err != nil {
			warn("%s não pôde ser lido; o que %s acrescentou nele não foi removido", rel, run.Key())
		}
		return content, err == nil
	}
	for _, insert := range run.Inserts {
		if slices.Contains(run.Files, insert.Path) || slottedPaths[insert.Path] {
			continue
		}
		content, ok := read(insert.Path)
		if !ok {
			continue
		}
		if insert.Each && claimsMark(s.m.Commands, insert.Path, insert.Mark) {
			continue
		}
		content, found := patch.RemoveMarked(content, insert.Count, insert.Mark)
		if !found && !insert.Each { // linhas avulsas costumam ser movidas (go mod tidy, isort)
			warn("%s: linhas de %s mudaram ou já foram apagadas; confira à mão", insert.Path, run.Key())
		}
		contents[insert.Path] = content
	}

	for _, merge := range run.Merges {
		if slices.Contains(run.Files, merge.Path) {
			continue
		}
		content, ok := read(merge.Path)
		if !ok {
			continue
		}
		// O que outra execução também acrescentou só sai com a última.
		values := withoutJSON(merge.Value, ownedJSON(s.m.Commands, merge.Path))
		content, changed, err := unmergeJSON(content, values)
		if err != nil {
			warn("%s: %v; o que %s acrescentou nele não foi removido", merge.Path, err, run.Key())
			continue
		}
		if len(changed) > 0 {
			warn("%s: valores de %s mudaram; confira à mão: %s", merge.Path, run.Key(), strings.Join(changed, ", "))
		}
		contents[merge.Path] = content
	}

	for _, shared := range run.Shared {
		if s.owned(shared.Path) {
			continue // outro comando ainda usa
		}
		if path.Base(shared.Path) == "__init__.py" {
			content, ok := contents[shared.Path]
			if !ok {
				var err error
				if content, err = os.ReadFile(filepath.Join(s.root, filepath.FromSlash(shared.Path))); err != nil {
					continue
				}
			}
			if !shared.IsInitial(string(content)) || !s.onlyPackageFile(path.Dir(shared.Path), run.Files) {
				continue
			}
		}
		delete(contents, shared.Path)
		p.Deletes = append(p.Deletes, shared.Path)
	}

	for _, rel := range sortedKeys(contents) {
		p.Rewrites = append(p.Rewrites, patch.Rewrite{Path: rel, Edit: func(original []byte) ([]byte, error) {
			if s.m.Language == "go" && strings.HasSuffix(rel, ".go") && isFormattedGo(original) {
				return formatGo(contents[rel]), nil
			}
			return contents[rel], nil
		}})
	}
	for _, merged := range run.Merged {
		warn("%s: %s trocou valores que já existiam e eles não voltam sozinhos; confira à mão", merged, run.Key())
	}
	if kept := slices.DeleteFunc(slices.Clone(run.Kept), func(rel string) bool { return !s.exists(rel) }); len(kept) > 0 {
		warn("%s: não apagado; se já foi aplicado, desfaça no banco antes de apagar", strings.Join(kept, ", "))
	}
	applied, err := patch.Apply(s.root, p, &s.journal)
	if err != nil {
		return err
	}
	s.result.add(applied)
	s.result.Keys = append(s.result.Keys, run.Key())
	appendNew(&s.result.Routes, run.Routes...)
	return nil
}

// onlyPackageFile diz se a pasta dir só tem __init__.py vazios, sem contar os
// arquivos em removed e as subpastas vazias.
func (s *session) onlyPackageFile(dir string, removed []string) bool {
	only := true
	_ = filepath.WalkDir(filepath.Join(s.root, filepath.FromSlash(dir)), func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(s.root, name)
		if rel = filepath.ToSlash(rel); slices.Contains(removed, rel) {
			return nil
		}
		if entry.Name() == "__init__.py" {
			if content, err := os.ReadFile(name); err == nil && strings.TrimSpace(string(content)) == "" {
				return nil
			}
		}
		only = false
		return filepath.SkipAll
	})
	return only
}
