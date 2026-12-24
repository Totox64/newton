package actweight

import "testing"

func TestStripHeredocs(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain", "cat > f <<EOF\nerr != nil\nEOF\ngo test", "cat > f <<EOF;\ngo test"},
		{"single quoted", "python3 - <<'EOF'\n; err != nil\nEOF", "python3 - <<'EOF';"},
		{"double quoted", "python3 - <<\"EOF\"\nx\nEOF\nls", "python3 - <<\"EOF\";\nls"},
		{"dash with tabs", "cat <<-EOF\n\tx\n\tEOF\nls", "cat <<-EOF;\nls"},
		{"rest of the opening line", "python3 - <<EOF 2>&1 | tail\nx\nEOF", "python3 - <<EOF 2>&1 | tail;"},
		{"two on a line", "diff <<A - <<B\n1\nA\n2\nB\nls", "diff <<A - <<B;\nls"},
		{"quotes in the body", "cat <<EOF\nit's \"open\nEOF\nmake x", "cat <<EOF;\nmake x"},
		{"inside a substitution in double quotes", "git commit -m \"$(cat <<'EOF'\nl'ajout (un)\nEOF\n)\" && make x",
			"git commit -m \"$(cat <<'EOF';\n)\" && make x"},
		{"here string", "cat <<<EOF\nmake x\nEOF", "cat <<<EOF\nmake x\nEOF"},
		{"comment", "ls # <<EOF\nmake x\nEOF", "ls # <<EOF\nmake x\nEOF"},
		{"between apostrophes", "echo '<<EOF'\nmake x\nEOF", "echo '<<EOF'\nmake x\nEOF"},
		{"between double quotes", "echo \"<<EOF\"\nmake x\nEOF", "echo \"<<EOF\"\nmake x\nEOF"},
		{"shift", "echo $((1<<3))\nmake x", "echo $((1<<3))\nmake x"},
		{"no end line", "cat <<EOF\nmake x", "cat <<EOF\nmake x"},
	} {
		if got := stripHeredocs(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
