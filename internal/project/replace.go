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
	var kept [][2]string
	for _, pair := range pairs {
		if pair[0] != "" && !slices.ContainsFunc(kept, func(other [2]string) bool { return other[0] == pair[0] }) {
			kept = append(kept, pair)
		}
	}
	slices.SortStableFunc(kept, func(a, b [2]string) int { return cmp.Compare(len(b[0]), len(a[0])) })
	var args []string
	for _, pair := range kept {
		args = append(args, pair[0], pair[1])
	}
	return strings.NewReplacer(args...)
}
