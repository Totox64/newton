package actweight_test

import (
	"testing"

	"newton/internal/actweight"
)

func TestGroup(t *testing.T) {
	for _, c := range []struct{ cmd, want string }{
		{"go test ./internal/web", "go test"},
		{"go test ./internal/...", "go test"},
		{"go test ./...", "go test ./..."},
		{"go test './...' 2>&1 | tail", "go test ./..."},
		{"cd /w/9 && go vet \"./...\"", "go vet ./..."},
		{"go build ./...", "go build ./..."},
		{"go build ./cmd/newton", "go build"},
		{"go vet ./internal/web", "go vet"},
		{"go test ./... -run TestX", "go test -run"},
		{"go test --run TestX ./a", "go test -run"},
		{"go test -run=TestX ./...", "go test -run"},
		{"go test --run=TestX", "go test -run"},
		{"go vet -run x", "go vet -run"},
		{"go build -run x", "go build -run"},
		{"make ./...", "make"},
		{"python3 - <<'EOF'\nimport x; err != nil\nEOF", "python3"},
		{"cat > f <<EOF\nerr != nil\nEOF\nmake lint", "make lint"},
		{"cat > f <<EOF\nerr != nil; go test\nEOF", ""},
	} {
		got, ok := actweight.Group(c.cmd, "/w/9")
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%q: %q %v, want %q", c.cmd, got, ok, c.want)
		}
	}
}

// The previous rule estimates from a group of close commands, Go commands split by scope.
func TestBookSeparatesGoScopes(t *testing.T) {
	b := actweight.NewOldBook()
	b.Add("go test ./...", "/w/9", 0.9, true)
	check(t, b, "go test ./internal/web", actweight.StartWeight, actweight.OriginStart)
	check(t, b, "go test ./... -run TestX", actweight.StartWeight, actweight.OriginStart)
	check(t, b, "go test -v ./...", 5, actweight.OriginEstimated)

	b = actweight.NewOldBook()
	b.Add("go test ./internal/web", "/w/9", 0.9, true)
	check(t, b, "go test ./...", actweight.StartWeight, actweight.OriginStart)
	check(t, b, "go test ./internal/store", 5, actweight.OriginEstimated)
}

func TestOldBookNeverEstimatesZero(t *testing.T) {
	b := actweight.NewOldBook()
	addLight(b, "go test ./a")
	check(t, b, "go test ./a", 0, actweight.OriginLearned)
	check(t, b, "go test ./b", 1, actweight.OriginEstimated)
}

// A command placed after a heredoc is weighed, even if nothing else in the line is.
func TestWeighCommandAfterHeredoc(t *testing.T) {
	const cmd = "cat > f <<EOF\nbonjour\nEOF\ngo test ./..."
	b := actweight.NewBook()
	b.Add("go test ./...", "/w/9", 0.9, true)
	check(t, b, cmd, 5, actweight.OriginLearned)
	check(t, b, "cat > f <<EOF\nbonjour\nEOF\ngo test -v ./...", 5, actweight.OriginEstimated)
	check(t, b, "cat > f <<EOF\ngo test ./...\nEOF", 0, actweight.OriginNone) // the text of a heredoc is not a command
	check(t, b, "cat > f <<EOF\nbonjour\nEOF\necho ok\ngo test ./...", 5, actweight.OriginLearned)
	check(t, b, "cat > f <<EOF\nbonjour\nEOF\nls", 0, actweight.OriginNone)

	// The previous rule already read the command after a heredoc.
	old := actweight.NewOldBook()
	old.Add("go test ./...", "/w/9", 0.9, true)
	check(t, old, cmd, 5, actweight.OriginLearned)
}

// A command placed after a heredoc is weighed even when another weighed command follows it.
func TestWeighCommandAfterHeredocBeforeAnother(t *testing.T) {
	const head = "cat > f <<EOF\nbonjour\nEOF\ngo test ./..."
	b := actweight.NewBook()
	b.Add("go test ./...", "/w/9", 0.9, true)
	b.Add("make lint", "/w/9", 0.05, true)
	for _, cmd := range []string{head + " && make lint", head + "; make lint", head + "\nmake lint"} {
		check(t, b, cmd, 5, actweight.OriginEstimated)
		if got, _ := actweight.Normalize(cmd, "/w/9"); got != "go test ./... && make lint" {
			t.Errorf("%q: %q", cmd, got)
		}
	}
}

// The action of a command keeps its text when the reading without heredocs reveals no other command.
func TestNormalizeKeepsHeredocText(t *testing.T) {
	for _, cmd := range []string{
		"python3 - <<'EOF'\nimport x\nEOF",
		"python3 - <<'EOF'\nimport x; y\nEOF\necho ok",
		"python3 - <<'EOF' && make lint\nimport x\nEOF",
		"set -e\npython3 - <<'EOF'\nimport x\nEOF",
		"git commit -m \"$(cat <<'EOF'\nun message\nEOF\n)\" && git push",
	} {
		got, _ := actweight.Normalize(cmd, "/w/9")
		old, _ := actweight.OldNormalize(cmd, "/w/9")
		if got != old {
			t.Errorf("%q: %q, want %q", cmd, got, old)
		}
	}
}

// A command placed after a heredoc is weighed even when its text is part of another command of the same line.
func TestWeighCommandAfterHeredocContainedInAnother(t *testing.T) {
	const head = "cat > f <<EOF\nbonjour\nEOF\n"
	b := actweight.NewBook()
	b.Add("make", "/w/9", 0.9, true)
	b.Add("go test ./...", "/w/9", 0.9, true)
	b.Add("make lint", "/w/9", 0.05, true)
	b.Add("go test ./... -run X", "/w/9", 0.05, true)
	check(t, b, head+"make && make lint", 5, actweight.OriginEstimated)
	check(t, b, head+"go test ./...; go test ./... -run X", 5, actweight.OriginEstimated)
}

// A command placed after a heredoc is weighed even when a later heredoc quotes it, and that script is already measured.
func TestWeighCommandAfterHeredocQuotedByALaterOne(t *testing.T) {
	const head = "cat > f <<EOF\nbonjour\nEOF\n"
	for _, script := range []string{
		"python3 - <<'EOF'\n# make test\nEOF",
		"python3 - <<-EOF\n\t# make test\n\tEOF",
	} {
		b := actweight.NewBook()
		b.Add("make test", "/w/9", 0.9, true)
		b.Add(script, "/w/9", 0.05, true)
		check(t, b, head+"make test && "+script, 5, actweight.OriginEstimated)
	}
}

// A command placed after a heredoc is weighed even when a later comment quotes it, and that line is already measured.
func TestWeighCommandAfterHeredocQuotedByAComment(t *testing.T) {
	const head = "cat > f <<EOF\nbonjour\nEOF\n"
	for _, tail := range []string{
		"python3 x.py # make test",
		"python3 x.py # it's make test",
		"python3 x.py;# make test",
	} {
		b := actweight.NewBook()
		b.Add("make test", "/w/9", 0.9, true)
		b.Add(tail, "/w/9", 0.05, true)
		check(t, b, head+"make test && "+tail, 5, actweight.OriginEstimated)
	}
}

// A command placed after a heredoc is weighed even when a later unweighed line quotes it, and the end of the
// command is already measured.
func TestWeighCommandAfterHeredocQuotedByAnUnweighedLine(t *testing.T) {
	const head = "cat > f <<EOF\nbonjour\nEOF\n"
	for _, c := range []struct{ first, rest string }{
		{"make test", "python3 x.py\necho make test"},
		{"make test", "python3 x.py\ngrep make test"},
		{"make test", "python3 x.py\nls make test"},
		{"make test", "python3 x.py & echo make test"},
		{"go test ./...", "python3 x.py\necho \"fin de go test ./... ok\""},
	} {
		b := actweight.NewBook()
		b.Add(c.first, "/w/9", 0.9, true)
		b.Add(c.rest, "/w/9", 0.05, true)
		check(t, b, head+c.first+" && "+c.rest, 5, actweight.OriginEstimated)
	}
}

// A command placed after a heredoc is weighed even when the heredoc body holds a separator followed by an
// instant command.
func TestWeighCommandAfterHeredocHoldingAnInstantCommand(t *testing.T) {
	for _, c := range []struct{ body, command string }{
		{"cd x && echo ok", "make test"},
		{"echo a; echo b", "go test ./..."},
		{"ls | grep x", "make test"},
	} {
		b := actweight.NewBook()
		b.Add(c.command, "/w/9", 0.9, true)
		check(t, b, "cat > run.sh <<'EOF'\n"+c.body+"\nEOF\n"+c.command, 5, actweight.OriginLearned)
	}
	cmd := "cat > run.sh <<'EOF'\ncd x && echo ok\nEOF\nmake test && python3 x.py"
	if got, _ := actweight.Normalize(cmd, "/w/9"); got != "make test && python3 x.py" {
		t.Errorf("Normalize = %q, want %q", got, "make test && python3 x.py")
	}
}
