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

func TestBookSeparatesGoScopes(t *testing.T) {
	b := actweight.NewBook()
	b.Add("go test ./...", "/w/9", 0.9, true)
	check(t, b, "go test ./internal/web", actweight.StartWeight, actweight.OriginStart)
	check(t, b, "go test ./... -run TestX", actweight.StartWeight, actweight.OriginStart)
	check(t, b, "go test -v ./...", 5, actweight.OriginEstimated)

	b = actweight.NewBook()
	b.Add("go test ./internal/web", "/w/9", 0.9, true)
	check(t, b, "go test ./...", actweight.StartWeight, actweight.OriginStart)
	check(t, b, "go test ./internal/store", 5, actweight.OriginEstimated)
}

func TestOldBookKeepsFamilies(t *testing.T) {
	b := actweight.NewOldBook()
	b.Add("go test ./...", "/w/9", 0.9, true)
	check(t, b, "go test ./internal/web", 5, actweight.OriginEstimated)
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

	old := actweight.NewOldBook()
	old.Add("go test ./...", "/w/9", 0.9, true)
	check(t, old, cmd, 0, actweight.OriginNone)
}
