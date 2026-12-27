package web_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/usage"
	"newton/internal/web"
)

// memSink garde les lignes d'usage reçues.
type memSink struct {
	mu   sync.Mutex
	rows []store.Usage
}

func (m *memSink) Record(u store.Usage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = append(m.rows, u)
}
func (m *memSink) all() []store.Usage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]store.Usage(nil), m.rows...)
}

// usageApp est app avec la collecte branchée sur sink.
func usageApp(t *testing.T, sink web.UsageSink) (http.Handler, *store.Store, *fakeEngine) {
	t.Helper()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fe := &fakeEngine{data: data}
	clone := func(_ context.Context, url, dir string) (string, error) { return "main", os.MkdirAll(dir, 0o755) }
	return web.New(web.Deps{Store: s, Engine: fe, DataDir: data, Clone: clone, Usage: sink, Log: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))}), s, fe
}

// doAs envoie une requête avec des en-têtes en plus.
func doAs(h http.Handler, method, path string, form url.Values, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var nav = map[string]string{"Sec-Fetch-Mode": "navigate"}

func seed(t *testing.T, s *store.Store) (store.Project, store.Ticket, store.Subscription) {
	t.Helper()
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, err := s.CreateSubscription("a", "tok-secret")
	if err != nil {
		t.Fatal(err)
	}
	return p, tk, sub
}

func TestEveryActionIsRecordedOnce(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	p, tk, sub := seed(t, s)
	tid, pid, sid := fmt.Sprint(tk.ID), fmt.Sprint(p.ID), fmt.Sprint(sub.ID)
	if err := s.PutPart(tk.ID, "revue", "t", false, []store.Finding{{Title: "t", Description: "d"}}); err != nil {
		t.Fatal(err)
	}
	// Le projet d'une action sur un ticket n'est pas connu de la route : le stockage le déduit du ticket (voir AddUsage).
	cases := []struct {
		action, screen string
		path           string
		form           url.Values
		project, tick  int64
	}{
		{store.ActCreerProjet, "projets", "/projets", url.Values{"name": {"neuf"}, "remote_url": {"git@github.com:x/neuf.git"}}, 2, 0},
		{store.ActCreerTicket, "kanban", "/projets/" + pid + "/tickets", url.Values{"kind": {"bug"}, "title": {"x"}, "description": {"y"}}, p.ID, 2},
		{store.ActRepondre, "fiche", "/tickets/" + tid + "/repondre", url.Values{"answer": {"oui"}}, 0, tk.ID},
		{store.ActValider, "fiche", "/tickets/" + tid + "/valider", nil, 0, tk.ID},
		{store.ActDemanderModification, "fiche", "/tickets/" + tid + "/modifier", url.Values{"part": {"spec"}, "comment": {"c"}}, 0, tk.ID},
		{store.ActRenvoyer, "fiche", "/tickets/" + tid + "/renvoyer", url.Values{"comment": {"c"}}, 0, tk.ID},
		{store.ActRelancer, "fiche", "/tickets/" + tid + "/relancer", nil, 0, tk.ID},
		{store.ActAutoriserCI, "fiche", "/tickets/" + tid + "/autoriser-ci", nil, 0, tk.ID},
		{store.ActMettreEnPause, "fiche", "/tickets/" + tid + "/pause", url.Values{"on": {"1"}}, 0, tk.ID},
		{store.ActReprendre, "fiche", "/tickets/" + tid + "/pause", url.Values{"on": {"0"}}, 0, tk.ID},
		{store.ActReglerAutonomeTicket, "fiche", "/tickets/" + tid + "/autonome", url.Values{"mode": {"oui"}}, 0, tk.ID},
		{store.ActPasserPremier, "fiche", "/tickets/" + tid + "/premier", nil, 0, tk.ID},
		{store.ActReglerPrioTicket, "fiche", "/tickets/" + tid + "/prio", url.Values{"on": {"1"}}, 0, tk.ID},
		// Treated before being set aside: a defect set aside is refused. The fake engine writes nothing.
		{store.ActTraiterDefautIci, "fiche", "/tickets/" + tid + "/defauts/1/ici", nil, 0, tk.ID},
		{store.ActRetirerRapprochement, "fiche", "/tickets/" + tid + "/defauts/1/rapprochement", nil, 0, tk.ID},
		{store.ActEcarterDefaut, "fiche", "/tickets/" + tid + "/defauts/1/ecarter", url.Values{"on": {"1"}}, 0, tk.ID},
		{store.ActAnnuler, "fiche", "/tickets/" + tid + "/annuler", nil, 0, tk.ID},
		{store.ActValiderProposition, "fiche", "/tickets/" + tid + "/valider-proposition", nil, 0, tk.ID},
		{store.ActRejeterProposition, "fiche", "/tickets/" + tid + "/rejeter-proposition", url.Values{"reason": {"non"}}, 0, tk.ID},
		{store.ActReglerAutonomeProjet, "kanban", "/projets/" + pid + "/autonome", url.Values{"on": {"1"}}, p.ID, 0},
		{store.ActReglerFusion, "kanban", "/projets/" + pid + "/fusion", url.Values{"methode": {"squash"}}, p.ID, 0},
		{store.ActRefaireFicheLancement, "kanban", "/projets/" + pid + "/fiche", nil, p.ID, 0},
		{store.ActReglerPoids, "kanban", "/projets/" + pid + "/poids", url.Values{"w-" + sid: {"3"}}, p.ID, 0},
		{store.ActReglerPartMachine, "reglages", "/reglages/part-machine", url.Values{"cpu": {"50"}, "ram": {"50"}}, 0, 0},
		{store.ActReglerLimiteAgents, "reglages", "/reglages/agents", url.Values{"agents": {"5"}}, 0, 0},
		{store.ActAjouterAbonnement, "reglages", "/reglages/abonnements", url.Values{"name": {"b"}, "token": {"tok-2"}, "expires": {"2099-01-01"}}, 0, 0},
		{store.ActTesterAbonnement, "reglages", "/reglages/abonnements/" + sid + "/tester", nil, 0, 0},
		{store.ActRemplacerToken, "reglages", "/reglages/abonnements/" + sid + "/token", url.Values{"token": {"tok-3"}, "expires": {"2099-01-01"}}, 0, 0},
	}
	for _, c := range cases {
		before := len(sink.all())
		rec := doAs(h, "POST", c.path, c.form, nav)
		rows := sink.all()
		if len(rows) != before+1 {
			t.Fatalf("%s : %d lignes ajoutées (statut %d)", c.action, len(rows)-before, rec.Code)
		}
		got := rows[len(rows)-1]
		if got.Action != c.action || got.Screen != c.screen || got.ProjectID != c.project || got.TicketID != c.tick || got.Result != store.UsageAcceptee {
			t.Errorf("%s (statut %d) : %+v", c.action, rec.Code, got)
		}
		if got.Journey != "" || got.Rank != store.UsageUnknown || got.Clicks != store.UsageUnknown {
			t.Errorf("%s : sans _u, parcours, rang et clics doivent être inconnus : %+v", c.action, got)
		}
	}
}

func TestActionCarriesScreenAndCountersFromTheirParameter(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	_, tk, _ := seed(t, s)
	doAs(h, "POST", fmt.Sprintf("/tickets/%d/valider?_u=0123456789abcdef.4.2.a_traiter", tk.ID), nil, nav)
	got := sink.all()[0]
	if got.Screen != "a_traiter" || got.Journey != "0123456789abcdef" || got.Rank != 4 || got.Clicks != 2 {
		t.Fatalf("%+v", got)
	}
	// Un paramètre mal formé ou hors liste est ignoré en bloc.
	for _, bad := range []string{"x.1.1.fiche", "0123456789abcdef.1.1.nimporte", "0123456789abcdef.-1.1.fiche", "0123456789abcdef.1.1", "<script>"} {
		doAs(h, "POST", fmt.Sprintf("/tickets/%d/valider?_u=%s", tk.ID, url.QueryEscape(bad)), nil, nav)
		g := sink.all()[len(sink.all())-1]
		if g.Journey != "" || g.Rank != store.UsageUnknown || g.Screen != "fiche" {
			t.Errorf("%q accepté : %+v", bad, g)
		}
	}
}

func TestRefusedAndAcceptedResults(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	_, tk, _ := seed(t, s)
	path := fmt.Sprintf("/tickets/%d/repondre", tk.ID)
	if rec := doAs(h, "POST", path, url.Values{"answer": {"  "}}, nav); rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	if rec := doAs(h, "POST", path, url.Values{"answer": {"ok"}}, nav); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	rows := sink.all()
	if len(rows) != 2 || rows[0].Result != store.UsageRefusee || rows[1].Result != store.UsageAcceptee {
		t.Fatalf("%+v", rows)
	}
	// Un 404 (ticket inconnu) ne laisse rien.
	doAs(h, "POST", "/tickets/999/valider", nil, nav)
	if len(sink.all()) != 2 {
		t.Fatal("404 enregistré")
	}
}

func TestActionWithoutBrowserRunsButLeavesNothing(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, fe := usageApp(t, sink)
	_, tk, _ := seed(t, s)
	rec := doAs(h, "POST", fmt.Sprintf("/tickets/%d/valider", tk.ID), nil, map[string]string{"User-Agent": "curl/8"})
	if rec.Code != 303 || len(fe.got()) == 0 {
		t.Fatal("action non exécutée", rec.Code, fe.got())
	}
	if len(sink.all()) != 0 {
		t.Fatalf("%+v", sink.all())
	}
}

type failingSink struct{}

func (failingSink) AddUsage(store.Usage) error          { return errors.New("stockage indisponible") }
func (failingSink) PurgeUsage(time.Time) (int64, error) { return 0, nil }

type blockedSink struct{ release chan struct{} }

func (b blockedSink) AddUsage(store.Usage) error        { <-b.release; return nil }
func (blockedSink) PurgeUsage(time.Time) (int64, error) { return 0, nil }

// Quand l'enregistrement échoue ou se bloque, les pages et les actions répondent comme sans collecte.
func TestBrokenOrBlockedRecordingChangesNothing(t *testing.T) {
	t.Parallel()
	requests := func(h http.Handler, s *store.Store) []string {
		p, tk, _ := seed(t, s)
		var out []string
		for _, r := range [][3]string{
			{"GET", "/projets", ""}, {"GET", fmt.Sprintf("/projets/%d", p.ID), ""}, {"GET", fmt.Sprintf("/tickets/%d", tk.ID), ""},
			{"POST", fmt.Sprintf("/tickets/%d/repondre", tk.ID), "answer="}, {"POST", fmt.Sprintf("/tickets/%d/valider", tk.ID), ""},
		} {
			var form url.Values
			if r[2] != "" {
				form = url.Values{"answer": {""}}
			}
			rec := doAs(h, r[0], r[1], form, nav)
			body := rec.Body.String()
			// Le compteur de la page change avec les écritures : il n'est pas ce qu'on compare.
			if i := strings.Index(body, "data-version"); i >= 0 {
				body = body[:i] + body[i+20:]
			}
			out = append(out, fmt.Sprint(rec.Code, rec.Header().Get("Location"), len(body)))
		}
		return out
	}
	hPlain, sPlain, fePlain := usageApp(t, nil)
	want := requests(hPlain, sPlain)

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	for name, sink := range map[string]usage.Sink{"échec": failingSink{}, "blocage": blockedSink{release: make(chan struct{})}} {
		rec := usage.Start(sink, log, usage.Options{})
		h, s, fe := usageApp(t, rec)
		start := time.Now()
		got := requests(h, s)
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%s : les réponses attendent l'enregistrement (%s)", name, took)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s : réponses différentes\n%v\n%v", name, got, want)
		}
		if fmt.Sprint(fe.got()) != fmt.Sprint(fePlain.got()) {
			t.Errorf("%s : actions exécutées différentes %v / %v", name, fe.got(), fePlain.got())
		}
		if b, ok := sink.(blockedSink); ok {
			close(b.release)
		}
		rec.Stop()
	}
	if !strings.Contains(logs.String(), "stockage indisponible") {
		t.Fatal("échec non signalé :", logs.String())
	}
}

// Aucun texte saisi, ni token, n'arrive dans les lignes d'usage.
func TestNoTypedTextReachesUsage(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	p, tk, _ := seed(t, s)
	secrets := []string{"REPONSE-secrete", "TITRE-secret", "DESCR-secrete", "NOM-abo-secret", "TOKEN-secret-xyz"}
	doAs(h, "POST", fmt.Sprintf("/tickets/%d/repondre?_u=0123456789abcdef.1.1.fiche", tk.ID), url.Values{"answer": {secrets[0]}}, nav)
	doAs(h, "POST", fmt.Sprintf("/projets/%d/tickets", p.ID), url.Values{"kind": {"bug"}, "title": {secrets[1]}, "description": {secrets[2]}}, nav)
	doAs(h, "POST", "/reglages/abonnements", url.Values{"name": {secrets[3]}, "token": {secrets[4]}, "expires": {"2099-01-01"}}, nav)
	if len(sink.all()) != 3 {
		t.Fatalf("%+v", sink.all())
	}
	dump := fmt.Sprintf("%+v", sink.all())
	for _, x := range secrets {
		if strings.Contains(dump, x) {
			t.Fatalf("%q dans %s", x, dump)
		}
	}
}

func bodyOf(h http.Handler, path string) string { return doAs(h, "GET", path, nil, nav).Body.String() }

func TestPagesDescribeThemselves(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	p, tk, _ := seed(t, s)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "validation"; x.Step = "specification" })
	tid, pid := fmt.Sprint(tk.ID), fmt.Sprint(p.ID)
	cases := []struct {
		path string
		want []string
		not  []string
	}{
		{"/projets", []string{`data-ecran="projets"`}, []string{"data-projet=", "data-ticket=", "data-partie="}},
		{"/projets/" + pid, []string{`data-ecran="kanban"`, `data-projet="` + pid + `"`}, []string{"data-ticket="}},
		{"/tickets/" + tid + "?partie=architecture", []string{`data-ecran="fiche"`, `data-partie="architecture"`, `data-projet="` + pid + `"`, `data-ticket="` + tid + `"`}, nil},
		{"/tickets/" + tid + "?partie=nimporte", []string{`data-ecran="fiche"`}, []string{`data-partie="nimporte"`}},
		{"/tickets/" + tid + "/journal", []string{`data-ecran="journal"`, `data-projet="` + pid + `"`, `data-ticket="` + tid + `"`}, []string{"data-partie="}},
		{"/a-traiter?ticket=" + tid, []string{`data-ecran="a_traiter"`, `data-projet="` + pid + `"`, `data-ticket="` + tid + `"`}, nil},
		{"/reglages", []string{`data-ecran="reglages"`}, []string{"data-projet=", "data-ticket="}},
	}
	for _, c := range cases {
		body := bodyOf(h, c.path)
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s : %s absent", c.path, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(body, n) {
				t.Errorf("%s : %s présent", c.path, n)
			}
		}
	}
	// « À traiter » sans rien à traiter : l'écran seul.
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "idle"; x.Step = "backlog" })
	if body := bodyOf(h, "/a-traiter"); !strings.Contains(body, `data-ecran="a_traiter"`) || strings.Contains(body, "data-ticket=") {
		t.Error("à traiter vide")
	}
	if len(sink.all()) != 0 {
		t.Fatal("un affichage ne doit rien enregistrer côté serveur")
	}
}

func TestPieceAndPRLinksAreMarked(t *testing.T) {
	t.Parallel()
	h, s, fe := usageApp(t, &memSink{})
	_, tk, _ := seed(t, s)
	dir := fe.PiecesDir(tk.ID)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "capture.png"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.PRNumber = 7; x.PRURL = "https://github.com/x/y/pull/7" })
	body := bodyOf(h, fmt.Sprintf("/tickets/%d?partie=design", tk.ID)) + bodyOf(h, fmt.Sprintf("/tickets/%d?partie=recette", tk.ID))
	if n := strings.Count(body, `data-usage="ouvrir_piece"`); n != 2 {
		t.Fatal("pièces marquées :", n)
	}
	if !strings.Contains(body, `data-usage="ouvrir_pr"`) {
		t.Fatal("PR non marquée")
	}
}

func beacon(h http.Handler, form url.Values, hdr map[string]string) *httptest.ResponseRecorder {
	return doAs(h, "POST", "/usage", form, hdr)
}

var same = map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "no-cors"}

func TestBeacon(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	p, tk, _ := seed(t, s)
	good := url.Values{"a": {"ouvrir_ecran"}, "u": {"0123456789abcdef.1.1.fiche"}, "part": {"revue"}, "project": {fmt.Sprint(p.ID)}, "ticket": {fmt.Sprint(tk.ID)}}
	if rec := beacon(h, good, same); rec.Code != 204 {
		t.Fatal(rec.Code)
	}
	rows := sink.all()
	if len(rows) != 1 {
		t.Fatalf("%+v", rows)
	}
	r := rows[0]
	if r.Action != "ouvrir_ecran" || r.Screen != "fiche" || r.Part != "revue" || r.ProjectID != p.ID || r.TicketID != tk.ID ||
		r.Journey != "0123456789abcdef" || r.Rank != 1 || r.Clicks != 1 || r.Result != store.UsageAcceptee {
		t.Fatalf("%+v", r)
	}
	with := func(k, v string) url.Values {
		f := url.Values{}
		for kk, vv := range good {
			f[kk] = vv
		}
		f.Set(k, v)
		return f
	}
	for name, form := range map[string]url.Values{
		"action métier":   with("a", "valider"),
		"action inconnue": with("a", "texte libre saisi"),
		"écran libre":     with("u", "0123456789abcdef.1.1.mon-ecran"),
		"parcours libre":  with("u", "mon texte"),
		"partie libre":    with("part", "mon texte"),
		"projet libre":    with("project", "1; DROP"),
		"ticket libre":    with("ticket", "abc"),
	} {
		if rec := beacon(h, form, same); rec.Code != 204 {
			t.Errorf("%s : %d", name, rec.Code)
		}
	}
	if len(sink.all()) != 1 {
		t.Fatalf("balises invalides enregistrées : %+v", sink.all()[1:])
	}
	// Sans navigateur (pas de Sec-Fetch-Site) ou depuis un autre site : rien.
	beacon(h, good, nil)
	beacon(h, good, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if len(sink.all()) != 1 {
		t.Fatal("balise sans navigateur enregistrée")
	}
	for _, a := range []string{"ouvrir_piece", "ouvrir_pr"} {
		beacon(h, with("a", a), same)
	}
	if len(sink.all()) != 3 {
		t.Fatal(len(sink.all()))
	}
}

func TestNonActionRequestsLeaveNothing(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	_, tk, _ := seed(t, s)
	curl := map[string]string{"User-Agent": "curl/8"}
	for _, path := range []string{"/healthz", "/version", "/static/newton.css", fmt.Sprintf("/tickets/%d/etat", tk.ID), "/projets", "/a-traiter", "/reglages",
		fmt.Sprintf("/tickets/%d", tk.ID), "/", "/inconnu"} {
		doAs(h, "GET", path, nil, curl)
		doAs(h, "GET", path, nil, map[string]string{"Sec-Fetch-Mode": "cors"}) // fetch de la mise à jour en direct
	}
	doAs(h, "POST", fmt.Sprintf("/tickets/%d/valider", tk.ID), nil, curl)
	doAs(h, "POST", "/inconnu", nil, nav)
	if len(sink.all()) != 0 {
		t.Fatalf("%+v", sink.all())
	}
}

// Une balise de l'écran « mesures » est enregistrée avec son parcours, son rang et ses clics.
func TestBeaconMesures(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, _, _ := usageApp(t, sink)
	form := url.Values{"a": {"ouvrir_ecran"}, "u": {"0123456789abcdef.3.2.mesures"}}
	if rec := beacon(h, form, same); rec.Code != 204 {
		t.Fatal(rec.Code)
	}
	rows := sink.all()
	if len(rows) != 1 || rows[0].Screen != store.ScreenMesures || rows[0].Journey != "0123456789abcdef" || rows[0].Rank != 3 || rows[0].Clicks != 2 {
		t.Fatalf("%+v", rows)
	}
}

// La balise d'ouverture d'un kanban, d'une fiche ou d'un journal note le projet, même sans GET (retour arrière).
func TestBeaconNotesLastProject(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	a, _ := s.CreateProject("a", "u", "main")
	b, _ := s.CreateProject("b", "u", "main")
	send := func(action, screen string, hdr map[string]string) {
		t.Helper()
		form := url.Values{"a": {action}, "u": {"0123456789abcdef.1.1." + screen}, "project": {fmt.Sprint(a.ID)}}
		// Un autre site est refusé (403) avant même la route.
		if rec := beacon(h, form, hdr); rec.Code != 204 && hdr["Sec-Fetch-Site"] != "cross-site" {
			t.Fatal(rec.Code)
		}
	}
	last := func() int64 {
		t.Helper()
		p, ok, err := s.LastProject()
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		return p.ID
	}
	for _, screen := range []string{"kanban", "fiche", "journal"} {
		if err := s.SetLastProject(b.ID); err != nil {
			t.Fatal(err)
		}
		n := len(sink.all())
		send("ouvrir_ecran", screen, same)
		if last() != a.ID || len(sink.all()) != n+1 {
			t.Fatal(screen, last(), len(sink.all())-n)
		}
	}
	if err := s.SetLastProject(b.ID); err != nil {
		t.Fatal(err)
	}
	send("ouvrir_ecran", "a_traiter", same)
	send("ouvrir_piece", "fiche", same)
	send("ouvrir_ecran", "kanban", map[string]string{"Sec-Fetch-Site": "cross-site"})
	send("ouvrir_ecran", "kanban", nil)
	if last() != b.ID {
		t.Fatal("projet changé", last())
	}
}

// Dans « À traiter », les pièces sont marquées, et la page dit l'écran, le projet et le ticket de l'ouverture.
func TestInboxPieceLinksAreMarked(t *testing.T) {
	t.Parallel()
	h, s, fe := usageApp(t, &memSink{})
	p, tk, _ := seed(t, s)
	writePieces(t, fe, tk.ID, "maquette.html", "capture.png")
	s.PutSection(tk.ID, "design", "## Design")
	s.PutSection(tk.ID, "recette", "## Recette")
	for step, name := range map[string]string{"specification": "maquette.html", "recette": "capture.png"} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = step, "validation", "" })
		body := bodyOf(h, fmt.Sprintf("/a-traiter?ticket=%d", tk.ID))
		link := fmt.Sprintf(`<a href="/tickets/%d/pieces/%s" target="_blank" rel="noopener" data-usage="ouvrir_piece">`, tk.ID, name)
		for _, want := range []string{link, `data-ecran="a_traiter"`, fmt.Sprintf(`data-projet="%d"`, p.ID), fmt.Sprintf(`data-ticket="%d"`, tk.ID)} {
			if !strings.Contains(body, want) {
				t.Errorf("%s : %q absent", step, want)
			}
		}
	}
}

// Choosing the mode at creation is part of creating: one action, never a mode setting.
func TestCreationWithModeIsASingleAction(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	p, _, _ := seed(t, s)
	rec := doAs(h, "POST", fmt.Sprintf("/projets/%d/tickets", p.ID),
		url.Values{"kind": {"bug"}, "title": {"x"}, "autonome_defaut": {"0"}, "autonome": {"1"}}, nav)
	if tk, _ := s.Ticket(2); rec.Code != 303 || tk.Autonomous == nil || !*tk.Autonomous {
		t.Fatal(rec.Code, tk.Autonomous)
	}
	rows := sink.all()
	if len(rows) != 1 || rows[0].Action != store.ActCreerTicket || rows[0].Result != store.UsageAcceptee {
		t.Fatalf("%+v", rows)
	}
}
