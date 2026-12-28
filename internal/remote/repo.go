package remote

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Version é um ponto do repositório: uma tag, uma branch ou, com Name vazio, um
// commit qualquer.
type Version struct {
	Name   string
	Commit string
}

// Repo é um clone com todo o histórico, para comparar versões.
type Repo struct {
	remote        Remote
	git, tmp, dir string
}

// Open clona o repositório de remote numa pasta temporária, que o Close apaga.
func Open(remote Remote) (*Repo, error) {
	if err := remote.validate(); err != nil {
		return nil, err
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, errors.New("o git não foi encontrado no PATH; instale o git para baixar de um repositório")
	}
	tmp, err := os.MkdirTemp("", "crudding-repo-*")
	if err != nil {
		return nil, fmt.Errorf("criar pasta temporária: %w", err)
	}
	r := &Repo{remote: remote, git: git, tmp: tmp, dir: filepath.Join(tmp, "repo")}
	if _, err := runGit(git, "-c", "protocol.ext.allow=never", "clone", "--quiet", "--no-checkout", "--", remote.URL, r.dir); err != nil {
		r.Close()
		return nil, fmt.Errorf("clonar %s: %w", remote.Public(), err)
	}
	return r, nil
}

func (r *Repo) Close() { _ = os.RemoveAll(r.tmp) }

func (r *Repo) run(args ...string) (string, error) {
	out, err := runGit(r.git, append([]string{"-c", "protocol.ext.allow=never", "-C", r.dir}, args...)...)
	return strings.TrimSpace(out), err
}

// commit devolve o commit de ref, ou "".
func (r *Repo) commit(ref string) string {
	if strings.ContainsAny(ref, "~^:{ ") { // sintaxe de revisão do git, não um nome
		return ""
	}
	out, err := r.run("rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return ""
	}
	return out
}

func (r *Repo) tag(name string) string    { return r.commit("refs/tags/" + name) }
func (r *Repo) branch(name string) string { return r.commit("refs/remotes/origin/" + name) }

var commitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// Resolve acha uma versão pelo nome da tag (v3 também como 3), da branch ou pelo
// commit.
func (r *Repo) Resolve(name string) (Version, error) {
	names := []string{name}
	if name != "" && name[0] >= '0' && name[0] <= '9' {
		names = append(names, "v"+name)
	}
	for _, name := range names {
		if commit := r.tag(name); commit != "" {
			return Version{name, commit}, nil
		}
	}
	if commit := r.branch(name); commit != "" {
		return Version{name, commit}, nil
	}
	if commitPattern.MatchString(name) {
		commit := r.commit(name)
		if commit == "" && len(name) >= 40 {
			// Fora de qualquer branch (ex.: depois de um push forçado).
			if _, err := r.run("fetch", "--quiet", "origin", name); err == nil {
				commit = r.commit(name)
			}
		}
		if commit != "" {
			return Version{"", commit}, nil
		}
	}
	return Version{}, fmt.Errorf("a versão %q não existe em %s", name, r.remote.Public())
}

// Latest é a versão mais nova para quem está em ref: o topo da branch, se ref for
// uma; senão, a maior tag de versão (sem contar as de pré-lançamento) ou, sem
// nenhuma, o topo da branch padrão.
func (r *Repo) Latest(ref string) (Version, error) {
	if ref != "" && r.tag(ref) == "" {
		if commit := r.branch(ref); commit != "" {
			return Version{ref, commit}, nil
		}
	}
	tags, err := r.Tags()
	if err != nil {
		return Version{}, err
	}
	for _, tag := range tags {
		if number, ok := parseVersion(tag.Name); ok && number.pre == "" {
			return tag, nil
		}
	}
	if commit := r.branch("HEAD"); commit != "" {
		return Version{"", commit}, nil
	}
	return Version{}, fmt.Errorf("%s não tem branch padrão; informe a versão", r.remote.Public())
}

// Tags lista as tags, da maior versão para a menor; as que não são versões vêm
// no fim.
func (r *Repo) Tags() ([]Version, error) {
	out, err := r.run("tag", "--list")
	if err != nil {
		return nil, fmt.Errorf("listar as tags: %w", err)
	}
	var tags []Version
	for _, name := range strings.Fields(out) {
		if commit := r.tag(name); commit != "" {
			tags = append(tags, Version{name, commit})
		}
	}
	slices.SortStableFunc(tags, func(a, b Version) int {
		left, leftOK := parseVersion(a.Name)
		right, rightOK := parseVersion(b.Name)
		switch {
		case leftOK && rightOK:
			return right.compare(left)
		case leftOK:
			return -1
		case rightOK:
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return tags, nil
}

// Contains diz se commit tem older no histórico.
func (r *Repo) Contains(commit, older string) bool {
	_, err := r.run("merge-base", "--is-ancestor", older, commit)
	return err == nil
}

// Checkout põe os arquivos de commit numa pasta, que some no Close, e devolve a
// pasta pedida nela (a raiz ou Path).
func (r *Repo) Checkout(commit string) (string, error) {
	dir := filepath.Join(r.tmp, commit, r.remote.repoDirName())
	if _, err := os.Stat(dir); err != nil {
		if _, err := r.run("worktree", "add", "--quiet", "--detach", dir, commit); err != nil {
			return "", fmt.Errorf("abrir o commit %.8s: %w", commit, err)
		}
	}
	source, err := r.remote.subdir(dir)
	if err != nil {
		return "", fmt.Errorf("commit %.8s: %w", commit, err)
	}
	return source, nil
}

var (
	versionPattern  = regexp.MustCompile(`^v?(\d{1,9})(?:\.(\d{1,9}))?(?:\.(\d{1,9}))?(?:-([0-9A-Za-z.-]+))?(?:\+.*)?$`)
	webCredentials  = regexp.MustCompile(`(?i)^(https?://)[^/]*@`)
	otherCredential = regexp.MustCompile(`(?i)^([a-z][a-z0-9+.-]*://[^/:@]*):[^/]*@`)
)

type versionNumber struct {
	parts [3]int
	pre   string
}

// parseVersion lê v3, 3.1, v3.1.4 e v3.0.0-rc.1.
func parseVersion(name string) (versionNumber, bool) {
	match := versionPattern.FindStringSubmatch(name)
	if match == nil {
		return versionNumber{}, false
	}
	number := versionNumber{pre: match[4]}
	for index := range number.parts {
		number.parts[index], _ = strconv.Atoi(match[index+1]) // vazio vale 0
	}
	return number, true
}

func (n versionNumber) compare(other versionNumber) int {
	if order := slices.Compare(n.parts[:], other.parts[:]); order != 0 {
		return order
	}
	switch {
	case n.pre == other.pre:
		return 0
	case n.pre == "": // 3.0 é mais nova que 3.0-rc
		return 1
	case other.pre == "":
		return -1
	}
	return comparePre(strings.Split(n.pre, "."), strings.Split(other.pre, "."))
}

// comparePre segue o semver: trechos numéricos comparam como número.
func comparePre(a, b []string) int {
	return slices.CompareFunc(a, b, func(x, y string) int {
		left, leftErr := strconv.Atoi(x)
		right, rightErr := strconv.Atoi(y)
		switch {
		case leftErr == nil && rightErr == nil:
			return cmp.Compare(left, right)
		case leftErr == nil:
			return -1
		case rightErr == nil:
			return 1
		}
		return cmp.Compare(x, y)
	})
}

// Public é a URL sem usuário e senha, para gravar em arquivos que vão para o git.
func (r Remote) Public() string {
	return otherCredential.ReplaceAllString(webCredentials.ReplaceAllString(r.URL, "$1"), "$1@")
}
