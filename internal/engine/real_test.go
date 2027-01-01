package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/dockerproxy"
	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// Ces tests utilisent le vrai systemd utilisateur et les vrais cgroups, avec le faux CLI : ils se sautent
// d'eux-mêmes, avec la raison, sur une machine qui ne permet pas le plafond (CI comprise).

// realBench rend un banc dont les exécutions passent par le vrai lanceur et le vrai plafond, limité à 200 Mo.
// Le dossier de scénario du faux CLI donne à l'Analyste un résultat valide ; script, s'il n'est pas vide, est
// lancé par le faux CLI avant son résultat (dans le même groupe).
func realBench(t *testing.T, script string, opts ...bool) *bench {
	needMemory := len(opts) > 0 && opts[0]
	t.Helper()
	b := newBench(t)
	m := quota.Detect(b.data)
	if st := m.Status(); !st.Applied {
		t.Skipf("plafond impossible sur cette machine : %s", st.Reason)
	}
	t.Cleanup(m.Stop)
	if needMemory {
		if ok, why := m.AgentScopeMemory(); !ok {
			t.Skipf("scope d'agent sans mesure de la mémoire sur cette machine : %s", why)
		}
	}
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	scen := t.TempDir()
	ok, err := os.ReadFile("../testmode/scenario/analyste.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(scen, "analyste.jsonl"), ok, 0o644)
	if script != "" {
		os.WriteFile(filepath.Join(scen, "analyste.sh"), []byte(script), 0o644)
	}
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", scen)
	b.quota = m
	d := b.deps()
	d.Run, d.ClaudeBin, d.Self = runner.Run, bin, newton(t)
	b.e = engine.New(d)
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("systemctl", "--user", "set-property", "--runtime", m.Slice(), "MemoryMax=200M", "MemorySwapMax=0").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return b
}

// firstRun lance un seul passage du moteur et rend la première exécution, relue après réouverture de la base.
func firstRun(t *testing.T, b *bench) store.Run {
	t.Helper()
	b.ticket(t, "feature", "Filtre")
	b.e.Tick(context.Background())
	b.e.Wait()
	b.s.Close()
	s, err := storetest.Open(filepath.Join(b.data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runs, err := s.RunsByTicket(1)
	if err != nil || len(runs) == 0 {
		t.Fatal(runs, err)
	}
	return runs[0]
}

// Critère 16 : une commande de l'agent tuée par le plafond mémoire est comptée sur l'exécution, qui se termine
// normalement ; le compteur est relu après la réouverture de la base.
func TestRealCapCommandKilledIsCounted(t *testing.T) {
	// Not parallel: it loads the machine.
	b := realBench(t, "head -c 600m /dev/zero | tail -n 1 > /dev/null\n")
	r := firstRun(t, b)
	if r.Agent != "analyste" || r.Status != "done" || r.OOMKills < 1 {
		t.Fatalf("%+v", r)
	}
}

// Critère 17 : le CLI lui-même tué par le plafond mémoire : l'exécution échoue en nommant le plafond.
func TestRealCapCLIKilledFailsWithMemoryMessage(t *testing.T) {
	// Not parallel: it loads the machine.
	b := realBench(t, "")
	t.Setenv("FAKECLAUDE_ALLOC_MB", "600")
	r := firstRun(t, b)
	if r.Status != "failed" || r.OOMKills < 1 || !strings.Contains(r.Error, "CLI tué : plafond mémoire atteint (RAM 50 % = ") {
		t.Fatalf("%+v", r)
	}
}

// Critère 19 : une exécution sans arrêt forcé n'en montre aucun.
func TestRealCapNoKillNoCount(t *testing.T) {
	// Not parallel: it loads the machine.
	b := realBench(t, "")
	r := firstRun(t, b)
	if r.Status != "done" || r.OOMKills != 0 {
		t.Fatalf("%+v", r)
	}
}

// dockerReal prépare un moteur sur le vrai Docker réservé et une slice plafonnée à 200 Mo, et rend le socket du
// proxy de l'exécution. Saute si le Docker réservé est absent ou ne permet pas le plafond, ou sans image busybox.
func dockerReal(t *testing.T) (e *engine.Engine, m *quota.Manager, slice string, c *http.Client, stop func()) {
	t.Helper()
	sock := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "newton-docker.sock")
	if os.Getenv("XDG_RUNTIME_DIR") == "" || !dockerproxy.Available(sock) {
		t.Skip("Docker réservé aux agents absent ou arrêté")
	}
	b := realBench(t, "")
	m = b.quota
	deps := b.deps()
	deps.DockerSock = sock
	e = engine.New(deps)
	if st := e.QuotaStatus(); !st.DockerCapped {
		t.Skipf("le Docker réservé ne permet pas le plafond : %s", st.DockerWhy)
	}
	slice, err := m.StartRun(1)
	if err != nil || slice == "" {
		t.Fatal(slice, err)
	}
	env, stopDocker, err := e.DockerForSliceForTest(1, slice)
	if err != nil {
		t.Fatal(err)
	}
	var host string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "DOCKER_HOST=unix://"); ok {
			host = v
		}
	}
	c = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", host)
	}}, Timeout: time.Minute}
	if r, err := c.Get("http://docker/images/busybox/json"); err != nil || r.StatusCode != 200 {
		if r != nil {
			r.Body.Close()
		}
		// Pas d'image : un essai de téléchargement, sinon le test est sauté.
		pr, err := c.Post("http://docker/images/create?fromImage=busybox&tag=latest", "", nil)
		if err == nil {
			io.Copy(io.Discard, pr.Body)
			pr.Body.Close()
		}
		if r, err := c.Get("http://docker/images/busybox/json"); err != nil || r.StatusCode != 200 {
			stopDocker()
			m.FinishRun(slice)
			t.Skip("image busybox absente et non téléchargeable")
		}
	} else {
		r.Body.Close()
	}
	return e, m, slice, c, func() { stopDocker(); m.FinishRun(slice) }
}

// dockerRun crée (avec un CgroupParent hostile) et démarre un conteneur ; rend son identifiant.
func dockerRun(t *testing.T, c *http.Client, cmd string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"Image": "busybox", "Cmd": []string{"sh", "-c", cmd},
		"HostConfig": map[string]any{"CgroupParent": "system.slice"}})
	r, err := c.Post("http://docker/containers/create", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var created struct{ Id string }
	json.NewDecoder(r.Body).Decode(&created)
	r.Body.Close()
	if r.StatusCode != 201 || created.Id == "" {
		t.Fatalf("création : code %d", r.StatusCode)
	}
	r, err = c.Post("http://docker/containers/"+created.Id+"/start", "", nil)
	if err != nil || r.StatusCode >= 300 {
		t.Fatalf("démarrage : %v %v", r, err)
	}
	r.Body.Close()
	return created.Id
}

// Critère 12 (CPU et rattachement) : le conteneur d'un agent tourne dans la slice de l'exécution, même si l'agent
// demande un autre groupe parent : son CPU et sa mémoire comptent dans la part.
func TestRealCapDockerContainerIsUnderTheSlice(t *testing.T) {
	// Not parallel: it loads the machine.
	_, _, slice, c, stop := dockerReal(t)
	defer stop()
	id := dockerRun(t, c, "sleep 30")
	r, err := c.Get("http://docker/containers/" + id + "/json")
	if err != nil {
		t.Fatal(err)
	}
	var info struct{ State struct{ Pid int } }
	json.NewDecoder(r.Body).Decode(&info)
	r.Body.Close()
	cg, _ := os.ReadFile("/proc/" + strconv.Itoa(info.State.Pid) + "/cgroup")
	if info.State.Pid == 0 || !strings.Contains(string(cg), "/"+slice+"/") {
		t.Fatalf("pid %d, cgroup %q, slice %s", info.State.Pid, cg, slice)
	}
}

// Critères 12 et 18 : un conteneur qui dépasse le plafond mémoire est tué, et l'arrêt est compté sur l'exécution.
func TestRealCapDockerContainerKilledByMemoryCap(t *testing.T) {
	// Not parallel: it loads the machine.
	_, m, slice, c, stop := dockerReal(t)
	defer stop()
	id := dockerRun(t, c, "head -c 600m /dev/zero | tail -n 1 > /dev/null")
	r, err := c.Post("http://docker/containers/"+id+"/wait", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var w struct{ StatusCode int }
	json.NewDecoder(r.Body).Decode(&w)
	r.Body.Close()
	if w.StatusCode == 0 {
		t.Fatal("le conteneur aurait dû échouer")
	}
	if n := m.FinishRun(slice); n < 1 {
		t.Fatalf("oom_kill = %d pour la slice %s", n, slice)
	}
}

// agentScriptFor rend un script de faux CLI qui passe la commande par le hook puis exécute la commande réécrite,
// comme le fait le vrai CLI.
func agentScriptFor(t *testing.T, b *bench, command string) string {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq absent : le script du faux CLI en a besoin")
	}
	in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}})
	file := filepath.Join(t.TempDir(), "in.json")
	os.WriteFile(file, in, 0o600)
	return "out=$('" + newton(t) + "' hook '" + b.e.MeasureSockForTest() + "' <'" + file + "')\n" +
		"cmd=$(printf '%s' \"$out\" | jq -r .hookSpecificOutput.updatedInput.command)\n" +
		// Le vrai CLI survit à sa dernière commande (il répond encore au modèle) ; le faux le fait ici.
		"sh -c \"$cmd\"\nsleep 1\n"
}

// Critères 11, 12, 18 : sous le plafond réel, la commande de l'agent est mesurée dans son sous-groupe : pic de RAM,
// temps CPU et aucun arrêt forcé.
func TestRealCapCommandIsMeasured(t *testing.T) {
	// Not parallel: it loads the machine.
	cmd := `head -c 70m /dev/zero | tr '\0' a | tail -n 1 | wc -c >/dev/null`
	b := realBench(t, "", true)
	script := agentScriptFor(t, b, cmd)
	os.WriteFile(filepath.Join(os.Getenv("FAKECLAUDE_SCRIPT_DIR"), "analyste.sh"), []byte(script), 0o644)
	b.ticket(t, "feature", "Filtre")
	b.e.Tick(context.Background())
	b.e.Wait()
	got := waitMeasures(t, b.s, 1, 1)
	m := got[0]
	if m.Command != cmd || m.TicketID != 1 {
		t.Fatalf("%+v", m)
	}
	if m.PeakBytes == nil || *m.PeakBytes < 60<<20 || m.CPUMS == nil || *m.CPUMS <= 0 || m.OOMKills == nil || *m.OOMKills != 0 {
		var peak, cpu int64 = -1, -1
		oom := -1
		if m.PeakBytes != nil {
			peak = *m.PeakBytes
		}
		if m.CPUMS != nil {
			cpu = *m.CPUMS
		}
		if m.OOMKills != nil {
			oom = *m.OOMKills
		}
		t.Fatalf("pic=%d cpu=%d oom=%d (-1 : inconnu)", peak, cpu, oom)
	}
}

// Critère 14 : une commande tuée par le plafond a une mesure avec au moins un arrêt forcé, et l'exécution le compte.
func TestRealCapCommandKilledIsMeasured(t *testing.T) {
	// Not parallel: it loads the machine.
	cmd := `head -c 600m /dev/zero | tr '\0' a | tail -n 1 | wc -c >/dev/null`
	b := realBench(t, "", true)
	script := agentScriptFor(t, b, cmd)
	os.WriteFile(filepath.Join(os.Getenv("FAKECLAUDE_SCRIPT_DIR"), "analyste.sh"), []byte(script), 0o644)
	b.ticket(t, "feature", "Filtre")
	b.e.Tick(context.Background())
	b.e.Wait()
	m := waitMeasures(t, b.s, 1, 1)[0]
	if m.OOMKills == nil || *m.OOMKills < 1 {
		t.Fatalf("%+v oom=%v", m, m.OOMKills)
	}
	if r, _ := b.s.Run(1); r.OOMKills < 1 {
		t.Fatalf("%+v", r)
	}
}

// Under the real cap, the command of the agent that loses a process gets the notice of Newton from the hook that
// follows it; a light command gets nothing.
func TestRealCapCommandKilledIsTold(t *testing.T) {
	// Not parallel: it loads the machine.
	heavy := `head -c 600m /dev/zero | tr '\0' a | tail -n 1 | wc -c >/dev/null`
	b := realBench(t, "", true)
	dir := t.TempDir()
	script := noticeScriptFor(t, b, filepath.Join(dir, "heavy"), "heavy", heavy) +
		noticeScriptFor(t, b, filepath.Join(dir, "light"), "light", "true")
	os.WriteFile(filepath.Join(os.Getenv("FAKECLAUDE_SCRIPT_DIR"), "analyste.sh"), []byte(script), 0o644)
	r := firstRun(t, b)
	told, err := os.ReadFile(filepath.Join(dir, "heavy"))
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		H struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(told, &o); err != nil {
		t.Fatalf("%v %q", err, told)
	}
	found := regexp.MustCompile(`tués par le plafond mémoire : (\d+)\. Pic de RAM de la commande : \d`).FindStringSubmatch(o.H.Context)
	if found == nil || found[1] == "0" {
		t.Fatalf("notice: %q", o.H.Context)
	}
	t.Log(o.H.Context)
	if light, err := os.ReadFile(filepath.Join(dir, "light")); err != nil || len(light) != 0 {
		t.Fatalf("light command: %q %v", light, err)
	}
	if r.OOMKills < 1 {
		t.Fatalf("%+v", r)
	}
}

// noticeScriptFor is agentScriptFor followed by the hook of the CLI after the command, whose answer goes to out.
func noticeScriptFor(t *testing.T, b *bench, out, use, command string) string {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq absent : le script du faux CLI en a besoin")
	}
	dir := t.TempDir()
	write := func(name, event string, input map[string]any) string {
		in, _ := json.Marshal(map[string]any{"hook_event_name": event, "tool_name": "Bash", "tool_use_id": use,
			"tool_input": input})
		file := filepath.Join(dir, name)
		os.WriteFile(file, in, 0o600)
		return file
	}
	before := write("before.json", "PreToolUse", map[string]any{"command": command})
	after := write("after.json", "PostToolUse", map[string]any{"command": command})
	sock := b.e.MeasureSockForTest()
	return "out=$('" + newton(t) + "' hook '" + sock + "' <'" + before + "')\n" +
		"cmd=$(printf '%s' \"$out\" | jq -r .hookSpecificOutput.updatedInput.command)\n" +
		"sh -c \"$cmd\"\n" +
		"'" + newton(t) + "' after-hook '" + sock + "' <'" + after + "' >'" + out + "'\n"
}
