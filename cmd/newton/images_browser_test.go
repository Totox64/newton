package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// writePNG writes a real image of the given size, so that the browser has something to lay out.
func writePNG(t *testing.T, path string, width, height int, c color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// The full-window view of a ticket's images, driven in a real Chrome. NEWTON_CAPTURES=<dir> also keeps screenshots.
func TestImagesInBrowser(t *testing.T) {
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
	p, err := st.CreateProject("newton", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	st.SetLaunch(p.ID, "done", "", "")
	st.SetNewton(p.ID, true)

	// Two proposals with a capture of the Auditor, created as the real audit does.
	audit, ok, err := st.CreateAudit(p.ID, false, time.Now())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	shot := filepath.Join(data, "auditeur.png")
	writePNG(t, shot, 1600, 1000, color.RGBA{120, 60, 160, 255})
	capture, err := os.ReadFile(shot)
	if err != nil {
		t.Fatal(err)
	}
	for _, pass := range store.AuditPasses {
		var cands []store.Candidate
		if pass == store.PassErgonomie {
			for _, title := range []string{"Restée proposition", "Passée en recette"} {
				cands = append(cands, store.Candidate{Kind: "feature", Title: title, Description: "Description.", Capture: capture})
			}
		}
		st.ClaimAudit(audit.ID)
		if err := st.FinishPass(audit.ID, cands, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	cands, err := st.Candidates(audit.ID)
	if err != nil || len(cands) != 2 {
		t.Fatal(cands, err)
	}
	st.ClaimAudit(audit.ID)
	place := func(id int64, content []byte) error {
		dir := filepath.Join(data, "pieces", fmt.Sprint(id), store.CaptureSub)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, store.CaptureName), content, 0o644)
	}
	if err := st.FinishSelection(audit.ID, []int64{cands[0].ID, cands[1].ID}, nil, place, time.Now()); err != nil {
		t.Fatal(err)
	}
	tickets, err := st.TicketsByProject(p.ID)
	if err != nil || len(tickets) != 2 {
		t.Fatal(tickets, err)
	}
	proposal, full := tickets[0], tickets[1]

	// The second one waits for the validation of its recette, with the three blocks of images.
	st.UpdateTicket(full.ID, func(x *store.Ticket) { x.Step, x.State = "recette", "validation" })
	st.PutSection(full.ID, "spec", "Spec.")
	// The recette names pieces of the agents in code: two images and a file that is not one.
	st.PutSection(full.ID, "recette", "Recette.\n\n| Critère | Preuve |\n|---|---|\n| 1 | `04-petite.png` |\n| 2 | `bug #12.png` |\n| 3 | `cahier.txt` |\n| 4 | `0*.png` |\n")
	root := filepath.Join(data, "pieces", fmt.Sprint(full.ID))
	long := "une-capture-au-nom-" + strings.Repeat("vraiment-", 14) + "long.png"
	blue, green := color.RGBA{30, 90, 200, 255}, color.RGBA{30, 140, 70, 255}
	writePNG(t, filepath.Join(root, "utilisateur", "a-haute.png"), 600, 3000, blue)
	writePNG(t, filepath.Join(root, "utilisateur", "b-large.png"), 3000, 400, green)
	writePNG(t, filepath.Join(root, "utilisateur", "bug #12.png"), 40, 30, blue)
	os.WriteFile(filepath.Join(root, "utilisateur", "notes.txt"), []byte("notes"), 0o644)
	writePNG(t, filepath.Join(root, "01-haute.png"), 700, 2400, green)
	writePNG(t, filepath.Join(root, "02-large.png"), 2600, 500, blue)
	writePNG(t, filepath.Join(root, "03-"+long), 1000, 700, green)
	writePNG(t, filepath.Join(root, "04-petite.png"), 80, 60, blue)
	writePNG(t, filepath.Join(root, "05-ecran.png"), 1400, 900, green)
	writePNG(t, filepath.Join(root, "bug #12.png"), 40, 30, green)
	os.WriteFile(filepath.Join(root, "cahier.txt"), []byte("cahier"), 0o644)

	// A third one cites 3 of its 7 captures, two of them by a name with « * »: the 4 others are folded away.
	grouped, err := st.CreateTicket(p.ID, "feature", "Captures groupées", "")
	if err != nil {
		t.Fatal(err)
	}
	st.UpdateTicket(grouped.ID, func(x *store.Ticket) { x.Step, x.State = "recette", "validation" })
	st.PutSection(grouped.ID, "spec", "Spec.")
	st.PutSection(grouped.ID, "recette", "Recette.\n\n| Critère | Preuve |\n|---|---|\n| 1 | `01-preuve.png` |\n| 2 | `critere-2-*.png` |\n")
	for i, name := range []string{"01-preuve.png", "critere-2-a.png", "critere-2-b.png",
		"etape-1.png", "etape-2.png", "etape-3.png", "etape-4-" + long} {
		c := blue
		if i%2 == 1 {
			c = green
		}
		writePNG(t, filepath.Join(data, "pieces", fmt.Sprint(grouped.ID), name), 800, 500, c)
	}

	// The server counts the openings the page reports.
	var mu sync.Mutex
	var opened []string // the screen of each opening
	app := web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: "aaa"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/usage" {
			if r.ParseForm() == nil && r.PostForm.Get("a") == store.ActOuvrirPiece {
				mu.Lock()
				// The journey « u » ends with the screen.
				u := r.PostForm.Get("u")
				opened = append(opened, u[strings.LastIndex(u, ".")+1:])
				mu.Unlock()
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		app.ServeHTTP(w, r)
	}))
	defer srv.Close()
	// The driver asks here for the number of openings, and for a change of the ticket behind the page's back.
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/change" {
			st.PutSection(full.ID, "recette", "Recette modifiée.")
		}
		if r.URL.Path == "/trim" {
			// A new pass of the third ticket, which leaves a single capture uncited.
			st.PutSection(grouped.ID, "recette", "Passe suivante : `critere-2-*.png` et `etape-*.png`.")
		}
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/screens" {
			fmt.Fprint(w, strings.Join(opened, " "))
			return
		}
		fmt.Fprint(w, len(opened))
	}))
	defer drive.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	out, err := browserCommand(t, ctx, node, "testdata/images.mjs", srv.URL, drive.URL, chrome,
		fmt.Sprint(full.ID), fmt.Sprint(proposal.ID), fmt.Sprint(grouped.ID), os.Getenv("NEWTON_CAPTURES")).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("la vue en grand ne se comporte pas comme attendu :", err)
	}
}
