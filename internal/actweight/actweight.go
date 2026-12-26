// Package actweight contient la règle des actions et de leur poids appris.
// Elle est pure (sans base ni horloge) : l'écran d'un projet s'en sert pour lister ses actions.
package actweight

import (
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"newton/internal/store"
)

const (
	// Capacity est la capacité totale de la machine, en points.
	Capacity = 10
	// StartWeight est le poids d'une action sans mesure exploitable.
	StartWeight = 3
	// History est le nombre de mesures exploitables gardées pour apprendre le poids d'une action.
	History = 10
	// HeavyLoad est la charge (fraction de la part de machine) au-dessus de laquelle une action est « trop lourde ».
	HeavyLoad = 0.50
	// MaxWeight est le poids le plus haut d'une action.
	MaxWeight = 5
	// ShortMS is the duration, in milliseconds, under which a measure counts with its RAM only.
	ShortMS = 1000
)

// unweighed est la liste des commandes instantanées, qui ne forment pas d'action : le premier mot,
// ou les deux premiers pour git et pour « newton mesures ». C'est le seul endroit où elle est définie.
var unweighed = map[string]bool{
	"ls": true, "cd": true, "pwd": true, "echo": true, "printf": true, "cat": true, "head": true, "tail": true,
	"wc": true, "grep": true, "rg": true, "find": true, "sort": true, "uniq": true, "cut": true, "sed": true,
	"awk": true, "jq": true, "which": true, "mkdir": true, "rm": true, "cp": true, "mv": true, "touch": true,
	"true": true, "test": true, "[": true,
	"git status": true, "git diff": true, "git log": true, "git show": true, "git branch": true,
	"git add": true, "git rev-parse": true,
	// La lecture des mesures par un agent : elle ne fait que lire, elle n'attend jamais dans la file.
	"newton mesures": true,
	// L'arrêt de processus : un agent doit pouvoir arrêter sa commande lente même quand la file est pleine.
	"kill": true, "pkill": true, "killall": true,
}

// isUnweighed dit si un segment (déjà aux blancs réduits) est une commande non pesée.
func isUnweighed(segment string) bool {
	words := strings.Fields(segment)
	if len(words) == 0 {
		return true
	}
	if (words[0] == "git" || words[0] == "newton") && len(words) > 1 && unweighed[words[0]+" "+words[1]] {
		return true
	}
	return unweighed[words[0]]
}

func isBoundary(c byte) bool {
	switch c {
	case '/', ' ', '\t', '\n', '\r', '"', '\'', ';', '&', '|':
		return true
	}
	return false
}

// replaceDir remplace le dossier de travail par « . », seulement en limite de chemin.
func replaceDir(cmd, dir string) string {
	dir = strings.TrimRight(dir, "/")
	if dir == "" {
		return cmd
	}
	var b strings.Builder
	for i := 0; i < len(cmd); {
		if strings.HasPrefix(cmd[i:], dir) && (i+len(dir) == len(cmd) || isBoundary(cmd[i+len(dir)])) {
			b.WriteByte('.')
			i += len(dir)
			continue
		}
		b.WriteByte(cmd[i])
		i++
	}
	return b.String()
}

// hasStop dit si un des segments est un arrêt de processus.
func hasStop(segs []string) bool {
	for _, s := range segs {
		switch words := strings.Fields(s); {
		case len(words) == 0:
		case words[0] == "kill" || words[0] == "pkill" || words[0] == "killall":
			return true
		}
	}
	return false
}

// segments réduit les blancs hors guillemets et coupe sur && || ; | hors guillemets. En découpage strict, il coupe
// aussi sur un retour à la ligne et sur un « & » seul (pas celui d'une redirection) et ignore les commentaires : une
// commande d'arrêt, sans poids, ne doit pas en cacher une pesée.
func segments(cmd string, strict bool) []string { return split(cmd, strict, false) }

// split is segments; with keepLines, a newline which does not separate two segments is kept as is in its segment.
func split(cmd string, strict, keepLines bool) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	var quote byte
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case quote != 0:
			cur.WriteByte(c)
			if c == '\\' && quote == '"' && i+1 < len(cmd) {
				i++
				cur.WriteByte(cmd[i])
			} else if c == quote {
				quote = 0
			}
		case c == '\\' && i+1 < len(cmd):
			cur.WriteByte(c)
			i++
			cur.WriteByte(cmd[i])
		case c == '\'' || c == '"':
			quote = c
			cur.WriteByte(c)
		case strict && c == '#' && (i == 0 || strings.IndexByte(" \t\r\n;&|()", cmd[i-1]) >= 0):
			for i+1 < len(cmd) && cmd[i+1] != '\n' {
				i++
			}
		case strict && c == '\n':
			flush()
		case keepLines && c == '\n':
			cur.WriteByte(c)
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if s := cur.String(); s != "" && !strings.HasSuffix(s, " ") {
				cur.WriteByte(' ')
			}
		case c == ';' || c == '|':
			if c == '|' && i+1 < len(cmd) && cmd[i+1] == '|' {
				i++
			}
			flush()
		case c == '&' && i+1 < len(cmd) && cmd[i+1] == '&':
			i++
			flush()
		case strict && c == '&' && (i == 0 || (cmd[i-1] != '>' && cmd[i-1] != '<')) && (i+1 == len(cmd) || cmd[i+1] != '>'):
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// weighed rend les segments pesés d'une commande lancée dans workdir.
func weighed(cmd, workdir string) []string {
	// A « sleep » on its own holds no points. It is not in unweighed: old measures of « sleep 5; go test » would then
	// be filed under « go test ».
	if SleepUse(cmd) == SleepAlone {
		return nil
	}
	cmd = replaceDir(cmd, workdir)
	// Le découpage strict ne sert qu'aux commandes qui contiennent un arrêt : pour les autres, la forme normalisée,
	// et donc les poids appris, ne changent pas.
	segs := segments(cmd, true)
	if !hasStop(segs) {
		segs = segments(cmd, false)
	}
	return dropUnweighed(segs)
}

func dropUnweighed(segs []string) []string {
	var kept []string
	for _, s := range segs {
		if !isUnweighed(s) {
			kept = append(kept, s)
		}
	}
	return kept
}

// outsideHeredocs returns the weighed segments of a command with the words of its here-document bodies
// and comments hidden. A segment is discarded from its raw text: hiding the words of a body must not turn an instant
// command into a weighed one. The lines of the others are then read one by one: an unweighed line holds no command,
// even when it is written after a weighed one.
func outsideHeredocs(cmd, workdir string) []string {
	cmd = replaceDir(cmd, workdir)
	strict := hasStop(segments(cmd, true))
	// Masking keeps blanks, quotes and separators: both texts are split into the same segments.
	raw, hidden := segments(cmd, strict), split(maskHeredocs(cmd), strict, true)
	var kept []string
	for i, s := range raw {
		if !isUnweighed(s) && i < len(hidden) {
			kept = append(kept, dropUnweighed(segments(hidden[i], true))...)
		}
	}
	return kept
}

// withoutHeredocs returns the weighed segments of a command read without the text of its here-documents. Newlines then
// separate commands too: a command placed after a here-document is never hidden by the one carrying it.
func withoutHeredocs(cmd, workdir string) []string {
	stripped := stripHeredocs(cmd)
	if stripped == cmd {
		return weighed(cmd, workdir)
	}
	return dropUnweighed(segments(replaceDir(stripped, workdir), true))
}

// containsAll reports whether every revealed command appears in the written segments at least as many times as in the
// revealed ones: "make" is not held by "make lint" alone when both were revealed. A written segment may still hold
// its here-documents (quoted "$(cat <<EOF)").
func containsAll(written, revealed []string) bool {
	pad := func(s string) string { return " " + strings.Join(strings.Fields(s), " ") + " " }
	// count includes overlapping occurrences: two neighbours share their space.
	count := func(text, sub string) (n int) {
		for i := range len(text) {
			if strings.HasPrefix(text[i:], sub) {
				n++
			}
		}
		return n
	}
	return !slices.ContainsFunc(revealed, func(r string) bool {
		sub, missing := pad(r), 0
		for _, s := range revealed {
			missing += count(pad(s), sub)
		}
		for _, w := range written {
			missing -= max(count(pad(w), sub), count(pad(stripHeredocs(w)), sub))
		}
		return missing > 0
	})
}

// Normalize rend la forme normalisée d'une commande lancée dans workdir. ok est faux si la commande
// n'est composée que de commandes non pesées : elle ne crée alors aucune action.
// A command in which PreviousNormalize finds nothing to weigh is read again in strict mode: in "cd x\ngo test", the
// newline ends the "cd".
func Normalize(cmd, workdir string) (string, bool) {
	if norm, ok := PreviousNormalize(cmd, workdir); ok {
		return norm, true
	}
	if SleepUse(cmd) == SleepAlone {
		return "", false
	}
	return joined(dropUnweighed(segments(replaceDir(stripHeredocs(cmd), workdir), true)))
}

// PreviousNormalize is Normalize without the strict second reading: the replay uses it to apply the previous
// weighing rule.
// A command keeps its text as written, unless reading it without here-documents reveals a weighed command it lacks.
// The text of a here-document body or of a comment does not count: quoting a command does not run it.
func PreviousNormalize(cmd, workdir string) (string, bool) {
	kept := weighed(cmd, workdir)
	// Without here-document text both readings below give kept: skip them, the accuracy tab normalizes every command.
	if stripHeredocs(cmd) == cmd {
		return joined(kept)
	}
	if revealed := withoutHeredocs(cmd, workdir); !containsAll(outsideHeredocs(cmd, workdir), revealed) {
		kept = revealed
	}
	return joined(kept)
}

// OldNormalize is Normalize without the here-document case: the replay uses it to apply the previous weighing rule.
func OldNormalize(cmd, workdir string) (string, bool) {
	return joined(weighed(cmd, workdir))
}

func joined(kept []string) (string, bool) {
	if len(kept) == 0 {
		return "", false
	}
	return strings.Join(kept, " && "), true
}

// Share est la part de machine : de quoi calculer la charge d'une mesure.
type Share struct {
	RAMBytes float64 // RAM totale × part de RAM
	CPUCores float64 // cœurs × part de CPU
}

// Load returns the load of a measure, as a fraction of the machine share: the highest of peak RAM and average CPU.
// A measure shorter than ShortMS counts with its RAM only: a few busy cores for an instant do not load the machine.
// ok is false if the peak RAM or the CPU time is unknown, or if no resource can be computed.
func Load(m store.CommandMeasure, sh Share) (load float64, ok bool) {
	if m.DurationMS < ShortMS {
		m.DurationMS = 0 // no average CPU
	}
	return OldLoad(m, sh)
}

// OldLoad is the load rule without the short measure case: the replay uses it to apply the previous weighing rule.
func OldLoad(m store.CommandMeasure, sh Share) (load float64, ok bool) {
	if m.PeakBytes == nil || m.CPUMS == nil {
		return 0, false
	}
	if sh.RAMBytes > 0 {
		load, ok = float64(*m.PeakBytes)/sh.RAMBytes, true
	}
	if m.DurationMS > 0 && sh.CPUCores > 0 {
		cpu := float64(*m.CPUMS) / float64(m.DurationMS) / sh.CPUCores
		if !ok || cpu > load {
			load = cpu
		}
		ok = true
	}
	return load, ok
}

// Band rend la tranche (1 à 5) d'une charge : 1 jusqu'à 10 %, 2 jusqu'à 20 %… 5 au-delà. Une borne exacte est dans la tranche basse.
func Band(load float64) int {
	b := int(math.Ceil(load*Capacity - 1e-9))
	if b < 1 {
		return 1
	}
	if b > MaxWeight {
		return MaxWeight
	}
	return b
}

// RestIdle is the load up to which a process left behind by a command holds no points.
const RestIdle = 0.05

// RestPoints returns the points held by the processes a command has left behind: 0 up to RestIdle of the machine
// share, the band of the load beyond. The load is the highest of the RAM they hold now and their average CPU since
// the previous reading: cpu is the CPU time used during elapsed. A nil value is unknown and ignored.
func RestPoints(ram *int64, cpu *time.Duration, elapsed time.Duration, sh Share) int {
	load := 0.0
	if ram != nil && sh.RAMBytes > 0 {
		load = float64(*ram) / sh.RAMBytes
	}
	if cpu != nil && elapsed > 0 && sh.CPUCores > 0 {
		load = max(load, cpu.Seconds()/elapsed.Seconds()/sh.CPUCores)
	}
	if load <= RestIdle+1e-9 {
		return 0
	}
	return Band(load)
}

// Learn rend le poids d'une action à partir des charges de ses mesures exploitables, de la plus ancienne à la plus récente.
// Seules les History dernières comptent. samples est le nombre de charges prises en compte.
func Learn(loads []float64) (weight, samples int, heavy bool) {
	if len(loads) > History {
		loads = loads[len(loads)-History:]
	}
	n := len(loads)
	if n == 0 {
		return StartWeight, 0, false
	}
	sorted := append([]float64(nil), loads...)
	sort.Float64s(sorted)
	high := sorted[(9*n+9)/10-1]
	if last := loads[n-1]; last > high {
		high = last
	}
	return Band(high), n, high > HeavyLoad
}

// Action est une commande normalisée d'un projet avec son poids appris.
type Action struct {
	Command string
	Weight  int
	Samples int
	Heavy   bool
}

// Learned dit si le poids vient de mesures (et non du poids de départ).
func (a Action) Learned() bool { return a.Samples > 0 }

// Actions regroupe les mesures d'un projet (de la plus ancienne à la plus récente) en actions, triées par commande.
// workdir donne le dossier de travail de la mesure.
func Actions(ms []store.CommandMeasure, workdir func(store.CommandMeasure) string, sh Share) []Action {
	loads := map[string][]float64{}
	for _, m := range ms {
		cmd, ok := Normalize(m.Command, workdir(m))
		if !ok {
			continue
		}
		l := loads[cmd]
		if v, ok := Load(m, sh); ok {
			l = append(l, v)
		}
		loads[cmd] = l
	}
	out := make([]Action, 0, len(loads))
	for cmd, l := range loads {
		w, n, heavy := Learn(l)
		out = append(out, Action{Command: cmd, Weight: w, Samples: n, Heavy: heavy})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Command < out[j].Command })
	return out
}

// Weigh rend le poids d'une commande lancée dans workdir : 0 si elle ne forme aucune action (commandes
// instantanées), le poids appris si son action est connue dans actions, StartWeight sinon.
func Weigh(actions []Action, cmd, workdir string) int {
	norm, ok := Normalize(cmd, workdir)
	if !ok {
		return 0
	}
	for _, a := range actions {
		if a.Command == norm {
			return a.Weight
		}
	}
	return StartWeight
}
