package actweight_test

import (
	"testing"

	"newton/internal/actweight"
)

func TestSleepUse(t *testing.T) {
	heredocCommit := "git commit -m \"$(cat <<'EOF'\nl'attente (inutile)\nsleep 1\n)\nEOF\n)\""
	for _, c := range []struct {
		name string
		want actweight.Sleep
		cmds []string
	}{
		{"alone", actweight.SleepAlone, []string{
			"sleep 60", "sleep 1m 30s", "sleep 5 # attente du serveur", "\n  sleep 5  \n\n", "# attente\nsleep 5",
			"/bin/sleep 2", "sleep 5; sleep 5", "sleep 5 >/dev/null 2>&1", "X=1 sleep 5", "sleep \\\n 5",
			"sleep $((2 * 30))", "(sleep 5)",
		}},
		{"mixed", actweight.SleepMixed, []string{
			"sleep 30 && go test ./...", "go test ./... ; sleep 5", "sleep 5; cat log",
			"./serveur & sleep 2; curl localhost:20020", "cd x\nsleep 5\ngo test",
			"until curl -s localhost:20020; do sleep 1; done", "for i in 1 2 3; do cat log; sleep 5; done",
			"timeout 30 sh -c 'until test -f x; do sleep 1; done'",
			"echo $(sleep 5)", "echo \"`sleep 5`\"", "diff <(sleep 5) x", "timeout -s KILL 30 sleep 5", "timeout 10 sleep 60",
			"bash -lc \"sleep 1; ls\"", "eval 'sleep 1; ls'", "nohup sleep 5 &", "sudo -nu bob sleep 5",
			"env -u A B=1 sleep 5", "sleep 5 | cat", "sleep 5 &> log; ls", "if true; then sleep 1; fi",
			"case $x in a|b) sleep 1;; *) ls;; esac", "{ sleep 1; ls; }", "! sleep 1 || echo ko",
			"A=(1 2); sleep 1; ls", "A=($(sleep 1)); ls", "sleep $(cat delai)", "cat <<EOF\nx\nEOF\nsleep 5",
			"((i++)); ls; sleep 1", "for ((i=0; i<3; i++)); do ls; sleep 1; done", "echo ${X:-$(sleep 1)}",
			"cat <<<x; sleep 1", "[[ -f x && -f y ]] && sleep 1",
		}},
		{"none", actweight.SleepNone, []string{
			"grep sleep main.go", `git commit -m "retirer le sleep ; plus rapide"`, "echo ok # sleep 5",
			"cat > s.sh <<'EOF'\nsleep 1\nEOF", "cat <<-FIN >s.sh\n\tsleep 1\n\tFIN\nls", heredocCommit,
			"command -v sleep", "case $x in sleep) ls;; esac", "echo 'sleep 1", `echo "$(sleep 1)`, "(sleep 1",
			"echo \\; sleep", "for sleep in a b; do ls; done", "[[ $x =~ (a|sleep) ]]", "A=(sleep 5)",
			"echo $'a\\'; sleep 1'", "go test ./...", "", "sleepy 5",
		}},
	} {
		for _, cmd := range c.cmds {
			if got := actweight.SleepUse(cmd); got != c.want {
				t.Errorf("%s : %q rend %d, attendu %d", c.name, cmd, got, c.want)
			}
		}
	}
}

func TestSleepAloneHasNoWeight(t *testing.T) {
	book := actweight.NewBook()
	for _, cmd := range []string{"sleep 60", "sleep 1m 30s", "sleep 5 # attente du serveur"} {
		for range 3 {
			book.Add(cmd, "/w", 0.9, true)
		}
		if w, origin := book.Weigh(cmd, "/w"); w != 0 || origin != actweight.OriginNone {
			t.Errorf("%q : poids %d, origine %q", cmd, w, origin)
		}
		if n, ok := actweight.Normalize(cmd, "/w"); ok {
			t.Errorf("%q forme une action : %q", cmd, n)
		}
		if w := actweight.Weigh(nil, cmd, "/w"); w != 0 {
			t.Errorf("%q : poids %d", cmd, w)
		}
	}
}

// Old measures of mixed commands stay filed under the same key: a « sleep » is not an unweighed segment.
func TestMixedSleepKeepsItsNormalizedForm(t *testing.T) {
	if n, ok := actweight.Normalize("sleep 5; go test ./...", "/w"); !ok || n != "sleep 5 && go test ./..." {
		t.Fatalf("%q %v", n, ok)
	}
}
