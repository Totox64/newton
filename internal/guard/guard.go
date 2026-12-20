// Package guard repère, dans le diff d'un ticket, ce qui touche aux deux interdits des agents :
// la configuration de la CI et les tests existants.
package guard

import (
	"path"
	"slices"
	"strings"

	"newton/internal/gitops"
)

// ciDirs et ciNames désignent la configuration de CI des plateformes courantes.
var (
	ciDirs  = []string{".github/workflows/", ".github/actions/", ".circleci/"}
	ciNames = map[string]bool{".gitlab-ci.yml": true, ".travis.yml": true, "Jenkinsfile": true,
		"azure-pipelines.yml": true, "bitbucket-pipelines.yml": true}
)

func isCI(p string) bool {
	for _, d := range ciDirs {
		if strings.HasPrefix(p, d) {
			return true
		}
	}
	return ciNames[path.Base(p)]
}

// CIFiles liste les fichiers de CI touchés, sous leur ancien comme sous leur nouveau nom. Triés, sans doublon.
func CIFiles(changes []gitops.Change) []string {
	var out []string
	for _, c := range changes {
		for _, p := range []string{c.Path, c.OldPath} {
			if p != "" && isCI(p) && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out
}

var (
	testSuffixes = []string{"_test.go", "_test.py", "Test.java", "Test.kt", "_spec.rb"}
	testDirs     = map[string]bool{"test": true, "tests": true, "__tests__": true, "spec": true}
	jsExts       = []string{".js", ".jsx", ".ts", ".tsx", ".mjs"}
)

// IsTest dit si un chemin désigne un fichier de test.
func IsTest(p string) bool {
	base := path.Base(p)
	for _, s := range testSuffixes {
		if strings.HasSuffix(base, s) {
			return true
		}
	}
	if strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py") {
		return true
	}
	for _, ext := range jsExts {
		if strings.HasSuffix(base, ".test"+ext) || strings.HasSuffix(base, ".spec"+ext) {
			return true
		}
	}
	dirs := strings.Split(path.Dir(p), "/")
	return slices.ContainsFunc(dirs, func(d string) bool { return testDirs[d] })
}

// TouchedTests liste les tests qui existaient avant le ticket et qu'il modifie, supprime ou renomme
// (sous leur ancien nom). Un test ajouté n'en fait jamais partie. Triés, sans doublon.
func TouchedTests(changes []gitops.Change) []string {
	var out []string
	for _, c := range changes {
		p := ""
		switch c.Status {
		case 'M', 'T', 'D':
			p = c.Path
		case 'R':
			p = c.OldPath
		}
		if p != "" && IsTest(p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}
