package agents_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"newton/internal/agents"
)

func TestDefaultModel(t *testing.T) {
	cases := []struct{ agent, kind, want string }{
		{"analyste", "feature", "fable"}, {"analyste", "bug", "opus"},
		{"architecte", "feature", "opus"}, {"relecteur", "bug", "opus"}, {"auditeur", "feature", "opus"},
		{"designer", "feature", "sonnet"}, {"developpeur", "bug", "sonnet"}, {"testeur", "feature", "sonnet"},
		{"eclaireur", "feature", "haiku"},
	}
	for _, c := range cases {
		if got := agents.DefaultModel(c.agent, c.kind); got != c.want {
			t.Errorf("%s/%s: %s", c.agent, c.kind, got)
		}
	}
}

func TestDefaultModelNeverBreaksFableRule(t *testing.T) {
	for _, a := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur", "eclaireur", "auditeur"} {
		for _, k := range []string{"feature", "bug"} {
			if err := agents.CheckModel(a, agents.DefaultModel(a, k)); err != nil {
				t.Errorf("%s/%s: %v", a, k, err)
			}
		}
	}
}

func TestFableOnlyForAnalyste(t *testing.T) {
	if err := agents.CheckModel("analyste", "fable"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"designer", "architecte", "developpeur", "relecteur", "testeur", "eclaireur", "auditeur"} {
		if err := agents.CheckModel(a, "fable"); !errors.Is(err, agents.ErrFableReserved) {
			t.Errorf("%s: %v", a, err)
		}
		if err := agents.CheckModel(a, "opus"); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestGetAnalyste(t *testing.T) {
	d, err := agents.Get("analyste")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "analyste" || d.Part != "spec" || !slices.Equal(d.Tools, []string{"Read", "Glob", "Grep", "Bash"}) {
		t.Fatalf("%+v", d)
	}
	for _, s := range []string{"Critères d'acceptation", "Hors périmètre", "pose une question", "Interdit de modifier ou supprimer un test"} {
		if !strings.Contains(d.Prompt, s) {
			t.Errorf("consigne absente : %s", s)
		}
	}
	if strings.Contains(d.Prompt, "tools:") {
		t.Error("l'en-tête ne doit pas faire partie des consignes")
	}
	for _, name := range []string{"inconnu", "_commun", "../analyste", ""} {
		if _, err := agents.Get(name); !errors.Is(err, agents.ErrUnknownAgent) {
			t.Errorf("%q: %v", name, err)
		}
	}
}
