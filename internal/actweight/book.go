package actweight

import (
	"path"
	"regexp"
	"strings"

	"newton/internal/store"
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
	name, _, ok := family(weighed(cmd, workdir))
	return name, ok
}

// family is Family over weighed segments, with the words of the segment it was read from, leading assignments removed.
func family(segs []string) (string, []string, bool) {
	for _, s := range segs {
		words := strings.Fields(s)
		for len(words) > 0 && plainAssignment.MatchString(words[0]) {
			words = words[1:]
		}
		if len(words) == 0 || !programWord.MatchString(words[0]) {
			continue
		}
		name := path.Base(words[0])
		if len(words) > 1 && subcommandWord.MatchString(words[1]) {
			name += " " + words[1]
		}
		return name, words, true
	}
	return "", nil, false
}

// Group returns the set of close commands used to estimate the weight of a command: its Family, read without the
// text of its here-documents. Go commands are further split by scope: named test (-run), whole project (./...), others.
func Group(cmd, workdir string) (string, bool) {
	name, words, ok := family(withoutHeredocs(cmd, workdir))
	if !ok || path.Base(words[0]) != "go" {
		return name, ok
	}
	scope := ""
	for _, w := range words[1:] {
		flag, _, _ := strings.Cut(w, "=")
		if flag == "-run" || flag == "--run" {
			return name + " -run", true
		}
		if strings.Trim(w, `"'`) == "./..." {
			scope = " ./..."
		}
	}
	return name + scope, true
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

// Book holds the measures of a project, by action and by group of close commands.
type Book struct {
	actions map[string][]sample // une action connue sans mesure exploitable a une liste vide
	groups  map[string][]sample
	group   func(cmd, workdir string) (string, bool)
	norm    func(cmd, workdir string) (string, bool)
}

// sample is what the book keeps of a usable measure.
type sample struct {
	load  float64
	light bool
}

// NewBook returns an empty book, which estimates by Group.
func NewBook() *Book { return newBook(Normalize, Group) }

// NewOldBook returns an empty book which applies the previous rule (OldNormalize and Family), for the replay.
func NewOldBook() *Book { return newBook(OldNormalize, Family) }

func newBook(norm, group func(cmd, workdir string) (string, bool)) *Book {
	return &Book{actions: map[string][]sample{}, groups: map[string][]sample{}, group: group, norm: norm}
}

// Add ajoute la mesure d'une commande, des plus anciennes aux plus récentes. ok est faux si sa charge est inconnue.
// Une mesure ajoutée ainsi n'est pas légère.
func (b *Book) Add(cmd, workdir string, load float64, ok bool) {
	b.add(cmd, workdir, sample{load: load}, ok)
}

// AddMeasure is Add from the measure itself, which also tells whether it is light.
func (b *Book) AddMeasure(m store.CommandMeasure, workdir string, sh Share) {
	load, ok := Load(m, sh)
	b.add(m.Command, workdir, sample{load, Light(m)}, ok)
}

func (b *Book) add(cmd, workdir string, s sample, ok bool) {
	norm, weighs := b.norm(cmd, workdir)
	if !weighs {
		return
	}
	samples := b.actions[norm]
	if ok {
		samples = append(samples, s)
		if group, found := b.group(cmd, workdir); found {
			b.groups[group] = append(b.groups[group], s)
		}
	}
	b.actions[norm] = samples
}

// Weigh rend le poids d'une commande lancée dans workdir et son origine : appris de son action, sinon estimé
// d'après les commandes proches, sinon StartWeight. Une commande non pesée a 0 et OriginNone. Only the measures of the
// action itself can give it a weight of 0: an estimate is at least 1.
func (b *Book) Weigh(cmd, workdir string) (int, Origin) {
	norm, ok := b.norm(cmd, workdir)
	if !ok {
		return 0, OriginNone
	}
	if samples := b.actions[norm]; len(samples) > 0 {
		if mostlyLight(samples) {
			return 0, OriginLearned
		}
		w, _, _ := Learn(loads(samples))
		return w, OriginLearned
	}
	if group, found := b.group(cmd, workdir); found {
		if samples := b.groups[group]; len(samples) > 0 {
			w, _, _ := Learn(loads(samples))
			return w, OriginEstimated
		}
	}
	return StartWeight, OriginStart
}

// mostlyLight reports whether, among the last History samples (at least one), the latest one is light and so are
// 9 out of 10, with the same rank as Learn: under 10 samples, all of them.
func mostlyLight(samples []sample) bool {
	samples = samples[max(0, len(samples)-History):]
	n, light := len(samples), 0
	for _, s := range samples {
		if s.light {
			light++
		}
	}
	return samples[n-1].light && light >= (9*n+9)/10
}

func loads(samples []sample) []float64 {
	out := make([]float64, len(samples))
	for i, s := range samples {
		out[i] = s.load
	}
	return out
}

// Exact rend l'action de la commande, vide si elle est inconnue.
func (b *Book) Exact(cmd, workdir string) []Action {
	norm, ok := b.norm(cmd, workdir)
	if !ok {
		return nil
	}
	samples, known := b.actions[norm]
	if !known {
		return nil
	}
	w, n, heavy := Learn(loads(samples))
	return []Action{{Command: norm, Weight: w, Samples: n, Heavy: heavy}}
}
