package web_test

import (
	"strings"
	"testing"

	"newton/internal/store"
)

// detailsBlock returns the <details> block with this id, nested ones included. It returns "" if there is none.
func detailsBlock(body, id string) string {
	start := strings.Index(body, `<details id="`+id+`"`)
	if start < 0 {
		return ""
	}
	depth := 0
	for i := start; i < len(body); i++ {
		switch {
		case strings.HasPrefix(body[i:], "<details"):
			depth++
		case strings.HasPrefix(body[i:], "</details>"):
			if depth--; depth == 0 {
				return body[start : i+len("</details>")]
			}
		}
	}
	return body[start:]
}

// finishedRun records a finished run of an agent without a ticket, on project 1.
func finishedRun(t *testing.T, s *store.Store, agent string, ms int64, usd float64) store.Run {
	t.Helper()
	run, err := s.StartProjectRun(1, 1, agent, "haiku")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(run.ID, "done", store.RunOutcome{DurationMS: ms, CostUSD: usd}); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestRunTablesFoldedBehindSummary(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	body := proposalPage(t, h, "/projets/1")
	for _, id := range []string{"executions-eclaireur", "executions-auditeur"} {
		if detailsBlock(body, id) != "" {
			t.Fatal("bloc affiché sans exécution :", id)
		}
	}

	finishedRun(t, s, "eclaireur", 65000, 0.12)
	body = proposalPage(t, h, "/projets/1")
	if detailsBlock(body, "executions-auditeur") != "" {
		t.Fatal("bloc de l'Auditeur affiché sans exécution")
	}
	wantAll(t, detailsBlock(body, "executions-eclaireur"),
		`<details id="executions-eclaireur">`, `<summary>Exécutions de l'Éclaireur <span class="muted">· 1 exécution · 1 min 05 s · 0,12 $</span></summary>`)

	finishedRun(t, s, "eclaireur", 5000, 0.5)
	finishedRun(t, s, "auditeur", 30000, 1.25)
	finishedRun(t, s, "auditeur", 40000, 2)
	body = proposalPage(t, h, "/projets/1")
	scouts := detailsBlock(body, "executions-eclaireur")
	wantAll(t, scouts,
		`<details id="executions-eclaireur">`, `<summary>Exécutions de l'Éclaireur <span class="muted">· 2 exécutions · 1 min 10 s · 0,62 $</span></summary>`,
		`<tr><th colspan="5">Total</th><td class="n">1 min 10 s</td>`, `<td class="n">0,62 $</td></tr></tfoot>`,
		"Les tokens d'entrée comptent ceux relus depuis le cache.")
	// The Éclaireur keeps its order, the oldest run first.
	if i, j := strings.Index(scouts, `<td class="n">1 min 05 s</td>`), strings.Index(scouts, `<td class="n">5 s</td>`); i < 0 || j < i {
		t.Fatal("ordre de l'Éclaireur", scouts)
	}
	wantAll(t, detailsBlock(body, "executions-auditeur"),
		`<details id="executions-auditeur" class="audit-runs">`, `<summary>Exécutions de l'Auditeur <span class="muted">· 2 exécutions · 1 min 10 s · 3,25 $</span></summary>`,
		`<td class="n">1 min 10 s</td>`, `<td class="n">3,25 $</td></tr></tfoot>`,
		"Les tokens d'entrée comptent ceux relus depuis le cache.")
}
