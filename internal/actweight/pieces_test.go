package actweight

import (
	"slices"
	"testing"
)

func TestPieces(t *testing.T) {
	for name, c := range map[string]struct {
		cmd  string
		want []string
	}{
		"and":                      {"make a && make b", []string{"make a", "make b"}},
		"or":                       {"make a || make b", []string{"make a", "make b"}},
		"semicolon":                {"make a; make b", []string{"make a", "make b"}},
		"pipe":                     {"make a | tee log", []string{"make a", "tee log"}},
		"lone ampersand":           {"make a & make b", []string{"make a", "make b"}},
		"redirections":             {"make a >log 2>&1 &>all", []string{"make a >log 2>&1 &>all"}},
		"newline":                  {"cd x\ngo test ./...", []string{"go test ./..."}},
		"working directory":        {"cd /w/9 && go test /w/9/a", []string{"go test ./a"}},
		"single quotes":            {"python3 -c 'a; b && c | d\ne'", []string{"python3 -c 'a; b && c | d\ne'"}},
		"double quotes":            {"git commit -m \"a && b; c\"", []string{"git commit -m \"a && b; c\""}},
		"heredoc text":             {"python3 - <<'EOF' && make a\nimport x; make b\nEOF\nmake c", []string{"python3 - <<'EOF'", "make a", "make c"}},
		"heredoc in quotes":        {"git commit -m \"$(cat <<'EOF'\na; make b\nEOF\n)\" && git push", []string{"git commit -m \"$(cat <<'EOF';\n)\"", "git push"}},
		"comments":                 {"make a # ; make b\n# make c\nmake d", []string{"make a", "make d"}},
		"unweighed":                {"ls; echo ok && make a | grep x | tail -3", []string{"make a"}},
		"only unweighed":           {"ls && echo ok", nil},
		"duplicates":               {"make a; make a && make  a", []string{"make a"}},
		"assignments":              {"A=1; B=x:y && make a", []string{"make a"}},
		"sleep alone":              {"sleep 5; sleep 2", nil},
		"sleep and a command":      {"sleep 5; make a", []string{"make a"}},
		"sleep and only unweighed": {"sleep 5; ls", []string{"sleep 5"}},
	} {
		if got := pieces(c.cmd, "/w/9"); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestProgramAndWords(t *testing.T) {
	for _, c := range []struct{ piece, program string }{
		{"go test ./...", "go"},
		{"A=1 B= /usr/bin/python3 x.py", "python3"},
		{`"$BIN" serve`, `"$BIN"`},
	} {
		if got := program(c.piece); got != c.program {
			t.Errorf("%q: program %q, want %q", c.piece, got, c.program)
		}
	}
	if got, want := words("go test ./a_b/go -run=TestX2 'é'"), []string{"go", "test", "a_b", "run", "TestX2"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestNormalizeRereadsStrictly(t *testing.T) {
	for _, c := range []struct{ cmd, norm, previous string }{
		{"cd x\ngo test ./...", "go test ./...", ""},
		{"echo a & make b", "make b", ""},
		// Something to weigh is found without the second reading: the normalized form does not change.
		{"cd x && go test ./...\nls", "go test ./... ls", "go test ./... ls"},
		{"cd x\nsleep 5", "sleep 5", ""},
		{"sleep 5\nsleep 2", "", ""},
		{"ls\necho ok", "", ""},
	} {
		got, ok := Normalize(c.cmd, "/w/9")
		previous, was := PreviousNormalize(c.cmd, "/w/9")
		if got != c.norm || ok != (c.norm != "") || previous != c.previous || was != (c.previous != "") {
			t.Errorf("%q: %q %v, previous %q %v", c.cmd, got, ok, previous, was)
		}
	}
}
