package actweight

import (
	"path"
	"regexp"
	"strings"
)

var (
	// plainAssignment est une affectation de tête qu'on peut ignorer : sa valeur n'exécute et ne cite rien.
	plainAssignment = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*=[^$\"'`()]*$")
	programWord     = regexp.MustCompile(`^[A-Za-z0-9_.+/-]+$`)
	subcommandWord  = regexp.MustCompile(`^[a-z][a-z0-9_:-]*$`)
)

// Family rend la famille d'une commande lancée dans workdir : le programme et la sous-commande de son premier
// segment pesé reconnaissable (« go test », « python3 »). Deux commandes de même famille sont proches. ok est
// faux si aucun segment n'est reconnaissable.
func Family(cmd, workdir string) (string, bool) {
	for _, s := range weighed(cmd, workdir) {
		words := strings.Fields(s)
		for len(words) > 0 && plainAssignment.MatchString(words[0]) {
			words = words[1:]
		}
		if len(words) == 0 || !programWord.MatchString(words[0]) {
			continue
		}
		family := path.Base(words[0])
		if len(words) > 1 && subcommandWord.MatchString(words[1]) {
			family += " " + words[1]
		}
		return family, true
	}
	return "", false
}
