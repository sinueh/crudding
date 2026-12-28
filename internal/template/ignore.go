package template

import (
	"bytes"
	"fmt"
	"path"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
)

// alwaysIgnored nunca vai para um template: o que se baixa de novo e segredos.
var alwaysIgnored = []string{".git", ".env", "node_modules", ".venv", "venv", "__pycache__", manifest.UpdatesDir}

// ignoreMatcher implementa o subconjunto do .gitignore aceito no campo ignore:
// "/" final é removida, "**/" inicial vale qualquer nível, padrão com "/" casa
// com o caminho relativo inteiro e padrão sem "/" casa com o nome de qualquer
// item.
type ignoreMatcher struct {
	paths []string
	names []string
}

func newIgnoreMatcher(patterns []string) (ignoreMatcher, error) {
	var m ignoreMatcher
	for _, pattern := range patterns {
		clean := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(pattern), "/"), "**/")
		if clean == "" {
			continue
		}
		if _, err := path.Match(clean, ""); err != nil {
			return ignoreMatcher{}, fmt.Errorf("padrão de ignore inválido %q: %w", pattern, err)
		}
		if strings.Contains(clean, "/") {
			m.paths = append(m.paths, strings.TrimPrefix(clean, "/"))
		} else {
			m.names = append(m.names, clean)
		}
	}
	return m, nil
}

func (m ignoreMatcher) match(rel string) bool {
	for _, pattern := range m.paths {
		if ok, _ := path.Match(pattern, rel); ok {
			return true
		}
	}
	base := path.Base(rel)
	for _, pattern := range m.names {
		if ok, _ := path.Match(pattern, base); ok {
			return true
		}
	}
	return false
}

// isBinary usa a mesma heurística do git: um byte NUL no começo do arquivo.
func isBinary(content []byte) bool {
	return bytes.IndexByte(content[:min(len(content), 8000)], 0) >= 0
}
