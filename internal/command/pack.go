package command

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/remote"
)

// Pack é um pacote de comandos instalado em UserDir.
type Pack struct {
	Name     string
	Dir      string
	Commands []string
	Remote   remote.Remote
}

// packs é a pasta dos pacotes; names recebe os comandos do que for instalado.
func packs(names *[]string) (remote.Store, error) {
	dir, err := UserDir()
	return remote.Store{Dir: dir, Kind: "pacote", Command: "crudding commands", Install: func(source, target string) error {
		installed, err := installPack(source, target)
		*names = installed
		return err
	}}, err
}

// Pull baixa os comandos de um repositório git para o pacote name.
func Pull(origin remote.Remote, name string) (Pack, error) {
	var names []string
	store, err := packs(&names)
	if err != nil {
		return Pack{}, err
	}
	name, origin, err = store.Pull(origin, name)
	if err != nil {
		return Pack{}, err
	}
	return Pack{Name: name, Dir: filepath.Join(store.Dir, name), Commands: names, Remote: origin}, nil
}

// Update baixa de novo um pacote; false se ele já estava em dia. Se name for um
// pacote oficial registrado (ex.: crudding-go) e ainda não estiver instalado,
// baixa-o do remoto padrão.
func Update(name string) (Pack, bool, error) {
	var names []string
	store, err := packs(&names)
	if err != nil {
		return Pack{}, false, err
	}
	if repos, _, repoErr := officialRepos(); repoErr == nil {
		if origin, ok := repos[name]; ok {
			remotes, err := store.Remotes()
			if err != nil {
				return Pack{}, false, err
			}
			if _, ok := remotes[name]; !ok && !isDir(filepath.Join(store.Dir, name)) {
				pack, err := Pull(origin, name)
				return pack, err == nil, err
			}
		}
	}
	origin, updated, err := store.Update(name)
	if err != nil {
		return Pack{}, false, err
	}
	return Pack{Name: name, Dir: filepath.Join(store.Dir, name), Commands: names, Remote: origin}, updated, nil
}

// UpdateOfficial atualiza os pacotes oficiais instalados (ou, quando language !=
// "", o pacote oficial daquela linguagem). Se nenhum pacote oficial estiver
// instalado ainda, baixa todos os registrados (ou só o da linguagem pedida).
func UpdateOfficial(language string) ([]Pack, []bool, error) {
	repos, langs, err := officialRepos()
	if err != nil {
		return nil, nil, err
	}
	remotes, err := PackRemotes()
	if err != nil {
		return nil, nil, err
	}
	var targets []string
	addTarget := func(name string) {
		if name == "" {
			return
		}
		if _, ok := repos[name]; ok || remotes[name].URL != "" {
			if !strings.Contains(" "+strings.Join(targets, " ")+" ", " "+name+" ") {
				targets = append(targets, name)
			}
		}
	}
	if language != "" {
		addTarget(OfficialPackName(language))
	} else {
		for _, name := range sortedKeys(remotes) {
			if IsOfficialPack(name) {
				addTarget(name)
			}
		}
		if len(targets) == 0 {
			for _, lang := range langs {
				addTarget(OfficialPackName(lang))
			}
		}
	}
	if len(targets) == 0 {
		return nil, nil, fmt.Errorf("nenhum pacote oficial configurado (verifique %s / %s)", DefaultRepoBaseEnv, DefaultReposEnv)
	}
	var results []Pack
	var changed []bool
	for _, name := range targets {
		pack, updated, err := Update(name)
		if err != nil {
			return nil, nil, err
		}
		results = append(results, pack)
		changed = append(changed, updated)
	}
	return results, changed, nil
}

// PackRemotes devolve as origens git dos pacotes instalados em UserDir.
func PackRemotes() (map[string]remote.Remote, error) {
	dir, err := UserDir()
	if err != nil {
		return nil, err
	}
	return remote.Store{Dir: dir}.Remotes()
}

// PackOrigin devolve o registro de versão (sem credenciais) do pacote name, se
// ele foi baixado com "crudding commands pull".
func PackOrigin(name string) (manifest.Template, bool) {
	remotes, err := PackRemotes()
	if err != nil {
		return manifest.Template{}, false
	}
	origin, ok := remotes[name]
	if !ok || origin.URL == "" || origin.Commit == "" {
		return manifest.Template{}, false
	}
	return manifest.Template{Name: name, URL: origin.Public(), Path: origin.Path, Ref: origin.Ref, Commit: origin.Commit}, true
}

// installPack copia os comandos de source para target e devolve os nomes deles.
// Se source é um projeto com .crudding/commands, usa essa pasta. Recusa symlinks
// e pacotes com uma receita ou stack.json inválido.
func installPack(source, target string) ([]string, error) {
	if inner := filepath.Join(source, filepath.FromSlash(manifest.CommandsDir)); isDir(inner) {
		source = inner
	}
	if rootStackPath := filepath.Join(source, "stack.json"); true {
		if info, err := os.Lstat(rootStackPath); err == nil {
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("instalar o pacote: stack.json não é um arquivo comum; links não são aceitos")
			}
			content, err := os.ReadFile(rootStackPath)
			if err != nil {
				return nil, fmt.Errorf("instalar o pacote: %w", err)
			}
			if _, err := parseStack(content); err != nil {
				return nil, fmt.Errorf("instalar o pacote: stack.json: %w", err)
			}
		}
	}
	knownStacks := installedStacks()
	topEntries, err := os.ReadDir(source)
	if err != nil {
		return nil, fmt.Errorf("instalar o pacote: %w", err)
	}
	for _, entry := range topEntries {
		if !entry.IsDir() || !namePattern.MatchString(entry.Name()) {
			continue
		}
		stackPath := filepath.Join(source, entry.Name(), "stack.json")
		info, err := os.Lstat(stackPath)
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("instalar o pacote: %s/stack.json não é um arquivo comum; links não são aceitos", entry.Name())
		}
		content, err := os.ReadFile(stackPath)
		if err != nil {
			return nil, fmt.Errorf("instalar o pacote: %w", err)
		}
		if _, err := parseStack(content); err != nil {
			return nil, fmt.Errorf("instalar o pacote: %s/stack.json: %w", entry.Name(), err)
		}
		knownStacks[entry.Name()] = true
	}
	var names []string
	err = filepath.WalkDir(source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, name)
		if err != nil {
			return err
		}
		dest := filepath.Join(target, rel)
		if entry.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s não é um arquivo comum; links não são aceitos", rel)
		}
		content, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if command, ok := packRecipe(rel, knownStacks); ok {
			if _, err := parseRecipe(command, content); err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			names = append(names, command)
		}
		return os.WriteFile(dest, content, 0o644)
	})
	if err != nil {
		return nil, fmt.Errorf("instalar o pacote: %w", err)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("nenhum comando encontrado: o repositório precisa ter <comando>%s na raiz ou em <linguagem>/ (use --path para indicar uma subpasta)", Ext)
	}
	return names, nil
}

// packRecipe diz se rel é uma receita: <comando>.crud ou <linguagem>/<comando>.crud.
func packRecipe(rel string, knownStacks map[string]bool) (string, bool) {
	dir, base := filepath.Split(rel)
	name, ok := strings.CutSuffix(base, Ext)
	if !ok || base == manifest.FileName || !namePattern.MatchString(name) {
		return "", false
	}
	if dir != "" && !knownStacks[filepath.Clean(dir)] {
		return "", false
	}
	return name, true
}

func isDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func validateFieldsConfig(cfg *FieldsConfig) error {
	if cfg == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(cfg.FieldCase)) {
	case "", "snake", "camel", "pascal":
	default:
		return fmt.Errorf("fields.field_case inválido %q (use snake, camel ou pascal)", cfg.FieldCase)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.StringLiteral)) {
	case "", "double", "single", "backtick", "auto":
		return nil
	default:
		return fmt.Errorf("fields.string_literal inválido %q (use double, single, backtick ou auto)", cfg.StringLiteral)
	}
}
