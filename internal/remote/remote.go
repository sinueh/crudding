// Package remote baixa pastas de repositórios git para uma pasta do usuário, com
// a origem anotada para atualizar depois. É usado pelos pacotes de comandos e
// pelos templates de projeto.
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sinueh/crudding/internal/project"
)

// remotesFile guarda, na pasta do usuário, de onde veio cada item.
const remotesFile = ".remotes.json"

// cloneTimeout limita o git clone, que pode ficar parado numa rede ruim.
const cloneTimeout = 2 * time.Minute

// Remote é a origem de um item baixado de um repositório git.
type Remote struct {
	URL      string    `json:"url"`
	Ref      string    `json:"ref,omitempty"`  // branch ou tag; vazio = branch padrão do remoto
	Path     string    `json:"path,omitempty"` // subpasta do repositório
	Commit   string    `json:"commit"`         // commit instalado
	PulledAt time.Time `json:"pulled_at"`
}

// Store é uma pasta de itens baixados: cada um numa subpasta com o nome dele.
type Store struct {
	Dir     string
	Kind    string // "pacote", "template": usado nas mensagens
	Command string // "crudding commands", "crudding template"
	// Install copia source, a pasta clonada, para target, que não existe. O nome
	// do item é o último trecho de target.
	Install func(source, target string) error
}

// Pull clona o repositório de remote (com o git da máquina e as credenciais do
// usuário) e instala o item name. Name vazio usa o nome da subpasta ou do
// repositório. Nunca sobrescreve um item.
func (s Store) Pull(remote Remote, name string) (string, Remote, error) {
	remote.URL, remote.Ref = strings.TrimSpace(remote.URL), strings.TrimSpace(remote.Ref)
	remote.Path = strings.Trim(strings.TrimSpace(remote.Path), "/")
	if err := remote.validate(); err != nil {
		return "", Remote{}, err
	}
	// Um caminho relativo só valeria na pasta atual.
	if info, err := os.Stat(remote.URL); err == nil && info.IsDir() {
		if remote.URL, err = filepath.Abs(remote.URL); err != nil {
			return "", Remote{}, fmt.Errorf("resolver %s: %w", remote.URL, err)
		}
	}
	if name == "" {
		name = remote.defaultName()
	}
	if err := project.ValidateName(name); err != nil {
		return "", Remote{}, fmt.Errorf("nome de %s inválido %q (informe o nome: %s pull <url> <nome>): %w", s.Kind, name, s.Command, err)
	}
	target := filepath.Join(s.Dir, name)
	if _, err := os.Lstat(target); err == nil {
		return "", Remote{}, fmt.Errorf("o %s %q já existe; para atualizá-lo rode: %s update %s", s.Kind, name, s.Command, name)
	}
	source, commit, cleanup, err := remote.clone()
	if err != nil {
		return "", Remote{}, err
	}
	defer cleanup()
	if err = s.Install(source, target); err == nil {
		remote.Commit, remote.PulledAt = commit, time.Now().UTC().Truncate(time.Second)
		err = setRemote(s.Dir, name, remote)
	}
	if err != nil {
		_ = os.RemoveAll(target)
		return "", Remote{}, err
	}
	return name, remote, nil
}

// Update baixa de novo o item name de onde o Pull o trouxe. Com o mesmo commit,
// não mexe em nada e devolve false. Se a troca falhar, o item antigo volta.
func (s Store) Update(name string) (Remote, bool, error) {
	if err := project.ValidateName(name); err != nil {
		return Remote{}, false, fmt.Errorf("nome de %s inválido: %w", s.Kind, err)
	}
	remotes, err := s.Remotes()
	if err != nil {
		return Remote{}, false, err
	}
	remote, ok := remotes[name]
	if !ok {
		return Remote{}, false, fmt.Errorf("o %s %q não veio de um repositório; use: %s pull <url> <nome>", s.Kind, name, s.Command)
	}
	source, commit, cleanup, err := remote.clone()
	if err != nil {
		return Remote{}, false, err
	}
	defer cleanup()
	target := filepath.Join(s.Dir, name)
	if _, err := os.Stat(target); commit == remote.Commit && err == nil {
		return remote, false, nil
	}

	backup := filepath.Join(s.Dir, "."+name+".old")
	if err := os.RemoveAll(backup); err != nil {
		return Remote{}, false, fmt.Errorf("limpar %s: %w", backup, err)
	}
	if err := os.Rename(target, backup); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Remote{}, false, fmt.Errorf("guardar a versão atual: %w", err)
	}
	if err = s.Install(source, target); err == nil {
		remote.Commit, remote.PulledAt = commit, time.Now().UTC().Truncate(time.Second)
		err = setRemote(s.Dir, name, remote)
	}
	if err != nil {
		_ = os.RemoveAll(target)
		if renameErr := os.Rename(backup, target); renameErr != nil && !errors.Is(renameErr, fs.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("restaurar a versão antiga (ela ficou em %s): %w", backup, renameErr))
		}
		return Remote{}, false, err
	}
	_ = os.RemoveAll(backup)
	return remote, true, nil
}

func (r Remote) validate() error {
	if r.URL == "" {
		return errors.New("informe a URL do repositório git")
	}
	// Um argumento começando por "-" viraria opção do git (ex.: --upload-pack).
	if strings.HasPrefix(r.URL, "-") || strings.HasPrefix(r.Ref, "-") {
		return fmt.Errorf("URL ou ref inválido: %q", r.URL+" "+r.Ref)
	}
	if strings.HasPrefix(strings.ToLower(r.URL), "ext::") {
		return errors.New("o transporte ext:: do git não é aceito")
	}
	if r.Path != "" && (!fs.ValidPath(r.Path) || !filepath.IsLocal(filepath.FromSlash(r.Path))) {
		return fmt.Errorf("subpasta %q inválida; use um caminho relativo dentro do repositório", r.Path)
	}
	return nil
}

// defaultName é o último trecho da subpasta ou, sem ela, o nome do
// repositório sem ".git" (https://host/grupo/api-base.git -> api-base).
func (r Remote) defaultName() string {
	if r.Path != "" {
		return filepath.Base(filepath.FromSlash(r.Path))
	}
	url := strings.TrimRight(r.URL, "/")
	if index := strings.LastIndexAny(url, "/:"); index >= 0 {
		url = url[index+1:]
	}
	return strings.TrimSuffix(url, ".git")
}

// clone faz um git clone raso do remoto numa pasta temporária e devolve a
// pasta pedida (a raiz ou Path), o commit clonado e a função que apaga
// a pasta temporária.
func (r Remote) clone() (source, commit string, cleanup func(), err error) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return "", "", nil, errors.New("o git não foi encontrado no PATH; instale o git para baixar de um repositório")
	}
	tmp, err := os.MkdirTemp("", "crudding-pull-*")
	if err != nil {
		return "", "", nil, fmt.Errorf("criar pasta temporária: %w", err)
	}
	removeTmp := func() { _ = os.RemoveAll(tmp) }
	defer func() {
		if err != nil {
			removeTmp()
		}
	}()

	repo := filepath.Join(tmp, r.repoDirName())
	args := []string{"-c", "protocol.ext.allow=never", "clone", "--depth", "1", "--quiet", "--no-tags"}
	if r.Ref != "" {
		args = append(args, "--branch", r.Ref)
	}
	args = append(args, "--", r.URL, repo)
	if _, err := runGit(gitPath, args...); err != nil {
		return "", "", nil, fmt.Errorf("clonar %s: %w", r.URL, err)
	}
	out, err := runGit(gitPath, "-C", repo, "rev-parse", "HEAD")
	if err != nil {
		return "", "", nil, fmt.Errorf("ler o commit clonado: %w", err)
	}
	commit = strings.TrimSpace(out)
	if err := os.RemoveAll(filepath.Join(repo, ".git")); err != nil {
		return "", "", nil, fmt.Errorf("remover .git do clone: %w", err)
	}

	if source, err = r.subdir(repo); err != nil {
		return "", "", nil, err
	}
	return source, commit, removeTmp, nil
}

func (r Remote) repoDirName() string {
	if name := r.defaultName(); project.ValidateName(name) == nil {
		return name
	}
	return "repo"
}

// subdir devolve a pasta pedida dentro de repo: a raiz ou Path.
func (r Remote) subdir(repo string) (string, error) {
	if r.Path == "" {
		return repo, nil
	}
	// A subpasta (ou um trecho dela) pode ser um symlink para fora do clone.
	resolved, err := filepath.EvalSymlinks(filepath.Join(repo, filepath.FromSlash(r.Path)))
	if err != nil {
		return "", fmt.Errorf("subpasta %q não existe no repositório", r.Path)
	}
	repoResolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(repoResolved, resolved); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("subpasta %q aponta para fora do repositório", r.Path)
	}
	if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
		return "", fmt.Errorf("subpasta %q não é uma pasta", r.Path)
	}
	return resolved, nil
}

// runGit roda o git sem prompts interativos (um agente não consegue digitar
// senha) e devolve o stdout; no erro, inclui o stderr do git.
func runGit(gitPath string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cloneTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, gitPath, args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("tempo esgotado (%s)", cloneTimeout)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

// Remotes devolve a origem de cada item baixado, pelo nome.
func (s Store) Remotes() (map[string]Remote, error) {
	target := filepath.Join(s.Dir, remotesFile)
	content, err := os.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]Remote{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ler %s: %w", target, err)
	}
	remotes := map[string]Remote{}
	if err := json.Unmarshal(content, &remotes); err != nil {
		return nil, fmt.Errorf("decodificar %s: %w", target, err)
	}
	return remotes, nil
}

// setRemote grava a origem do item name.
func setRemote(dir, name string, remote Remote) error {
	remotes, err := Store{Dir: dir}.Remotes()
	if err != nil {
		return err
	}
	remotes[name] = remote
	content, err := json.MarshalIndent(remotes, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, remotesFile)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, append(content, '\n'), 0o644); err != nil {
		return fmt.Errorf("gravar %s: %w", target, err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("gravar %s: %w", target, err)
	}
	return nil
}
