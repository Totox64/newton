package engine_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"newton/internal/store"
)

// props builds n proposals titled prefix1, prefix2…
func props(prefix string, n int) []string {
	var out []string
	for i := range n {
		out = append(out, prop("bug", fmt.Sprint(prefix, i+1)))
	}
	return out
}

func (b *bench) candidates(t *testing.T) []store.Candidate {
	t.Helper()
	all, err := b.s.Candidates(1)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func candidateTitles(cands []store.Candidate) string {
	var out []string
	for _, c := range cands {
		out = append(out, c.Title)
	}
	return strings.Join(out, ",")
}

// passesOnly plays the four passes of a new audit.
func (b *bench) passesOnly(t *testing.T) {
	t.Helper()
	b.start(t)
	for range store.AuditPasses {
		b.step(context.Background())
	}
}

// However many candidates a pass finds, the four passes are played and nothing is proposed before the selection.
func TestEveryPassIsPlayed(t *testing.T) {
	b := auditBench(t)
	b.f.set("auditeur", audited(props("a", 7)...), audited(props("u", 1)...), audited(), audited())
	b.passesOnly(t)
	if got := passes(b.f.callsOf("auditeur")); got != "fiabilite,usage,tokens,ergonomie" {
		t.Fatal(got)
	}
	a := b.lastAudit(t)
	if a.State != store.AuditIdle || a.Pass != store.PassSelection || a.Created != 0 || a.Discarded != 0 {
		t.Fatalf("%+v", a)
	}
	if len(b.proposals(t)) != 0 || len(b.candidates(t)) != 8 {
		t.Fatal(titles(b.proposals(t)), candidateTitles(b.candidates(t)))
	}
}

// A pass is told what was already found, in this audit and in the reserve, and no number of proposals.
func TestPassPromptListsCandidates(t *testing.T) {
	b := auditBench(t)
	b.f.set("auditeur", audited(prop("bug", "Sujet en réserve")), audited(), audited(), audited())
	b.passesOnly(t)
	first := b.f.callsOf("auditeur")[0].Prompt
	for _, want := range []string{"## Candidats déjà trouvés dans cet audit\n\nAucun.", "## Candidats en réserve\n\nAucun."} {
		if !strings.Contains(first, want) {
			t.Errorf("%q absent de la consigne :\n%s", want, first)
		}
	}
	if _, err := b.s.ClaimAudit(1); err != nil {
		t.Fatal(err)
	}
	b.s.FailPass(1, "x", false, b.clock())
	if err := b.e.AbandonAudit(1); err != nil {
		t.Fatal(err)
	}
	b.f.set("auditeur", audited(prop("bug", "Sujet neuf")), audited())
	b.start(t)
	b.step(context.Background())
	b.step(context.Background())
	c := b.f.callsOf("auditeur")
	p := c[len(c)-1].Prompt
	for _, want := range []string{"## Candidats déjà trouvés dans cet audit\n\n- Sujet neuf\n", "## Candidats en réserve\n\n- Sujet en réserve\n"} {
		if !strings.Contains(p, want) {
			t.Errorf("%q absent de la consigne :\n%s", want, p)
		}
	}
	for _, call := range c {
		if strings.Contains(call.Prompt, "encore permises") {
			t.Fatal(call.Prompt)
		}
	}
}

// Nothing found and an empty reserve: the audit ends without a selection.
func TestNoSelectionWithoutCandidates(t *testing.T) {
	b := auditBench(t)
	b.f.set("auditeur", audited())
	b.start(t)
	b.drain()
	if a := b.lastAudit(t); a.State != store.AuditDone || a.Pass != store.PassErgonomie || len(b.f.all()) != 4 {
		t.Fatalf("%+v %d", a, len(b.f.all()))
	}
}
