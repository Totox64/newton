package web_test

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

const batchPath = "/tickets/1/defauts/tickets"

// picked is the form of a batch: the chosen defects, with the other fields given as name and value pairs.
func picked(findings []store.Finding, fields ...string) url.Values {
	form := url.Values{}
	for _, f := range findings {
		form.Add("defaut", strconv.FormatInt(f.ID, 10))
	}
	for i := 0; i < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	return form
}

// lotAddress is where a batch on the first ticket redirects to; entries are "<defect>-<code>".
func lotAddress(query string, entries ...string) string {
	return "/tickets/1?" + query + "lot=" + strings.Join(entries, ".") + "#defauts"
}

func entry(f store.Finding, code string) string { return fmt.Sprintf("%d-%s", f.ID, code) }

func projectTickets(t *testing.T, s *store.Store) []store.Ticket {
	t.Helper()
	all, err := s.TicketsByProject(1)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func sent(t *testing.T, rec *httptest.ResponseRecorder, code int, location string) {
	t.Helper()
	if rec.Code != code || rec.Header().Get("Location") != location {
		t.Fatalf("%d %q, attendu %d %q\n%s", rec.Code, rec.Header().Get("Location"), code, location, rec.Body.String())
	}
}

func wakes(calls []string) (n int) {
	for _, c := range calls {
		if c == "Wake" {
			n++
		}
	}
	return n
}

func TestBatchCreatesOneTicketPerDefect(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := sheet(t, s)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { yes := true; x.Autonomous = &yes })
	f := reported(t, s, tk.ID, "revue", "Un", "Deux", "Trois", "Quatre")
	before := wakes(fe.got())

	// Sent out of order: the tickets follow the order of the block.
	rec := do(h, "POST", batchPath, picked([]store.Finding{f[2], f[0], f[1], f[0]}, "partie", "revue", "de", "kanban"))
	sent(t, rec, 303, lotAddress("partie=revue&de=kanban&", entry(f[0], "cree"), entry(f[1], "cree"), entry(f[2], "cree")))

	all := projectTickets(t, s)
	if len(all) != 4 {
		t.Fatalf("%+v", all)
	}
	slices.SortFunc(all, func(a, b store.Ticket) int { return int(a.ID - b.ID) })
	for i, got := range all[1:] {
		if got.Kind != "bug" || got.Title != f[i].Title || got.Description != f[i].Description || got.Autonomous != nil ||
			got.Parent != 0 || got.Prio || got.Step != "backlog" {
			t.Errorf("%+v", got)
		}
		if d, _ := s.Finding(f[i].ID); d.Created != got.ID {
			t.Errorf("défaut %d : %+v", i, d)
		}
		if source, err := s.SourceTicket(got.ID); err != nil || source.ID != tk.ID {
			t.Error(err, source.ID)
		}
		expect(t, head(t, h, got.ID), "Ticket d'origine :")
	}
	if d, _ := s.Finding(f[3].ID); d.Created != 0 {
		t.Error("défaut non choisi créé")
	}
	if n := wakes(fe.got()) - before; n != 1 {
		t.Error("réveils du moteur :", n)
	}
}

func TestBatchOfOneDefect(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un", "Deux")
	sent(t, do(h, "POST", batchPath, picked(f[1:])), 303, lotAddress("", entry(f[1], "cree")))
	if len(projectTickets(t, s)) != 2 {
		t.Fatal(projectTickets(t, s))
	}
}

func TestBatchSkipsDecidedDefects(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	other, _ := s.CreateTicket(1, "bug", "Existant", "d")
	f := reported(t, s, tk.ID, "revue", "Écarté", "Ici", "Pris", "Libre")
	m := matched(t, s, tk.ID, other.ID, "Rapproché")
	f = append(f, m)
	s.SetFindingDismissed(tk.ID, f[0].ID, true)
	if err := s.TreatFindingHere(tk.ID, f[1].ID, func(*store.Ticket) error { return nil }); err != nil {
		t.Fatal(err)
	}
	ticketFrom(t, s, f[2], "Déjà là")
	before := len(projectTickets(t, s))

	rec := do(h, "POST", batchPath, picked(f))
	sent(t, rec, 303, lotAddress("", entry(f[0], "ecarte"), entry(f[1], "ici"), entry(f[2], "pris"), entry(f[3], "cree"),
		entry(f[4], "pris")))
	if after := len(projectTickets(t, s)); after != before+1 {
		t.Fatal(before, after)
	}
}

func TestSameBatchSentTwice(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un", "Deux")
	sent(t, do(h, "POST", batchPath, picked(f)), 303, lotAddress("", entry(f[0], "cree"), entry(f[1], "cree")))
	before, calls := len(projectTickets(t, s)), wakes(fe.got())
	sent(t, do(h, "POST", batchPath, picked(f)), 303, lotAddress("", entry(f[0], "pris"), entry(f[1], "pris")))
	if len(projectTickets(t, s)) != before || wakes(fe.got()) != calls {
		t.Fatal(projectTickets(t, s))
	}
}

func TestEmptyBatchIsRefused(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	reported(t, s, tk.ID, "revue", "Un", "Deux")
	rec := do(h, "POST", batchPath, url.Values{"partie": {"revue"}})
	if rec.Code != 422 || len(projectTickets(t, s)) != 1 {
		t.Fatal(rec.Code, projectTickets(t, s))
	}
	expect(t, rec.Body.String(), "Choisis au moins un défaut.", `data-path="/tickets/1?partie=revue"`)
}

func TestBatchRefusesForeignDefects(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")
	other, _ := s.CreateTicket(1, "bug", "autre", "d")
	foreign := reported(t, s, other.ID, "revue", "Ailleurs")[0]
	for _, bad := range []string{strconv.FormatInt(foreign.ID, 10), "999", "x", ""} {
		form := picked(f)
		form.Add("defaut", bad)
		if rec := do(h, "POST", batchPath, form); rec.Code != 404 {
			t.Error(bad, rec.Code)
		}
	}
	if len(projectTickets(t, s)) != 2 {
		t.Fatal(projectTickets(t, s))
	}
}

func TestBatchOnCancelledAndFinishedTickets(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un", "Deux")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	if rec := do(h, "POST", batchPath, picked(f)); rec.Code != 404 || len(projectTickets(t, s)) != 0 {
		t.Fatal(rec.Code, projectTickets(t, s))
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived, x.Step = false, "termine" })
	sent(t, do(h, "POST", batchPath, picked(f)), 303, lotAddress("", entry(f[0], "cree"), entry(f[1], "cree")))
}

func TestBatchStopsAtATechnicalError(t *testing.T) {
	t.Parallel()
	h, s, fe, data := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un", "Panne", "Trois")
	db, err := sql.Open("sqlite", "file:"+filepath.Join(data, "newton.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER panne BEFORE INSERT ON tickets WHEN NEW.title = 'Panne'
		BEGIN SELECT RAISE(ABORT, 'disque plein'); END`); err != nil {
		t.Fatal(err)
	}
	calls := wakes(fe.got())
	rec := do(h, "POST", batchPath, picked(f))
	if rec.Code != 500 || len(projectTickets(t, s)) != 2 || wakes(fe.got()) != calls+1 {
		t.Fatal(rec.Code, projectTickets(t, s))
	}
	expect(t, rec.Body.String(), "1 ticket créé avant l&#39;erreur", "disque plein")
}

// result is the result of a batch shown at the top of the block, "" when there is none.
func result(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	block := foundBlock(t, h, path)
	i := strings.Index(block, `<div class="result"`)
	if i < 0 {
		return ""
	}
	return block[i:strings.Index(block, `<li id="defaut-`)]
}

func link(tk store.Ticket) string {
	return fmt.Sprintf(`<a href="/tickets/%d">#%d · %s</a>`, tk.ID, tk.ID, tk.Title)
}

func created(t *testing.T, s *store.Store, f store.Finding) store.Ticket {
	t.Helper()
	d, err := s.Finding(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := s.Ticket(d.Created)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestBatchResultWhenAllCreated(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un <b>gras</b>", "Deux")
	rec := do(h, "POST", batchPath, picked(f, "partie", "revue", "de", "kanban"))
	address := strings.TrimSuffix(rec.Header().Get("Location"), "#defauts")
	r := result(t, h, address)
	expect(t, r, `role="status"`, `<div class="msg ok"><b>2 tickets créés</b>`, "Un &lt;b&gt;gras&lt;/b&gt;</a>", link(created(t, s, f[1])))
	expectNone(t, r, "msg warn", "<b>gras</b></a>")

	page := do(h, "GET", address, nil).Body.String()
	lot := "lot=" + entry(f[0], "cree") + "." + entry(f[1], "cree")
	expect(t, page, `data-path="/tickets/1?partie=revue&amp;de=kanban&amp;`+lot+`"`, `<h2 id="defauts">`)
	// Neither the tabs nor the actions take the result along.
	expect(t, page, `href="/tickets/1?partie=revue&amp;de=kanban"`)
	if n := strings.Count(page, "lot="); n != 1 {
		t.Error("lot repris :", n)
	}
}

func TestBatchResultWhenSomeAreMissing(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	other, _ := s.CreateTicket(1, "bug", "Existant", "d")
	f := reported(t, s, tk.ID, "revue", "Écarté", "Ici", "Pris", "Libre")
	f = append(f, matched(t, s, tk.ID, other.ID, "Rapproché"))
	s.SetFindingDismissed(tk.ID, f[0].ID, true)
	s.TreatFindingHere(tk.ID, f[1].ID, func(*store.Ticket) error { return nil })
	before := ticketFrom(t, s, f[2], "Déjà là")
	rec := do(h, "POST", batchPath, picked(f))
	address := strings.TrimSuffix(rec.Header().Get("Location"), "#defauts")
	r := result(t, h, address)
	expect(t, r, "<b>1 ticket créé</b>", link(created(t, s, f[3])),
		`<div class="msg warn"><b>4 défauts n&#39;ont pas donné de ticket</b>`,
		"«&nbsp;Écarté&nbsp;» : écarté entre-temps.", "«&nbsp;Ici&nbsp;» : déjà traité dans ce ticket.",
		"«&nbsp;Pris&nbsp;» : a déjà un ticket, "+link(before)+".",
		"«&nbsp;Rapproché&nbsp;» : a déjà un ticket, "+link(other)+".")

	// A ticket cancelled since keeps its name, without link.
	s.UpdateTicket(before.ID, func(x *store.Ticket) { x.Archived = true })
	r = result(t, h, address)
	expect(t, r, fmt.Sprintf("a déjà un ticket, #%d · Déjà là.", before.ID))
	expectNone(t, r, link(before))
}

func TestBatchResultWhenNothingIsCreated(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un", "Deux")
	s.SetFindingDismissed(tk.ID, f[0].ID, true)
	rec := do(h, "POST", batchPath, picked(f[:1]))
	r := result(t, h, strings.TrimSuffix(rec.Header().Get("Location"), "#defauts"))
	expect(t, r, `<div class="msg warn"><b>Aucun ticket créé</b>`, "écarté entre-temps")
	expectNone(t, r, "msg ok")
}

func TestBatchResultIgnoresForgedValues(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un", "Deux")
	other, _ := s.CreateTicket(1, "bug", "autre", "d")
	foreign := reported(t, s, other.ID, "revue", "Ailleurs")[0]
	for _, lot := range []string{"", "x", "-", "999-ecarte", entry(f[0], "autre"), entry(foreign, "ecarte"),
		entry(f[0], "cree"), // it has no ticket
		"<script>"} {
		path := "/tickets/1?lot=" + url.QueryEscape(lot)
		if r := result(t, h, path); r != "" {
			t.Error(lot, r)
		}
		expectNone(t, do(h, "GET", path, nil).Body.String(), "lot=", "<script>alert")
	}
	path := "/tickets/1?lot=x." + entry(f[1], "ecarte") + "." + entry(f[1], "ici")
	r := result(t, h, path)
	if strings.Count(r, "«&nbsp;Deux&nbsp;»") != 1 {
		t.Error(r)
	}
	expect(t, do(h, "GET", path, nil).Body.String(), `data-path="/tickets/1?lot=`+entry(f[1], "ecarte")+`"`)
}

func TestBatchIsMeasuredAsOneCreationPerTicket(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un", "Deux", "Trois")
	path := batchPath + "?_u=0123456789abcdef.4.2.fiche"
	if rec := doAs(h, "POST", path, picked(f), nav); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	rows := sink.all()
	if len(rows) != 3 {
		t.Fatalf("%+v", rows)
	}
	for i, u := range rows {
		if u.Action != store.ActCreerTicket || u.Screen != store.ScreenFiche || u.Result != store.UsageAcceptee ||
			u.TicketID != tk.ID {
			t.Errorf("%+v", u)
		}
		// Only one line holds the gesture: repeating its clicks would distort the averages.
		want := store.Usage{Journey: "", Rank: store.UsageUnknown, Clicks: store.UsageUnknown}
		if i == 0 {
			want = store.Usage{Journey: "0123456789abcdef", Rank: 4, Clicks: 2}
		}
		if u.Journey != want.Journey || u.Rank != want.Rank || u.Clicks != want.Clicks {
			t.Errorf("ligne %d : %+v", i, u)
		}
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	_, stats, _, err := s.MesuresUsage(store.MesuresFilter{From: time.Now().Add(-time.Hour), To: time.Now().Add(time.Hour), Limit: 10})
	if err != nil || len(stats) != 1 || stats[0].N != 3 || stats[0].Refused != 0 || stats[0].ClicksAvg == nil ||
		*stats[0].ClicksAvg != 2 || stats[0].ClicksUnknown != 2 {
		t.Fatalf("%v %+v", err, stats)
	}
}

func TestMixedAndEmptyBatchesInTheMeasures(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un", "Deux")
	s.SetFindingDismissed(tk.ID, f[0].ID, true)

	doAs(h, "POST", batchPath, picked(f), nav) // one created, one left out
	if rows := sink.all(); len(rows) != 1 || rows[0].Result != store.UsageAcceptee {
		t.Fatalf("%+v", rows)
	}
	doAs(h, "POST", batchPath, picked(f), nav) // nothing left to create
	if rows := sink.all(); len(rows) != 2 || rows[1].Result != store.UsageRefusee || rows[1].Action != store.ActCreerTicket {
		t.Fatalf("%+v", rows)
	}
	do(h, "POST", batchPath, picked(f)) // without a browser
	if rows := sink.all(); len(rows) != 2 {
		t.Fatalf("%+v", rows)
	}
}

func pickBox(f store.Finding) string {
	return fmt.Sprintf(`<input type="checkbox" id="defaut-%[1]d-choisir" name="defaut" value="%[1]d" form="defauts-lot">`, f.ID)
}

func TestBatchSelectionNeedsTwoOpenDefects(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 2, 4} {
		h, s, _, _ := app(t)
		tk := sheet(t, s)
		titles := []string{"Décidé", "Un", "Deux", "Trois", "Quatre"}[:n+1]
		f := reported(t, s, tk.ID, "revue", titles...)
		s.SetFindingDismissed(tk.ID, f[0].ID, true)
		block := foundBlock(t, h, "/tickets/1")
		if n < 2 {
			expectNone(t, block, `type="checkbox"`, "defauts-lot", "Tout choisir", "<label", `class="batch"`, "Coche des défauts")
			continue
		}
		expect(t, block, `<section class="found">`, `<div class="batch">`, "Coche des défauts",
			`<form id="defauts-lot" class="send" method="post" action="/tickets/1/defauts/tickets" role="group" aria-label="Créer plusieurs tickets">`,
			`<input type="checkbox" id="defauts-tout"> Tout choisir`, `role="status">Aucun défaut choisi</p>`,
			`<button id="defauts-creer" disabled>Créer les tickets</button>`)
		expectNone(t, block, "checked")
		for _, open := range f[1:] {
			e := item(t, block, open.ID)
			expect(t, e, pickBox(open), fmt.Sprintf(`<label for="defaut-%d-choisir">%s</label>`, open.ID, open.Title))
		}
		expectNone(t, item(t, block, f[0].ID), `type="checkbox"`, "<label")
		if got := strings.Count(block, `name="defaut"`); got != n {
			t.Error(n, "cases :", got)
		}
	}
}

func TestBatchSelectionLeavesDecidedDefectsOut(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "spec", "Spec")
	other, _ := s.CreateTicket(1, "bug", "Existant", "d")
	f := reported(t, s, tk.ID, "revue", "Écarté", "Ici", "Créé", "Annulé", "Libre")
	m := matched(t, s, tk.ID, other.ID, "Rapproché")
	s.SetFindingDismissed(tk.ID, f[0].ID, true)
	s.TreatFindingHere(tk.ID, f[1].ID, func(*store.Ticket) error { return nil })
	ticketFrom(t, s, f[2], "Déjà là")
	gone := ticketFrom(t, s, f[3], "Parti")
	s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	for _, step := range []string{"developpement", "termine"} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = step })
		for _, path := range []string{"/tickets/1", "/tickets/1?partie=spec", "/tickets/1?partie=recette&de=kanban"} {
			block := foundBlock(t, h, path)
			for _, decided := range []store.Finding{f[0], f[1], f[2], m} {
				expectNone(t, item(t, block, decided.ID), `type="checkbox"`, "<label")
			}
			for _, open := range []store.Finding{f[3], f[4]} {
				e := item(t, block, open.ID)
				expect(t, e, pickBox(open), fmt.Sprintf(`id="defaut-%d-creer"`, open.ID), ">Écarter</button>")
				if step != "termine" {
					expect(t, e, "<summary>Traiter ici</summary>") // the ticket would go back at once: confirmed
				}
			}
			if strings.HasSuffix(path, "kanban") {
				expect(t, block, `name="partie" value="recette"`, `name="de" value="kanban"`)
			}
		}
	}
}
