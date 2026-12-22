package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/store"
	"newton/internal/workflow"
)

// sheetParts sont les six parties d'une fiche, dans l'ordre des onglets.
var sheetParts = []struct{ key, title string }{
	{"spec", "Spec"}, {"design", "Design"}, {"architecture", "Architecture"},
	{"developpement", "Développement"}, {"revue", "Revue"}, {"recette", "Recette"},
}

// tabView est un onglet de la fiche.
type tabView struct {
	Key, Title string
	On         bool   // partie affichée
	Written    bool   // la partie a un contenu
	Working    bool   // un agent y travaille en ce moment
	Note       string // précision au survol
}

type ticketData struct {
	chrome
	Ticket      store.Ticket
	Project     store.Project
	Status      string // où en est le ticket, en clair
	StatusClass string
	Wait        waitView // pourquoi aucun agent ne prend le ticket, si c'est le cas
	Autonomous  bool     // mode effectif
	Mode        string   // "oui", "non" ou "projet"
	Tabs        []tabView
	Part        string   // partie affichée, vide au Backlog
	Content     string   // son contenu, en Markdown
	Working     string   // l'agent qui y travaille, s'il y en a un
	UserFiles   []string // pièces jointes par l'utilisateur à la création
	Files       []string // pièces qui ne sont pas des images (maquettes), montrées avec le design
	Shots       []string // images des pièces (captures), montrées avec la recette
	Verdict     string
	VerdictOK   bool
	Action      actionView
	PRLink      string       // adresse de la PR, seulement si elle est en https
	Local       bool         // dépôt distant local : intégration sans plateforme
	Measures    []measureRun // mesures des commandes, une entrée par exécution du ticket
}

// loadTicket renvoie le ticket désigné par la requête, s'il existe et n'est pas annulé.
func (s *server) loadTicket(r *http.Request) (store.Ticket, bool) {
	id, ok := pathID(r)
	if !ok {
		return store.Ticket{}, false
	}
	t, err := s.d.Store.Ticket(id)
	return t, err == nil && !t.Archived
}

// defaultPart choisit la partie sur laquelle la fiche s'ouvre : celle de l'étape en cours.
func defaultPart(t store.Ticket) string {
	switch {
	case t.Step == "backlog", t.Step == store.StepPropositions:
		return ""
	case t.State == "validation" && t.Step == "specification":
		return "spec"
	case t.State == "validation" && t.Step == "recette", stepRank[t.Step] > stepRank["recette"]:
		return "recette"
	}
	return workflow.PartOf(t.Agent)
}

// verdict annonce l'avis du dernier passage réussi du Testeur, gardé en base.
func verdict(v string) (label string, ok bool) {
	switch v {
	case "ok":
		return "Verdict du Testeur : conforme", true
	case "retour":
		return "Verdict du Testeur : non conforme", false
	}
	return "", false
}

var imageExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true}

// pieces liste les pièces jointes d'un ticket : les images d'un côté, le reste de l'autre.
func (s *server) pieces(ticketID int64) (files, shots []string) {
	entries, err := os.ReadDir(s.d.Engine.PiecesDir(ticketID))
	if err != nil {
		return nil, nil
	}
	for _, e := range entries {
		// Fichiers ordinaires seulement : ni dossier, ni lien posé par un agent vers un autre endroit du disque.
		if !e.Type().IsRegular() || !safePiece(e.Name()) {
			continue
		}
		if imageExt[strings.ToLower(filepath.Ext(e.Name()))] {
			shots = append(shots, e.Name())
		} else {
			files = append(files, e.Name())
		}
	}
	return files, shots
}

func (s *server) renderTicket(w http.ResponseWriter, status int, t store.Ticket, part, errMsg string) {
	st := s.d.Store
	project, err := st.Project(t.ProjectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	frame, err := s.projectFrame(t.Title, project, errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sections, err := st.Sections(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	subs, err := st.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := ticketData{chrome: frame, Ticket: t, Mode: "projet", Action: s.actionFor(t, sections, "")}
	data.Project = project
	data.Autonomous = workflow.Autonomous(t, data.Project)
	if t.Autonomous != nil {
		data.Mode = "non"
		if *t.Autonomous {
			data.Mode = "oui"
		}
	}
	if t.PRNumber != 0 && strings.HasPrefix(t.PRURL, "https://") {
		data.PRLink = t.PRURL
	}
	_, data.Local = forge.For(data.Project.RemoteURL, "").(forge.Local)
	allWeights, err := st.AllWeights()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	wc, err := s.newWaitCtx(subs, allWeights, time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if data.Wait, err = wc.ticket(t, data.Project); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	runs, err := st.RunsByTicket(t.ID)
	if err == nil {
		var ms []store.CommandMeasure
		if ms, err = st.MeasuresByTicket(t.ID); err == nil {
			var names map[int64]string
			if names, err = s.subNames(); err == nil {
				data.Measures = measureRuns(runs, ms, names)
			}
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data.Status = ticketStatus(t)
	_, data.StatusClass = cardState(t, data.Wait)
	switch data.Wait.Reason {
	case "quota":
		data.Status = "⏳ quota atteint, reprise " + hour(data.Wait.Until)
	}

	working := ""
	if t.State == "running" {
		working = workflow.PartOf(t.Agent)
	}
	known := false
	for _, p := range sheetParts {
		known = known || p.key == part
	}
	if !known || t.Step == store.StepPropositions {
		part = defaultPart(t)
	}
	data.Part = part
	data.usage(store.ScreenFiche, part, t.ProjectID, t.ID)
	data.Path = ticketPath(t.ID)
	if part != "" {
		data.Path += "?partie=" + part
	}
	for _, p := range sheetParts {
		tab := tabView{Key: p.key, Title: p.title, On: p.key == part, Written: sections[p.key] != "", Working: p.key == working}
		if p.key == "design" && !tab.Written && !tab.Working && !t.TouchesUI && sections["spec"] != "" {
			tab.Note = "Sans objet : ce ticket ne touche pas l'interface."
		}
		data.Tabs = append(data.Tabs, tab)
	}
	data.Content = sections[part]
	if part != "" && part == working {
		data.Working = agentName(t.Agent)
	}
	data.UserFiles = engine.ListUserPieces(s.userPiecesDir(t.ID))
	files, shots := s.pieces(t.ID)
	switch part {
	case "design":
		data.Files = files
	case "recette":
		data.Shots = shots
		if data.Content != "" {
			v, err := st.LastVerdict(t.ID, "testeur")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			data.Verdict, data.VerdictOK = verdict(v)
		}
	}
	s.render(w, status, "ticket", data)
}

func (s *server) ticket(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.consult(r, t.ProjectID)
	s.renderTicket(w, http.StatusOK, t, r.URL.Query().Get("partie"), "")
}

func (s *server) ticketState(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Step  string `json:"step"`
		State string `json:"state"`
		Agent string `json:"agent"`
	}{t.Step, t.State, t.Agent})
}

// safePiece dit si un nom de pièce jointe est un simple nom de fichier visible.
func safePiece(name string) bool {
	return name != "" && name == filepath.Base(name) && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, `/\`)
}

// userPiecesDir est le dossier des pièces jointes par l'utilisateur à un ticket.
func (s *server) userPiecesDir(id int64) string {
	return filepath.Join(s.d.Engine.PiecesDir(id), engine.UserPiecesSub)
}

// piece sert une pièce du ticket écrite par un agent.
func (s *server) piece(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	servePiece(w, r, s.d.Engine.PiecesDir(t.ID))
}

// userPiece sert une pièce jointe par l'utilisateur à la création du ticket.
func (s *server) userPiece(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	servePiece(w, r, s.userPiecesDir(t.ID))
}

// capture sert la capture jointe à la proposition d'où vient le ticket. La base fait foi : un fichier laissé par un
// arrêt brutal n'est pas servi.
func (s *server) capture(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok || t.Capture == "" || r.PathValue("fichier") != t.Capture {
		http.NotFound(w, r)
		return
	}
	servePiece(w, r, filepath.Join(s.d.Engine.PiecesDir(t.ID), store.CaptureSub))
}

// servePiece sert un fichier de dir dans un bac à sable, sans pouvoir exécuter de script ni agir sur Newton.
func servePiece(w http.ResponseWriter, r *http.Request, dir string) {
	name := r.PathValue("fichier")
	if !safePiece(name) {
		http.NotFound(w, r)
		return
	}
	// Sans suivre de lien : un fichier ne doit pas pouvoir en faire servir un autre situé ailleurs.
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

type journalRun struct {
	store.Run
	Duration string
	Sub      string // nom de l'abonnement sur lequel l'exécution a tourné
	Note     string // « reprise de la session » ou « session neuve », d'après l'exécution précédente du même agent
}

type journalQA struct{ Agent, Text, Answer string }

type journalData struct {
	chrome
	Ticket  store.Ticket
	Project store.Project
	RunTable
	QA []journalQA
}

// RunTable est le tableau des exécutions et ses totaux, partagé par le journal d'un ticket et le Kanban.
type RunTable struct {
	Runs                                  []journalRun
	TotalDuration, TotalTokens, TotalCost string
}

// runRows prépare les lignes d'un tableau d'exécutions et ses totaux.
// subNames donne le nom de chaque abonnement. Une exécution qui suit une coupure de quota du même agent est une reprise de
// la session ; celle qui suit une reprise refusée repart en session neuve.
func runRows(runs []store.Run, subNames map[int64]string) RunTable {
	var t RunTable
	var ms, in, out int64
	var usd float64
	prev := map[string]string{} // dernier état de chaque agent
	for _, run := range runs {
		d := run.DurationMS
		if d == 0 && !run.EndedAt.IsZero() { // exécution coupée : le CLI n'a pas donné sa durée
			d = run.EndedAt.Sub(run.StartedAt).Milliseconds()
		}
		label := duration(d)
		if run.Status == "running" {
			label = "—"
		}
		note := ""
		switch prev[run.Agent] {
		case "quota":
			note = "reprise de la session"
		case "refused":
			note = "session neuve"
		}
		prev[run.Agent] = run.Status
		name := subNames[run.SubscriptionID]
		if name == "" {
			name = "#" + strconv.FormatInt(run.SubscriptionID, 10)
		}
		t.Runs = append(t.Runs, journalRun{Run: run, Duration: label, Sub: name, Note: note})
		ms += d
		in += run.InputTokens + run.CacheReadTokens + run.CacheCreationTokens
		out += run.OutputTokens
		usd += run.CostUSD
	}
	t.TotalDuration, t.TotalTokens, t.TotalCost = duration(ms), fmt.Sprintf("%d / %d", in, out), cost(usd)
	return t
}

// journal affiche le détail des exécutions d'un ticket et les questions posées.
func (s *server) journal(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.consult(r, t.ProjectID)
	st := s.d.Store
	project, err := st.Project(t.ProjectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	frame, err := s.projectFrame("Journal · "+t.Title, project, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	runs, err := st.RunsByTicket(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	names, err := s.subNames()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := journalData{chrome: frame, Ticket: t, Project: project}
	data.Path = ticketPath(t.ID) + "/journal"
	data.usage(store.ScreenJournal, "", t.ProjectID, t.ID)
	data.RunTable = runRows(runs, names)
	agentOf := map[int64]string{}
	for _, run := range runs {
		agentOf[run.ID] = run.Agent
	}
	answered, err := st.AnsweredQuestions(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for _, q := range answered {
		data.QA = append(data.QA, journalQA{Agent: agentOf[q.RunID], Text: q.Text, Answer: q.Answer})
	}
	if q, open, _ := st.OpenQuestion(t.ID); open {
		data.QA = append(data.QA, journalQA{Agent: agentOf[q.RunID], Text: q.Text})
	}
	s.render(w, http.StatusOK, "journal", data)
}

// ticketPath rend l'adresse de la fiche d'un ticket.
func ticketPath(id int64) string { return "/tickets/" + strconv.FormatInt(id, 10) }

// subNames donne le nom de chaque abonnement, par numéro.
func (s *server) subNames() (map[int64]string, error) {
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, sub := range subs {
		names[sub.ID] = sub.Name
	}
	return names, nil
}

// measureCell est une valeur d'une mesure : Unknown dit qu'elle n'a pas été relevée (jamais affichée comme zéro).
type measureCell struct {
	Text    string
	Unknown bool
}

// measureRow est une commande mesurée.
type measureRow struct {
	Start, Command string
	Duration       string
	Peak, CPU      measureCell
	Kills          measureCell
	KilledN        int // arrêts forcés ; 0 si aucun ou inconnu
}

// measureRun est le bloc d'une exécution : ses commandes mesurées dans l'ordre chronologique.
type measureRun struct {
	Agent, Started, Sub string
	Open                bool // le premier bloc est ouvert
	Rows                []measureRow
	Stops               int  // arrêts forcés de l'ensemble
	DurationOnly        bool // au moins une commande n'a que sa durée
}

// measureRuns groupe les mesures d'un ticket par exécution, dans l'ordre des exécutions.
func measureRuns(runs []store.Run, ms []store.CommandMeasure, subNames map[int64]string) []measureRun {
	by := map[int64][]store.CommandMeasure{}
	for _, m := range ms {
		by[m.RunID] = append(by[m.RunID], m)
	}
	var out []measureRun
	for _, run := range runs {
		name := subNames[run.SubscriptionID]
		if name == "" {
			name = "#" + strconv.FormatInt(run.SubscriptionID, 10)
		}
		mr := measureRun{Agent: agentName(run.Agent), Started: when(run.StartedAt), Sub: name, Open: len(out) == 0}
		for _, m := range by[run.ID] {
			row := measureRow{Start: m.StartedAt.Local().Format("15:04:05"), Command: m.Command, Duration: shortDuration(m.DurationMS)}
			unknown := measureCell{Text: "inconnu", Unknown: true}
			row.Peak, row.CPU, row.Kills = unknown, unknown, unknown
			if m.PeakBytes != nil {
				row.Peak = measureCell{Text: megabytes(*m.PeakBytes)}
			}
			if m.CPUMS != nil {
				row.CPU = measureCell{Text: shortDuration(*m.CPUMS)}
			}
			if m.OOMKills != nil {
				row.Kills = measureCell{Text: strconv.Itoa(*m.OOMKills)}
				row.KilledN = *m.OOMKills
				mr.Stops += *m.OOMKills
			}
			mr.DurationOnly = mr.DurationOnly || row.Peak.Unknown || row.CPU.Unknown || row.Kills.Unknown
			mr.Rows = append(mr.Rows, row)
		}
		out = append(out, mr)
	}
	return out
}
