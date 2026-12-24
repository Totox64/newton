package engine_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"newton/internal/agents"
	"newton/internal/forge"
	"newton/internal/mesures"
	"newton/internal/runner"
	"newton/internal/store"
)

var (
	redCI    = forge.Status{State: "OPEN", Mergeable: "MERGEABLE", Checks: []forge.Check{{Name: "test", Bucket: "fail"}}}
	conflict = forge.Status{State: "OPEN", Mergeable: "CONFLICTING"}
)

func modelsOf(calls []runner.Spec) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c.Model)
	}
	return out
}

func wantReviewModels(t *testing.T, b *bench, want ...string) {
	t.Helper()
	if got := modelsOf(b.f.callsOf("relecteur")); !slices.Equal(got, want) {
		t.Fatalf("modèles des revues : %v, attendu %v", got, want)
	}
}

func TestFixReviewUsesSonnet(t *testing.T) {
	for _, c := range []struct {
		name   string
		status forge.Status
	}{{"CI rouge", redCI}, {"conflit", conflict}} {
		for _, kind := range []string{"feature", "bug"} {
			t.Run(c.name+" "+kind, func(t *testing.T) {
				// Not parallel: gitIdentity changes the environment of the process.
				b, _ := reviewBench(t)
				b.ff.set(c.status, open("pending"))
				retour, ok := out(`,"verdict":"retour"`), out(`,"verdict":"ok"`)
				b.f.set("relecteur", retour, ok, retour, ok)
				tk := b.ticket(t, kind, "Filtre")
				b.drain()
				b.poll()
				wantReviewModels(t, b, "opus", "opus", "sonnet", "sonnet")
				for _, call := range b.f.all() {
					if agent := agentOf(call); agent != "relecteur" && call.Model != agents.DefaultModel(agent, kind) {
						t.Errorf("%s : modèle %q", agent, call.Model)
					}
				}
				if n := len(b.f.callsOf("developpeur")); n != 4 {
					t.Fatalf("%d développements", n)
				}

				runs, err := b.s.RunsByTicket(tk.ID)
				if err != nil {
					t.Fatal(err)
				}
				var recorded []string
				for _, r := range runs {
					if r.Agent == "relecteur" {
						recorded = append(recorded, r.Model)
					}
				}
				if sent := modelsOf(b.f.callsOf("relecteur")); !slices.Equal(recorded, sent) {
					t.Errorf("modèles enregistrés %v, passés au CLI %v", recorded, sent)
				}
				measure := func(args ...string) string {
					text, errMsg, code := mesures.Answer(b.s, args, mesures.Caller{ProjectID: 1}, time.Now().Add(time.Minute))
					if code != mesures.CodeOK {
						t.Fatal(code, errMsg)
					}
					return text
				}
				byModel := measure("tokens", "--agent", "relecteur", "--par", "modele", "--json")
				for _, s := range []string{`"cle":"opus","executions":2`, `"cle":"sonnet","executions":2`} {
					if !strings.Contains(byModel, s) {
						t.Errorf("%s absent : %s", s, byModel)
					}
				}
				list := measure("executions", "--agent", "relecteur", "--json")
				if n := strings.Count(list, `"modele":"sonnet"`); n != 2 {
					t.Errorf("%d exécutions en sonnet : %s", n, list)
				}
			})
		}
	}
}

func TestFixReviewAfterCIFilesSendBackUsesSonnet(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.ff.set(redCI, open("pending"))
	runs := 0
	b.f.do("developpeur", func(dir string) {
		switch runs++; runs {
		case 1:
			commitFile(t, dir, "code.txt", "x\n")
		case 2:
			commitFile(t, dir, ".github/workflows/ci.yml", "v1\n")
		default:
			git(t, dir, "rm", ".github/workflows/ci.yml")
			git(t, dir, "commit", "-m", "retire la CI")
		}
	})
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.State != "cifiles" || !got.CIFix {
		t.Fatalf("%+v", got)
	}
	wantReviewModels(t, b, "opus")
	if err := b.e.SendBack(tk.ID, "retire ce fichier"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantReviewModels(t, b, "opus", "sonnet")
}

func TestResumedFixReviewKeepsSonnet(t *testing.T) {
	for _, c := range []struct {
		name   string
		cut    func(b *bench) runner.Result
		resume func(t *testing.T, b *bench, id int64)
	}{
		{"question", func(*bench) runner.Result {
			return runner.Result{SessionID: "s-fix", Structured: []byte(`{"status":"question","question":"Quoi ?"}`)}
		}, func(t *testing.T, b *bench, id int64) {
			if err := b.e.Answer(id, "ceci"); err != nil {
				t.Fatal(err)
			}
		}},
		{"quota", func(b *bench) runner.Result {
			return runner.Result{IsError: true, SessionID: "s-fix", Text: "You've hit your session limit",
				Quota: &runner.Quota{Status: "rejected", ResetsAt: b.clock().Add(time.Hour).Unix()}}
		}, func(_ *testing.T, b *bench, _ int64) { b.advance(2 * time.Hour) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Not parallel: gitIdentity changes the environment of the process.
			b, _ := reviewBench(t)
			b.ff.set(redCI, open("pending"))
			b.f.set("relecteur", out(`,"verdict":"ok"`), c.cut(b), out(`,"verdict":"ok"`))
			tk := b.ticket(t, "feature", "Filtre")
			b.drain()
			b.poll()
			wantReviewModels(t, b, "opus", "sonnet")
			c.resume(t, b, tk.ID)
			b.drain()
			wantReviewModels(t, b, "opus", "sonnet", "sonnet")
			if last := b.f.callsOf("relecteur")[2]; last.Resume == "" {
				t.Errorf("session non reprise : %+v", last)
			}
		})
	}
}

func TestReviewOutsideFixUsesOpus(t *testing.T) {
	t.Run("retour du Testeur", func(t *testing.T) {
		// Not parallel: gitIdentity changes the environment of the process.
		b, _ := reviewBench(t)
		b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
		b.ticket(t, "feature", "Filtre")
		b.drain()
		wantReviewModels(t, b, "opus", "opus")
	})
	t.Run("renvoi depuis la recette", func(t *testing.T) {
		// Not parallel: gitIdentity changes the environment of the process.
		b, _ := reviewBench(t)
		b.s.SetProjectAutonomous(1, false)
		tk := b.ticket(t, "feature", "Filtre")
		b.toRecetteGate(t, tk.ID)
		if err := b.e.SendBack(tk.ID, "trop petit"); err != nil {
			t.Fatal(err)
		}
		b.drain()
		wantReviewModels(t, b, "opus", "opus")
	})
	t.Run("après un correctif relu", func(t *testing.T) {
		// Not parallel: gitIdentity changes the environment of the process.
		b, _ := reviewBench(t)
		b.ff.set(redCI, open("pending"))
		tk := b.ticket(t, "feature", "Filtre")
		b.drain()
		b.poll()
		wantReviewModels(t, b, "opus", "sonnet")
		if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || got.CIFix {
			t.Fatalf("%+v", got)
		}
		// As the integration does when it finds changed CI files.
		b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "cifiles" })
		if err := b.e.SendBack(tk.ID, "à revoir"); err != nil {
			t.Fatal(err)
		}
		b.drain()
		wantReviewModels(t, b, "opus", "sonnet", "opus")
	})
}
