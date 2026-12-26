package mesures

import (
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// Returns for discussion threads are counted apart from those of the CI and of conflicts.
func TestAnswerTokensShowDiscussionApart(t *testing.T) {
	w := seedLaunches(t)
	tk, _ := w.s.CreateTicket(w.p1.ID, "bug", "t", "d")
	w.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Cause, x.Motive = store.CauseDiscussion, store.MotiveNormal })
	r, err := w.s.StartRun(tk.ID, 1, "developpeur", "opus")
	if err != nil {
		t.Fatal(err)
	}
	w.s.FinishRun(r.ID, "done", store.RunOutcome{CostUSD: 0.25})
	w.s.AddReturn(tk.ID, store.ReturnDiscussion, 0)

	m, _ := groups(t, w, "--par", "cause")
	got := m["discussion"]
	if got.Executions != 1 || got.CoutUSD != 0.25 || got.Retours != 1 || got.ParOrigine["discussion"] != 1 {
		t.Fatalf("%+v", got)
	}
	if m["ci"].ParOrigine["discussion"] != 0 || m["conflit"].ParOrigine["discussion"] != 0 {
		t.Fatalf("%+v", m)
	}
}

func TestAnswerHelpNamesTheDiscussionCause(t *testing.T) {
	out, _, code := Answer(nil, []string{"--aide"}, Caller{}, time.Now())
	if code != 0 || !strings.Contains(strings.Join(strings.Fields(out), " "), "conflit anticipé, discussion,") {
		t.Fatal(out)
	}
}
