package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"newton/internal/measure"
)

// startRecorder : un serveur de mesure de test qui accepte tout et note les pid reçus.
type startRecorder struct {
	mu   sync.Mutex
	pids []int
}

func (r *startRecorder) Hook(_ context.Context, marker, command string, _ bool) string { return "tok" }
func (r *startRecorder) Start(token string, pid int) {
	r.mu.Lock()
	r.pids = append(r.pids, pid)
	r.mu.Unlock()
}

// shortDir returns a temporary directory with a short path, for Unix sockets: their path is limited to 107
// characters, which t.TempDir() can exceed.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "nt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func recorder(t *testing.T) (*startRecorder, string) {
	t.Helper()
	dir := shortDir(t)
	sock := filepath.Join(dir, "hook.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	r := &startRecorder{}
	done := make(chan struct{})
	go func() { measure.Serve(ln, r); close(done) }()
	t.Cleanup(func() { ln.Close(); <-done })
	return r, sock
}

type outcome struct {
	stdout, stderr string
	code           int
	signal         syscall.Signal
}

func bash(t *testing.T, script string, dir string) outcome {
	t.Helper()
	c := exec.Command("bash", "-c", script)
	c.Dir = dir
	var o, e bytes.Buffer
	c.Stdout, c.Stderr = &o, &e
	err := c.Run()
	out := outcome{stdout: o.String(), stderr: e.String()}
	if ee, ok := err.(*exec.ExitError); ok {
		ws := ee.Sys().(syscall.WaitStatus)
		out.code = ws.ExitStatus()
		if ws.Signaled() {
			out.signal = ws.Signal()
		}
	} else if err != nil {
		t.Fatal(err)
	}
	return out
}

// Critères 6, 7 et 8 : la commande réécrite donne les mêmes sorties et le même code de retour.
func TestRewrittenCommandIsInvisible(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	_, sock := recorder(t)
	cases := map[string]string{
		"succès":          `echo bonjour`,
		"échec":           `echo avant; exit 3`,
		"deux sorties":    `echo out; echo err >&2; echo out2; echo err2 >&2`,
		"guillemets":      `echo 'simples "dedans"' "doubles 'dedans' \$HOME $HOME" "a\"b"`,
		"dollar":          `X=5; echo "$X ${X}0 $((X*2)) $(echo sub) \$X" '$X'`,
		"sauts de ligne":  "echo un\necho deux\n\necho trois",
		"here-document":   "cat <<'EOF'\nligne $HOME\n'quote' \"dq\"\nEOF\ncat <<EOF2\nexpansé $((1+1))\nEOF2",
		"enchaînement":    `echo a | tr a b && echo c; false || echo d; (exit 4) | cat; echo $?`,
		"signal":          `echo avant; kill -TERM $$`,
		"stdin":           `cat; echo fin`,
		"exit en tête":    `exit 7`,
		"introuvable":     `nope_xyz`,
		"introuvable l2":  "echo a\nnope_xyz\necho b",
		"syntaxe ligne 3": "echo a\necho b\nif then fi",
		"lineno":          `echo $LINENO`,
		"lineno l3":       "echo a\n\necho $LINENO",
		"statut":          `echo "$?"`,
	}
	for name, cmd := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			want := bash(t, cmd, dir)
			got := bash(t, measure.Prefix(bin, sock, "tok")+cmd, dir)
			if got != want {
				t.Fatalf("origine %+v\nréécrite %+v", want, got)
			}
		})
	}
}

// Critère 8 : même dossier courant, même environnement.
func TestRewrittenCommandKeepsCwdAndEnv(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	_, sock := recorder(t)
	dir := t.TempDir()
	for _, cmd := range []string{"pwd", "pwd -P", "env"} {
		want := bash(t, cmd, dir)
		got := bash(t, measure.Prefix(bin, sock, "tok")+cmd, dir)
		if cmd == "env" { // l'ordre d'affichage de bash n'est pas celui de l'environnement : seul l'ensemble compte
			want.stdout, got.stdout = sortLines(want.stdout), sortLines(got.stdout)
		}
		if got != want || want.stdout == "" {
			t.Fatalf("%s :\n%+v\n%+v", cmd, want, got)
		}
	}
}

// Critère 9 : un cd reste acquis pour la suite, dans le même shell, comme le fait le CLI.
func TestRewrittenCommandKeepsCd(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	_, sock := recorder(t)
	dir := t.TempDir()
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	final := func(cmd string) string {
		file := filepath.Join(t.TempDir(), "cwd")
		bash(t, "eval "+quote(cmd)+" && pwd -P >| "+quote(file), dir)
		b, _ := os.ReadFile(file)
		return string(b)
	}
	want := final("cd /tmp\necho x")
	got := final(measure.Prefix(bin, sock, "tok") + "cd /tmp\necho x")
	if want != "/tmp\n" || got != want {
		t.Fatalf("%q %q", want, got)
	}
}

// Le pid reçu par Newton est celui du shell qui exécute la commande.
func TestStartCmdSendsShellPid(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	rec, sock := recorder(t)
	o := bash(t, measure.Prefix(bin, sock, "tok")+`echo $$`, t.TempDir())
	pid, _ := strconv.Atoi(strings.TrimSpace(o.stdout))
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if pid == 0 || len(rec.pids) != 1 || rec.pids[0] != pid {
		t.Fatalf("shell %d, reçu %v", pid, rec.pids)
	}
}

// Critères 7 et 22 : Newton injoignable (serveur arrêté), mêmes sorties et même code, en un temps borné.
func TestRewrittenCommandWithoutServer(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	sock := filepath.Join(t.TempDir(), "absent.sock")
	cmd := "echo out; echo err >&2; exit 5"
	want := bash(t, cmd, t.TempDir())
	start := time.Now()
	got := bash(t, measure.Prefix(bin, sock, "tok")+cmd, t.TempDir())
	if got != want {
		t.Fatalf("%+v %+v", want, got)
	}
	if time.Since(start) > measure.ReachTimeout+2*time.Second {
		t.Fatal(time.Since(start))
	}
}

func sortLines(s string) string {
	l := strings.Split(s, "\n")
	sort.Strings(l)
	return strings.Join(l, "\n")
}
