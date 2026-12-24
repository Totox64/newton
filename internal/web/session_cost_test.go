package web_test

import (
	"regexp"
	"testing"

	"newton/internal/store"
)

// Critère 10 : après deux reprises, le journal du ticket et l'onglet Mesures totalisent les coûts propres.
func TestResumedSessionTotals(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.CreateSubscription("perso", "tok")
	// Ce que le moteur enregistre quand le CLI rend les cumuls 0,60 $, 0,70 $ puis 1,00 $.
	for _, c := range []struct{ own, total float64 }{{0.6, 0.6}, {0.1, 0.7}, {0.3, 1.0}} {
		r, err := s.StartRun(tk.ID, 1, "analyste", "opus")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(r.ID, "done", store.RunOutcome{SessionID: "s", CostUSD: c.own, SessionCostUSD: c.total}); err != nil {
			t.Fatal(err)
		}
	}
	for path, total := range map[string]string{
		"/tickets/1/journal": `(?s)<tfoot>.*?<td class="n">1,00 \$</td></tr></tfoot>`,
		"/mesures?axe=agent": `(?s)<tfoot>.*?1,00 \$.*?</tfoot>`,
	} {
		rec := do(h, "GET", path, nil)
		if rec.Code != 200 || !regexp.MustCompile(total).MatchString(rec.Body.String()) {
			t.Errorf("%s (%d) : total de 1,00 $ absent\n%s", path, rec.Code, rec.Body.String())
		}
	}
}
