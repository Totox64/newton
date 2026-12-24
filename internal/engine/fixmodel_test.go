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
