package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/agents"
)

// Ports réservés à ces tests : 20010 à 20019.
const (
	portMesuresA = "127.0.0.1:20010"
	portMesuresB = "127.0.0.1:20011"
)

// mesuresInstance lance le vrai exécutable sur addr, avec un script d'agent factice pour l'Analyste, et attend qu'il réponde.
func mesuresInstance(t *testing.T, addr, script string, env []string) (cmd *exec.Cmd, base string) {
	t.Helper()
	dir := scripts(t)
	if err := os.WriteFile(filepath.Join(dir, "analyste.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(buildNewton(t), "serve", "--data", t.TempDir(), "--addr", addr)
	cmd.Env = append(env, "NEWTON_CLAUDE_BIN="+buildFake(t), "FAKECLAUDE_SCRIPT_DIR="+dir)
	startMu.Lock()
	defer startMu.Unlock()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	base = "http://" + addr
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if r, err := http.Get(base + "/healthz"); err == nil {
			r.Body.Close()
			return cmd, base
		}
		if time.Now().After(deadline) {
			t.Fatal("l'instance n'a pas démarré")
		}
	}
}

func waitFile(t *testing.T, path string) string {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return strings.TrimSpace(string(b))
		}
	}
	t.Fatalf("%s jamais écrit", path)
	return ""
}

// waitScout attend la fiche de lancement du projet : l'exécution de l'Éclaireur est alors enregistrée. Sans cette
// attente, l'Analyste peut démarrer avant elle et ne pas la voir dans les mesures.
func waitScout(t *testing.T, base, project string) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !strings.Contains(get(t, base+"/projets/"+project), "PARTIE"); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("fiche de lancement du projet %s jamais écrite", project)
		}
	}
}

func envValue(env, key string) string {
	for _, l := range strings.Split(env, "\n") {
		if v, ok := strings.CutPrefix(l, key+"="); ok {
			return v
		}
	}
	return ""
}

// Critères 19, 20, 22, 24 : deux instances aux données différentes ; la commande lancée par un agent de B (lancée
// depuis un agent de A) lit B, jamais A ; le lanceur de A ne donne rien à un agent de B.
func TestMesuresTwoInstancesEndToEnd(t *testing.T) {
	// Not parallel: the instances listen on fixed ports.
	xdg := t.TempDir()
	base := append(os.Environ(), "XDG_RUNTIME_DIR="+xdg)
	cited := regexp.MustCompile("`(newton mesures --aide)`").FindStringSubmatch(agents.MesuresHint())
	if cited == nil {
		t.Fatal("la consigne ne cite pas d'appel")
	}

	outA := t.TempDir()
	scriptA := "env > " + outA + "/env.txt\n" +
		cited[1] + " > " + outA + "/aide.txt\n" +
		"newton mesures executions --json > " + outA + "/data.json 2> " + outA + "/err.txt; echo $? > " + outA + "/code.txt\n"
	_, a := mesuresInstance(t, portMesuresA, scriptA, base)
	setup(t, a)
	waitScout(t, a, "1")
	post(t, a, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	envA := waitFile(t, outA+"/env.txt")
	waitFile(t, outA+"/code.txt")
	if got := waitFile(t, outA+"/code.txt"); got != "0" {
		t.Fatalf("code A = %s (%s)", got, waitFile(t, outA+"/err.txt"))
	}
	if aide := waitFile(t, outA+"/aide.txt"); !strings.HasPrefix(aide, "usage : newton mesures") {
		t.Fatalf("le texte cité ne fonctionne pas tel quel : %q", aide)
	}
	dataA := waitFile(t, outA+"/data.json")
	if !json.Valid([]byte(dataA)) || !strings.Contains(dataA, `"vue":"executions"`) || !strings.Contains(dataA, `"total":2`) || strings.Contains(dataA, `"projet":2`) {
		t.Fatalf("données de A : %s", dataA)
	}
	pathA := envValue(envA, "PATH")
	launcherA := strings.SplitN(pathA, ":", 2)[0]
	if _, err := os.Stat(filepath.Join(launcherA, "newton")); err != nil {
		t.Fatalf("lanceur de A absent : %v", err)
	}

	// B est lancée depuis l'agent de A : elle hérite de son NEWTON_RUN et de son PATH.
	outB := t.TempDir()
	scriptB := "env > " + outB + "/env.txt\n" +
		"newton mesures executions --json > " + outB + "/data.json 2> " + outB + "/err.txt; echo $? > " + outB + "/code.txt\n" +
		filepath.Join(launcherA, "newton") + " mesures executions --json > " + outB + "/cross.json 2> " + outB + "/cross.err; echo $? > " + outB + "/cross.code\n"
	envB := []string{"XDG_RUNTIME_DIR=" + xdg, "NEWTON_RUN=" + envValue(envA, "NEWTON_RUN"), "PATH=" + pathA}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") && !strings.HasPrefix(kv, "NEWTON_RUN=") && !strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") {
			envB = append(envB, kv)
		}
	}
	bCmd, b := mesuresInstance(t, portMesuresB, scriptB, envB)
	post(t, b, "/reglages/abonnements", url.Values{"name": {"perso"}, "token": {"tok"}, "expires": {time.Now().AddDate(1, 0, 0).Format("2006-01-02")}})
	post(t, b, "/projets", url.Values{"name": {"autre"}, "remote_url": {remote(t)}}) // projet 1 : B n'a pas les mêmes identifiants
	post(t, b, "/projets", url.Values{"name": {"boutique"}, "remote_url": {remote(t)}})
	waitScout(t, b, "1")
	waitScout(t, b, "2")
	post(t, b, "/projets/2/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	waitFile(t, outB+"/cross.code")
	if got := waitFile(t, outB+"/code.txt"); got != "0" {
		t.Fatalf("code B = %s (%s)", got, waitFile(t, outB+"/err.txt"))
	}
	dataB := waitFile(t, outB+"/data.json")
	if !json.Valid([]byte(dataB)) || !strings.Contains(dataB, `"total":3`) || !strings.Contains(dataB, `"agent":"analyste"`) {
		t.Fatalf("B doit rendre ses données, pas celles de A : %s", dataB)
	}
	envInB := waitFile(t, outB+"/env.txt")
	if !strings.Contains(envValue(envInB, "NEWTON_RUN"), ",") {
		t.Fatalf("NEWTON_RUN devrait garder le marqueur de A : %q", envValue(envInB, "NEWTON_RUN"))
	}
	// Le lanceur de A, appelé par un agent de B : refusé, sans donnée.
	if code := waitFile(t, outB+"/cross.code"); code == "0" {
		t.Fatal("le lanceur de A a répondu à un agent de B")
	}
	if cross, _ := os.ReadFile(outB + "/cross.json"); len(cross) != 0 {
		t.Fatalf("données de A rendues à B : %s", cross)
	}

	// Newton arrêté : message clair, rien sur stdout, code non nul, sans blocage.
	sockB := filepath.Join(filepath.Dir(strings.SplitN(envValue(envInB, "PATH"), ":", 2)[0]), "hook.sock")
	bCmd.Process.Signal(syscall.SIGINT)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if r, err := http.Get(b + "/healthz"); err != nil {
			break
		} else {
			r.Body.Close()
		}
		if time.Now().After(deadline) {
			t.Fatal("B ne s'est pas arrêtée")
		}
	}
	start := time.Now()
	code, out, errOut := runBin(t, buildNewton(t), "", []string{"NEWTON_RUN=x-1"}, "lire-mesures", sockB, "executions")
	if code == 0 || out != "" || errOut == "" || time.Since(start) > 5*time.Second {
		t.Fatalf("%d %q %q %s", code, out, errOut, time.Since(start))
	}
	// Lancée directement, sans agent : refus.
	code, out, errOut = runBin(t, buildNewton(t), "", []string{"PATH=" + os.Getenv("PATH")}, "mesures", "executions")
	if code == 0 || out != "" || !strings.Contains(errOut, "se lance depuis un agent de Newton") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}
