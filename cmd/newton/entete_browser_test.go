package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// headerSheet is a ticket sheet whose header the browser measures.
type headerSheet struct {
	Name  string `json:"nom"`
	URL   string `json:"url"`
	Prio  bool   `json:"prio"` // false for a done ticket: no switch and no menu, only « Journal »
	Title string `json:"titre"`
	Kind  string `json:"genre"` // "court", "200" (ordinary words), "sans-espace", "57" or empty
}

// The header commands of a ticket sheet stay together and, unless the ticket is done, the « ⋯ » menu opens inside the
// window, whatever the title length: tried in a real Chrome.
func TestSheetHeaderInBrowser(t *testing.T) {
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
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data}))
	t.Cleanup(srv.Close)
	p, err := st.CreateProject("newton", "u", "main")
	if err != nil {
		t.Fatal(err)
	}

	const title57 = "Ticket à valider : rendre l'action accessible dès le haut de la fiche et d'« À traiter »"
	cut := func(n int) string { return string([]rune(strings.Repeat(title57+" ", 3))[:n]) }
	type title struct{ kind, text string }
	titles := []title{{"court", "Titre court"}, {"57", title57}}
	for n := 70; n <= 110; n += 4 {
		titles = append(titles, title{"", cut(n)})
	}
	titles = append(titles, title{"200", cut(200)}, title{"sans-espace", strings.Repeat("m", 200)})

	var sheets []headerSheet
	for _, step := range []string{"developpement", "termine"} {
		for _, c := range titles {
			tk, err := st.CreateTicket(p.ID, "feature", c.text, "Demande.")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = step, "idle" }); err != nil {
				t.Fatal(err)
			}
			// A real sheet is long: its vertical scrollbar takes some width from the header.
			if err := st.PutSection(tk.ID, "developpement", strings.Repeat("Un texte à lire.\n\n", 60)); err != nil {
				t.Fatal(err)
			}
			prio := step != "termine"
			name := fmt.Sprintf("%d car.", utf8.RuneCountInString(c.text))
			if c.kind != "" {
				name += " (" + c.kind + ")"
			}
			if prio {
				name += " avec PRIO"
			} else {
				name += " sans PRIO"
			}
			sheets = append(sheets, headerSheet{name, fmt.Sprintf("%s/tickets/%d?partie=developpement", srv.URL, tk.ID), prio, c.text, c.kind})
		}
	}
	list, err := json.Marshal(sheets)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/entete.mjs", chrome, string(list)).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("l'en-tête de la fiche ne tient pas avec un titre long :", err)
	}
}
