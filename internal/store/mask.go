package store

import (
	"sort"
	"strings"
)

// Masque remplace un token d'abonnement dans un texte.
const Masque = "[token masqué]"

// MaskTokens remplace la valeur exacte de chaque token non vide, les plus longs d'abord.
func MaskTokens(text string, tokens []string) string {
	sorted := make([]string, 0, len(tokens))
	for _, t := range tokens {
		if t != "" {
			sorted = append(sorted, t)
		}
	}
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, t := range sorted {
		text = strings.ReplaceAll(text, t, Masque)
	}
	return text
}
