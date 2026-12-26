package actweight_test

import (
	"fmt"
	"testing"

	"newton/internal/actweight"
)

func TestFamily(t *testing.T) {
	const wd = "/w/9"
	for _, c := range []struct{ cmd, want string }{
		{"go test ./internal/a -run X", "go test"},
		{"go test ./internal/b -run Y 2>&1", "go test"},
		{"cd /w/9 && go test /w/9/internal/a", "go test"},
		{"A=1 /usr/bin/go vet ./...", "go vet"},
		{"A= B_2=x:y go vet", "go vet"},
		{"python3 x.py", "python3"},
		{"python3 - <<'EOF'\nprint(1)\nEOF", "python3"},
		{"gofmt -l .", "gofmt"},
		{"make lint && go build", "make lint"},
		{"ls; make lint", "make lint"},
		// Un premier segment illisible fait passer au suivant.
		{`"$BIN" serve && make lint`, "make lint"},
		{`X=$(date) && make lint`, "make lint"},
		{`A="x y" go test; go build`, "go build"},
		{"(cd a) ; go build", "go build"},
		{"A=1 ; go build", "go build"},
		// Aucun segment lisible, ou commande non pesée : pas de famille.
		{`"$BIN" serve`, ""},
		{"$(which go) test", ""},
		{"ls -l", ""},
		{"", ""},
	} {
		got, ok := actweight.Family(c.cmd, wd)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%q : %q %v, attendu %q", c.cmd, got, ok, c.want)
		}
	}
}

// check vérifie le poids et l'origine rendus par le livre.
func check(t *testing.T, b *actweight.Book, cmd string, weight int, origin actweight.Origin) {
	t.Helper()
	if w, o := b.Weigh(cmd, "/w/9"); w != weight || o != origin {
		t.Errorf("%q : %d %q, attendu %d %q", cmd, w, o, weight, origin)
	}
}

func TestBookOrder(t *testing.T) {
	b := actweight.NewBook()
	check(t, b, "go test ./...", 3, actweight.OriginStart)
	b.Add("go test ./internal/a -run X", "/w/9", 0.05, true)
	// Proche : même programme et même sous-commande.
	check(t, b, "go test ./internal/b -run Y", 1, actweight.OriginEstimated)
	// A piece of the same program is compared, whatever its subcommand.
	check(t, b, "go build ./...", 1, actweight.OriginEstimated)
	check(t, b, "ls", 0, actweight.OriginNone)
	// La mesure exacte l'emporte sur une famille plus lourde.
	b.Add("go test ./lourd", "/w/9", 0.9, true)
	check(t, b, "go test ./internal/a -run X", 1, actweight.OriginLearned)
	check(t, b, "go test ./autre", 5, actweight.OriginEstimated)
	// Le dossier de travail de la mesure n'entre pas dans l'action.
	b.Add("go vet /w/1/x", "/w/1", 0.15, true)
	check(t, b, "go vet /w/9/x", 2, actweight.OriginLearned)
}

func TestBookActionWithoutLoadIsEstimated(t *testing.T) {
	b := actweight.NewBook()
	b.Add("go test ./a", "/w/9", 0, false)
	check(t, b, "go test ./a", 3, actweight.OriginStart)
	b.Add("go test ./b", "/w/9", 0.45, true)
	check(t, b, "go test ./a", 5, actweight.OriginEstimated)
}

func TestBookFamilyKeepsLastMeasures(t *testing.T) {
	b := actweight.NewBook()
	b.Add("go test ./vieux", "/w/9", 0.9, true)
	for i := range actweight.History {
		b.Add(fmt.Sprintf("go test ./p%d", i), "/w/9", 0.05, true)
	}
	check(t, b, "go test ./neuf", 1, actweight.OriginEstimated)
}

func TestBookExact(t *testing.T) {
	b := actweight.NewBook()
	b.Add("go test ./a", "/w/9", 0.15, true)
	b.Add("go test ./b", "/w/9", 0, false)
	if got := b.Exact("go test ./a", "/w/9"); len(got) != 1 || got[0] != (actweight.Action{Command: "go test ./a", Weight: 2, Samples: 1}) {
		t.Errorf("%+v", got)
	}
	if got := b.Exact("go test ./b", "/w/9"); len(got) != 1 || got[0].Weight != 3 || got[0].Learned() {
		t.Errorf("%+v", got)
	}
	// Une commande proche n'est pas l'action : l'ancienne règle ne la voit pas.
	if got := b.Exact("go test ./c", "/w/9"); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}
