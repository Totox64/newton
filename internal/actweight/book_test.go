package actweight_test

import (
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
