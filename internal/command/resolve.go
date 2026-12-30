package command

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
)

// O project.crud tem as linhas de comando, e o manifest.LockFile, o que cada uma
// criou. Load junta os dois: executa as receitas na mesma ordem, sem gravar nada,
// para saber os argumentos e vars, e troca o que elas fariam hoje pelo que está no
// lock. Só o que falta nele (o arquivo foi apagado) fica como as receitas dizem.

// errDone é executar de novo algo que já foi executado.
var errDone = errors.New("já foi executado")

// migrationPattern entra no lugar do número da migração, que só o disco sabe.
const migrationPattern = "[0-9][0-9][0-9][0-9][0-9][0-9]"

// Load lê o projeto em root com o que cada comando fez.
func Load(root string) (manifest.Manifest, error) {
	m, err := manifest.Read(root)
	if err != nil {
		return manifest.Manifest{}, err
	}
	return Resolve(root, m)
}

func load(root string, catalog *Catalog) (manifest.Manifest, error) {
	m, err := manifest.Read(root)
	if err != nil {
		return manifest.Manifest{}, err
	}
	return resolve(root, m, catalog), nil
}

// LoadWithCatalog lê o projeto em root usando catalog para resolver as receitas.
func LoadWithCatalog(root string, catalog *Catalog) (manifest.Manifest, error) {
	return load(root, catalog)
}

// Resolve completa m, lido de outros arquivos, como Load faz com o do projeto.
func Resolve(root string, m manifest.Manifest) (manifest.Manifest, error) {
	catalog, err := OpenCatalog(root)
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer catalog.Close()
	return resolve(root, m, catalog), nil
}

// resolve troca as linhas de m pelas execuções completas. A que a receita não
// consegue mais refazer fica com Err, sem impedir as outras.
func resolve(root string, m manifest.Manifest, catalog *Catalog) manifest.Manifest {
	if m.Legacy { // os registros antigos já vêm completos
		return m
	}
	s := &session{root: root, m: m, catalog: catalog, replay: true, lock: m.Lock, loadedFromLock: map[string]bool{}}
	s.m.Commands, s.m.Lock = nil, nil
	for _, run := range m.Commands {
		done := len(s.m.Commands)
		tokens, err := manifest.SplitLine(run.Line)
		if err == nil {
			err = s.step(Step{Command: tokens[0], Args: tokens[1:]}, run.Line)
		}
		if err == nil || errors.Is(err, errDone) { // repetida por um merge no git: sai na próxima gravação
			continue
		}
		s.m.Commands = s.m.Commands[:done:done]
		s.recover(run.Line, tokens, err)
	}
	s.populateReplaySlotMarks(s.loadedFromLock)
	return s.m
}

// recover registra, só com o lock, o comando de line, que falhou com err.
func (s *session) recover(line string, tokens []string, err error) {
	failed := manifest.Run{Line: line, Err: err, Lost: true}
	if len(tokens) > 0 {
		failed.Command = tokens[0]
		// Sem a receita, não se sabe qual argumento é o nome.
		for _, token := range append(slices.Clone(tokens[1:]), "") {
			name := token[strings.Index(token, ":")+1:]
			if _, ok := s.lock[manifest.Key(tokens[0], name)]; ok {
				if s.m.Has(manifest.Key(tokens[0], name)) {
					return // repetida
				}
				failed.Name, failed.Lost = name, false
				break
			}
		}
		if failed.Lost && len(tokens) > 1 && snakePattern.MatchString(tokens[1]) {
			failed.Name = tokens[1]
		}
	}
	if !failed.Lost {
		s.recovering = append(s.recovering, failed.Key())
		s.fromLock(&failed)
	}
	s.m.Commands = append(s.m.Commands, failed)
}

// fromLock completa run com o que está no lock, acrescentando antes as execuções
// que ele usou e a receita não usa mais. Diz se o lock tem run.
func (s *session) fromLock(run *manifest.Run) bool {
	record, ok := s.lock[run.Key()]
	if !ok {
		return false
	}
	if s.loadedFromLock != nil {
		s.loadedFromLock[run.Key()] = true
	}
	run.Files, run.Kept, run.Shared, run.Inserts = record.Files, record.Kept, record.Shared, record.Inserts
	run.Merges, run.Merged, run.Uses = record.Merges, record.Merged, nil
	for _, key := range record.Uses {
		if !s.m.Has(key) && key != run.Key() && !slices.Contains(s.recovering, key) {
			used := manifest.Run{}
			used.Command, used.Name, _ = strings.Cut(key, " ")
			s.recovering = append(s.recovering, key) // um lock editado pode ter um ciclo
			if !s.fromLock(&used) {
				continue
			}
			s.m.Commands = append(s.m.Commands, used)
		}
		appendNew(&run.Uses, key)
	}
	return true
}

// onDisk acha o arquivo de um caminho com migrationPattern: o mais novo, se houver
// mais de um. Sem o padrão, devolve o próprio caminho.
func (s *session) onDisk(rel string) (string, bool) {
	if !strings.Contains(rel, migrationPattern) {
		return rel, true
	}
	entries, _ := os.ReadDir(filepath.Join(s.root, filepath.FromSlash(path.Dir(rel))))
	for _, entry := range slices.Backward(entries) {
		if ok, _ := path.Match(path.Base(rel), entry.Name()); ok {
			return path.Join(path.Dir(rel), entry.Name()), true
		}
	}
	return "", false
}
