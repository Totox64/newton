package web

import (
	"fmt"
	"strings"
	"testing"

	"newton/internal/store"
)

func TestAuditGroups(t *testing.T) {
	t.Parallel()
	// The passes of the runs: audits 1 and 3 are full, audit 2 is a selection alone. Run 0 has no audit.
	of := map[int]store.AuditRun{
		1: {Audit: 1}, 2: {Audit: 1}, 3: {Audit: 2, SelectionOnly: true}, 4: {Audit: 3}, 5: {Audit: 3},
	}
	for _, c := range []struct {
		name, want string
		kinds      []int // for each run, oldest first, the key in of; 0: no audit
	}{
		{"empty", "", nil},
		{"one audit", "Audit 1: 1 2", []int{1, 2}},
		{"several", "Audit 3: 3 4 | Audit 1: 1 2", []int{1, 2, 4, 5}},
		{"selection last", "Sélection seule: 3 | Audit 1: 1 2", []int{1, 2, 3}},
		{"selection in the middle", "Audit 3: 3 | Sélection seule: 2 | Audit 1: 1", []int{1, 3, 4}},
		{"retry after a failure", "Audit 1: 1 2 3", []int{1, 1, 2}},
		{"no audit first", "Audit 3: 3 | Audit 1: 1 2", []int{0, 1, 4}},
		{"no audit in the middle", "Audit 3: 3 | Audit 1: 1 2", []int{1, 0, 4}},
		{"no audit last", "Audit 3: 2 3 | Audit 1: 1", []int{1, 4, 0}},
		{"no audit at all", ": 1 2", []int{0, 0}},
	} {
		var runs []journalRun
		passes := map[int64]store.AuditRun{}
		for i, k := range c.kinds {
			id := int64(i + 1)
			runs = append(runs, journalRun{Run: store.Run{ID: id}})
			if k != 0 {
				passes[id] = of[k]
			}
		}
		var got []string
		total := 0
		for _, g := range auditGroups(runs, passes) {
			s := g.Title + ":"
			for _, r := range g.Runs {
				s += fmt.Sprintf(" %d", r.ID)
				total++
			}
			got = append(got, s)
		}
		if g := strings.Join(got, " | "); g != c.want || total != len(runs) {
			t.Errorf("%s: %q (%d rows), want %q (%d rows)", c.name, g, total, c.want, len(runs))
		}
	}
}
