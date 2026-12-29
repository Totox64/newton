package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// The mockups read inside a ticket, driven in a real Chrome: displayed in their frame, running their scripts but
// unable to act on Newton, kept by the live update and not wider than a narrow screen. NEWTON_CAPTURES=<dir> also keeps screenshots.
func TestMockupsInBrowser(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	chrome := ""
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			chrome = path
			break
		}
	}
	if chrome == "" {
		t.Skip("Chrome absent")
	}
	data := t.TempDir()
	st, err := storetest.Open(data + "/newton.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := st.CreateProject("boutique", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	st.SetLaunch(p.ID, "done", "", "")
	tk, err := st.CreateTicket(p.ID, "feature", "Filtre par date", "Je veux filtrer.")
	if err != nil {
		t.Fatal(err)
	}
	st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = "specification", "validation" })
	st.PutSection(tk.ID, "spec", "Spec.")
	st.PutSection(tk.ID, "design", "Design initial.")

	// The script of the mockup marks the page, then tries to read the page around it and another page of Newton, and to
	// change a setting. It writes on the page what each attempt gave.
	const hostile = `<script>(async () => {
		document.body.setAttribute("data-ran", "1");
		const tries = {};
		try { tries.parent = parent === window ? "aucun" : (parent.document.title, "lu"); } catch (e) { tries.parent = e.name; }
		try { await (await fetch("/reglages")).text(); tries.page = "lue"; } catch (e) { tries.page = e.name; }
		await fetch("/reglages/agents", {method: "POST", mode: "no-cors", body: new URLSearchParams({agents: "7"})}).catch(() => {});
		document.body.setAttribute("data-tries", JSON.stringify(tries));
	})()</script>`
	mockup := func(version string) []byte {
		return []byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">` +
			`<body><p id="v">` + version + `</p><div style="height:3000px">long</div>` +
			hostile)
	}
	dir := filepath.Join(data, "pieces", strconv.FormatInt(tk.ID, 10))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "maquette.html")
	long := "une-maquette-au-nom-" + strings.Repeat("vraiment-", 14) + "long.html"
	for _, name := range []string{file, filepath.Join(dir, long)} {
		if err := os.WriteFile(name, mockup("version 1"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	app := web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: "aaa"})
	// The status of every attempt to change the setting.
	var mu sync.Mutex
	var posts []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/reglages/agents" {
			app.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, r)
		mu.Lock()
		posts = append(posts, rec.Code)
		mu.Unlock()
		w.WriteHeader(rec.Code)
	}))
	defer srv.Close()
	// The driver asks here for changes of the ticket behind the page's back.
	changes := 0
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reglage" {
			n, err := st.MaxAgents()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"agents": n, "posts": posts})
			return
		}
		if r.URL.Path == "/rewrite" {
			os.WriteFile(file, mockup("version 2"), 0o644)
			later := time.Now().Add(time.Minute)
			os.Chtimes(file, later, later)
		}
		changes++
		st.PutSection(tk.ID, "design", "Design modifié "+strconv.Itoa(changes)+".")
		fmt.Fprint(w, changes)
	}))
	defer drive.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := browserCommand(t, ctx, node, "testdata/maquette.mjs", srv.URL, drive.URL, chrome,
		strconv.FormatInt(tk.ID, 10), os.Getenv("NEWTON_CAPTURES")).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("les maquettes du ticket ne se comportent pas comme attendu :", err)
	}
}
