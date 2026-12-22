package quota

import (
	"strconv"
	"strings"
)

// eventField lit un compteur d'un fichier memory.events, 0 s'il est absent.
func eventField(events, name string) int {
	for _, line := range strings.Split(events, "\n") {
		if rest, ok := strings.CutPrefix(line, name+" "); ok {
			n, _ := strconv.Atoi(strings.TrimSpace(rest))
			return n
		}
	}
	return 0
}

// oomSample est un relevé des compteurs cumulatifs d'une exécution.
type oomSample struct {
	kills int  // oom_kill de la slice de l'exécution : processus tués, toutes causes
	below int  // oom du même fichier : un plafond posé sous l'exécution a été atteint
	own   int  // oom de memory.events.local de l'instance : notre plafond a été atteint
	local bool // ce dernier fichier est lisible
}

// oomTally attribue les processus tués d'une exécution, relevé après relevé, et ne retient que ceux dus au
// plafond de l'instance : ceux d'une instance imbriquée ont leur propre plafond, ils ne sont pas comptés.
type oomTally struct {
	last                 oomSample
	causeOwn, causeBelow int // hausses du dernier relevé où un plafond a été atteint
	total                int
}

// newOOMTally part d'une slice d'exécution neuve ; own est le compteur de l'instance à cet instant.
func newOOMTally(own int) *oomTally { return &oomTally{last: oomSample{own: own}} }

// add prend en compte un relevé. Une valeur plus basse que la dernière retenue est ignorée (fichier lu en pleine
// réécriture) : elle ne fait rien compter deux fois.
func (t *oomTally) add(s oomSample) {
	kills := max(0, s.kills-t.last.kills)
	own := max(0, s.own-t.last.own)
	below := max(0, s.below-t.last.below)
	t.last.kills += kills
	t.last.own += own
	t.last.below += below
	// La cause peut être vue un relevé avant l'arrêt : on la garde.
	if own > 0 || below > 0 {
		t.causeOwn, t.causeBelow = own, below
	}
	switch {
	case kills == 0:
	case !s.local: // rien ne permet de trancher : tout est compté
		t.total += kills
	case t.causeOwn == 0:
	case t.causeBelow == 0:
		t.total += kills
	default: // les deux plafonds dans la même fenêtre
		t.total += min(kills, t.causeOwn)
	}
}
