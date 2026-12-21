package workflow_test

import (
	"strings"
	"testing"
	"time"

	"newton/internal/forge"
	"newton/internal/store"
	"newton/internal/workflow"
)

func checks(buckets ...string) []forge.Check {
	var out []forge.Check
	for i, b := range buckets {
		out = append(out, forge.Check{Name: string(rune('a' + i)), Bucket: b})
	}
	return out
}

func TestDecide(t *testing.T) {
	open := func(m string, c ...string) forge.Status {
		return forge.Status{State: "OPEN", Mergeable: m, Checks: checks(c...)}
	}
	cases := []struct {
		name  string
		s     forge.Status
		since time.Duration
		want  workflow.Decision
	}{
		{"fusionnée dehors, même rouge", forge.Status{State: "MERGED", Checks: checks("fail")}, time.Hour, workflow.MergedOutside},
		{"fermée dehors", forge.Status{State: "CLOSED"}, time.Hour, workflow.Closed},
		{"conflit malgré contrôles verts", open("CONFLICTING", "pass"), time.Hour, workflow.Conflicting},
		{"un contrôle rouge", open("MERGEABLE", "pass", "fail"), time.Hour, workflow.Red},
		{"un contrôle annulé", open("MERGEABLE", "cancel"), time.Hour, workflow.Red},
		{"rouge mais d'autres contrôles tournent : on attend la fin", open("MERGEABLE", "pending", "fail"), time.Hour, workflow.Wait},
		{"en attente", open("MERGEABLE", "pass", "pending"), time.Hour, workflow.Wait},
		{"en attente depuis 2 h 1 s", open("MERGEABLE", "pending"), 2*time.Hour + time.Second, workflow.Stuck},
		{"mergeable inconnu depuis 2 h 1 s", open("UNKNOWN", "pass"), 2*time.Hour + time.Second, workflow.Stuck},
		{"en attente depuis 1 h 59", open("MERGEABLE", "pending"), 119 * time.Minute, workflow.Wait},
		{"vert après 3 h", open("MERGEABLE", "pass"), 3 * time.Hour, workflow.Merge},
		{"rouge après 3 h", open("MERGEABLE", "fail"), 3 * time.Hour, workflow.Red},
		{"mergeable inconnu", open("UNKNOWN", "pass"), time.Hour, workflow.Wait},
		{"vert", open("MERGEABLE", "pass", "skipping"), time.Hour, workflow.Merge},
		{"skipping seul", open("MERGEABLE", "skipping"), time.Hour, workflow.Merge},
		{"aucun contrôle, trop tôt", open("MERGEABLE"), 3*time.Minute - time.Second, workflow.Wait},
		{"aucun contrôle, délai passé", open("MERGEABLE"), 3 * time.Minute, workflow.MergeNoCI},
		{"plateforme sans CI : pas d'attente", forge.Status{State: "OPEN", Mergeable: "MERGEABLE", NoCI: true}, 0, workflow.MergeNoCI},
		{"plateforme sans CI en conflit", forge.Status{State: "OPEN", Mergeable: "CONFLICTING", NoCI: true}, 0, workflow.Conflicting},
	}
	for _, c := range cases {
		if got := workflow.Decide(c.s, c.since); got != c.want {
			t.Errorf("%s : %v, attendu %v", c.name, got, c.want)
		}
	}
}

func TestCISignature(t *testing.T) {
	c := []forge.Check{{Name: "test", Bucket: "fail"}, {Name: "build", Bucket: "cancel"}, {Name: "lint", Bucket: "pass"}}
	if got := workflow.CISignature(c); got != "build, test" {
		t.Fatal(got)
	}
}

func integ() store.Ticket {
	t := tk("integration", "running", "")
	t.PRNumber, t.Returns = 4, 1
	return t
}

func TestCIRedCountsSameError(t *testing.T) {
	x := integ()
	for i := 1; i <= 3; i++ {
		x = workflow.CIRed(x, "JOURNAL", "test", "sha")
		if x.Returns != 1 || x.PRNumber != 4 || !x.CIFix || x.FixBase != "sha" || x.FeedbackFrom != "ci" || x.Feedback != "JOURNAL" {
			t.Fatalf("%d : %+v", i, x)
		}
		if i < 3 && (x.State != "idle" || x.Agent != "developpeur" || x.Step != "developpement") {
			t.Fatalf("%d : %+v", i, x)
		}
		x.Step, x.State, x.Agent = "integration", "ci", ""
	}
	x = workflow.CIRed(integ(), "J", "test", "s")
	x = workflow.CIRed(x, "J", "test", "s")
	x = workflow.CIRed(x, "J", "test", "s")
	if x.State != "failed" || !strings.Contains(x.Error, "3 fois de suite") || !strings.Contains(x.Error, "test") {
		t.Fatalf("%+v", x)
	}
	r, err := workflow.Retry(x)
	if err != nil || r.CIFailures != 0 || r.CISignature != "" {
		t.Fatalf("%+v %v", r, err)
	}
	y := integ()
	for i := 0; i < 6; i++ {
		y = workflow.CIRed(y, "J", []string{"test", "lint"}[i%2], "s")
	}
	if y.State == "failed" || y.CIFailures != 1 {
		t.Fatalf("signatures alternées arrêtées : %+v", y)
	}
}

func TestConflict(t *testing.T) {
	x := workflow.Conflict(integ(), "main", "sha")
	if x.Agent != "developpeur" || x.State != "idle" || !x.CIFix || x.FixBase != "sha" || x.FeedbackFrom != "conflit" ||
		!strings.Contains(x.Feedback, "origin/main") || x.Returns != 1 {
		t.Fatalf("%+v", x)
	}
	// Un conflit que l'agent ne sait pas résoudre ne boucle pas sans fin.
	x = workflow.Conflict(x, "main", "sha")
	x = workflow.Conflict(x, "main", "sha")
	if x.State != "failed" || !strings.Contains(x.Error, "3 fois de suite") || !strings.Contains(x.Error, "conflit") {
		t.Fatalf("%+v", x)
	}
	// Un échec de CI entre deux conflits remet le compte à zéro.
	y := workflow.Conflict(integ(), "main", "s")
	y = workflow.CIRed(y, "J", "test", "s")
	y = workflow.Conflict(y, "main", "s")
	y = workflow.Conflict(y, "main", "s")
	if y.State == "failed" {
		t.Fatalf("%+v", y)
	}
}

func TestFixGoesBackToIntegration(t *testing.T) {
	x := workflow.CIRed(integ(), "J", "test", "sha")
	x = workflow.Done(x, done(""), false)
	if x.Agent != "relecteur" {
		t.Fatalf("%+v", x)
	}
	ok := workflow.Done(x, done("ok"), false)
	if ok.Step != "integration" || ok.State != "idle" || ok.Agent != "" || ok.CIFix || ok.FixBase != "" || ok.Feedback != "" {
		t.Fatalf("%+v", ok)
	}
	back := workflow.Done(x, done("retour"), false)
	if back.Agent != "developpeur" || back.Returns != 2 || !back.CIFix {
		t.Fatalf("%+v", back)
	}
}

func TestMerged(t *testing.T) {
	x := integ()
	x.Branch, x.Agent = "newton/1-x", "x"
	m := workflow.Merged(x)
	if m.Step != "termine" || m.State != "idle" || m.Agent != "" || m.Branch != "" || m.PRNumber != 4 {
		t.Fatalf("%+v", m)
	}
}

func TestClosedOutside(t *testing.T) {
	x := workflow.ClosedOutside(integ())
	if x.State != "failed" || !strings.Contains(x.Error, "#4") || !strings.Contains(x.Error, "fermée hors de Newton") {
		t.Fatalf("%+v", x)
	}
	r, _ := workflow.Retry(x)
	if r.PRNumber != 0 || r.State != "idle" || r.Step != "integration" {
		t.Fatalf("relance sans nouvelle PR : %+v", r)
	}
}

func TestNoCommit(t *testing.T) {
	x := workflow.NoCommit(integ(), "main")
	if x.State != "failed" || x.Error != "Le ticket n'a produit aucun commit par rapport à main." {
		t.Fatalf("%+v", x)
	}
}

func TestOpenedPR(t *testing.T) {
	x := workflow.OpenedPR(integ(), forge.PR{Number: 9, URL: "https://github.com/a/b/pull/9"}, 1797800000)
	if x.State != "ci" || x.PRNumber != 9 || x.PRURL != "https://github.com/a/b/pull/9" || x.CISince != 1797800000 {
		t.Fatalf("%+v", x)
	}
}

func TestOpenedPRResetsRetries(t *testing.T) {
	got := workflow.OpenedPR(store.Ticket{Retries: 1, State: "running"}, forge.PR{Number: 3, URL: "u"}, 10)
	if got.Retries != 0 || got.State != "ci" || got.PRNumber != 3 {
		t.Fatalf("%+v", got)
	}
}

func TestOpenedPRSamePRKeepsRetries(t *testing.T) {
	got := workflow.OpenedPR(store.Ticket{Retries: 1, PRNumber: 3}, forge.PR{Number: 3, URL: "u"}, 10)
	if got.Retries != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestStuckCIStopsWithoutRetry(t *testing.T) {
	got := workflow.StuckCI(store.Ticket{State: "ci", Retries: 0, PRURL: "https://x/pull/1"})
	if got.State != "failed" || got.Retries != 0 || !strings.Contains(got.Error, "2 heures") ||
		!strings.Contains(got.Error, "runner") || !strings.Contains(got.Error, "https://x/pull/1") {
		t.Fatalf("%+v", got)
	}
}

func TestPRTitle(t *testing.T) {
	bug := store.Ticket{ID: 13, Kind: "bug", Title: "Normalisation format titre de PR."}
	cases := []struct{ name, proposed, want string }{
		{"valide avec scope", "feat(action): amélioration de l'ux", "feat(action): amélioration de l'ux"},
		{"valide sans scope", "ci: corrige le lint", "ci: corrige le lint"},
		{"scope avec tiret", "fix(a-b): c", "fix(a-b): c"},
		{"espaces autour", "  ci: corrige  \n", "ci: corrige"},
		{"type inconnu", "feature: truc", "fix: normalisation format titre de PR"},
		{"scope majuscule", "feat(Action): truc", "fix: normalisation format titre de PR"},
		{"scope avec espace", "feat(a b): truc", "fix: normalisation format titre de PR"},
		{"scope vide", "feat(): truc", "fix: normalisation format titre de PR"},
		{"majuscule", "feat: Truc", "fix: normalisation format titre de PR"},
		{"point final", "feat: truc.", "fix: normalisation format titre de PR"},
		{"deux lignes", "feat: truc\nsuite", "fix: normalisation format titre de PR"},
		{"numéro du ticket", "feat: truc (#13)", "fix: normalisation format titre de PR"},
		{"numéro en tête", "feat: 13 truc", "fix: normalisation format titre de PR"},
		{"autre numéro", "feat: 130 truc", "feat: 130 truc"},
		{"vide", "", "fix: normalisation format titre de PR"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tk := bug
			tk.PRTitle = c.proposed
			if got := workflow.PRTitle(tk); got != c.want {
				t.Fatalf("%q, attendu %q", got, c.want)
			}
		})
	}
	feat := store.Ticket{ID: 2, Kind: "feature", Title: "Filtre\npar date"}
	if got := workflow.PRTitle(feat); got != "feat: filtre par date" {
		t.Fatal(got)
	}
}

func TestFallbackPRTitleIsValid(t *testing.T) {
	for _, tk := range []store.Ticket{
		{ID: 1, Kind: "bug", Title: "Normalisation format titre de PR."},
		{ID: 2, Kind: "feature", Title: "Filtre\npar date"},
	} {
		if got := workflow.PRTitle(tk); !workflow.ValidPRTitle(got, tk.ID) {
			t.Fatalf("secours invalide : %q", got)
		}
	}
}
