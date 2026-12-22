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

// Origin dit d'où vient le poids d'une commande.
type Origin string

// Origines d'un poids.
const (
	OriginLearned   Origin = "appris" // mesures de la même action
	OriginEstimated Origin = "estimé" // mesures de commandes proches
	OriginStart     Origin = "départ" // aucune mesure : StartWeight
	OriginNone      Origin = "aucune" // commande non pesée
)

// Book regroupe les mesures d'un projet, par action et par famille.
type Book struct {
	actions  map[string][]float64 // une action connue sans mesure exploitable a une liste vide
	families map[string][]float64
}

// NewBook rend un livre vide.
func NewBook() *Book {
	return &Book{actions: map[string][]float64{}, families: map[string][]float64{}}
}

// Add ajoute la mesure d'une commande, des plus anciennes aux plus récentes. ok est faux si sa charge est inconnue.
func (b *Book) Add(cmd, workdir string, load float64, ok bool) {
	norm, weighs := Normalize(cmd, workdir)
	if !weighs {
		return
	}
	loads := b.actions[norm]
	if ok {
		loads = append(loads, load)
		if family, found := Family(cmd, workdir); found {
			b.families[family] = append(b.families[family], load)
		}
	}
	b.actions[norm] = loads
}

// Weigh rend le poids d'une commande lancée dans workdir et son origine : appris de son action, sinon estimé
// d'après sa famille, sinon StartWeight. Une commande non pesée a 0 et OriginNone.
func (b *Book) Weigh(cmd, workdir string) (int, Origin) {
	norm, ok := Normalize(cmd, workdir)
	if !ok {
		return 0, OriginNone
	}
	if loads := b.actions[norm]; len(loads) > 0 {
		w, _, _ := Learn(loads)
		return w, OriginLearned
	}
	if family, found := Family(cmd, workdir); found {
		if loads := b.families[family]; len(loads) > 0 {
			w, _, _ := Learn(loads)
			return w, OriginEstimated
		}
	}
	return StartWeight, OriginStart
}

// Exact rend l'action de la commande, vide si elle est inconnue.
func (b *Book) Exact(cmd, workdir string) []Action {
	norm, ok := Normalize(cmd, workdir)
	if !ok {
		return nil
	}
	loads, known := b.actions[norm]
	if !known {
		return nil
	}
	w, n, heavy := Learn(loads)
	return []Action{{Command: norm, Weight: w, Samples: n, Heavy: heavy}}
}
