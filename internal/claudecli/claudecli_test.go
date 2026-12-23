package claudecli

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeCLI écrit un faux CLI en shell : --version rend le contenu du fichier « version », update joue body.
// $d est le dossier du faux CLI.
func fakeCLI(t *testing.T, body string) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	bin = filepath.Join(dir, "claude")
	script := "#!/bin/sh\nd='" + dir + "'\nif [ \"$1\" = --version ]; then echo v >> \"$d/lectures\"; echo \"$(cat \"$d/version\") (Claude Code)\"; exit 0; fi\n" + body + "\n"
	write(t, bin, script)
	write(t, filepath.Join(dir, "version"), "1.0.0")
	return bin, dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func keeper(bin string, tokens ...string) (*Keeper, *bytes.Buffer) {
	log := &bytes.Buffer{}
	return &Keeper{Bin: bin, Tokens: func() ([]string, error) { return tokens, nil },
		Log: slog.New(slog.NewTextHandler(log, nil))}, log
}

func TestCheckInstallsNewVersion(t *testing.T) {
	bin, _ := fakeCLI(t, `echo 2.0.0 > "$d/version"`)
	k, _ := keeper(bin)
	before := k.Revision()
	start := time.Now()
	k.CheckNow(context.Background())
	s := k.Status()
	if s.Version != "2.0.0" || s.Err != "" || s.CheckedAt.Before(start) {
		t.Fatalf("%+v", s)
	}
	if k.Revision() == before {
		t.Fatal("la révision n'a pas changé")
	}
}

// La version en place est publiée pendant la première vérification.
func TestVersionShownDuringFirstCheck(t *testing.T) {
	bin, _ := fakeCLI(t, "")
	k, _ := keeper(bin)
	var during Status
	k.Exec = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		if args[0] == "update" {
			during = k.Status()
		}
		return run(ctx, name, args...)
	}
	k.CheckNow(context.Background())
	if during.Version != "1.0.0" || !during.CheckedAt.IsZero() {
		t.Fatalf("%+v", during)
	}
}

func TestFailureKeepsVersionThenSuccessClearsError(t *testing.T) {
	bin, dir := fakeCLI(t, `if [ -f "$d/panne" ]; then echo "réseau injoignable" >&2; exit 1; fi`)
	write(t, filepath.Join(dir, "panne"), "")
	k, log := keeper(bin)
	k.CheckNow(context.Background())
	s := k.Status()
	if s.Version != "1.0.0" || s.CheckedAt.IsZero() || s.Err != "claude update : exit status 1\nréseau injoignable" {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "réseau injoignable") {
		t.Fatal("journal :", log)
	}
	os.Remove(filepath.Join(dir, "panne"))
	k.CheckNow(context.Background())
	if s := k.Status(); s.Err != "" {
		t.Fatalf("%+v", s)
	}
}

func TestMissingCLI(t *testing.T) {
	k, _ := keeper(filepath.Join(t.TempDir(), "absent"))
	k.CheckNow(context.Background())
	s := k.Status()
	if s.Version != "" || s.CheckedAt.IsZero() || !strings.HasPrefix(s.Err, "claude update : ") {
		t.Fatalf("%+v", s)
	}
}

func TestUnreadableVersionAfterUpdateIsAFailure(t *testing.T) {
	bin, _ := fakeCLI(t, `: > "$d/version"; printf '#!/bin/sh\nexit 0\n' > "$d/claude"`)
	k, _ := keeper(bin)
	k.CheckNow(context.Background())
	if s := k.Status(); s.Version != "" || !strings.HasPrefix(s.Err, "claude --version : ") {
		t.Fatalf("%+v", s)
	}
}

// Un processus laissé par le CLI, qui garde sa sortie ouverte, ne fait pas d'une réussite un échec.
func TestBackgroundChildIsNotAFailure(t *testing.T) {
	bin, _ := fakeCLI(t, `sleep 5 &`)
	k, _ := keeper(bin)
	k.CheckNow(context.Background())
	if s := k.Status(); s.Err != "" {
		t.Fatalf("%+v", s)
	}
}

func TestTokensAreMasked(t *testing.T) {
	const token = "sk-ant-oat01-SECRETSECRETSECRET"
	// Le second token est à cheval sur la coupure des 2 000 derniers octets.
	bin, _ := fakeCLI(t, `echo "`+token+`"; printf '%s' "`+token+`"; printf 'x%.0s' $(seq 1 1990); exit 1`)
	k, log := keeper(bin, token)
	k.CheckNow(context.Background())
	s := k.Status()
	if len(s.Err) > 2000 {
		t.Fatal("erreur trop longue :", len(s.Err))
	}
	for _, text := range []string{s.Err, log.String()} {
		if strings.Contains(text, "SECRET") || strings.Contains(text, "CRET") {
			t.Fatal("token visible :", text)
		}
	}
}

func TestUnreadableTokensHideOutput(t *testing.T) {
	bin, _ := fakeCLI(t, `echo sortie-sensible; exit 1`)
	k, log := keeper(bin)
	k.Tokens = func() ([]string, error) { return nil, errors.New("base illisible") }
	k.CheckNow(context.Background())
	s := k.Status()
	if !strings.HasPrefix(s.Err, "claude update : exit status 1") || strings.Contains(s.Err+log.String(), "sortie-sensible") {
		t.Fatalf("%+v %s", s, log)
	}
}

func TestCancelRecordsNothing(t *testing.T) {
	bin, _ := fakeCLI(t, `sleep 30`)
	k, log := keeper(bin)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	k.CheckNow(ctx)
	if time.Since(start) > 5*time.Second {
		t.Fatal("annulation trop lente")
	}
	if s := k.Status(); !s.CheckedAt.IsZero() || s.Err != "" || log.Len() != 0 {
		t.Fatalf("%+v %s", s, log)
	}
}

func TestEnvironmentCarriesNoToken(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "secret")
	t.Setenv("ANTHROPIC_API_KEY", "cle")
	t.Setenv("CLAUDE_CONFIG_DIR", "/sub")
	bin, dir := fakeCLI(t, `env > "$d/env"`)
	k, _ := keeper(bin)
	k.CheckNow(context.Background())
	env, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CONFIG_DIR"} {
		if strings.Contains(string(env), bad+"=") {
			t.Fatal("variable transmise :", bad)
		}
	}
}

func TestRunRepeatsEveryTwoHours(t *testing.T) {
	if Interval != 2*time.Hour || (&Keeper{}).every() != Interval {
		t.Fatal("intervalle :", Interval)
	}
	// Le premier passage échoue : les suivants ont lieu quand même.
	bin, dir := fakeCLI(t, `echo u >> "$d/appels"; [ $(wc -l < "$d/appels") -gt 1 ]`)
	k, _ := keeper(bin)
	k.interval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { k.Run(ctx); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(dir, "appels"))
		if strings.Count(string(b), "u") >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("passages :", string(b))
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run ne rend pas la main")
	}
}

// Le CLI peut être mis à jour hors de Newton : le lien déplacé change la version rendue.
func TestStatusFollowsTheInstalledVersion(t *testing.T) {
	old, oldDir := fakeCLI(t, "")
	newer, newDir := fakeCLI(t, "")
	write(t, filepath.Join(newDir, "version"), "2.0.0")
	link := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink(old, link); err != nil {
		t.Fatal(err)
	}
	k, _ := keeper(link)
	k.CheckNow(context.Background())
	reads := func(dir string) int {
		b, _ := os.ReadFile(filepath.Join(dir, "lectures"))
		return strings.Count(string(b), "v")
	}
	before := reads(oldDir)
	if k.Status().Version != "1.0.0" || k.Status().Version != "1.0.0" || reads(oldDir) != before {
		t.Fatal("version relue sans changement")
	}
	revision := k.Revision()
	os.Remove(link)
	if err := os.Symlink(newer, link); err != nil {
		t.Fatal(err)
	}
	if v := k.Status().Version; v != "2.0.0" || k.Revision() == revision {
		t.Fatal("version :", v)
	}
	k.Status()
	if reads(newDir) != 1 {
		t.Fatal("lectures :", reads(newDir))
	}
	os.Remove(link)
	if v := k.Status().Version; v != "" {
		t.Fatal("CLI retiré, version :", v)
	}
}
