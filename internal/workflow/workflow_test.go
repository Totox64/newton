package workflow_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

func tk(step, state, agent string) store.Ticket {
	return store.Ticket{ID: 1, ProjectID: 1, Kind: "feature", Step: step, State: state, Agent: agent}
}
func done(v string) workflow.Outcome {
	return workflow.Outcome{Status: "done", Section: "x", Verdict: v}
}

func TestDoneTransitions(t *testing.T) {
	cases := []struct {
		name               string
		in                 store.Ticket
		o                  workflow.Outcome
		auto               bool
		step, state, agent string
	}{
		{"analyste sans interface", tk("specification", "running", "analyste"), done(""), false, "specification", "idle", "architecte"},
		{"analyste avec interface", tk("specification", "running", "analyste"), workflow.Outcome{Status: "done", Section: "x", TouchesUI: true}, false, "specification", "idle", "designer"},
		{"designer, point d'arrêt", tk("specification", "running", "designer"), done(""), false, "specification", "validation", "designer"},
		{"designer, autonome", tk("specification", "running", "designer"), done(""), true, "specification", "idle", "architecte"},
		{"architecte, point d'arrêt", tk("specification", "running", "architecte"), done(""), false, "specification", "validation", ""},
		{"architecte, autonome", tk("specification", "running", "architecte"), done(""), true, "developpement", "idle", "developpeur"},
		{"développeur", tk("developpement", "running", "developpeur"), done(""), false, "revue", "idle", "relecteur"},
		{"relecteur ok", tk("revue", "running", "relecteur"), done("ok"), false, "recette", "idle", "testeur"},
		{"relecteur retour", tk("revue", "running", "relecteur"), done("retour"), false, "developpement", "idle", "developpeur"},
		{"testeur retour", tk("recette", "running", "testeur"), done("retour"), true, "developpement", "idle", "developpeur"},
		{"testeur ok, point d'arrêt", tk("recette", "running", "testeur"), done("ok"), false, "recette", "validation", ""},
		{"testeur ok, autonome", tk("recette", "running", "testeur"), done("ok"), true, "integration", "idle", ""},
	}
	for _, c := range cases {
		c.in.Retries, c.in.Error, c.in.Feedback = 1, "ancienne erreur", "ancien commentaire"
		got := workflow.Done(c.in, c.o, c.auto)
		if got.Step != c.step || got.State != c.state || got.Agent != c.agent {
			t.Errorf("%s: %+v", c.name, got)
		}
		if got.Retries != 0 || got.Error != "" {
			t.Errorf("%s: compteurs non remis à zéro %+v", c.name, got)
		}
		// Le commentaire suit le tronçon qu'il a relancé et tombe au point d'arrêt suivant ou à l'intégration.
		if atGate := got.State == "validation" || got.Step == "integration"; (got.Feedback == "") != atGate {
			t.Errorf("%s: commentaire %q", c.name, got.Feedback)
		}
	}
}

func TestAnalystRecordsTouchesUI(t *testing.T) {
	got := workflow.Done(tk("specification", "running", "analyste"), workflow.Outcome{Status: "done", Section: "x", TouchesUI: true}, false)
	if !got.TouchesUI {
		t.Fatal("touches_ui non enregistré")
	}
	// Une spec refaite qui ne touche plus l'interface efface l'ancienne valeur.
	got = workflow.Done(got, done(""), false)
	got.Agent = "analyste"
	if got = workflow.Done(got, done(""), false); got.TouchesUI || got.Agent != "architecte" {
		t.Fatalf("%+v", got)
	}
}

func TestBugNeverGetsDesigner(t *testing.T) {
	in := tk("specification", "running", "analyste")
	in.Kind = "bug"
	if got := workflow.Done(in, workflow.Outcome{Status: "done", Section: "x", TouchesUI: true}, false); got.Agent != "architecte" {
		t.Fatal(got.Agent)
	}
}

// A review or recette loop never stops the ticket: only the user does.
func TestReturnsNeverStopTheTicket(t *testing.T) {
	for _, agent := range []string{"relecteur", "testeur"} {
		x := tk("revue", "running", agent)
		for i := 1; i <= 5; i++ {
			x = workflow.Done(x, done("retour"), false)
			if x.State != "idle" || x.Agent != "developpeur" || x.Error != "" {
				t.Fatalf("%s, retour %d: %+v", agent, i, x)
			}
			x.Step, x.Agent, x.State = "recette", agent, "running"
		}
	}
}

// A ticket stopped by a former cap is still restarted by « Relancer ».
func TestRetryRestartsAStoppedTicket(t *testing.T) {
	x := tk("developpement", "failed", "developpeur")
	x.Error, x.Retries = "Plafond de 3 allers-retours atteint entre le développement, la revue et la recette.", 1
	y, err := workflow.Retry(x)
	if err != nil || y.State != "idle" || y.Retries != 0 || y.Error != "" || y.Agent != "developpeur" {
		t.Fatalf("%+v %v", y, err)
	}
	if _, err := workflow.Retry(tk("revue", "idle", "relecteur")); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
}

func TestFailedRetriesOnce(t *testing.T) {
	x := workflow.Failed(tk("developpement", "running", "developpeur"), "boum")
	if x.State != "idle" || x.Retries != 1 || x.Error != "boum" || x.Agent != "developpeur" {
		t.Fatalf("%+v", x)
	}
	x = workflow.Failed(x, "boum encore")
	if x.State != "failed" || x.Error != "boum encore" {
		t.Fatalf("%+v", x)
	}
}

func TestStartAndGates(t *testing.T) {
	s := workflow.Start(tk("backlog", "running", ""))
	if s.Step != "specification" || s.Agent != "analyste" {
		t.Fatalf("%+v", s)
	}
	g1, err := workflow.Validate(tk("specification", "validation", ""))
	if err != nil || g1.Step != "developpement" || g1.Agent != "developpeur" || g1.State != "idle" {
		t.Fatalf("%+v %v", g1, err)
	}
	g2, err := workflow.Validate(tk("recette", "validation", ""))
	if err != nil || g2.Step != "integration" || g2.Agent != "" || g2.State != "idle" {
		t.Fatalf("%+v %v", g2, err)
	}
	if _, err := workflow.Validate(tk("revue", "idle", "relecteur")); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
}

func TestRequestChange(t *testing.T) {
	gate := tk("specification", "validation", "")
	cases := []struct {
		part      string
		hasDesign bool
		agent     string
		stale     []string
		err       error
	}{
		{"spec", true, "analyste", []string{"design", "architecture"}, nil},
		{"design", true, "designer", []string{"architecture"}, nil},
		{"architecture", false, "architecte", nil, nil},
		{"design", false, "", nil, workflow.ErrBadPart},
		{"recette", true, "", nil, workflow.ErrBadPart},
	}
	for _, c := range cases {
		got, stale, err := workflow.RequestChange(gate, c.part, " plus court ", c.hasDesign)
		if !errors.Is(err, c.err) {
			t.Errorf("%s: %v", c.part, err)
			continue
		}
		if c.err == nil && (got.Agent != c.agent || got.State != "idle" || got.Step != "specification" || got.Feedback != "plus court" || !slices.Equal(stale, c.stale)) {
			t.Errorf("%s: %+v %v", c.part, got, stale)
		}
	}
	if _, _, err := workflow.RequestChange(tk("recette", "validation", ""), "spec", "c", true); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
	if _, _, err := workflow.RequestChange(gate, "spec", "  ", true); err == nil {
		t.Fatal("commentaire vide accepté")
	}
}

func TestSendBack(t *testing.T) {
	in := tk("recette", "validation", "")
	got, err := workflow.SendBack(in, "le total est faux")
	if err != nil || got.Step != "developpement" || got.Agent != "developpeur" || got.State != "idle" || got.Feedback != "le total est faux" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := workflow.SendBack(tk("specification", "validation", ""), "c"); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
	if _, err := workflow.SendBack(in, " "); err == nil {
		t.Fatal("commentaire vide accepté")
	}
}

func TestCheck(t *testing.T) {
	bad := []struct {
		agent string
		o     workflow.Outcome
	}{
		{"analyste", workflow.Outcome{Status: "autre"}}, {"analyste", workflow.Outcome{Status: "done", Section: "  "}},
		{"analyste", workflow.Outcome{Status: "question"}}, {"relecteur", workflow.Outcome{Status: "done", Section: "x"}},
		{"testeur", workflow.Outcome{Status: "done", Section: "x", Verdict: "bof"}},
	}
	for _, c := range bad {
		if err := workflow.Check(c.agent, c.o); !errors.Is(err, workflow.ErrBadOutcome) {
			t.Errorf("%s %+v: %v", c.agent, c.o, err)
		}
	}
	for _, c := range []struct {
		agent string
		o     workflow.Outcome
	}{
		{"analyste", done("")}, {"relecteur", done("ok")}, {"testeur", done("retour")},
		{"developpeur", workflow.Outcome{Status: "question", Questions: []string{"?"}}},
		{"relecteur", workflow.Outcome{Status: "question", Questions: []string{"?"}}},
	} {
		if err := workflow.Check(c.agent, c.o); err != nil {
			t.Errorf("%s: %v", c.agent, err)
		}
	}
}

// Review Focus 2 : mode autonome par projet, surchargé par ticket.
func TestAutonomous(t *testing.T) {
	yes, no := true, false
	if workflow.Autonomous(store.Ticket{}, store.Project{}) {
		t.Fatal("défaut")
	}
	if !workflow.Autonomous(store.Ticket{}, store.Project{Autonomous: true}) {
		t.Fatal("projet")
	}
	if !workflow.Autonomous(store.Ticket{Autonomous: &yes}, store.Project{}) {
		t.Fatal("ticket oui")
	}
	if workflow.Autonomous(store.Ticket{Autonomous: &no}, store.Project{Autonomous: true}) {
		t.Fatal("ticket non")
	}
}

func TestStepAndPart(t *testing.T) {
	for agent, want := range map[string][2]string{
		"analyste": {"specification", "spec"}, "designer": {"specification", "design"}, "architecte": {"specification", "architecture"},
		"developpeur": {"developpement", "developpement"}, "relecteur": {"revue", "revue"}, "testeur": {"recette", "recette"},
	} {
		if workflow.StepOf(agent) != want[0] || workflow.PartOf(agent) != want[1] {
			t.Errorf("%s", agent)
		}
	}
}

func TestCIFilesGate(t *testing.T) {
	in := tk("revue", "idle", "relecteur")
	stopped := workflow.StopForCIFiles(in, "h1", ".github/workflows/ci.yml")
	if stopped.State != "cifiles" || stopped.CIPending != "h1" || !strings.Contains(stopped.Error, ".github/workflows/ci.yml") {
		t.Fatalf("%+v", stopped)
	}
	allowed, err := workflow.AllowCIFiles(stopped)
	if err != nil || allowed.State != "idle" || allowed.CIApproved != "h1" || allowed.Error != "" || allowed.Agent != "relecteur" {
		t.Fatalf("%+v %v", allowed, err)
	}
	if _, err := workflow.AllowCIFiles(allowed); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
	back, err := workflow.SendBack(stopped, "remets la CI comme avant")
	if err != nil || back.Agent != "developpeur" || back.State != "idle" || back.FeedbackFrom != "cifiles" ||
		back.Feedback != "remets la CI comme avant" {
		t.Fatalf("%+v %v", back, err)
	}
}

func TestSendBackFromNoCommit(t *testing.T) {
	stopped := workflow.NoCommit(store.Ticket{ID: 1, Step: "integration", State: "running", CIFix: true, FixBase: "x", Retries: 1}, "main")
	if !workflow.IsNoCommit(stopped) {
		t.Fatal("ticket sans commit non reconnu")
	}
	got, err := workflow.SendBack(stopped, "  fais un vrai commit ")
	if err != nil || got.Step != "developpement" || got.Agent != "developpeur" || got.State != "idle" || got.Feedback != "fais un vrai commit" ||
		got.FeedbackFrom != "nocommit" || got.CIFix || got.FixBase != "" || got.Retries != 0 || got.Error != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := workflow.SendBack(stopped, " "); err == nil {
		t.Fatal("commentaire vide accepté")
	}
	other := workflow.ClosedOutside(store.Ticket{Step: "integration", State: "ci", PRNumber: 3})
	if workflow.IsNoCommit(other) {
		t.Fatal("autre arrêt pris pour « sans commit »")
	}
	if _, err := workflow.SendBack(other, "c"); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
	if workflow.IsNoCommit(store.Ticket{Step: "developpement", State: "failed", Error: stopped.Error}) {
		t.Fatal("seul l'étape d'intégration compte")
	}
}

func TestDonePRTitle(t *testing.T) {
	dev := func(title string) workflow.Outcome {
		return workflow.Outcome{Status: "done", Section: "x", PRTitle: title}
	}
	t1 := tk("developpement", "running", "developpeur")
	if got := workflow.Done(t1, dev("  fix(a): b \n"), false); got.PRTitle != "fix(a): b" {
		t.Fatalf("proposition non copiée : %q", got.PRTitle)
	}
	t1.PRTitle = "ci: ancien"
	if got := workflow.Done(t1, dev(""), false); got.PRTitle != "ci: ancien" {
		t.Fatalf("proposition vide : %q", got.PRTitle)
	}
	t1.CIFix = true
	if got := workflow.Done(t1, dev("fix(a): b"), false); got.PRTitle != "ci: ancien" {
		t.Fatalf("correctif de CI : %q", got.PRTitle)
	}
	rel := tk("revue", "running", "relecteur")
	o := workflow.Outcome{Status: "done", Section: "x", Verdict: "ok", PRTitle: "fix(a): b"}
	if got := workflow.Done(rel, o, false); got.PRTitle != "" {
		t.Fatalf("autre agent : %q", got.PRTitle)
	}
}

// A user send back or a rewritten sheet makes the next review cover the whole diff; everything else keeps the
// reviewed commit.
func TestReviewedSHA(t *testing.T) {
	reviewed := func(step, state, agent string) store.Ticket {
		x := tk(step, state, agent)
		x.ReviewedSHA = "abc"
		return x
	}
	nocommit := reviewed("integration", "failed", "")
	nocommit.Error = workflow.NoCommitPrefix
	for name, in := range map[string]store.Ticket{
		"recette": reviewed("recette", "validation", ""),
		"cifiles": reviewed("developpement", "cifiles", "developpeur"),
		"commit":  nocommit,
	} {
		if got, err := workflow.SendBack(in, "c"); err != nil || got.ReviewedSHA != "" {
			t.Errorf("SendBack %s : %q %v", name, got.ReviewedSHA, err)
		}
	}
	for _, agent := range []string{"analyste", "designer", "architecte"} {
		if got := workflow.Done(reviewed("specification", "running", agent), done(""), false); got.ReviewedSHA != "" {
			t.Errorf("%s : commit gardé", agent)
		}
	}
	for _, c := range []struct{ step, agent, verdict string }{
		{"developpement", "developpeur", ""},
		{"revue", "relecteur", "retour"},
		{"recette", "testeur", "retour"},
	} {
		if got := workflow.Done(reviewed(c.step, "running", c.agent), done(c.verdict), false); got.ReviewedSHA != "abc" {
			t.Errorf("%s : commit perdu", c.agent)
		}
	}
	if got, err := workflow.AllowCIFiles(reviewed("developpement", "cifiles", "developpeur")); err != nil || got.ReviewedSHA != "abc" {
		t.Error("AllowCIFiles :", got.ReviewedSHA, err)
	}
	if got, err := workflow.Retry(reviewed("developpement", "failed", "developpeur")); err != nil || got.ReviewedSHA != "abc" {
		t.Error("Retry :", got.ReviewedSHA, err)
	}
}

// A user send back or a rewritten sheet makes the next recette check every criterion again; everything else keeps
// the tested commit.
func TestTestedSHA(t *testing.T) {
	tested := func(step, state, agent string) store.Ticket {
		x := tk(step, state, agent)
		x.TestedSHA = "abc"
		return x
	}
	nocommit := tested("integration", "failed", "")
	nocommit.Error = workflow.NoCommitPrefix
	for name, in := range map[string]store.Ticket{
		"recette": tested("recette", "validation", ""),
		"cifiles": tested("developpement", "cifiles", "developpeur"),
		"commit":  nocommit,
	} {
		if got, err := workflow.SendBack(in, "c"); err != nil || got.TestedSHA != "" {
			t.Errorf("SendBack %s : %q %v", name, got.TestedSHA, err)
		}
	}
	for _, agent := range []string{"analyste", "designer", "architecte"} {
		if got := workflow.Done(tested("specification", "running", agent), done(""), false); got.TestedSHA != "" {
			t.Errorf("%s : commit gardé", agent)
		}
	}
	for _, c := range []struct{ step, agent, verdict string }{
		{"developpement", "developpeur", ""},
		{"revue", "relecteur", "ok"},
		{"revue", "relecteur", "retour"},
		{"recette", "testeur", "retour"},
	} {
		if got := workflow.Done(tested(c.step, "running", c.agent), done(c.verdict), false); got.TestedSHA != "abc" {
			t.Errorf("%s %s : commit perdu", c.agent, c.verdict)
		}
	}
	if got, err := workflow.AllowCIFiles(tested("developpement", "cifiles", "developpeur")); err != nil || got.TestedSHA != "abc" {
		t.Error("AllowCIFiles :", got.TestedSHA, err)
	}
	if got, err := workflow.Retry(tested("developpement", "failed", "developpeur")); err != nil || got.TestedSHA != "abc" {
		t.Error("Retry :", got.TestedSHA, err)
	}
}
