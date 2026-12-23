package main

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/config"
)

// cliDir prépare de faux CLI en shell. Chacun note ses appels de version et de mise à jour, joue updateBody à
// « update », et passe la main au faux CLI des agents pour le reste, en notant la version qui a servi.
type cliDir struct {
	t    *testing.T
	dir  string
	fake string
}

// newCLIDir takes the environment variables of the fake CLI of the agents.
func newCLIDir(t *testing.T, env ...string) cliDir {
	t.Helper()
	return cliDir{t: t, dir: t.TempDir(), fake: buildFake(t, env...)}
}

func (c cliDir) path(name string) string { return filepath.Join(c.dir, name) }

func (c cliDir) script(name, version, updateBody, runBody string) string {
	c.t.Helper()
	script := "#!/bin/sh\nd='" + c.dir + "'\n" +
		`case "$1" in
--version) echo version >> "$d/appels"; echo "` + version + ` (Claude Code)"; exit 0;;
update) echo update >> "$d/appels"
` + updateBody + `
exit 0;;
esac
echo ` + version + ` >> "$d/agents"
` + runBody + `
exec '` + c.fake + `' "$@"
`
	writeExec(c.t, c.path(name), script)
	return c.path(name)
}

func (c cliDir) read(name string) string {
	b, _ := os.ReadFile(c.path(name))
	return string(b)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("attente dépassée :", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func cliConfig(t *testing.T, bin string) config.Config {
	return config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: bin, GhBin: "gh-absent", KeepClaude: true}
}

// La version installée au démarrage apparaît dans les réglages sans redémarrer.
func TestClaudeIsUpdatedAtStart(t *testing.T) {
	t.Parallel()
	c := newCLIDir(t)
	c.script("v1", "1.0.0", `ln -sfn "$d/v2" "$d/claude"`, "")
	c.script("v2", "2.0.0", "", "")
	if err := os.Symlink(c.path("v1"), c.path("claude")); err != nil {
		t.Fatal(err)
	}
	base := serve(t, cliConfig(t, c.path("claude")))
	waitFor(t, "nouvelle version", func() bool {
		b := get(t, base+"/reglages")
		return strings.Contains(b, "<code>2.0.0</code>") && strings.Contains(b, `<span class="badge ok">réussie</span>`)
	})
}

// Un échec de mise à jour s'affiche et les agents tournent quand même.
func TestFailedUpdateDoesNotStopAgents(t *testing.T) {
	t.Parallel()
	c := newCLIDir(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t))
	base := serve(t, cliConfig(t, c.script("claude", "1.0.0", `echo "réseau injoignable" >&2; exit 1`, "")))
	waitFor(t, "erreur affichée", func() bool {
		b := get(t, base+"/reglages")
		return strings.Contains(b, "réseau injoignable") && strings.Contains(b, "<code>1.0.0</code>")
	})
	setup(t, base)
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	waitState(t, base, `"step":"specification","state":"validation"`)
}

// Une exécution en cours pendant la mise à jour se termine ; la suivante utilise la nouvelle version.
func TestUpdateDuringAnAgentRun(t *testing.T) {
	t.Parallel()
	c := newCLIDir(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t))
	// La mise à jour attend le feu vert, et l'agent de la version 1 attend qu'elle soit faite.
	c.script("v1", "1.0.0", `while [ ! -e "$d/go" ]; do sleep 0.05; done
ln -sfn "$d/v2" "$d/claude"; touch "$d/fait"`, `while [ ! -e "$d/fait" ]; do sleep 0.05; done`)
	c.script("v2", "2.0.0", "", "")
	if err := os.Symlink(c.path("v1"), c.path("claude")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // débloque les scripts si le test échoue
		os.WriteFile(c.path("go"), nil, 0o644)
		os.WriteFile(c.path("fait"), nil, 0o644)
	})
	base := serve(t, cliConfig(t, c.path("claude")))
	setup(t, base)
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	waitFor(t, "agent en cours", func() bool { return strings.Contains(c.read("agents"), "1.0.0") })
	if err := os.WriteFile(c.path("go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitState(t, base, `"step":"specification","state":"validation"`)
	post(t, base, "/tickets/1/valider", nil)
	waitFor(t, "agent suivant en 2.0.0", func() bool { return strings.Contains(c.read("agents"), "2.0.0") })
}

// L'instance de test ne met jamais le CLI à jour, même si on le lui demande.
func TestTestInstanceNeverUpdatesClaude(t *testing.T) {
	// Not parallel: prepareTest changes the environment of the process.
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	t.Setenv("FAKECLAUDE_RECORD_DIR", "")
	c := newCLIDir(t)
	cfg := cliConfig(t, c.script("claude", "1.0.0", "", ""))
	cfg.Test = true
	base, stop := start(t, cfg)
	if b := get(t, base+"/reglages"); !strings.Contains(b, "le vrai CLI n") {
		t.Fatal("mention de l'instance de test absente")
	}
	time.Sleep(500 * time.Millisecond)
	stop()
	if calls := c.read("appels"); calls != "" {
		t.Fatal("appels :", calls)
	}
}

// Sans KeepClaude (tous les tests qui appellent run), le CLI n'est jamais mis à jour.
func TestNoUpdateWithoutKeepClaude(t *testing.T) {
	t.Parallel()
	c := newCLIDir(t)
	cfg := cliConfig(t, c.script("claude", "1.0.0", "", ""))
	cfg.KeepClaude = false
	_, stop := start(t, cfg)
	time.Sleep(500 * time.Millisecond)
	stop()
	if calls := c.read("appels"); calls != "" {
		t.Fatal("appels :", calls)
	}
}

// L'arrêt de Newton n'attend pas la fin d'une mise à jour lente.
func TestStopDuringSlowUpdate(t *testing.T) {
	t.Parallel()
	c := newCLIDir(t)
	_, stop := start(t, cliConfig(t, c.script("claude", "1.0.0", "sleep 60", "")))
	waitFor(t, "mise à jour en cours", func() bool { return strings.Contains(c.read("appels"), "update") })
	began := time.Now()
	stop()
	if time.Since(began) > 8*time.Second {
		t.Fatal("arrêt en", time.Since(began))
	}
}

// Le vrai exécutable tient le CLI à jour sans rien demander : main() l'active.
func TestBinaryKeepsClaudeUpToDate(t *testing.T) {
	t.Parallel()
	c := newCLIDir(t)
	bin := c.script("claude", "1.0.0", "", "")
	addr := freeAddr(t)
	cmd := exec.Command(buildNewton(t), "serve", "--data", t.TempDir(), "--addr", addr)
	cmd.Env = append(os.Environ(), "NEWTON_CLAUDE_BIN="+bin)
	startMu.Lock()
	defer startMu.Unlock() // until the instance has called the CLI
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(os.Interrupt)
		cmd.Wait()
	})
	waitFor(t, "mise à jour lancée", func() bool { return strings.Contains(c.read("appels"), "update") })
}
