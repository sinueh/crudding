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
// Pares em camelCase/PascalCase compostos (ex.: "JavaStarter", "javaStarter",
// "App1") também casam em fronteiras de identificador composto
// ("JavaStarterApplication", "getJavaStarter", "App1Application"). Pares em
// PascalCase de uma palavra com pelo menos 3 caracteres (ex.: "Demo") também
// casam no início de um identificador seguido de maiúscula ("DemoApplication",
// "DemoApplicationTests"), sem alterar ocorrências no meio ("MyDemo").
func (r *WordReplacer) Replace(text string) string {
	var out strings.Builder
	last := 0 // o que já foi copiado para out
	for at := 0; at < len(text); {
		prevIsWord := at > 0 && isWordByte(text[at-1])
		found := -1
		for index, pair := range r.pairs {
			src := pair[0]
			if !strings.HasPrefix(text[at:], src) {
				continue
			}
			compound := isCompoundCamel(src)
			pascalPrefix := !compound && isPascalWord(src)
			if prevIsWord {
				// Só permite começar no meio de um identificador se for PascalCase
				// composto precedido por letra minúscula (ex.: getJavaStarter).
				if !compound || !isUpperASCII(src[0]) || !isLowerASCII(text[at-1]) {
					continue
				}
			}
			end := at + len(src)
			if end < len(text) && isWordByte(text[end]) && isWordByte(src[len(src)-1]) {
				// Permite terminar antes de maiúscula em camel/Pascal composto
				// (JavaStarterApplication, App1Application) ou em prefixo
				// PascalCase de uma palavra no início do identificador (DemoApplication).
				if (!compound && !pascalPrefix) || !isUpperASCII(text[end]) {
					continue
				}
			}
			found = index
			break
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

func isUpperASCII(b byte) bool { return b >= 'A' && b <= 'Z' }
func isLowerASCII(b byte) bool { return b >= 'a' && b <= 'z' }
func isDigitASCII(b byte) bool { return b >= '0' && b <= '9' }

// isCompoundCamel diz se s é um identificador camelCase ou PascalCase com mais
// de uma palavra (só letras/dígitos ASCII e pelo menos uma transição
// minúscula/dígito -> maiúscula ou letra -> dígito, ex.: "JavaStarter",
// "javaStarter", "App1").
func isCompoundCamel(s string) bool {
	if len(s) < 2 {
		return false
	}
	hasBoundary := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !isLowerASCII(b) && !isUpperASCII(b) && !isDigitASCII(b) {
			return false
		}
		if i > 0 {
			prev := s[i-1]
			if (isUpperASCII(b) && (isLowerASCII(prev) || isDigitASCII(prev))) ||
				(isDigitASCII(b) && (isLowerASCII(prev) || isUpperASCII(prev))) {
				hasBoundary = true
			}
		}
	}
	return hasBoundary
}

// isPascalWord diz se s é uma palavra simples em PascalCase com pelo menos 3
// caracteres ASCII (maiúscula seguida só de minúsculas, ex.: "Demo").
func isPascalWord(s string) bool {
	if len(s) < 3 || !isUpperASCII(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isLowerASCII(s[i]) {
			return false
		}
	}
	return true
}

// isWordByte diz se b é parte de uma palavra: letra, número ou um byte de um
// caractere fora do ASCII (ex.: ç).
func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
}
