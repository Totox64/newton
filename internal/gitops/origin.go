package gitops

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"
)

// Origin rend l'adresse du dépôt distant origin de dir, ou rien si elle ne peut pas être lue.
// L'adresse peut contenir un jeton : ne pas la journaliser.
func Origin(ctx context.Context, dir string) string {
	if dir == "" {
		return "" // git lirait alors le dépôt du dossier courant
	}
	out, err := git(ctx, dir, "config", "--get", "remote.origin.url")
	if err != nil {
		return ""
	}
	return out
}

// SameRepo dit si deux adresses désignent le même dépôt.
func SameRepo(a, b string) bool {
	ka := repoKey(a)
	return ka != "" && ka == repoKey(b)
}

// repoKey ramène une adresse distante à « hôte/chemin », sans utilisateur, port, « .git » ni barre finale, en
// minuscules. Un chemin local est seulement nettoyé et garde sa casse.
func repoKey(address string) string {
	address = strings.TrimSpace(address)
	if address == "" {
		return ""
	}
	if path, ok := strings.CutPrefix(address, "file://"); ok {
		return filepath.Clean(path)
	}
	var host, path string
	if strings.Contains(address, "://") {
		u, err := url.Parse(address)
		if err != nil {
			return ""
		}
		host, path = u.Hostname(), u.Path
	} else {
		// Forme courte « [utilisateur@]hôte:chemin » : le deux-points vient avant toute barre.
		before, after, ok := strings.Cut(address, ":")
		if !ok || strings.Contains(before, "/") {
			return filepath.Clean(address)
		}
		host, path = before[strings.LastIndex(before, "@")+1:], after
	}
	path = strings.Trim(strings.ToLower(path), "/")
	path = strings.TrimRight(strings.TrimSuffix(path, ".git"), "/")
	return strings.ToLower(host) + "/" + path
}
