package mesures

import (
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

func TestCommandsGiveWeightOrigin(t *testing.T) {
	w := world{s: openStore(t)}
	w.p1, _ = w.s.CreateProject("p1", "u1", "main")
	w.s.CreateSubscription("a", "tok")
	w.sc, _ = w.s.StartProjectRun(w.p1.ID, 1, "eclaireur", "haiku")
	now := time.Now()
	// De la plus récente à la plus ancienne dans la sortie.
	want := []string{"appris", "estimé", "départ", "aucune", ""}
	for i, o := range want {
		if err := w.s.AddCommandMeasure(store.CommandMeasure{RunID: w.sc.ID, Command: "go test ./secret", StartedAt: now.Add(-time.Duration(i) * time.Second), Origin: o}); err != nil {
			t.Fatal(err)
		}
	}
	text, _, code := run(t, w, "commandes")
	if code != CodeOK || strings.Contains(text, "secret") {
		t.Fatal(code, text)
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")[1:]
	out, _, _ := run(t, w, "commandes", "--json")
	r := decode(t, out)
	if len(lines) != len(want) || len(r.Commandes) != len(want) || !strings.Contains(out, `"origine":null`) || strings.Contains(out, "secret") {
		t.Fatal(text, out)
	}
	for i, o := range want {
		shown := o
		if o == "" {
			shown = "inconnu"
		}
		if !strings.HasSuffix(lines[i], " origine="+shown) {
			t.Errorf("texte %d : %q, attendu %s", i, lines[i], shown)
		}
		got := r.Commandes[i].Origine
		if (o == "" && got != nil) || (o != "" && (got == nil || *got != o)) {
			t.Errorf("JSON %d : %v, attendu %q", i, got, o)
		}
	}
}

// A learned weight of 0 is given as 0, not as unknown.
func TestCommandsGiveLearnedZeroWeight(t *testing.T) {
	w := world{s: openStore(t)}
	w.p1, _ = w.s.CreateProject("p1", "u1", "main")
	w.s.CreateSubscription("a", "tok")
	w.sc, _ = w.s.StartProjectRun(w.p1.ID, 1, "eclaireur", "haiku")
	zero := 0
	if err := w.s.AddCommandMeasure(store.CommandMeasure{RunID: w.sc.ID, Command: "go version", StartedAt: time.Now(), Weight: &zero, Origin: "appris"}); err != nil {
		t.Fatal(err)
	}
	text, _, code := run(t, w, "commandes")
	out, _, _ := run(t, w, "commandes", "--json")
	if code != CodeOK || !strings.Contains(text, " poids=0 origine=appris") || !strings.Contains(out, `"poids":0`) {
		t.Fatal(code, text, out)
	}
}
