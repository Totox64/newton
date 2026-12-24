package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newton/internal/forge"
	"newton/internal/runner"
	"newton/internal/store"
)

// Une erreur que le moteur écrit au niveau « erreur » laisse un événement, tokens d'abonnement masqués.
func TestEngineLogErrIsJournaled(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.s.CreateSubscription("autre", "sk-ant-secret")
	b.e.LogErrForTest("lecture des tickets", errors.New("boum sk-ant-secret"))
	evs, _ := b.s.Events()
	if len(evs) != 1 || evs[0].Kind != store.EventErreurServeur || !strings.Contains(evs[0].Message, "lecture des tickets") {
		t.Fatalf("%+v", evs)
	}
	if strings.Contains(evs[0].Message, "sk-ant-secret") {
		t.Fatal(evs[0].Message)
	}
}

// eventsOf rend les événements d'un type.
func eventsOf(t *testing.T, s *store.Store, kind string) []store.Event {
	t.Helper()
	all, err := s.Events()
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Event
	for _, e := range all {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// Échec, relance, second échec : deux « échec » et une « relance », reliés au projet, au ticket, à l'exécution et
// à l'abonnement. Le texte de l'erreur et la fiche de lancement ne sont recopiés nulle part (hors erreur du serveur).
func TestFailureAndRetryEvents(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetLaunch(1, "done", "FICHE-TEMOIN avec un secret", "")
	b.f.set("analyste", runner.Result{IsError: true, Text: "CHAINE-TEMOIN venue du CLI"})
	tk := b.ticket(t, "feature", "A")
	b.drain()
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) != 2 {
		t.Fatalf("%+v", runs)
	}
	fails := eventsOf(t, b.s, store.EventEchec)
	if len(fails) != 2 {
		t.Fatalf("%+v", fails)
	}
	for i, e := range fails {
		if e.ProjectID != 1 || e.TicketID != tk.ID || e.RunID != runs[i].ID || e.SubscriptionID != 1 || e.At.IsZero() || e.Message == "" {
			t.Fatalf("%+v", e)
		}
	}
	retries := eventsOf(t, b.s, store.EventRelance)
	if len(retries) != 1 || retries[0].TicketID != tk.ID || retries[0].ProjectID != 1 {
		t.Fatalf("%+v", retries)
	}
	all, _ := b.s.Events()
	for _, e := range all {
		if e.Kind != store.EventErreurServeur && (strings.Contains(e.Message, "CHAINE-TEMOIN") || strings.Contains(e.Message, "FICHE-TEMOIN")) {
			t.Fatalf("texte recopié : %+v", e)
		}
	}
}

// Un arrêt voulu (Newton s'arrête) ne produit ni échec ni relance.
func TestStopIsNotAFailureEvent(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.hold()
	b.ticket(t, "feature", "A")
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	for deadline := time.Now().Add(5 * time.Second); len(b.f.all()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("agent non démarré")
		}
	}
	cancel()
	b.e.Wait()
	if n := len(eventsOf(t, b.s, store.EventEchec)) + len(eventsOf(t, b.s, store.EventRelance)); n != 0 {
		t.Fatal(n, "événement(s)")
	}
}

// L'Éclaireur : un projet, pas de ticket.
func TestScoutFailureEvents(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.sheetless()
	b.f.set("eclaireur", runner.Result{IsError: true, Text: "plantage"})
	b.drain()
	fails, retries := eventsOf(t, b.s, store.EventEchec), eventsOf(t, b.s, store.EventRelance)
	if len(fails) != 2 || len(retries) != 1 {
		t.Fatalf("%+v %+v", fails, retries)
	}
	for _, e := range append(fails, retries...) {
		if e.ProjectID != 1 || e.TicketID != 0 || e.SubscriptionID != 1 {
			t.Fatalf("%+v", e)
		}
	}
	if fails[0].RunID == 0 {
		t.Fatalf("%+v", fails[0])
	}
}

// Échec d'intégration suivi d'une relance.
func TestIntegrationFailureRetryEvent(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "code.txt", "x\n") })
	b.ff.openErr = errors.New("gh pr list : HTTP 401: Bad credentials")
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	retries := eventsOf(t, b.s, store.EventRelance)
	if len(retries) != 1 || retries[0].TicketID != tk.ID || retries[0].RunID != 0 || strings.Contains(retries[0].Message, "Bad credentials") {
		t.Fatalf("%+v", retries)
	}
}

// Quota atteint : pause avec l'abonnement et l'heure de reprise ; l'heure passée lève la pause.
func TestQuotaPauseAndResumeEvents(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	reset := b.clock().Add(time.Hour).Unix()
	b.f.set("analyste", runner.Result{IsError: true, SessionID: "s", Text: "limit", Quota: &runner.Quota{Status: "rejected", ResetsAt: reset}}, out(""))
	b.ticket(t, "feature", "A")
	b.drain()
	pauses := eventsOf(t, b.s, store.EventPauseQuota)
	if len(pauses) != 1 || pauses[0].SubscriptionID != 1 || pauses[0].RunID == 0 ||
		!strings.Contains(pauses[0].Message, time.Unix(reset, 0).UTC().Format(time.RFC3339)) || !strings.Contains(pauses[0].Message, "perso") {
		t.Fatalf("%+v", pauses)
	}
	if n := len(eventsOf(t, b.s, store.EventRepriseQuota)); n != 0 {
		t.Fatal("reprise trop tôt")
	}
	b.advance(2 * time.Hour)
	b.drain()
	if r := eventsOf(t, b.s, store.EventRepriseQuota); len(r) != 1 || r[0].SubscriptionID != 1 {
		t.Fatalf("%+v", r)
	}
}

// Un essai réussi d'un abonnement en pause le reprend ; sans pause, rien n'est écrit.
func TestTrialResumeEvent(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.f.set("", runner.Result{Text: "OK"})
	b.e.TestSubscription(context.Background(), 1)
	if n := len(eventsOf(t, b.s, store.EventRepriseQuota)); n != 0 {
		t.Fatal("reprise sans pause :", n)
	}
	b.s.SetExhaustedUntil(1, b.clock().Add(time.Hour).Unix())
	b.e.TestSubscription(context.Background(), 1)
	if r := eventsOf(t, b.s, store.EventRepriseQuota); len(r) != 1 || r[0].SubscriptionID != 1 {
		t.Fatalf("%+v", r)
	}
}

// Bascule sur l'autre abonnement, puis repli en session neuve quand la reprise est refusée.
func TestSwitchAndFallbackEvents(t *testing.T) {
	t.Parallel()
	b, tk, _ := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	b.f.set("analyste", runner.Result{IsError: true, Text: "No conversation found CHAINE-TEMOIN"}, out(""))
	b.drain()
	runs, _ := b.s.RunsByTicket(tk.ID)
	sw := eventsOf(t, b.s, store.EventBascule)
	if len(sw) != 1 || sw[0].RunID != runs[1].ID || sw[0].SubscriptionID != 2 ||
		!strings.Contains(sw[0].Message, "« perso »") || !strings.Contains(sw[0].Message, "« pro »") {
		t.Fatalf("%+v", sw)
	}
	fb := eventsOf(t, b.s, store.EventRepliSessionNeuve)
	if len(fb) != 1 || fb[0].RunID != runs[1].ID || strings.Contains(fb[0].Message, "CHAINE-TEMOIN") {
		t.Fatalf("%+v", fb)
	}
}

// Le plafond mémoire : un seul événement par exécution, avec le nombre d'arrêts.
func TestCapKillEvent(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.happy()
	q.f.do("analyste", func(string) {
		for _, c := range q.f.callsOf("analyste") {
			q.setOOM(sliceOf(c), 2)
		}
	})
	q.ticket(t, "feature", "Filtre")
	q.drain()
	ev := eventsOf(t, q.s, store.EventArretPlafond)
	if len(ev) != 1 || !strings.Contains(ev[0].Message, "2 processus") || ev[0].RunID == 0 || ev[0].TicketID != 1 {
		t.Fatalf("%+v", ev)
	}
}

// Retours datés : Relecteur, avec l'exécution du verdict ; le plafond n'en ajoute pas.
func TestReviewReturnsAreDated(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.set("relecteur", out(`,"verdict":"retour"`))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	rs, _ := b.s.Returns(tk.ID)
	if len(rs) != 3 { // le 4e retour est arrêté par le plafond
		t.Fatalf("%+v", rs)
	}
	for _, r := range rs {
		run, _ := b.s.Run(r.RunID)
		if r.Origin != store.ReturnRelecteur || r.At.IsZero() || run.Agent != "relecteur" || run.Verdict != "retour" {
			t.Fatalf("%+v %+v", r, run)
		}
	}
	// « Relancer » remet le compteur à zéro sans effacer les retours datés.
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.s.Ticket(tk.ID); got.Returns != 0 {
		t.Fatalf("%+v", got)
	}
	if rs, _ := b.s.Returns(tk.ID); len(rs) != 3 {
		t.Fatalf("%+v", rs)
	}
}

func TestTesterReturnIsDated(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	rs, _ := b.s.Returns(tk.ID)
	if len(rs) != 1 || rs[0].Origin != store.ReturnTesteur || rs[0].RunID == 0 {
		t.Fatalf("%+v", rs)
	}
}

func TestUserSendBackReturnIsDated(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.drain()
	b.e.Validate(tk.ID)
	b.drain()
	if err := b.e.SendBack(tk.ID, "le total est faux"); err != nil {
		t.Fatal(err)
	}
	rs, _ := b.s.Returns(tk.ID)
	if len(rs) != 1 || rs[0].Origin != store.ReturnUtilisateur || rs[0].RunID != 0 || rs[0].At.IsZero() {
		t.Fatalf("%+v", rs)
	}
	// Un renvoi refusé n'écrit rien.
	b.e.SendBack(tk.ID, "")
	if rs, _ := b.s.Returns(tk.ID); len(rs) != 1 {
		t.Fatalf("%+v", rs)
	}
}

// CI rouge et conflit : un retour chacun ; la troisième CI rouge identique, arrêtée, n'en fait pas.
func TestCIAndConflictReturnsAreDated(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(forge.Status{State: "OPEN", Mergeable: "CONFLICTING"}, open("pass"))
	tk := b.toCI(t, "Filtre")
	b.poll()
	rs, _ := b.s.Returns(tk.ID)
	if len(rs) != 1 || rs[0].Origin != store.ReturnConflit || rs[0].At.IsZero() || rs[0].RunID != 0 {
		t.Fatalf("%+v", rs)
	}

	r := newBench(t)
	r.ff.set(forge.Status{State: "OPEN", Mergeable: "MERGEABLE", HeadSHA: "sha-rouge", Checks: []forge.Check{{Name: "test", Bucket: "fail"}}}, open("pass"))
	tkr := r.toCI(t, "Filtre")
	r.poll()
	if rs, _ := r.s.Returns(tkr.ID); len(rs) != 1 || rs[0].Origin != store.ReturnCI {
		t.Fatalf("%+v", rs)
	}

	b2 := newBench(t)
	b2.ff.set(open("fail"))
	tk2 := b2.toCI(t, "Filtre")
	for i := 0; i < 5; i++ {
		b2.poll()
	}
	if got, _ := b2.s.Ticket(tk2.ID); got.State != "failed" {
		t.Fatalf("%+v", got)
	}
	if rs, _ := b2.s.Returns(tk2.ID); len(rs) != 2 {
		t.Fatalf("%+v", rs)
	}
}
