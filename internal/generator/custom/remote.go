package custom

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

	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/project"
)

// RemotesFile guarda, dentro da pasta de templates, de onde veio cada template
// baixado por "crudding template pull". Começa com "." para o List ignorá-lo.
const RemotesFile = ".remotes.json"

// cloneTimeout limita o git clone, para um remoto lento não travar a CLI.
const cloneTimeout = 2 * time.Minute

// Remote é a origem de um template baixado de um repositório git.
type Remote struct {
	URL      string    `json:"url"`
	Ref      string    `json:"ref,omitempty"`  // branch ou tag; vazio = branch padrão do remoto
	Path     string    `json:"path,omitempty"` // subpasta do repositório com o template
	Commit   string    `json:"commit"`         // commit instalado
	PulledAt time.Time `json:"pulled_at"`
}

// PullOptions são as opções de Pull. Name vazio usa o nome da subpasta (Path)
// ou do repositório.
type PullOptions struct {
	Name string
	Ref  string
	Path string
}

// Pull clona o repositório git url (com o git instalado na máquina, usando as
// credenciais do usuário) e instala o template em .crudding/templates/<nome>
// do mesmo jeito que o Save, registrando a origem em RemotesFile para o Update.
// Nunca sobrescreve um template existente.
func Pull(url string, opts PullOptions) (string, manifest.Manifest, Remote, error) {
	remote := Remote{URL: strings.TrimSpace(url), Ref: strings.TrimSpace(opts.Ref), Path: strings.Trim(strings.TrimSpace(opts.Path), "/")}
	if err := remote.validate(); err != nil {
		return "", manifest.Manifest{}, Remote{}, err
	}
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = remote.defaultName()
	}
	if err := project.ValidateProjectName(name); err != nil {
		return "", manifest.Manifest{}, Remote{}, fmt.Errorf("nome de template inválido %q (informe o nome: crudding template pull <url> <nome>): %w", name, err)
	}
	templatesDir, err := EnsureTemplatesDir()
	if err != nil {
		return "", manifest.Manifest{}, Remote{}, err
	}
	if _, err := os.Stat(filepath.Join(templatesDir, name)); err == nil {
		return "", manifest.Manifest{}, Remote{}, fmt.Errorf("template %q já existe; para atualizá-lo rode: crudding template update %s", name, name)
	}

	source, commit, cleanup, err := remote.clone()
	if err != nil {
		return "", manifest.Manifest{}, Remote{}, err
	}
	defer cleanup()
	target, m, err := Save(source, name)
	if err != nil {
		return "", manifest.Manifest{}, Remote{}, err
	}
	remote.Commit = commit
	remote.PulledAt = time.Now().UTC().Truncate(time.Second)
	if err := setRemote(templatesDir, name, &remote); err != nil {
		_ = os.RemoveAll(target)
		return "", manifest.Manifest{}, Remote{}, err
	}
	return target, m, remote, nil
}

// Update baixa de novo o template name do remoto registrado por Pull e troca
// o template salvo pelo novo. Se o commit do remoto for o mesmo, não mexe em
// nada e devolve updated = false. Se a troca falhar, o template antigo volta.
func Update(name string) (target string, m manifest.Manifest, remote Remote, updated bool, err error) {
	if err := project.ValidateProjectName(name); err != nil {
		return "", manifest.Manifest{}, Remote{}, false, fmt.Errorf("nome de template inválido: %w", err)
	}
	templatesDir, err := EnsureTemplatesDir()
	if err != nil {
		return "", manifest.Manifest{}, Remote{}, false, err
	}
	remotes, err := readRemotes(templatesDir)
	if err != nil {
		return "", manifest.Manifest{}, Remote{}, false, err
	}
	saved, ok := remotes[name]
	if !ok {
		return "", manifest.Manifest{}, Remote{}, false, fmt.Errorf("template %q não veio de um repositório remoto; use: crudding template pull <url> %s", name, name)
	}
	target, current, err := Get(name)
	if err != nil {
		return "", manifest.Manifest{}, Remote{}, false, err
	}

	source, commit, cleanup, err := saved.clone()
	if err != nil {
		return "", manifest.Manifest{}, Remote{}, false, err
	}
	defer cleanup()
	if commit == saved.Commit {
		return target, current, saved, false, nil
	}

	backup := filepath.Join(templatesDir, "."+name+".old")
	if err := os.RemoveAll(backup); err != nil {
		return "", manifest.Manifest{}, Remote{}, false, fmt.Errorf("limpar %s: %w", backup, err)
	}
	if err := os.Rename(target, backup); err != nil {
		return "", manifest.Manifest{}, Remote{}, false, fmt.Errorf("guardar a versão atual do template: %w", err)
	}
	restore := func(cause error) error {
		_ = os.RemoveAll(target)
		if renameErr := os.Rename(backup, target); renameErr != nil {
			return errors.Join(cause, fmt.Errorf("restaurar o template antigo (ele ficou em %s): %w", backup, renameErr))
		}
		return cause
	}
	if _, m, err = Save(source, name); err != nil {
		return "", manifest.Manifest{}, Remote{}, false, restore(err)
	}
	saved.Commit = commit
	saved.PulledAt = time.Now().UTC().Truncate(time.Second)
	if err := setRemote(templatesDir, name, &saved); err != nil {
		return "", manifest.Manifest{}, Remote{}, false, restore(err)
	}
	_ = os.RemoveAll(backup)
	return target, m, saved, true, nil
}

// Remotes devolve a origem dos templates baixados por Pull, pelo nome.
func Remotes() (map[string]Remote, error) {
	templatesDir, err := TemplatesDir()
	if err != nil {
		return nil, err
	}
	return readRemotes(templatesDir)
}

func (r Remote) validate() error {
	if r.URL == "" {
		return errors.New("informe a URL do repositório git: crudding template pull <url> [nome]")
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
// pasta do template (a raiz ou Path), o commit clonado e a função que apaga
// a pasta temporária.
func (r Remote) clone() (source, commit string, cleanup func(), err error) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return "", "", nil, errors.New("o git não foi encontrado no PATH; instale o git para baixar templates remotos")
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

	repo := filepath.Join(tmp, "repo")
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

	source = repo
	if r.Path != "" {
		source = filepath.Join(repo, filepath.FromSlash(r.Path))
		// A subpasta (ou um trecho dela) pode ser um symlink para fora do clone.
		resolved, err := filepath.EvalSymlinks(source)
		if err != nil {
			return "", "", nil, fmt.Errorf("subpasta %q não existe no repositório", r.Path)
		}
		repoResolved, err := filepath.EvalSymlinks(repo)
		if err != nil {
			return "", "", nil, err
		}
		if rel, err := filepath.Rel(repoResolved, resolved); err != nil || !filepath.IsLocal(rel) {
			return "", "", nil, fmt.Errorf("subpasta %q aponta para fora do repositório", r.Path)
		}
		if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
			return "", "", nil, fmt.Errorf("subpasta %q não é uma pasta", r.Path)
		}
		source = resolved
	}
	return source, commit, removeTmp, nil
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

func readRemotes(templatesDir string) (map[string]Remote, error) {
	path := filepath.Join(templatesDir, RemotesFile)
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]Remote{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ler %s: %w", path, err)
	}
	remotes := map[string]Remote{}
	if err := json.Unmarshal(content, &remotes); err != nil {
		return nil, fmt.Errorf("decodificar %s: %w", path, err)
	}
	return remotes, nil
}

// setRemote grava (ou, com remote nil, apaga) a origem do template name.
func setRemote(templatesDir, name string, remote *Remote) error {
	remotes, err := readRemotes(templatesDir)
	if err != nil {
		return err
	}
	if remote == nil {
		if _, ok := remotes[name]; !ok {
			return nil
		}
		delete(remotes, name)
	} else {
		remotes[name] = *remote
	}
	content, err := json.MarshalIndent(remotes, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(templatesDir, RemotesFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(content, '\n'), 0o644); err != nil {
		return fmt.Errorf("gravar %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("gravar %s: %w", path, err)
	}
	return nil
}
