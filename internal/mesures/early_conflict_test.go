package mesures

import (
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// Early conflicts are counted apart from the conflicts found at integration.
func TestAnswerTokensShowEarlyConflictsApart(t *testing.T) {
	w := seedLaunches(t)
	tk, _ := w.s.CreateTicket(w.p1.ID, "bug", "t", "d")
	w.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Cause, x.Motive = store.CauseEarlyConflict, store.MotiveNormal })
	r, err := w.s.StartRun(tk.ID, 1, "developpeur", "opus")
	if err != nil {
		t.Fatal(err)
	}
	w.s.FinishRun(r.ID, "done", store.RunOutcome{CostUSD: 0.25})
	w.s.AddReturn(tk.ID, store.ReturnEarlyConflict, 0)

	m, _ := groups(t, w, "--par", "cause")
	early, late := m["conflit anticipé"], m["conflit"]
	if early.Executions != 1 || early.CoutUSD != 0.25 || early.Retours != 1 || early.ParOrigine["conflit anticipé"] != 1 {
		t.Fatalf("%+v", early)
	}
	if late.Executions != 3 || late.Retours != 1 {
		t.Fatalf("%+v", late)
	}
	// Returns by origin, whatever the grouping.
	if _, report := groups(t, w); report.Totaux.ParOrigine["conflit anticipé"] != 1 || report.Totaux.ParOrigine["conflit"] != 1 {
		t.Fatalf("%+v", report.Totaux)
	}
	if text, _, _ := run(t, w.world, "tokens"); !strings.Contains(text, "conflit anticipé") {
		t.Fatal(text)
	}
}

func TestAnswerHelpNamesTheEarlyConflictCause(t *testing.T) {
	out, _, code := Answer(nil, []string{"--aide"}, Caller{}, time.Now())
	if code != 0 || !strings.Contains(out, "conflit, conflit anticipé,") {
		t.Fatal(out)
	}
}
