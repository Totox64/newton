package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"newton/internal/engine"
	"newton/internal/store"
)

const (
	defectTitle = "Bogue voisin"
	defectText  = "description du bogue voisin"
)

// reportedDefect adds to a ticket a defect reported outside of it, as a past run would have, and returns its id.
func (b *bench) reportedDefect(t *testing.T, ticketID int64, title, description string) int64 {
	t.Helper()
	if err := b.s.PutPart(ticketID, "spec", "PARTIE", false, []store.Finding{{Title: title, Description: description}}); err != nil {
		t.Fatal(err)
	}
	found := findingsOf(t, b, ticketID)
	return found[len(found)-1].ID
}

func (b *bench) treat(t *testing.T, ticketID, findingID int64) {
	t.Helper()
	if err := b.e.TreatFinding(ticketID, findingID, true); err != nil {
		t.Fatal(err)
	}
}

// treatDuring treats the defect while the first run of agent from now is in progress.
func (b *bench) treatDuring(t *testing.T, agent string, ticketID, findingID int64) {
	t.Helper()
	var once sync.Once
	b.f.do(agent, func(string) {
		once.Do(func() {
			if err := b.e.TreatFinding(ticketID, findingID, false); err != nil {
				t.Error(err)
			}
		})
	})
}

// agentsRun lists the agents launched, in order.
func (b *bench) agentsRun() []string {
	var out []string
	for _, c := range b.f.all() {
		out = append(out, agentOf(c))
	}
	return out
}

func (b *bench) userReturns(t *testing.T, ticketID int64) int {
	t.Helper()
	returns, err := b.s.Returns(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range returns {
		if r.Origin == store.ReturnUtilisateur {
			n++
		}
	}
	return n
}

// atRecette returns a bench whose ticket, not autonomous, waits for the validation of the recette with a defect.
func atRecette(t *testing.T) (*bench, store.Ticket, int64) {
	t.Helper()
	b := newBench(t)
	b.happy()
	b.ff.set(open("pending"))
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	if err := b.e.Validate(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	tk = b.reload(t, tk.ID)
	if tk.Step != "recette" || tk.State != "validation" {
		t.Fatalf("pas en attente de la recette : %+v", tk)
	}
	return b, tk, b.reportedDefect(t, tk.ID, defectTitle, defectText)
}

func TestTreatDuringARunSendsAfterIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, agent, verdict string
		want                 []string
		userReturns          int
	}{
		{"développeur", "developpeur", "", []string{"analyste", "architecte", "developpeur", "developpeur", "relecteur", "testeur"}, 1},
		{"relecteur ok", "relecteur", "ok", []string{"analyste", "architecte", "developpeur", "relecteur", "developpeur", "relecteur", "testeur"}, 1},
		{"relecteur retour", "relecteur", "retour", []string{"analyste", "architecte", "developpeur", "relecteur", "developpeur", "relecteur", "testeur"}, 0},
		{"testeur ok", "testeur", "ok", []string{"analyste", "architecte", "developpeur", "relecteur", "testeur", "developpeur", "relecteur", "testeur"}, 1},
		{"testeur retour", "testeur", "retour", []string{"analyste", "architecte", "developpeur", "relecteur", "testeur", "developpeur", "relecteur", "testeur"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			b.happy()
			b.s.SetProjectAutonomous(1, true)
			b.ff.set(open("pending"))
			if c.verdict == "retour" {
				b.f.set(c.agent, out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
			}
			tk := b.ticket(t, "feature", "Filtre")
			id := b.reportedDefect(t, tk.ID, defectTitle, defectText)
			b.treatDuring(t, c.agent, tk.ID, id)
			b.drain()
			if got := b.agentsRun(); !slices.Equal(got, c.want) {
				t.Fatalf("agents : %v", got)
			}
			if n := b.userReturns(t, tk.ID); n != c.userReturns {
				t.Errorf("retours de l'utilisateur : %d", n)
			}
			runs, err := b.s.RunsByTicket(tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range runs {
				if r.Status != "done" {
					t.Errorf("exécution de %s : %s", r.Agent, r.Status)
				}
			}
		})
	}
}

func TestTreatAtRecetteValidationSendsBackAtOnce(t *testing.T) {
	t.Parallel()
	b, tk, id := atRecette(t)
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.ReviewedSHA, x.TestedSHA = "a", "b" })
	b.treat(t, tk.ID, id)
	got := b.reload(t, tk.ID)
	if got.Agent != "developpeur" || got.Step != "developpement" || got.State != "idle" || got.ReviewedSHA != "" || got.TestedSHA != "" {
		t.Fatalf("%+v", got)
	}
	if n := b.userReturns(t, tk.ID); n != 1 {
		t.Fatal(n)
	}
	b.drain()
	if got := b.reload(t, tk.ID); got.Step != "recette" || got.State != "validation" {
		t.Fatalf("ni revue ni recette refaites : %+v", got)
	}
}

func TestTreatBeforeDevelopmentAddsNoRun(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"backlog", "spécification à valider"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			b.happy()
			b.ff.set(open("pending"))
			tk := b.ticket(t, "feature", "Filtre")
			var id int64
			if when == "backlog" {
				id = b.reportedDefect(t, tk.ID, defectTitle, defectText)
				b.treat(t, tk.ID, id)
				b.drain()
			} else {
				b.drain()
				id = b.reportedDefect(t, tk.ID, defectTitle, defectText)
				b.treat(t, tk.ID, id)
			}
			if err := b.e.Validate(tk.ID); err != nil {
				t.Fatal(err)
			}
			b.drain()
			want := []string{"analyste", "architecte", "developpeur", "relecteur", "testeur"}
			if got := b.agentsRun(); !slices.Equal(got, want) {
				t.Fatalf("agents : %v", got)
			}
			if n := b.userReturns(t, tk.ID); n != 0 {
				t.Fatal(n)
			}
		})
	}
}

func TestTreatOnAStoppedTicketWaitsForItToGoOn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		stop   func(*store.Ticket)
		resume func(*bench, int64) error
	}{
		{"pause", func(x *store.Ticket) { x.Paused = true },
			func(b *bench, id int64) error { return b.e.SetPaused(id, false) }},
		{"arrêt sur erreur", func(x *store.Ticket) { x.Step, x.Agent, x.State = "revue", "relecteur", "failed" },
			func(b *bench, id int64) error { return b.e.Retry(id) }},
		{"question", func(x *store.Ticket) { x.Step, x.Agent, x.State = "revue", "relecteur", "question" },
			// The answer itself only puts the ticket back to "idle".
			func(b *bench, id int64) error {
				_, err := b.s.UpdateTicket(id, func(x *store.Ticket) { x.State = "idle" })
				return err
			}},
		{"fichiers de CI", func(x *store.Ticket) { x.Step, x.Agent, x.State, x.CIPending = "revue", "relecteur", "cifiles", "h" },
			func(b *bench, id int64) error { return b.e.AllowCIFiles(id) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b, tk, id := atRecette(t)
			before, err := b.s.UpdateTicket(tk.ID, c.stop)
			if err != nil {
				t.Fatal(err)
			}
			b.treat(t, tk.ID, id)
			b.drain()
			got := b.reload(t, tk.ID)
			before.FindingsWaiting = true
			if got != before || len(b.f.callsOf("developpeur")) != 1 {
				t.Fatalf("le ticket a bougé : %+v", got)
			}
			if err := c.resume(b, tk.ID); err != nil {
				t.Fatal(err)
			}
			b.drain()
			if n := len(b.f.callsOf("developpeur")); n != 2 {
				t.Fatalf("Développeur lancé %d fois", n)
			}
			if n := b.userReturns(t, tk.ID); n != 1 {
				t.Fatal(n)
			}
		})
	}
}

func TestPausedTicketNeverEntersIntegrationWithAWaitingDefect(t *testing.T) {
	t.Parallel()
	b, tk, id := atRecette(t)
	if err := b.e.SetPaused(tk.ID, true); err != nil {
		t.Fatal(err)
	}
	b.treat(t, tk.ID, id)
	if got := b.reload(t, tk.ID); got.Step != "recette" || got.State != "validation" {
		t.Fatalf("%+v", got)
	}
	if err := b.e.Validate(tk.ID); err != nil {
		t.Fatal(err)
	}
	got := b.reload(t, tk.ID)
	if got.Agent != "developpeur" || got.Step != "developpement" || !got.Paused {
		t.Fatalf("%+v", got)
	}
	if n := b.userReturns(t, tk.ID); n != 1 {
		t.Fatal(n)
	}
}

func TestWaitingDefectKeepsAnAutonomousTicketOutOfIntegration(t *testing.T) {
	t.Parallel()
	b, tk, id := atRecette(t)
	// Paused while the ticket turns autonomous: the click moves nothing, the next pass must not integrate.
	if err := b.e.SetPaused(tk.ID, true); err != nil {
		t.Fatal(err)
	}
	b.treat(t, tk.ID, id)
	if err := b.e.SetTicketAutonomous(tk.ID, "oui"); err != nil {
		t.Fatal(err)
	}
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = false })
	b.e.Tick(context.Background())
	b.e.Wait()
	if got := b.agentsRun(); got[len(got)-1] != "developpeur" {
		t.Fatalf("agents : %v ; ticket %+v", got, b.reload(t, tk.ID))
	}
	// And a ticket already in the integration column, not claimed yet, goes back too.
	b2, tk2, id2 := atRecette(t)
	b2.s.UpdateTicket(tk2.ID, func(x *store.Ticket) { x.Step, x.State = "integration", "idle" })
	b2.s.TreatFindingHere(tk2.ID, id2, func(*store.Ticket) error { return nil })
	b2.e.Tick(context.Background())
	b2.e.Wait()
	if got := b2.reload(t, tk2.ID); got.Step == "integration" || got.PRNumber != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestTreatDuringACIFixBringsARecette(t *testing.T) {
	t.Parallel()
	b, tk, id := atRecette(t)
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Step, x.Agent, x.State, x.CIFix, x.FixBase = "revue", "relecteur", "idle", true, "HEAD"
	})
	b.treatDuring(t, "relecteur", tk.ID, id)
	b.drain()
	want := []string{"relecteur", "developpeur", "relecteur", "testeur"}
	if got := b.agentsRun(); !slices.Equal(got[len(got)-4:], want) {
		t.Fatalf("agents : %v", got)
	}
}

func TestRecoverSendsAWaitingDefect(t *testing.T) {
	t.Parallel()
	b, tk, id := atRecette(t)
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.Agent, x.State = "revue", "relecteur", "running" })
	b.treat(t, tk.ID, id)
	b.e = engine.New(b.deps())
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if n := len(b.f.callsOf("developpeur")); n != 2 {
		t.Fatalf("Développeur lancé %d fois", n)
	}
}

func TestCIFilesAreCheckedAfterTheDefectIsFixed(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	tk := b.ticket(t, "feature", "CI")
	id := b.reportedDefect(t, tk.ID, defectTitle, defectText)
	var once sync.Once
	b.f.do("developpeur", func(dir string) {
		once.Do(func() {
			commitFile(t, dir, ".github/workflows/ci.yml", "v1\n")
			if err := b.e.TreatFinding(tk.ID, id, false); err != nil {
				t.Error(err)
			}
		})
	})
	b.drain()
	if got := b.reload(t, tk.ID); got.State != "cifiles" {
		t.Fatalf("%+v", got)
	}
	want := []string{"analyste", "architecte", "developpeur", "developpeur"}
	if got := b.agentsRun(); !slices.Equal(got, want) {
		t.Fatalf("agents : %v", got)
	}
}

func TestTreatRefused(t *testing.T) {
	t.Parallel()
	b, tk, id := atRecette(t)
	other := b.ticket(t, "feature", "Autre")
	if err := b.e.TreatFinding(other.ID, id, false); !errors.Is(err, store.ErrNotFound) {
		t.Error("défaut d'un autre ticket :", err)
	}
	for name, stop := range map[string]func(*store.Ticket){
		"intégration": func(x *store.Ticket) { x.Step, x.Agent, x.State = "integration", "", "ci" },
		"terminé":     func(x *store.Ticket) { x.Step = "termine" },
		"annulé":      func(x *store.Ticket) { x.Step, x.Archived = "revue", true },
	} {
		before, err := b.s.UpdateTicket(tk.ID, stop)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.e.TreatFinding(tk.ID, id, false); !errors.Is(err, engine.ErrTreatRefused) || !strings.Contains(err.Error(), "défaut") {
			t.Errorf("%s : %v", name, err)
		}
		if f := findingsOf(t, b, tk.ID)[0]; f.Here || b.reload(t, tk.ID) != before {
			t.Errorf("%s : %+v a été modifié", name, f)
		}
		b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = false })
	}
}

const (
	defectsToFix = "# Défauts à corriger dans ce ticket"
	defectsAdded = "# Défauts ajoutés au ticket par l'utilisateur"
)

// promptsOf lists the prompts given to an agent, in order.
func (b *bench) promptsOf(agent string) []string {
	var out []string
	for _, c := range b.f.callsOf(agent) {
		out = append(out, c.Prompt)
	}
	return out
}

// sendBack sends the ticket back to the Developer from the validation of the recette and runs what follows.
func (b *bench) sendBack(t *testing.T, ticketID int64) {
	t.Helper()
	if err := b.e.SendBack(ticketID, "encore un point"); err != nil {
		t.Fatal(err)
	}
	b.drain()
}

func TestOneRunReceivesEveryWaitingDefectOnce(t *testing.T) {
	t.Parallel()
	b, tk, first := atRecette(t)
	second := b.reportedDefect(t, tk.ID, "Second bogue", "ligne un\n# pas un titre")
	b.treat(t, tk.ID, first)
	b.treat(t, tk.ID, second)
	b.drain()
	dev := b.promptsOf("developpeur")
	if len(dev) != 2 {
		t.Fatalf("Développeur lancé %d fois", len(dev))
	}
	if strings.Contains(dev[0], defectsToFix) {
		t.Error("défauts donnés avant le clic")
	}
	for _, want := range []string{defectsToFix, "## " + defectTitle + "\n\n> " + defectText, "## Second bogue\n\n> ligne un\n> # pas un titre",
		"s'ajoutent à la spec"} {
		if !strings.Contains(dev[1], want) {
			t.Errorf("%q absent :\n%s", want, dev[1])
		}
	}
	for _, f := range findingsOf(t, b, tk.ID) {
		if !f.Here || !f.Sent {
			t.Errorf("%+v", f)
		}
	}
	// A later run of the Developer is not given them again.
	b.sendBack(t, tk.ID)
	dev = b.promptsOf("developpeur")
	if len(dev) != 3 || strings.Contains(dev[2], defectsToFix) || strings.Contains(dev[2], defectTitle) {
		t.Fatal(len(dev), dev[len(dev)-1])
	}
}

func TestReviewerAndTesterKnowTheAddedDefects(t *testing.T) {
	t.Parallel()
	b, tk, id := atRecette(t)
	b.treat(t, tk.ID, id)
	b.drain()
	b.sendBack(t, tk.ID)
	for _, agent := range []string{"relecteur", "testeur"} {
		got := b.promptsOf(agent)
		if len(got) != 3 || strings.Contains(got[0], defectsAdded) {
			t.Fatalf("%s : %d consignes", agent, len(got))
		}
		// The Developer received it long ago: they are still told.
		for _, p := range got[1:] {
			for _, want := range []string{defectsAdded, "## " + defectTitle, "> " + defectText, "critère de la spec",
				"pas hors périmètre", "doit être vérifiée"} {
				if !strings.Contains(p, want) {
					t.Errorf("%s : %q absent :\n%s", agent, want, p)
				}
			}
			if strings.Contains(p, defectsToFix) {
				t.Errorf("%s : consigne du Développeur", agent)
			}
		}
	}
}

func TestDefectComesWithTheReturnOfTheReviewer(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	back := out(`,"verdict":"retour"`)
	back.Structured = json.RawMessage(`{"status":"done","verdict":"retour","section":"REMARQUE BLOQUANTE"}`)
	b.f.set("relecteur", back, out(`,"verdict":"ok"`))
	tk := b.ticket(t, "feature", "Filtre")
	b.treatDuring(t, "relecteur", tk.ID, b.reportedDefect(t, tk.ID, defectTitle, defectText))
	b.drain()
	dev := b.promptsOf("developpeur")
	if len(dev) != 2 || !strings.Contains(dev[1], "REMARQUE BLOQUANTE") || !strings.Contains(dev[1], defectsToFix) {
		t.Fatal(len(dev), dev[len(dev)-1])
	}
}

func TestFailedRunDoesNotReceiveTheDefect(t *testing.T) {
	t.Parallel()
	b, tk, id := atRecette(t)
	b.f.set("developpeur", failedRun, out(""))
	b.treat(t, tk.ID, id)
	b.drain()
	dev := b.promptsOf("developpeur")
	if len(dev) != 3 || !strings.Contains(dev[1], defectsToFix) || !strings.Contains(dev[2], defectsToFix) {
		t.Fatal(len(dev))
	}
}

func TestResumedDeveloperReceivesTheNewDefectsOnly(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	b.f.set("developpeur", question("s1", "Laquelle ?"), out(""))
	tk := b.ticket(t, "feature", "Filtre")
	b.treat(t, tk.ID, b.reportedDefect(t, tk.ID, defectTitle, defectText)) // given with the first prompt
	b.drain()
	b.treat(t, tk.ID, b.reportedDefect(t, tk.ID, "Second bogue", "autre description"))
	if err := b.e.Answer(tk.ID, "La première"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	calls := b.f.callsOf("developpeur")
	if len(calls) != 2 || calls[1].Resume != "s1" {
		t.Fatalf("%d exécutions", len(calls))
	}
	p := calls[1].Prompt
	if !strings.HasPrefix(p, "La première\n") || !strings.Contains(p, defectsToFix) || !strings.Contains(p, "Second bogue") ||
		strings.Contains(p, defectTitle) {
		t.Fatal(p)
	}
	for _, f := range findingsOf(t, b, tk.ID) {
		if f.Here && !f.Sent {
			t.Errorf("%+v", f)
		}
	}
}

func TestSplitRealisationReceivesTheDefectInOneGroup(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"avant le premier groupe", "pendant le premier groupe", "pendant le dernier groupe"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			b, tk := splitBench(t, 8)
			b.ff.set(open("pending"))
			id := b.reportedDefect(t, tk.ID, defectTitle, defectText)
			var want []bool // per Developer run, whether it is given the defect
			switch when {
			case "avant le premier groupe":
				b.treat(t, tk.ID, id)
				want = []bool{true, false}
			case "pendant le premier groupe":
				b.treatDuring(t, "developpeur", tk.ID, id)
				want = []bool{false, true}
			default:
				b.devRuns(t, 1)
				b.treatDuring(t, "developpeur", tk.ID, id)
				want = []bool{false, false, true}
			}
			b.drain()
			var got []bool
			for _, p := range b.promptsOf("developpeur") {
				got = append(got, strings.Contains(p, defectsToFix))
			}
			if !slices.Equal(got, want) {
				t.Fatal(got)
			}
		})
	}
}

func TestTreatUnconfirmedChangesNothingWhenItWouldSendBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		place func(*store.Ticket)
	}{
		{"recette à valider", func(x *store.Ticket) { x.ReviewedSHA, x.TestedSHA = "a", "b" }},
		{"revue dans la file", func(x *store.Ticket) { x.Step, x.Agent, x.State = "revue", "relecteur", "idle" }},
		{"correctif de CI", func(x *store.Ticket) {
			x.Step, x.Agent, x.State, x.CIFix, x.FixBase, x.ReviewedSHA, x.TestedSHA = "revue", "relecteur", "idle", true, "HEAD", "a", "b"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b, tk, id := atRecette(t)
			before, err := b.s.UpdateTicket(tk.ID, c.place)
			if err != nil {
				t.Fatal(err)
			}
			if err := b.e.TreatFinding(tk.ID, id, false); !errors.Is(err, engine.ErrTreatUnconfirmed) {
				t.Fatal(err)
			}
			if got := b.reload(t, tk.ID); got != before {
				t.Errorf("ticket modifié : %+v", got)
			}
			if f := findingsOf(t, b, tk.ID)[0]; f.Here {
				t.Errorf("défaut marqué : %+v", f)
			}
			if n := b.userReturns(t, tk.ID); n != 0 {
				t.Error("retours enregistrés :", n)
			}
		})
	}
}

func TestTreatConfirmedWhenNothingIsSentBackAnyMore(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		place func(*store.Ticket)
	}{
		{"agent lancé", func(x *store.Ticket) { x.Step, x.Agent, x.State = "revue", "relecteur", "running" }},
		{"pause", func(x *store.Ticket) { x.Paused = true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b, tk, id := atRecette(t)
			before, err := b.s.UpdateTicket(tk.ID, c.place)
			if err != nil {
				t.Fatal(err)
			}
			b.treat(t, tk.ID, id)
			got := b.reload(t, tk.ID)
			if got.Step != before.Step || got.Agent != before.Agent || got.State != before.State {
				t.Errorf("ticket déplacé : %+v", got)
			}
			if f := findingsOf(t, b, tk.ID)[0]; !f.Here {
				t.Errorf("défaut non ajouté : %+v", f)
			}
		})
	}
}
