package web

import (
	"encoding/json"
	"errors"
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

// passView is a pass of the displayed part.
type passView struct {
	Number  int
	At      time.Time
	Changes string // what its text holds: everything, or the changes since the previous pass
	Content string // Markdown, left empty for the current pass
}

func newPassView(p store.Pass) passView {
	v := passView{Number: p.Number, At: p.At, Changes: "complète", Content: p.Content}
	if p.Number > 1 {
		v.Changes = "changements depuis la passe " + strconv.Itoa(p.Number-1)
	}
	return v
}

// splitPasses separates the current pass, nil unless it follows older ones, from those, listed newest first.
func splitPasses(passes []store.Pass) (current *passView, old []passView) {
	for i := len(passes) - 1; i >= 0; i-- {
		v := newPassView(passes[i])
		switch {
		case !passes[i].Current:
			old = append(old, v)
		case len(passes) > 1:
			v.Content = ""
			current = &v
		}
	}
	return current, old
}

// tabView est un onglet de la fiche.
type tabView struct {
	Key, Title string
	On         bool   // partie affichée
	Written    bool   // la partie a un contenu
	Working    bool   // un agent y travaille en ce moment
	HasPasses  bool   // the part has passes to read, even if it has to be redone
	Step       bool   // part of the current step
	Note       string // précision au survol
}

// stepView is the line saying where the ticket stands while the part of its current step is empty.
type stepView struct {
	Part   string // title of the current part
	Agent  string // the agent working on it, "" if none does
	Status string // otherwise the status of the ticket
	Class  string // colour of the status, "" if it has none
	Shown  bool   // the current part is the displayed one: the line replaces its empty message
}

type ticketData struct {
	chrome
	Ticket      store.Ticket
	Project     store.Project
	Status      string // où en est le ticket, en clair
	StatusClass string
	Wait        waitView // pourquoi aucun agent ne prend le ticket, si c'est le cas
	Idle        idleView // set when the agent of the ticket only waits
	Autonomous  bool     // mode effectif
	Mode        string   // "oui", "non" ou "projet"
	Tabs        []tabView
	Step        *stepView  // nil when the current part is written, or when there is none
	Part        string     // partie affichée, vide au Backlog
	RequestOpen bool       // the original request is unfolded: there is no part to read
	Content     string     // son contenu, en Markdown
	Pass        *passView  // current pass of the displayed part, nil when it is its only one
	OldPasses   []passView // replaced or erased passes, newest first
	Working     string     // l'agent qui y travaille, s'il y en a un
	UserFiles   []string   // user attachments that are not images
	UserShots   []string   // user attachments that are images, shown as thumbnails
	Mockups     []mockup   // HTML pieces, read in place with the design
	Files       []string   // the other pieces that are not images, listed below the mockups
	Shots       []string   // images des pièces (captures), montrées avec la recette
	OtherShots  []string   // captures the recette does not cite, folded below Shots
	Pieces      pieceSet   // pieces the names written in the text of the parts link to
	Verdict     string
	VerdictOK   bool
	Action      actionView
	PRLink      string           // adresse de la PR, seulement si elle est en https
	Local       bool             // dépôt distant local : intégration sans plateforme
	Pull        *pullWait        // what the pull request waits for, nil while the header says enough
	Parent      *store.Ticket    // parent ticket, nil if none
	Source      *store.Ticket    // ticket whose reported defect gave this one, nil if none
	Findings    *findingsView    // defects reported outside the ticket, nil if none
	Window      *newTicketWindow // creation of a ticket from one of them, nil if none
	Unsent      *unsentText      // text of a refused form that is no longer shown
	Edit        *editView        // « Modifier la demande », nil unless the ticket is editable
	Gone        *goneEdit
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

// defaultPart picks the part the sheet opens on: the current step's one, or the recette once the ticket is past it.
func defaultPart(t store.Ticket) string {
	switch {
	case t.Step == "backlog", t.Step == store.StepPropositions:
		return ""
	case t.State == "validation" && t.Step == "specification":
		return gates[stopKind(t)].Part
	case t.State == "validation" && t.Step == "recette", stepRank[t.Step] > stepRank["recette"]:
		return "recette"
	}
	return workflow.PartOf(t.Agent)
}

// openingPart is the part the sheet opens on when none is asked for: the current step's one if it is written,
// else the last written one in the order of the tabs, else the current one.
func openingPart(current string, sections map[string]string) string {
	if current == "" || sections[current] != "" {
		return current
	}
	for i := len(sheetParts) - 1; i >= 0; i-- {
		if key := sheetParts[i].key; sections[key] != "" {
			return key
		}
	}
	return current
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

// isImage reports whether a piece is shown as an image.
func isImage(name string) bool { return imageExt[strings.ToLower(filepath.Ext(name))] }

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
		if isImage(e.Name()) {
			shots = append(shots, e.Name())
		} else {
			files = append(files, e.Name())
		}
	}
	return files, shots
}

// mockup is an HTML piece, shown in a frame.
type mockup struct {
	Name    string
	Version int64 // modification time: a rewritten file gets another address, so its frame is reloaded
}

// isHTML tells whether a piece is an HTML page, whatever the case of its extension.
func isHTML(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".html" || ext == ".htm"
}

// The sandbox of a piece. A page written by an agent may run its scripts, but stays in an opaque origin: never add
// allow-same-origin, allow-forms nor allow-popups.
const (
	sandboxAll     = "sandbox"
	sandboxScripts = "sandbox allow-scripts"
)

// splitMockups separates, among the pieces that are not images, the HTML ones from the others.
func (s *server) splitMockups(ticketID int64, files []string) (mockups []mockup, rest []string) {
	for _, name := range files {
		if !isHTML(name) {
			rest = append(rest, name)
			continue
		}
		m := mockup{Name: name}
		if info, err := os.Lstat(filepath.Join(s.d.Engine.PiecesDir(ticketID), name)); err == nil {
			m.Version = info.ModTime().UnixNano()
		}
		mockups = append(mockups, m)
	}
	return mockups, rest
}

// sheetState is what the request says about the sheet to render, apart from its ticket.
type sheetState struct {
	Part      string // tab asked for, "" for the default one
	Error     string // why the action was refused
	FromBoard bool   // the sheet was opened from the board
	Typed     typedText
	Refused   *refusedDefect // refused creation of a ticket from a defect
	// Unconfirmed is the defect whose « Traiter ici » was clicked without the confirmation it needs, 0 if none.
	Unconfirmed int64
	Edit        *refusedEdit // input of a refused save of the request
	Gone        *goneEdit    // the ticket left during the input of its request
	Lot         string       // result of a batch of defects, as the address gives it
}

func (s *server) renderTicket(w http.ResponseWriter, status int, t store.Ticket, state sheetState) {
	part := state.Part
	st := s.d.Store
	project, err := st.Project(t.ProjectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	frame, err := s.projectFrame(t.Title, project, state.Error)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sections, err := st.Sections(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	passes, err := st.Passes(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	subs, err := st.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The capture of the Auditor is shown from the database: it is hidden once its file has been removed, a week after
	// the ticket closed.
	if t.Capture != "" {
		info, err := os.Lstat(filepath.Join(s.d.Engine.PiecesDir(t.ID), store.CaptureSub, t.Capture))
		if err != nil || !info.Mode().IsRegular() {
			t.Capture = ""
		}
	}
	data := ticketData{chrome: frame, Ticket: t, Mode: "projet", Action: s.actionFor(t, sections, "")}
	data.Action.FromBoard, data.Action.Typed = state.FromBoard, state.Typed
	data.Unsent = data.Action.unsent()
	data.Project = project
	data.Autonomous = workflow.Autonomous(t, data.Project)
	if t.Autonomous != nil {
		data.Mode = "non"
		if *t.Autonomous {
			data.Mode = "oui"
		}
	}
	data.PRLink = prLink(t)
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
	if !data.Local && data.Wait.Reason == "" {
		data.Pull = pullWaitOf(t)
	}
	data.Idle = idleWarning(s.d.Engine.Sched(), t.ID)
	if t.Parent != 0 {
		parent, err := st.Ticket(t.Parent)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		data.Parent = &parent
	}
	switch source, err := st.SourceTicket(t.ID); {
	case err == nil:
		data.Source = &source
	case !errors.Is(err, store.ErrNotFound):
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data.Gone = state.Gone
	if t.Editable() && state.Gone == nil {
		if data.Edit, err = s.editView(t, data.Parent); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if state.Edit != nil {
			data.Edit.refill(*state.Edit)
		}
	}
	// The live update must not replace a refused input.
	data.Keep = data.Keep || state.Gone != nil || state.Edit != nil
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
	current := defaultPart(t)
	if !known || t.Step == store.StepPropositions {
		part = openingPart(current, sections)
	}
	data.Part = part
	written := false
	for _, p := range sheetParts {
		written = written || sections[p.key] != ""
	}
	// Only the default opening unfolds it: the live update asks for the displayed part and keeps what the user did.
	data.RequestOpen = part == "" || (!known && !written)
	data.usage(store.ScreenFiche, part, t.ProjectID, t.ID)
	data.Path = boardSheetPath(t.ID, state.FromBoard)
	if part != "" {
		data.Path = ticketPath(t.ID) + "?partie=" + part
		if state.FromBoard {
			data.Path += "&de=" + boardOrigin
		}
	}
	if current != "" && sections[current] == "" {
		data.Step = &stepView{Shown: part == current}
		for _, p := range sheetParts {
			if p.key == current {
				data.Step.Part = p.title
			}
		}
		switch {
		case current == working:
			data.Step.Agent = agentName(t.Agent)
		case data.Status == "en attente":
			data.Step.Status = "pas encore commencée"
		default:
			data.Step.Status, data.Step.Class = data.Status, data.StatusClass
		}
	}
	// Past the recette, current only picks the part to open: no step tab is in progress any more.
	stepMarked := stepRank[t.Step] <= stepRank["recette"]
	for _, p := range sheetParts {
		tab := tabView{Key: p.key, Title: p.title, On: p.key == part, Written: sections[p.key] != "", Working: p.key == working,
			HasPasses: len(passes[p.key]) > 0, Step: stepMarked && p.key == current}
		if p.key == "design" && !tab.Written && !tab.Working && !t.TouchesUI && sections["spec"] != "" {
			tab.Note = "Sans objet : ce ticket ne touche pas l'interface."
		}
		if tab.Step && tab.Note == "" {
			tab.Note = "Étape en cours"
		}
		data.Tabs = append(data.Tabs, tab)
	}
	if data.Findings, err = s.findings(t, passes, part, state.FromBoard, state.Unconfirmed, state.Lot); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The live update must not take away the confirmation asked for, nor its message.
	data.Keep = data.Keep || state.Unconfirmed != 0
	if data.Findings != nil {
		// The live update reads this address again: the result of a batch stays, with its tickets up to date.
		if res := data.Findings.Result; res != nil {
			separator := "?"
			if strings.Contains(data.Path, "?") {
				separator = "&"
			}
			data.Path += separator + "lot=" + res.Lot
		}
		if data.Window, err = s.defectTicketWindow(project, t, part, state.FromBoard, state.Refused); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		data.Keep = data.Keep || state.Refused != nil // the refused window keeps what was typed
	}
	data.Content = sections[part]
	data.Pass, data.OldPasses = splitPasses(passes[part])
	if part != "" && part == working {
		data.Working = agentName(t.Agent)
	}
	for _, name := range engine.ListUserPieces(s.userPiecesDir(t.ID)) {
		if isImage(name) {
			data.UserShots = append(data.UserShots, name)
		} else {
			data.UserFiles = append(data.UserFiles, name)
		}
	}
	files, shots := s.pieces(t.ID)
	data.Pieces = newPieceSet(t.ID, files, shots)
	switch part {
	case "design":
		data.Mockups, data.Files = s.splitMockups(t.ID, files)
	case "recette":
		data.Shots, data.OtherShots = splitShots(data.Content, shots)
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
	q := r.URL.Query()
	s.renderTicket(w, http.StatusOK, t, sheetState{Part: q.Get("partie"), FromBoard: q.Get("de") == boardOrigin,
		Lot: q.Get("lot")})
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
	// The only answers Newton frames: the sheet shows the mockups in an <iframe>. Their own sandbox still applies.
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	policy := sandboxAll
	if isHTML(r.PathValue("fichier")) {
		policy = sandboxScripts
	}
	servePiece(w, r, s.d.Engine.PiecesDir(t.ID), policy)
}

// userPiece sert une pièce jointe par l'utilisateur à la création du ticket.
func (s *server) userPiece(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	servePiece(w, r, s.userPiecesDir(t.ID), sandboxAll)
}

// capture sert la capture jointe à la proposition d'où vient le ticket. La base fait foi : un fichier laissé par un
// arrêt brutal n'est pas servi.
func (s *server) capture(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok || t.Capture == "" || r.PathValue("fichier") != t.Capture {
		http.NotFound(w, r)
		return
	}
	servePiece(w, r, filepath.Join(s.d.Engine.PiecesDir(t.ID), store.CaptureSub), sandboxAll)
}

// servePiece serves a file of dir under the given sandbox policy, so that it cannot act on Newton.
func servePiece(w http.ResponseWriter, r *http.Request, dir, policy string) {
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
	w.Header().Set("Content-Security-Policy", policy)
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
	Events []eventView // technical events of the ticket, oldest first
	QA     []journalQA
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
	var unknown, minimum int64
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
		switch run.CostKind {
		case store.CostUnknown:
			unknown++
		case store.CostMinimum:
			minimum++
		}
	}
	t.TotalDuration, t.TotalTokens, t.TotalCost = duration(ms), fmt.Sprintf("%d / %d", in, out), totalCost(usd, int64(len(runs)), unknown, minimum)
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
	events, err := st.EventsByTicket(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	tokens, err := st.SubscriptionTokens()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for _, e := range events {
		data.Events = append(data.Events, eventViewOf(e.At, e.Kind, e.Message, tokens))
	}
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
	open, err := st.OpenQuestions(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for _, q := range open {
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
