package navigateur_test

import (
	"bytes"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"newton/internal/navigateur"
)

func env(base, dir, chrome string) func(string) string {
	return func(k string) string {
		return map[string]string{navigateur.EnvCopy: base, navigateur.EnvDir: dir, navigateur.EnvChrome: chrome}[k]
	}
}

func run(t *testing.T, getenv func(string) string, stdin string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	code = navigateur.Command(args, strings.NewReader(stdin), &o, &e, getenv)
	return code, o.String(), e.String()
}

// sansChrome est un exécutable qui ne doit pas être lancé : il laisse une trace s'il l'est.
func witness(t *testing.T) (bin, trace string) {
	t.Helper()
	dir := t.TempDir()
	bin, trace = filepath.Join(dir, "chrome"), filepath.Join(dir, "lance")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n: > '"+trace+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, trace
}

func TestHelp(t *testing.T) {
	code, out, _ := run(t, env("", "", ""), "", "--aide")
	if code != 0 {
		t.Fatal(code)
	}
	for _, action := range []string{"taille", "ouvrir", "cliquer", "remplir", "texte", "structure", "capture"} {
		if !strings.Contains(out, action) {
			t.Errorf("%q absent du mode d'emploi", action)
		}
	}
}

func TestRefusedBeforeChrome(t *testing.T) {
	bin, trace := witness(t)
	getenv := env("http://127.0.0.1:20000", t.TempDir(), bin)
	for input, want := range map[string]string{
		"ouvrir http://example.com/":  "chemin",
		"ouvrir //example.com/":       "chemin",
		"ouvrir /\\example.com":       "chemin",
		"ouvrir":                      "chemin",
		"capture ../x.png":            "nom",
		"capture /tmp/x.png":          "nom",
		"capture x.jpg":               "nom",
		"capture .x.png":              "nom",
		"taille 10":                   "taille",
		"taille large haut":           "taille",
		"remplir #a":                  "remplir",
		"cliquer":                     "cliquer",
		"texte tout":                  "texte",
		"effacer /":                   "inconnue",
		"ouvrir /a\nouvrir http://x/": "chemin",
		"":                            "aucune action",
	} {
		code, out, errOut := run(t, getenv, input)
		if code == 0 || out != "" || !strings.Contains(errOut, want) {
			t.Errorf("%q : %d %q %q", input, code, out, errOut)
		}
	}
	if _, err := os.Stat(trace); err == nil {
		t.Fatal("Chrome lancé pour une demande refusée")
	}
}

func TestOutsideAnAudit(t *testing.T) {
	code, _, errOut := run(t, env("", "", ""), "texte")
	if code == 0 || !strings.Contains(errOut, "passe ergonomie") {
		t.Fatal(code, errOut)
	}
}

func TestChromeMissing(t *testing.T) {
	const want = "google-chrome est introuvable sur cette machine. Installe Chrome, puis relance l'audit."
	code, _, errOut := run(t, env("http://127.0.0.1:20000", t.TempDir(), "/chrome-absent"), "texte")
	if code == 0 || !strings.Contains(errOut, want) {
		t.Fatal(code, errOut)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := navigateur.Find(""); err == nil || err.Error() != want {
		t.Fatal(err)
	}
}

func chromeOrSkip(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	path, err := navigateur.Find("")
	if err != nil {
		t.Skip("Chrome absent")
	}
	return path
}

const page = `<!doctype html><html lang="fr"><head><meta charset="utf-8"><title>essai</title></head><body>
<h1>Page d'essai</h1>
<a href="/suite">Voir la suite</a>
<form action="/envoi" method="get"><label for="nom">Nom</label><input id="nom" name="nom"><button id="ok">Envoyer</button></form>
<script src="/largeur.js"></script><p id="largeur"></p>
</body></html>`

// site sert la page d'essai et un autre serveur local qui ne doit rien recevoir.
func site(t *testing.T) (base, other string, hits *atomic.Int64) {
	t.Helper()
	hits = &atomic.Int64{}
	o := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(o.Close)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/suite":
			io.WriteString(w, "<p>La suite est là</p>")
		case "/envoi":
			io.WriteString(w, "<p>Reçu : "+r.FormValue("nom")+"</p>")
		case "/largeur.js":
			w.Header().Set("Content-Type", "text/javascript")
			io.WriteString(w, `addEventListener("load",()=>{largeur.textContent="largeur "+innerWidth})`)
		case "/sortie":
			port := o.URL[strings.LastIndex(o.URL, ":")+1:]
			io.WriteString(w, `<img src="`+o.URL+`/a"><img src="http://localhost:`+port+`/b"><a href="`+o.URL+`/c">dehors</a><p>sortie</p>`)
		default:
			io.WriteString(w, page)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL, o.URL, hits
}

// processes compte les processus dont la ligne de commande cite dir.
func processes(dir string) int {
	n := 0
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		if b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline"); err == nil && bytes.Contains(b, []byte(dir)) {
			n++
		}
	}
	return n
}

func nothingLeft(t *testing.T, dir string, profiles bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for processes(dir) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("processus restants :", processes(dir))
		}
		time.Sleep(50 * time.Millisecond)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "navigateur")); profiles && len(left) != 0 {
		t.Fatal("profil restant :", left)
	}
}

func TestSevenActions(t *testing.T) {
	chrome := chromeOrSkip(t)
	base, _, _ := site(t)
	// Un dossier au chemin long, comme peut l'être un dossier de données.
	dir := filepath.Join(t.TempDir(), strings.Repeat("long-", 12), "audit")
	code, out, errOut := run(t, env(base, dir, chrome), `taille 640 480
ouvrir /
texte
structure
capture accueil.png
remplir #nom Zoé l'été
cliquer Envoyer
texte
ouvrir /
cliquer a[href="/suite"]
texte
`)
	if code != 0 {
		t.Fatal(code, out, errOut)
	}
	for _, want := range []string{"Page d'essai", "largeur 640", `heading "Page d'essai"`, `link "Voir la suite"`, `textbox "Nom"`, `button "Envoyer"`, "Reçu : Zoé l'été", "La suite est là"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q absent :\n%s", want, out)
		}
	}
	f, err := os.Open(filepath.Join(dir, "captures", "accueil.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil || img.Bounds().Dx() != 640 || img.Bounds().Dy() != 480 {
		t.Fatal(err, img.Bounds())
	}
	nothingLeft(t, dir, true)

	code, _, errOut = run(t, env(base, dir, chrome), "ouvrir /\ncliquer Introuvable nulle part\n")
	if code == 0 || !strings.Contains(errOut, "aucun élément") {
		t.Fatal(code, errOut)
	}
	nothingLeft(t, dir, true)
}

// Chrome n'atteint que la copie : ni un autre port local, ni le nom localhost.
func TestOnlyTheCopyIsReachable(t *testing.T) {
	chrome := chromeOrSkip(t)
	base, _, hits := site(t)
	dir := t.TempDir()
	code, out, errOut := run(t, env(base, dir, chrome), "ouvrir /sortie\ncliquer dehors\ntexte\n")
	if hits.Load() != 0 {
		t.Fatal("l'autre serveur a reçu une requête :", code, out, errOut)
	}
	nothingLeft(t, dir, true)
}

// L'arrêt de la commande, propre ou forcé, ne laisse aucun Chrome.
func TestStoppedCommandLeavesNothing(t *testing.T) {
	chrome := chromeOrSkip(t)
	bin := filepath.Join(t.TempDir(), "newton")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/newton").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	block := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	defer s.Close()
	defer close(block)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		dir := t.TempDir()
		cmd := exec.Command(bin, "navigateur")
		cmd.Stdin = strings.NewReader("ouvrir /\n")
		cmd.Env = append(os.Environ(), navigateur.EnvCopy+"="+s.URL, navigateur.EnvDir+"="+dir, navigateur.EnvChrome+"="+chrome)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(15 * time.Second); processes(dir) < 2; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				cmd.Process.Kill()
				t.Fatal("Chrome pas lancé")
			}
		}
		cmd.Process.Signal(sig)
		cmd.Wait()
		nothingLeft(t, dir, sig == syscall.SIGTERM)
	}
}
