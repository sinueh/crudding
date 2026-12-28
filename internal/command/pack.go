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

// Update baixa de novo um pacote; false se ele já estava em dia.
func Update(name string) (Pack, bool, error) {
	var names []string
	store, err := packs(&names)
	if err != nil {
		return Pack{}, false, err
	}
	origin, updated, err := store.Update(name)
	if err != nil {
		return Pack{}, false, err
	}
	return Pack{Name: name, Dir: filepath.Join(store.Dir, name), Commands: names, Remote: origin}, updated, nil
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
// e pacotes com uma receita inválida.
func installPack(source, target string) ([]string, error) {
	if inner := filepath.Join(source, filepath.FromSlash(manifest.CommandsDir)); isDir(inner) {
		source = inner
	}
	var names []string
	err := filepath.WalkDir(source, func(name string, entry fs.DirEntry, err error) error {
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
		if command, ok := packRecipe(rel); ok {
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
func packRecipe(rel string) (string, bool) {
	dir, base := filepath.Split(rel)
	name, ok := strings.CutSuffix(base, Ext)
	if _, isLanguage := LookupStack(filepath.Clean(dir)); !ok || dir != "" && !isLanguage || base == manifest.FileName {
		return "", false
	}
	return name, namePattern.MatchString(name)
}

func isDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}
