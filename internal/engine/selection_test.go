package engine_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	b := auditBench(t)
	b.f.set("auditeur", audited())
	b.start(t)
	b.drain()
	if a := b.lastAudit(t); a.State != store.AuditDone || a.Pass != store.PassErgonomie || len(b.f.all()) != 4 {
		t.Fatalf("%+v %d", a, len(b.f.all()))
	}
}

// selection builds the result of a selection.
func selection(selected, discarded []int64) runner.Result {
	raw, _ := json.Marshal(map[string]any{"status": "done",
		"selected": append([]int64{}, selected...), "discarded": append([]int64{}, discarded...)})
	r := out("")
	r.Structured = raw
	return r
}

func ids(n ...int64) []int64 { return n }

// thenSelect queues the results of an audit: what each pass finds, then the selection.
func (b *bench) thenSelect(fiabilite []string, sel runner.Result) {
	b.f.set("auditeur", audited(fiabilite...), audited(), audited(), audited(), sel)
}

// lastPrompt is the prompt of the last call of the Auditor.
func (b *bench) lastPrompt() string {
	c := b.f.callsOf("auditeur")
	return c[len(c)-1].Prompt
}

// At most 5 proposals, in the order returned; the others are kept and taken up by the next audit, which selects on the
// reserve alone.
func TestSelectionCreatesAtMostFive(t *testing.T) {
	t.Parallel()
	if engine.MaxAuditProposals != 5 {
		t.Fatal(engine.MaxAuditProposals)
	}
	b := auditBench(t)
	b.thenSelect(props("p", 7), selection(ids(7, 6, 5, 4, 3, 2, 1), nil))
	before := b.refs(t)
	b.start(t)
	b.drain()
	if got := titles(b.proposals(t)); got != "p7,p6,p5,p4,p3" {
		t.Fatal(got)
	}
	a := b.lastAudit(t)
	if a.State != store.AuditDone || a.Pass != store.PassSelection || a.Created != 5 || a.Discarded != 0 || b.refs(t) != before {
		t.Fatalf("%+v", a)
	}
	if got := candidateTitles(b.candidates(t)); got != "p1,p2" {
		t.Fatal(got)
	}
	c := b.f.callsOf("auditeur")
	if got := passes(c); got != "fiabilite,usage,tokens,ergonomie,selection" {
		t.Fatal(got)
	}
	last := c[len(c)-1]
	if !strings.Contains(last.Schema, "selected") || last.Model != "opus" {
		t.Fatal(last.Schema, last.Model)
	}
	for _, want := range []string{"Sélection", "Propositions à retenir au plus : 5", "## Candidats en réserve (à revérifier)\n\nAucun.",
		"## Candidats de cet audit", "### Candidat 1 — p1\n", "Type : bug · origine : audit 1, passe fiabilité", "## Constaté"} {
		if !strings.Contains(last.Prompt, want) {
			t.Errorf("%q absent de la consigne :\n%s", want, last.Prompt)
		}
	}
	runs, err := b.s.AuditRuns(1)
	if err != nil {
		t.Fatal(err)
	}
	selections := 0
	for _, r := range runs {
		if r.Pass == store.PassSelection {
			selections++
		}
	}
	if len(runs) != 5 || selections != 1 {
		t.Fatal(runs)
	}

	b.thenSelect(nil, selection(ids(2, 1), nil))
	b.start(t)
	b.drain()
	if got := titles(b.proposals(t)); got != "p7,p6,p5,p4,p3,p2,p1" {
		t.Fatal(got)
	}
	p := b.lastPrompt()
	reserve, current, _ := strings.Cut(p, "## Candidats de cet audit")
	if !strings.Contains(reserve, "### Candidat 1 — p1") || !strings.Contains(current, "Aucun.") {
		t.Fatal(p)
	}
	// They keep the audit that found them.
	if got := b.proposals(t)[6]; got.Origin != (store.Origin{Audit: "1", Pass: "fiabilité"}) {
		t.Fatalf("%+v", got.Origin)
	}
	if a := b.lastAudit(t); a.ID != 2 || a.State != store.AuditDone || a.Created != 2 || len(b.candidates(t)) != 0 {
		t.Fatalf("%+v", a)
	}
}

func TestSelectionDiscardsRejectedAndIdenticalTitles(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	rejected := b.proposal(t, "Sujet refusé")
	b.thenSelect([]string{prop("bug", "  SUJET REFUSÉ "), prop("bug", "Double"), prop("feature", " double"), prop("bug", "Périmé"), prop("bug", "Bon")},
		selection(ids(1, 2, 3, 5), ids(4)))
	b.start(t)
	for range store.AuditPasses {
		b.step(context.Background())
	}
	// Rejected while the selection runs: read again when it is applied.
	b.f.do("auditeur", func(string) { b.s.RejectProposal(rejected.ID, "non") })
	b.step(context.Background())
	a := b.lastAudit(t)
	if a.State != store.AuditDone || a.Created != 2 || a.Discarded != 3 || titles(b.proposals(t)) != "Double,Bon" || len(b.candidates(t)) != 0 {
		t.Fatalf("%+v %s %s", a, titles(b.proposals(t)), candidateTitles(b.candidates(t)))
	}
}

func TestSelectionFailureRetriesOnceThenStops(t *testing.T) {
	t.Parallel()
	raw := func(s string) runner.Result {
		r := out("")
		r.Structured = json.RawMessage(s)
		return r
	}
	bad := map[string]runner.Result{
		"erreur du CLI":    {IsError: true, Text: "x"},
		"question":         raw(`{"status":"question","selected":[],"discarded":[]}`),
		"sans listes":      raw(`{"status":"done"}`),
		"sans écartés":     raw(`{"status":"done","selected":[1]}`),
		"numéro inconnu":   selection(ids(1, 9), nil),
		"retenu répété":    selection(ids(1, 1), nil),
		"retenu et écarté": selection(ids(1), ids(1)),
	}
	for name, res := range bad {
		t.Run(name, func(t *testing.T) {
			b := auditBench(t)
			b.thenSelect([]string{prop("bug", "seul")}, res)
			b.start(t)
			b.drain()
			a := b.lastAudit(t)
			if a.State != store.AuditFailed || a.Pass != store.PassSelection || a.Error == "" || a.Created != 0 {
				t.Fatalf("%+v", a)
			}
			if got := passes(b.f.callsOf("auditeur")); got != "fiabilite,usage,tokens,ergonomie,selection,selection" {
				t.Fatal(got)
			}
			if len(b.proposals(t)) != 0 || candidateTitles(b.candidates(t)) != "seul" || len(eventsOf(t, b.s, store.EventRelance)) != 1 {
				t.Fatal(titles(b.proposals(t)))
			}
			// « Relancer » replays the selection alone.
			b.f.set("auditeur", selection(ids(1), nil))
			if err := b.e.RetryAudit(1); err != nil {
				t.Fatal(err)
			}
			b.drain()
			if got := passes(b.f.callsOf("auditeur")); got != "fiabilite,usage,tokens,ergonomie,selection,selection,selection" {
				t.Fatal(got)
			}
			if titles(b.proposals(t)) != "seul" {
				t.Fatal(titles(b.proposals(t)))
			}
		})
	}
}

// An abandoned audit creates nothing; the findings of its successful passes join the reserve.
func TestAbandonedAuditFeedsTheReserve(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.f.set("auditeur", audited(prop("bug", "gardé")), runner.Result{IsError: true, Text: "x"})
	b.start(t)
	b.drain()
	if err := b.e.AbandonAudit(1); err != nil {
		t.Fatal(err)
	}
	if len(b.proposals(t)) != 0 || candidateTitles(b.candidates(t)) != "gardé" {
		t.Fatal(candidateTitles(b.candidates(t)))
	}
	b.thenSelect(nil, selection(ids(1), nil))
	b.start(t)
	b.drain()
	if titles(b.proposals(t)) != "gardé" {
		t.Fatal(titles(b.proposals(t)))
	}
}

func TestSelectionQuotaAndStopAreNotFailures(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	cut := runner.Result{SessionID: "s", IsError: true, Text: "You've hit your session limit",
		Quota: &runner.Quota{Status: "rejected", ResetsAt: b.clock().Unix() + 600}}
	b.f.set("auditeur", audited(prop("bug", "un")), audited(), audited(), audited(), cut, selection(ids(1), nil))
	b.start(t)
	b.drain()
	if a := b.lastAudit(t); a.State != store.AuditIdle || a.Tries != 0 || a.Pass != store.PassSelection || len(b.proposals(t)) != 0 {
		t.Fatalf("%+v", a)
	}
	b.advance(11 * time.Minute)

	// Newton stops during the selection.
	b.f.hold()
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	for deadline := time.Now().Add(5 * time.Second); len(b.f.all()) < 6; sleepShort() {
		if time.Now().After(deadline) {
			t.Fatal("sélection non lancée")
		}
	}
	cancel()
	b.e.Wait()
	if a := b.lastAudit(t); a.State != store.AuditIdle || a.Tries != 0 || len(b.proposals(t)) != 0 || len(b.candidates(t)) != 1 ||
		len(eventsOf(t, b.s, store.EventEchec)) != 0 {
		t.Fatalf("%+v", a)
	}
	b.f.block = nil
	b.f.set("auditeur", selection(ids(1), nil))
	d := b.deps()
	d.NoAutoAudit = true
	b.e = engine.New(d)
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if titles(b.proposals(t)) != "un" || len(b.candidates(t)) != 0 || b.lastAudit(t).State != store.AuditDone {
		t.Fatal(titles(b.proposals(t)))
	}
}

// The copy is opened for the selection only if the reserve holds an ergonomics candidate, whose capture stays intact.
func TestSelectionOpensTheCopyForReservedCaptures(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.toErgonomie(t)
	img := pngBytes(t)
	b.shoots(t, map[string][]byte{"a.png": img})
	b.f.set("auditeur", audited(seen("feature", "Vu à l'écran", "a.png")))
	b.step(context.Background())
	// The ergonomics candidate of the current audit needs no copy.
	b.f.set("auditeur", selection(nil, nil))
	b.step(context.Background())
	if opened, _ := b.copies.counts(); opened != 1 || b.lastAudit(t).State != store.AuditDone || len(b.candidates(t)) != 1 {
		t.Fatal(opened, b.lastAudit(t))
	}

	b.thenSelect(nil, selection(ids(1), nil))
	b.passesOnly(t)
	b.step(context.Background())
	if opened, _ := b.copies.counts(); opened != 3 { // the ergonomics pass of this audit, then its selection
		t.Fatal(opened)
	}
	c := b.f.callsOf("auditeur")
	if last := c[len(c)-1]; envOf(last, "NEWTON_COPIE") == "" || !strings.Contains(last.Prompt, "## Copie isolée à parcourir") {
		t.Fatal(last.Env)
	}
	b.cleanedUp(t)
	got := b.proposals(t)
	if len(got) != 1 {
		t.Fatal(titles(got))
	}
	content, err := os.ReadFile(b.capture(got[0].ID))
	if got[0].Capture != store.CaptureName || got[0].Origin != (store.Origin{Audit: "1", Pass: "ergonomie"}) || err != nil || !bytes.Equal(content, img) {
		t.Fatalf("%+v %v", got[0], err)
	}
}

// An audit still open at the update, with proposals already created, only creates what is left of the five.
func TestSelectionCountsProposalsAlreadyCreated(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.thenSelect(props("p", 4), selection(ids(1, 2, 3, 4), nil))
	b.start(t)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(b.data, "newton.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE audits SET created = 2`); err != nil {
		t.Fatal(err)
	}
	b.drain()
	a := b.lastAudit(t)
	if a.Created != 5 || titles(b.proposals(t)) != "p1,p2,p3" || candidateTitles(b.candidates(t)) != "p4" {
		t.Fatalf("%+v %s", a, titles(b.proposals(t)))
	}
	if !strings.Contains(b.lastPrompt(), "Propositions à retenir au plus : 3") {
		t.Fatal(b.lastPrompt())
	}
}

// reserveOf plays a first audit of 8 candidates, 5 of which become proposals: 3 stay in reserve.
func (b *bench) reserveOf(t *testing.T) {
	t.Helper()
	b.thenSelect(props("p", 8), selection(ids(1, 2, 3, 4, 5), nil))
	b.start(t)
	b.drain()
	if got := candidateTitles(b.candidates(t)); got != "p6,p7,p8" {
		t.Fatal(got)
	}
}

func (b *bench) startSelection(t *testing.T) {
	t.Helper()
	if err := b.e.StartSelection(1); err != nil {
		t.Fatal(err)
	}
}

// A selection alone is a single run on the reserve: no pass, and the proposals keep their origin.
func TestSelectionAlone(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.reserveOf(t)
	before := len(b.f.callsOf("auditeur"))
	b.f.set("auditeur", selection(ids(8, 6), nil))
	b.startSelection(t)
	b.drain()
	c := b.f.callsOf("auditeur")
	if len(c) != before+1 || !strings.HasSuffix(passes(c), "ergonomie,selection,selection") {
		t.Fatal(passes(c))
	}
	for _, want := range []string{"Propositions à retenir au plus : 5", "## Candidats en réserve (à revérifier)\n\n### Candidat 6 — p6\n",
		"### Candidat 8 — p8\n", "## Candidats de cet audit\n\nAucun."} {
		if !strings.Contains(b.lastPrompt(), want) {
			t.Errorf("%q absent de la consigne :\n%s", want, b.lastPrompt())
		}
	}
	got := b.proposals(t)
	if titles(got) != "p1,p2,p3,p4,p5,p8,p6" || got[5].Origin != (store.Origin{Audit: "1", Pass: "fiabilité"}) {
		t.Fatalf("%s %+v", titles(got), got)
	}
	a := b.lastAudit(t)
	if !a.SelectionOnly || a.State != store.AuditDone || a.Created != 2 || a.Discarded != 0 || candidateTitles(b.candidates(t)) != "p7" {
		t.Fatalf("%+v", a)
	}
}

// A reserved ergonomics candidate opens the isolated copy, and its proposal keeps the screenshot.
func TestSelectionAloneKeepsCapture(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.toErgonomie(t)
	img := pngBytes(t)
	b.shoots(t, map[string][]byte{"a.png": img})
	b.f.set("auditeur", audited(seen("feature", "Vu à l'écran", "a.png")))
	b.step(context.Background())
	b.f.set("auditeur", selection(nil, nil))
	b.step(context.Background())
	b.f.set("auditeur", selection(ids(1), nil))
	b.startSelection(t)
	b.drain()
	if opened, _ := b.copies.counts(); opened != 2 { // the ergonomics pass, then the selection alone
		t.Fatal(opened)
	}
	b.cleanedUp(t)
	got := b.proposals(t)
	if len(got) != 1 {
		t.Fatal(titles(got))
	}
	content, err := os.ReadFile(b.capture(got[0].ID))
	if got[0].Capture != store.CaptureName || err != nil || !bytes.Equal(content, img) {
		t.Fatalf("%+v %v", got[0], err)
	}
}

func TestSelectionAloneRefusals(t *testing.T) {
	t.Parallel()
	refused := func(b *bench, project int64, want error) {
		t.Helper()
		calls := len(b.f.all())
		if err := b.e.StartSelection(project); !errors.Is(err, want) {
			t.Fatal(err, "au lieu de", want)
		}
		b.drain()
		if len(b.f.all()) != calls {
			t.Fatal("une exécution est partie")
		}
	}
	plain := newBench(t)
	refused(plain, 1, engine.ErrAuditNotNewton)
	refused(plain, 99, store.ErrNotFound)

	b := auditBench(t)
	refused(b, 1, engine.ErrReserveEmpty)
	b.reserveOf(t)
	// No subscription: what is open stays open.
	if err := b.s.SetWeights(1, map[int64]int{1: 0}); err != nil {
		t.Fatal(err)
	}
	b.startSelection(t)
	refused(b, 1, engine.ErrSelectionOpen)
	if err := b.e.StartAudit(1); !errors.Is(err, engine.ErrSelectionOpen) {
		t.Fatal(err)
	}
	if _, err := b.s.ClaimAudit(b.lastAudit(t).ID); err != nil {
		t.Fatal(err)
	}
	if err := b.s.FailPass(b.lastAudit(t).ID, "x", false, b.clock()); err != nil {
		t.Fatal(err)
	}
	refused(b, 1, engine.ErrSelectionOpen)
	if err := b.e.AbandonAudit(1); err != nil {
		t.Fatal(err)
	}
	b.start(t)
	refused(b, 1, engine.ErrAuditOpen)
}

func TestSelectionAloneFailsTwiceThenRetryOrAbandon(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.reserveOf(t)
	proposals := titles(b.proposals(t))
	before := len(b.f.callsOf("auditeur"))
	stop := func() {
		t.Helper()
		b.f.set("auditeur", runner.Result{IsError: true, Text: "x"})
		b.startSelection(t)
		b.drain()
		if a := b.lastAudit(t); !a.SelectionOnly || a.State != store.AuditFailed || a.Pass != store.PassSelection {
			t.Fatalf("%+v", a)
		}
	}
	stop()
	if n := len(b.f.callsOf("auditeur")) - before; n != 2 {
		t.Fatal(n)
	}
	if err := b.e.AbandonAudit(1); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if titles(b.proposals(t)) != proposals || candidateTitles(b.candidates(t)) != "p6,p7,p8" {
		t.Fatal(titles(b.proposals(t)), candidateTitles(b.candidates(t)))
	}
	stop()
	b.f.set("auditeur", selection(ids(6), nil))
	if err := b.e.RetryAudit(1); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if titles(b.proposals(t)) != proposals+",p6" || candidateTitles(b.candidates(t)) != "p7,p8" {
		t.Fatal(titles(b.proposals(t)))
	}
}

func TestSelectionAloneQuotaAndStopAreNotFailures(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.reserveOf(t)
	cut := runner.Result{SessionID: "s", IsError: true, Text: "You've hit your session limit",
		Quota: &runner.Quota{Status: "rejected", ResetsAt: b.clock().Unix() + 600}}
	b.f.set("auditeur", cut, selection(ids(6), nil))
	b.startSelection(t)
	b.drain()
	if a := b.lastAudit(t); a.State != store.AuditIdle || a.Tries != 0 {
		t.Fatalf("%+v", a)
	}
	b.advance(11 * time.Minute)
	b.f.hold()
	calls := len(b.f.all())
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	for deadline := time.Now().Add(5 * time.Second); len(b.f.all()) == calls; sleepShort() {
		if time.Now().After(deadline) {
			t.Fatal("sélection non lancée")
		}
	}
	cancel()
	b.e.Wait()
	if a := b.lastAudit(t); a.State != store.AuditIdle || a.Tries != 0 || len(eventsOf(t, b.s, store.EventEchec)) != 0 {
		t.Fatalf("%+v", a)
	}
}

// A selection alone, finished or abandoned, does not push back the automatic audit.
func TestSelectionAloneDoesNotDelayAutomaticAudit(t *testing.T) {
	t.Parallel()
	for _, abandoned := range []bool{false, true} {
		t.Run(fmt.Sprint("abandonnée=", abandoned), func(t *testing.T) {
			b := autoBench(t)
			b.f.set("auditeur", audited(prop("bug", "un")), audited(), audited(), audited(), selection(nil, nil))
			b.drain()
			if a := b.lastAudit(t); !a.Auto || a.State != store.AuditDone {
				t.Fatalf("%+v", a)
			}
			b.advance(3 * 24 * time.Hour)
			b.f.set("auditeur", selection(nil, nil))
			if abandoned {
				b.f.set("auditeur", runner.Result{IsError: true, Text: "x"})
			}
			b.startSelection(t)
			b.drain()
			if abandoned {
				if err := b.e.AbandonAudit(1); err != nil {
					t.Fatal(err)
				}
			}
			b.f.set("auditeur", audited(), audited(), audited(), audited(), selection(nil, nil))
			b.advance(engine.AuditInterval - 3*24*time.Hour - time.Second)
			b.drain()
			if a := b.lastAudit(t); !a.SelectionOnly {
				t.Fatal("parti avant 7 jours")
			}
			b.advance(time.Second)
			b.drain()
			if a := b.lastAudit(t); a.SelectionOnly || !a.Auto {
				t.Fatalf("pas parti à 7 jours : %+v", a)
			}
		})
	}
}

// While a selection alone is stopped, no automatic audit starts.
func TestStoppedSelectionAloneBlocksAutomaticAudit(t *testing.T) {
	t.Parallel()
	b := autoBench(t)
	b.f.set("auditeur", audited(prop("bug", "un")), audited(), audited(), audited(), selection(nil, nil))
	b.drain()
	b.advance(3 * 24 * time.Hour)
	b.f.set("auditeur", runner.Result{IsError: true, Text: "x"})
	b.startSelection(t)
	b.drain()
	b.f.set("auditeur", audited(), audited(), audited(), audited(), selection(nil, nil))
	b.advance(engine.AuditInterval)
	b.drain()
	if a := b.lastAudit(t); !a.SelectionOnly || a.State != store.AuditFailed {
		t.Fatalf("%+v", a)
	}
	if err := b.e.AbandonAudit(1); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if a := b.lastAudit(t); a.SelectionOnly || !a.Auto {
		t.Fatalf("%+v", a)
	}
}
