package web_test

import (
	"strings"
	"testing"
)

// Run 1 (developer) has a minimum cost, run 2 (developer) and run 3 (reviewer) an unknown one.
func TestPagesShowIncompleteCosts(t *testing.T) {
	t.Parallel()
	h, _, db := mesData(t)
	mustExec(t, db, `UPDATE runs SET cost_usd = 0 WHERE id IN (2, 3)`)
	mustExec(t, db, `INSERT INTO partial_costs (run_id, kind) VALUES (1, 'minimum'), (2, 'inconnu'), (3, 'inconnu')`)
	for path, wants := range map[string][]string{
		"/tickets/1/journal":                    {">au moins 0,75 $</td>", ">au moins 0,75 $ (1 coût inconnu)</td>"},
		"/tickets/3/journal":                    {`<td class="n">inconnu</td>`},
		"/mesures?axe=agent":                    {">au moins 0,75 $ (2 coûts inconnus)</td>", `<td class="n">inconnu</td>`, ">au moins 1,50 $ (3 coûts inconnus)</td>"},
		"/mesures?axe=agent&valeur=developpeur": {">au moins 0,75 $</td>", `<td class="n">inconnu</td>`},
	} {
		body := getPage(h, path).Body.String()
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s : %q absent\n%s", path, want, body)
			}
		}
	}
}
