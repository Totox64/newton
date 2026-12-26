package web_test

import (
	"strings"
	"testing"
	"time"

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

func TestAuditorShowsLatestAuditFirst(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	// auditRun adds a run of a pass to an audit; its duration names it in the page.
	auditRun := func(a store.Audit, pass string, ms int64) {
		t.Helper()
		run := finishedRun(t, s, "auditeur", ms, 1)
		if err := s.AddAuditRun(a.ID, run.ID, pass); err != nil {
			t.Fatal(err)
		}
	}
	startAudit := func() store.Audit {
		t.Helper()
		a, ok, err := s.CreateAudit(1, false, time.Now())
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		return a
	}
	closeAudit := func(a store.Audit) {
		t.Helper()
		stopAudit(t, s, a.ID)
		if ok, err := s.AbandonAudit(a.ID, time.Now()); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	auditor := func() string { return detailsBlock(proposalPage(t, h, "/projets/1"), "executions-auditeur") }
	// split separates what is shown at once from the second fold.
	split := func(block string) (shown, past string) {
		past = detailsBlock(block, "audits-precedents")
		return strings.Replace(block, past, "", 1), past
	}
	cell := func(d string) string { return `<td class="n">` + d + `</td>` }

	first := startAudit()
	playPass(t, s, first.ID, found("a"))
	auditRun(first, store.PassFiabilite, 11000)
	auditRun(first, store.PassUsage, 12000)
	block := auditor()
	shown, past := split(block)
	if past != "" {
		t.Fatal("second repli avec un seul audit", block)
	}
	wantAll(t, shown, cell("11 s"), cell("12 s"), "Audit 1 · passe fiabilité", "Audit 1 · passe usage",
		`<tr><th colspan="5">Total</th>`)
	closeAudit(first)

	selection := startSelection(t, s, time.Now())
	auditRun(selection, store.PassSelection, 21000)
	shown, past = split(auditor())
	wantAll(t, shown, cell("21 s"), "Sélection seule",
		`<tr><th colspan="5">Total <span class="muted">des 3 exécutions, audits précédents compris</span></th>`)
	wantAll(t, past, "<summary>1 audit précédent</summary>",
		`<tr class="group"><th colspan="8" scope="rowgroup">Audit 1 <span class="muted">· 2 exécutions</span></th></tr>`,
		cell("11 s"), cell("12 s"))
	closeAudit(selection)

	last := startAudit()
	auditRun(last, store.PassFiabilite, 31000)
	running, err := s.StartProjectRun(1, 1, "auditeur", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddAuditRun(last.ID, running.ID, store.PassUsage); err != nil {
		t.Fatal(err)
	}
	block = auditor()
	shown, past = split(block)
	wantAll(t, block, "· 5 exécutions ·")
	wantAll(t, shown, cell("31 s"), "en cours", "Audit 3 · passe usage",
		`des 5 exécutions, audits précédents compris`, cell("1 min 15 s"), `<td class="n">4,00 $</td></tr></tfoot>`,
		"Les tokens d'entrée comptent ceux relus depuis le cache.")
	if strings.Contains(shown, "Audit 1") || strings.Contains(shown, cell("21 s")) || strings.Contains(past, "Audit 3") {
		t.Fatal(block)
	}
	wantAll(t, past, "<summary>2 audits précédents</summary>",
		`Sélection seule <span class="muted">· 1 exécution</span></th>`, `Audit 1 <span class="muted">· 2 exécutions</span></th>`,
		`<div class="muted">Sélection seule</div>`, "Audit 1 · passe usage")
	if strings.Contains(past, "<tfoot>") || strings.Contains(past, " open") {
		t.Fatal(past)
	}
	// Most recent audit first, oldest run first inside an audit.
	at := -1
	for _, want := range []string{"Sélection seule <span", cell("21 s"), "Audit 1 <span", cell("11 s"), cell("12 s")} {
		i := strings.Index(past, want)
		if i <= at {
			t.Fatal("ordre des audits précédents :", want, past)
		}
		at = i
	}
	if rows := strings.Count(shown, "<td>Auditeur</td>") + strings.Count(past, "<td>Auditeur</td>"); rows != 5 {
		t.Fatal(rows, block)
	}
}
