package project

import (
	"cmp"
	"slices"
	"strings"
)

// NewReplacer troca vários textos de uma vez, a partir de pares {antigo, novo}.
// Os mais longos vêm primeiro, porque o strings.Replacer decide empates pela
// ordem. De um antigo repetido vale o primeiro par.
func NewReplacer(pairs [][2]string) *strings.Replacer {
	var args []string
	for _, pair := range sortPairs(pairs) {
		args = append(args, pair[0], pair[1])
	}
	return strings.NewReplacer(args...)
}

// sortPairs tira os pares sem antigo ou com um antigo repetido e põe os mais
// longos primeiro.
func sortPairs(pairs [][2]string) [][2]string {
	var kept [][2]string
	for _, pair := range pairs {
		if pair[0] != "" && !slices.ContainsFunc(kept, func(other [2]string) bool { return other[0] == pair[0] }) {
			kept = append(kept, pair)
		}
	}
	slices.SortStableFunc(kept, func(a, b [2]string) int { return cmp.Compare(len(b[0]), len(a[0])) })
	return kept
}

// WordReplacer troca vários textos de uma vez, como o NewReplacer, mas só onde
// eles não estão colados a uma letra ou um número: o nome "api" muda em
// "api/handlers" e em "api_test.go", não em "fastapi" nem em "apiKey".
type WordReplacer struct{ pairs [][2]string }

// NewWordReplacer cria um WordReplacer a partir de pares {antigo, novo}.
func NewWordReplacer(pairs [][2]string) *WordReplacer {
	return &WordReplacer{sortPairs(pairs)}
}

// Replace devolve text com as trocas feitas.
func (r *WordReplacer) Replace(text string) string {
	var out strings.Builder
	last := 0 // o que já foi copiado para out
	for at := 0; at < len(text); {
		if at > 0 && isWordByte(text[at-1]) {
			at++
			continue
		}
		found := -1
		for index, pair := range r.pairs {
			end := at + len(pair[0])
			if strings.HasPrefix(text[at:], pair[0]) && (end == len(text) || !isWordByte(text[end]) || !isWordByte(pair[0][len(pair[0])-1])) {
				found = index
				break
			}
		}
		if found < 0 {
			at++
			continue
		}
		out.WriteString(text[last:at])
		out.WriteString(r.pairs[found][1])
		at += len(r.pairs[found][0])
		last = at
	}
	if last == 0 {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

// isWordByte diz se b é parte de uma palavra: letra, número ou um byte de um
// caractere fora do ASCII (ex.: ç).
func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
}
