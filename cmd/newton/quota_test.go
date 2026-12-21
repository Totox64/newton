package main

import (
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/config"
	"newton/internal/quota"
	"newton/internal/store"
)

// Sans systemd utilisateur (systemctl en échec, comme en CI), Newton démarre et un agent factice s'exécute
// jusqu'au bout : sans plafond, comme avant.
func TestStartsAndRunsWithoutSystemd(t *testing.T) {
	fake := buildFake(t) // avant de changer le PATH : go doit rester trouvable
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\necho 'Failed to connect to bus' >&2\nexit 1\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "systemd-run"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", scripts(t))
	base := serve(t, config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: fake})
	setup(t, base)
	post(t, base, "/projets/1/autonome", url.Values{"on": {"1"}})
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"Total faux"}, "description": {"d"}})
	waitState(t, base, `"step":"termine"`)
}

// Critère 6 : pendant qu'une commande d'agent sature le CPU et la mémoire du groupe plafonné, le serveur Newton
// (hors du groupe) répond. Port 20000 : un des ports réservés aux essais de ce ticket.
func TestRealCapServerStaysResponsive(t *testing.T) {
	data := t.TempDir()
	if m := quota.Detect(data); !m.Status().Applied {
		t.Skipf("plafond impossible sur cette machine : %s", m.Status().Reason)
	}
	// Part minimale (10 % du CPU et de la RAM) : la saturation arrive vite.
	st, err := store.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.SetMachineShare(10, 10)
	st.Close()
	dir := scripts(t)
	marker := filepath.Join(t.TempDir(), "sature")
	// La mémoire d'abord (tenue par tail jusqu'à la fin du tube), puis les boucles qui saturent le CPU.
	os.WriteFile(filepath.Join(dir, "analyste.sh"), []byte(`{ head -c 1200m /dev/zero; sleep 12; } | tail -n 1 > /dev/null &
sleep 3
for i in 1 2 3 4 5 6 7 8; do (while :; do :; done) & done
sleep 1
touch `+marker+`
sleep 5
kill $(jobs -p) 2>/dev/null
`), 0o644)
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", dir)
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:20000", ClaudeBin: buildFake(t)})
	setup(t, base)
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("l'agent n'a pas saturé le groupe")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// La saturation est réelle : le groupe de l'instance occupe de la mémoire et du CPU.
	cgSelf, _ := os.ReadFile("/proc/self/cgroup")
	slice := quota.SliceName(string(cgSelf), data)
	usage := func() (mem, cpu int64) {
		out, err := exec.Command("systemctl", "--user", "show", "-p", "MemoryCurrent", "-p", "CPUUsageNSec", slice).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(l, "MemoryCurrent="); ok {
				mem, _ = strconv.ParseInt(v, 10, 64)
			}
			if v, ok := strings.CutPrefix(l, "CPUUsageNSec="); ok {
				cpu, _ = strconv.ParseInt(v, 10, 64)
			}
		}
		return
	}
	mem1, cpu1 := usage()
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var worst time.Duration
	for i := 0; i < 10; i++ {
		start := time.Now()
		r, err := client.Get(base + "/")
		if err != nil {
			t.Fatalf("la page d'accueil ne répond plus : %v", err)
		}
		r.Body.Close()
		worst = max(worst, time.Since(start))
		time.Sleep(100 * time.Millisecond)
	}
	if worst > time.Second {
		t.Fatalf("réponse en %s", worst)
	}
	mem2, cpu2 := usage()
	t.Logf("groupe %s : mémoire %d Mo, CPU %d ms pendant les requêtes", slice, mem2>>20, (cpu2-cpu1)/1e6)
	if max(mem1, mem2) < 500<<20 || cpu2-cpu1 < 300e6 {
		t.Fatalf("le groupe n'est pas saturé : mémoire %d Mo, CPU %d ms", max(mem1, mem2)>>20, (cpu2-cpu1)/1e6)
	}
	// Le serveur n'est dans aucune slice de l'instance.
	if strings.Contains(string(cgSelf), "/"+slice) || strings.Contains(string(cgSelf), strings.TrimSuffix(slice, ".slice")+"-") {
		t.Fatalf("le serveur est dans le groupe plafonné : %s", cgSelf)
	}
	waitState(t, base, `"step":"specification"`)
}
