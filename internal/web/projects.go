package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/subpick"
	"newton/internal/testmode"
)

// home envoie vers « À traiter » s'il y a quelque chose à traiter, sinon vers « Projets ».
func (s *server) home(w http.ResponseWriter, r *http.Request) {
	items, err := s.pending()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(items) > 0 {
		http.Redirect(w, r, "/a-traiter", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/projets", http.StatusFound)
}

// version donne le compteur de changements de la base : les pages ouvertes le lisent pour se mettre à jour.
func (s *server) version(w http.ResponseWriter, _ *http.Request) {
	v, err := s.changes()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	st, err := s.updateStatus()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(struct {
		V       int64  `json:"v"`
		Commit  string `json:"commit"`
		Maj     bool   `json:"maj"`
		Control bool   `json:"controle"`
	}{v, s.d.Version, updating(st), s.controlling()})
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil
}

// boardSteps sont les colonnes du Kanban, dans l'ordre.
var boardSteps = []string{"backlog", "specification", "developpement", "revue", "recette", "integration", "termine"}

// needsAgent dit si un ticket attend qu'un agent le prenne.
func needsAgent(t store.Ticket) bool {
	return t.State == "idle" && !t.Paused && !t.WaitsParent && t.Step != store.StepPropositions && stepRank[t.Step] < stepRank["integration"]
}

// cardState donne l'état court d'un ticket sur sa carte, et la classe qui le colore.
func cardState(t store.Ticket, wait waitView) (label, class string) {
	switch kind := pendingKind(t); {
	case kind == "proposition":
		return "À valider ou rejeter", "proposition"
	case t.State == "running" && t.Step == "integration":
		return "● intégration", "run"
	case t.State == "running":
		return "● " + agentName(t.Agent), "run"
	case kind == "cifiles":
		return "⏸ fichiers de CI", "wait"
	case kind == "question" && t.OpenQuestions > 1:
		return "? " + severalQuestions(t.OpenQuestions), "wait"
	case kind == "question":
		return "? question", "wait"
	case kind == "maquette":
		return "⏸ maquette à valider", "wait"
	case kind == "architecture":
		return "⏸ architecture à valider", "wait"
	case kind == "spec":
		return "⏸ spec à valider", "wait"
	case kind == "recette":
		return "⏸ recette à valider", "wait"
	case kind == "arrete" || kind == "nocommit":
		return "✕ arrêté", "stop"
	case t.WaitsParent:
		return wait.Label, wait.Class // says « en pause » too
	case t.Paused && t.Step != "termine":
		return "en pause", "muted"
	case wait.blocked() && wait.Label != "":
		return wait.Label, wait.Class
	case t.Step == "integration" && t.State == "ci" && t.PRReady == "":
		return "⏳ CI en cours", "run"
	case t.Step == "integration" && t.State == "ci" && t.AutoMergeRefusal == "":
		return "⏳ fusion par GitHub", "run"
	case t.Step == "integration" && t.State == "ci":
		return "⏸ à fusionner à la main", "wait"
	case t.Step == "integration" && t.State == "idle":
		return "→ intégration", "muted"
	case t.Step == "termine":
		return "✓ fusionné", "run"
	}
	return "", ""
}

type overviewRow struct {
	Project  store.Project
	Counts   []int // un nombre par colonne, de Backlog à Intégration
	Now      string
	NowClass string
}

type overviewData struct {
	chrome
	Machine pointsView
	Warning string
	Rows    []overviewRow
	Form    projectForm
}

type projectForm struct{ Name, RemoteURL string }

// renderOverview affiche la vue d'ensemble : une ligne par projet.
func (s *server) renderOverview(w http.ResponseWriter, status int, errMsg string, form projectForm) {
	st := s.d.Store
	frame, items, err := s.frame("Projets", "projets", errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := overviewData{chrome: frame, Form: form}
	data.Path = "/projets"
	data.usage(store.ScreenProjets, "", 0, 0)
	subs, err := st.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(subs) == 0 {
		data.Warning = "Aucun abonnement configuré : les agents ne peuvent pas démarrer."
	}
	wc, err := s.loadWaits()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	projects, err := st.Projects()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data.Machine = pointsOf(wc.sched, wc.names, time.Now())
	// One read for both: the bar and the block of this page never disagree.
	data.Points = data.Machine
	cmdWaiting := map[int64]int{}
	for _, c := range wc.sched.Queue {
		cmdWaiting[c.ProjectID]++
	}
	waitingUser := map[int64]int{}
	for _, it := range items {
		waitingUser[it.Project.ID]++
	}
	for _, p := range projects {
		tickets, err := st.TicketsByProject(p.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		row := overviewRow{Project: p, Counts: make([]int, len(boardSteps)-1), Now: "—", NowClass: "muted"}
		running, queued, scarce, held := 0, 0, 0, 0
		var scarceW waitView
		for _, t := range tickets {
			if t.Step == store.StepPropositions {
				continue // ni colonne, ni place : elle n'est comptée que dans ce qui est à traiter
			}
			if i := stepRank[t.Step]; i < len(row.Counts) {
				row.Counts[i]++
			}
			if t.State == "running" {
				running++
			}
			if needsAgent(t) {
				queued++
				tw, err := wc.ticket(t, p)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				if tw.Reason == "scarce" {
					scarce++
					scarceW = tw
				}
				if tw.Reason == "agents" {
					held++
				}
			}
		}
		pw := wc.project(p)
		switch n := waitingUser[p.ID]; {
		case running == 1:
			row.Now, row.NowClass = "● 1 agent actif", "run"
		case running > 1:
			row.Now, row.NowClass = fmt.Sprintf("● %d agents actifs", running), "run"
		case pw.blocked() && queued > 0 && (pw.Reason == "quota"):
			row.Now, row.NowClass = pw.Label, pw.Class
		case pw.blocked() && queued > 0:
			row.Now, row.NowClass = fmt.Sprintf("%s (%d en attente)", pw.Label, queued), "stop"
		case scarce > 0:
			row.Now, row.NowClass = scarceW.Label, scarceW.Class
		case held > 0:
			row.Now, row.NowClass = "en attente d'un agent libre", "points"
		case n > 0:
			row.Now, row.NowClass = fmt.Sprintf("%d à traiter", n), "wait"
		}
		if n := cmdWaiting[p.ID]; n > 0 {
			text := plural(n, "commande en attente", "commandes en attente")
			if row.Now == "—" {
				row.Now, row.NowClass = text, "points"
			} else {
				row.Now += " · " + text
			}
		}
		data.Rows = append(data.Rows, row)
	}
	s.render(w, status, "projets", data)
}

func (s *server) overview(w http.ResponseWriter, _ *http.Request) {
	s.renderOverview(w, http.StatusOK, "", projectForm{})
}

func (s *server) addProject(w http.ResponseWriter, r *http.Request) {
	form := projectForm{Name: strings.TrimSpace(r.FormValue("name")), RemoteURL: strings.TrimSpace(r.FormValue("remote_url"))}
	refuse := func(msg string) { s.renderOverview(w, http.StatusUnprocessableEntity, msg, form) }
	if !projectName.MatchString(form.Name) {
		refuse("Nom de projet invalide : minuscules, chiffres et tirets, 40 caractères au plus.")
		return
	}
	if form.RemoteURL == "" {
		refuse("L'adresse du dépôt est obligatoire.")
		return
	}
	if s.d.Test && !filepath.IsAbs(form.RemoteURL) && !strings.HasPrefix(form.RemoteURL, "file://") {
		refuse("L'instance de test n'accepte que des dépôts locaux (chemin absolu ou file://) : rien n'est poussé ailleurs.")
		return
	}
	dir := filepath.Join(s.d.DataDir, "repos", form.Name)
	// Vérifié avant de cloner : le dossier d'un projet existant ne doit jamais être touché.
	if _, err := os.Stat(dir); err == nil {
		refuse("Un projet porte déjà ce nom.")
		return
	}
	// Jugé sur le dépôt donné : l'instance de test en remplace l'adresse par celle de sa copie.
	newton := s.d.IsNewton != nil && s.d.IsNewton(r.Context(), form.RemoteURL)
	if s.d.Test {
		// L'instance de test pousse dans une copie gardée dans ses données, jamais dans le dépôt donné.
		mirror := filepath.Join(s.d.DataDir, "mirrors", form.Name+".git")
		if err := s.d.Mirror(r.Context(), form.RemoteURL, mirror); err != nil {
			refuse("Copie du dépôt impossible : " + err.Error())
			return
		}
		form.RemoteURL = mirror
	}
	branch, err := s.d.Clone(r.Context(), form.RemoteURL, dir)
	if err != nil {
		refuse("Clone impossible : " + err.Error())
		return
	}
	p, err := s.d.Store.CreateProject(form.Name, form.RemoteURL, branch)
	if err != nil {
		os.RemoveAll(dir)
		msg := "Création du projet impossible : " + err.Error()
		if errors.Is(err, store.ErrDuplicate) {
			msg = "Un projet porte déjà ce nom."
		}
		refuse(msg)
		return
	}
	if newton {
		s.markNewton(p)
	}
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10), http.StatusSeeOther)
}

// markNewton note que le projet ajouté est celui de Newton. L'instance de test y crée alors une proposition
// d'exemple. Le projet est déjà créé : un échec est seulement journalisé.
func (s *server) markNewton(p store.Project) {
	if err := s.d.Store.SetNewton(p.ID, true); err != nil {
		s.log.Error("reconnaissance du projet Newton", "erreur", err)
		return
	}
	if s.d.Test {
		if err := testmode.ExampleProposal(s.d.Store, p.ID); err != nil {
			s.log.Error("proposition d'exemple", "erreur", err)
		}
	}
}

type boardCard struct {
	Ticket       store.Ticket
	State, Class string
	Icon, Hint   string // icône ⏳ du coin : une attente de points ou d'agent, et son détail au survol
	PRLink       string // set at integration only: the card then holds a second link
}

type boardColumn struct {
	Step  string
	Cards []boardCard
	Count int // nombre de tickets de l'étape, cartes masquées comprises
}

type ticketForm struct {
	Kind, Title, Description, Error string
	// Autonomous is the state of the « Autonome » box; AutonomousDefault is the project's mode when the page was
	// loaded, "0" or "1", sent back in a hidden field. Empty, the board takes the project's current mode for both.
	Autonomous        bool
	AutonomousDefault string
	Parent            int64 // chosen parent ticket, 0 for none
	Prio              bool  // PRIO tag asked at creation
}

// newTicketWindow is what the « Nouveau ticket » window shows, on the board and on a sheet.
type newTicketWindow struct {
	Action  string // address the window is sent to; empty on a sheet until a defect is chosen
	Form    ticketForm
	Parents []parentOption // tickets offered as parent
	Rows    int            // height of the description
	// Bornes des pièces jointes, dites dans la modale et lues par son script.
	AttachLimits, AttachAccept, AttachExt string
	MaxFiles, MaxSize                     int
	Defect                                *defectWindow // nil on the board
}

// defectWindow is what the window of a sheet adds: where the defect comes from and where to go back.
type defectWindow struct {
	TicketID  int64
	PartTitle string // part which reported the defect, empty until one is chosen
	Tab       string // tab of the sheet, to come back to it
	FromBoard bool
	Opener    string // button the focus returns to when a refused window is closed
	Reread    bool   // its ticket is not the one shown: closing the window reads the page again
}

// newWindow is the window of a project. An untouched form takes the project's autonomous mode.
func newWindow(p store.Project, tickets []store.Ticket, form ticketForm) newTicketWindow {
	if form.AutonomousDefault == "" {
		form.Autonomous, form.AutonomousDefault = p.Autonomous, "0"
		if p.Autonomous {
			form.AutonomousDefault = "1"
		}
	}
	return newTicketWindow{Form: form, Parents: parentOptions(tickets), AttachLimits: attachLimits(),
		AttachAccept: attachAccept(), AttachExt: strings.Join(attachExtList(), ","),
		MaxFiles: maxAttachments, MaxSize: maxAttachmentSize}
}

// parentOption is a ticket offered as parent in the creation and edit windows.
type parentOption struct {
	ID    int64
	Label string
}

// parentOptions lists the tickets of a project that can be a parent, the most recent first.
func parentOptions(tickets []store.Ticket) []parentOption {
	var out []parentOption
	for _, t := range tickets {
		if t.CanBeParent() {
			out = append(out, newParentOption(t, label(stepLabels, t.Step)))
		}
	}
	sortParents(out)
	return out
}

func newParentOption(t store.Ticket, state string) parentOption {
	return parentOption{ID: t.ID, Label: fmt.Sprintf("#%d · %s (%s)", t.ID, t.Title, state)}
}

// sortParents puts the most recent first.
func sortParents(l []parentOption) {
	slices.SortFunc(l, func(a, b parentOption) int { return cmp.Compare(b.ID, a.ID) })
}

const badParentMsg = "Le ticket n'a pas été créé : le ticket parent choisi n'est plus disponible (terminé, annulé ou introuvable). Choisis-en un autre ou « Aucun »."

type boardData struct {
	chrome
	Project store.Project
	Columns []boardColumn
	Window  newTicketWindow
	Total   int
	// ScoutRuns : exécutions de l'Éclaireur, sans ticket ; vide s'il n'y en a pas.
	ScoutRuns RunTable
	// Audit : le bloc « Audit », nil hors du projet Newton. AuditRuns : les exécutions de l'Auditeur.
	Audit     *auditView
	AuditRuns RunTable
	// LastAudit and PastAudits split the rows of AuditRuns: the most recent audit, then the older ones, most
	// recent first. AuditRuns keeps every row and the totals.
	LastAudit  auditGroup
	PastAudits []auditGroup

	Weights     []weightRow // poids des abonnements pour ce projet
	WeightsNote string      // « Poids enregistrés. »
	WeightsOpen bool        // le panneau reste ouvert (message ou refus)
	WeightsSum  string      // résumé du panneau fermé : « perso 3, pro 5 »

}

// weightRow est une ligne du panneau des poids : un abonnement, son état pour ce projet et son poids.
type weightRow struct {
	Sub    store.Subscription
	State  string // "ok", "scarce", "exhausted", "forbidden" ou "expired"
	Weight string // valeur du champ : le poids enregistré, ou la saisie refusée
	// Pour l'état "scarce" : les fenêtres en rareté, et le projet plus fort qui garde les tokens restants (vide s'il ne bloque pas ce projet).
	Windows       string
	Blocker       string
	BlockerWeight int
}

// weightRows décrit l'état de chaque abonnement pour un projet. typed remplace les valeurs enregistrées après un refus.
func weightRows(subs []store.Subscription, weights map[int64]int, typed map[int64]string, wc waitCtx) []weightRow {
	now := wc.now
	rows := make([]weightRow, len(subs))
	for i, sub := range subs {
		sub.Token = ""
		row := weightRow{Sub: sub, Weight: strconv.Itoa(weights[sub.ID])}
		if v, ok := typed[sub.ID]; ok {
			row.Weight = v
		}
		switch {
		case subpick.Expired(sub.ExpiresOn, now):
			row.State = "expired"
		case subpick.Exhausted(sub, now):
			row.State = "exhausted"
		case weights[sub.ID] == 0:
			row.State = "forbidden"
		case subpick.Scarce(sub, now).Any():
			row.State = "scarce"
			row.Windows = scarceWindows(subpick.Scarce(sub, now))
			if subpick.Blocked(sub, weights[sub.ID], wc.claims, now) {
				c := wc.claims[sub.ID]
				row.Blocker, row.BlockerWeight = wc.names[c.Project], c.Weight
			}
		default:
			row.State = "ok"
		}
		rows[i] = row
	}
	return rows
}

// renderBoard affiche le Kanban d'un projet.
func (s *server) renderBoard(w http.ResponseWriter, status int, p store.Project, errMsg string, form ticketForm) {
	s.renderBoardWith(w, status, p, errMsg, form, nil, "", nil)
}

// renderBoardWith affiche le Kanban avec, en plus, les poids saisis puis refusés (typed) ou un message de succès.
func (s *server) renderBoardWith(w http.ResponseWriter, status int, p store.Project, errMsg string, form ticketForm, typed map[int64]string, note string, done *confirmation) {
	frame, err := s.projectFrame(p.Name, p, errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	frame.Keep = frame.Keep || form.Error != "" // la modale refusée garde sa saisie
	frame.Done = done
	tickets, err := s.d.Store.TicketsByProject(p.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	allWeights, err := s.d.Store.AllWeights()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	wc, err := s.newWaitCtx(subs, allWeights, time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	scoutRuns, err := s.d.Store.RunsByProject(p.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := boardData{chrome: frame, Project: p, Window: newWindow(p, tickets, form), Total: len(tickets)}
	data.Window.Action, data.Window.Rows = "/projets/"+strconv.FormatInt(p.ID, 10)+"/tickets", 5
	data.Weights = weightRows(subs, wc.weights[p.ID], typed, wc)
	data.WeightsNote = note
	data.WeightsOpen = len(typed) > 0 || note != ""
	var sum []string
	for _, r := range data.Weights {
		sum = append(sum, r.Sub.Name+" "+strconv.Itoa(wc.weights[p.ID][r.Sub.ID]))
	}
	data.WeightsSum = strings.Join(sum, ", ")
	data.Path = "/projets/" + strconv.FormatInt(p.ID, 10)
	data.usage(store.ScreenKanban, "", p.ID, 0)
	if p.IsNewton {
		if data.Audit, err = s.auditBlock(p, wc); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if len(scoutRuns) > 0 {
		names, err := s.subNames()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		passes, err := s.d.Store.AuditRuns(p.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var scouts, audits []store.Run
		for _, r := range scoutRuns {
			if r.Agent == "auditeur" {
				audits = append(audits, r)
			} else {
				scouts = append(scouts, r)
			}
		}
		if len(scouts) > 0 {
			data.ScoutRuns = runRows(scouts, names)
		}
		if len(audits) > 0 {
			data.AuditRuns = runRows(audits, names)
			// La passe remplace la note de reprise : une passe coupée repart d'une session neuve.
			for i, r := range data.AuditRuns.Runs {
				data.AuditRuns.Runs[i].Note = ""
				if ar, ok := passes[r.ID]; ok {
					data.AuditRuns.Runs[i].Note = fmt.Sprintf("Audit %d · %s", ar.Audit, stepLabel(ar.Pass))
					if ar.SelectionOnly {
						data.AuditRuns.Runs[i].Note = "Sélection seule"
					}
				}
			}
			if groups := auditGroups(data.AuditRuns.Runs, passes); len(groups) > 0 {
				data.LastAudit, data.PastAudits = groups[0], groups[1:]
			}
		}
	}
	steps := boardSteps
	if p.IsNewton {
		steps = append([]string{store.StepPropositions}, boardSteps...)
	}
	for _, step := range steps {
		var inStep []store.Ticket
		for _, t := range tickets {
			if t.Step == step {
				inStep = append(inStep, t)
			}
		}
		col := boardColumn{Step: step, Count: len(inStep)}
		if step == "termine" {
			sortDone(inStep)
			inStep = inStep[:min(len(inStep), maxDone)]
		}
		for _, t := range inStep {
			tw, err := wc.ticket(t, p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			label, class := cardState(t, tw)
			card := boardCard{Ticket: t, State: label, Class: class, Icon: tw.Icon, Hint: tw.Hint}
			if t.Step == "integration" {
				card.PRLink = prLink(t)
			}
			col.Cards = append(col.Cards, card)
		}
		data.Columns = append(data.Columns, col)
	}
	s.render(w, status, "kanban", data)
}

// auditGroup holds the runs of one audit of the Auditeur, the oldest first.
type auditGroup struct {
	Audit int64  // 0 if no run of the group belongs to an audit
	Title string // « Audit N » or « Sélection seule »
	Runs  []journalRun
}

// auditGroups splits the runs of the Auditeur, given oldest first, by audit, the most recent audit first. Only one
// audit is open at a time, so their numbers follow the order in which they were started. A run without an audit (just
// created, not linked yet) stays with the run before it, or with the first audit if it comes first: no run is lost
// and no extra audit is counted.
func auditGroups(runs []journalRun, passes map[int64]store.AuditRun) []auditGroup {
	var groups []auditGroup
	var orphans []journalRun // runs without an audit seen before the first audit
	index := map[int64]int{} // audit number to position in groups
	at := -1                 // group of the previous run
	for _, r := range runs {
		ar, ok := passes[r.ID]
		if !ok {
			if at < 0 {
				orphans = append(orphans, r)
			} else {
				groups[at].Runs = append(groups[at].Runs, r)
			}
			continue
		}
		i, seen := index[ar.Audit]
		if !seen {
			g := auditGroup{Audit: ar.Audit, Title: fmt.Sprintf("Audit %d", ar.Audit)}
			if ar.SelectionOnly {
				g.Title = "Sélection seule"
			}
			if len(groups) == 0 {
				g.Runs, orphans = orphans, nil
			}
			i = len(groups)
			index[ar.Audit] = i
			groups = append(groups, g)
		}
		at = i
		groups[at].Runs = append(groups[at].Runs, r)
	}
	if len(orphans) > 0 {
		groups = append(groups, auditGroup{Runs: orphans})
	}
	slices.Reverse(groups)
	return groups
}

// maxDone is the number of cards of the « Terminé » column. Older tickets are only in the list of finished tickets.
const maxDone = 10

// sortDone sorts finished tickets in place, the most recently merged first. An unknown merge date (0) comes after
// the known ones, and those tickets are ordered by the date of their PR. On a tie, the highest number comes first.
func sortDone(tickets []store.Ticket) {
	slices.SortFunc(tickets, func(a, b store.Ticket) int {
		c := cmp.Compare(b.MergedAt, a.MergedAt)
		if c == 0 && a.MergedAt == 0 {
			c = cmp.Compare(b.CISince, a.CISince)
		}
		return cmp.Or(c, cmp.Compare(b.ID, a.ID))
	})
}

// doneData feeds the list of the finished tickets of a project.
type doneData struct {
	chrome
	Project store.Project
	Tickets []store.Ticket
}

// doneList shows every finished ticket of a project, in the order of the « Terminé » column. The page is not one of
// the screens of the usage measures: it records none.
func (s *server) doneList(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.consult(r, p.ID)
	frame, err := s.projectFrame("Tickets terminés · "+p.Name, p, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	tickets, err := s.d.Store.TicketsByProject(p.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := doneData{chrome: frame, Project: p}
	data.Path = "/projets/" + strconv.FormatInt(p.ID, 10) + "/termines"
	for _, t := range tickets {
		if t.Step == "termine" {
			data.Tickets = append(data.Tickets, t)
		}
	}
	sortDone(data.Tickets)
	s.render(w, http.StatusOK, "termines", data)
}

// loadProject renvoie le projet désigné par la requête.
func (s *server) loadProject(r *http.Request) (store.Project, bool) {
	id, ok := pathID(r)
	if !ok {
		return store.Project{}, false
	}
	p, err := s.d.Store.Project(id)
	return p, err == nil
}

func (s *server) board(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	note := ""
	if r.URL.Query().Get("poids") == "ok" {
		note = "Poids enregistrés. Ils s'appliqueront au prochain lancement."
	}
	s.consult(r, p.ID)
	s.renderBoardWith(w, http.StatusOK, p, "", ticketForm{}, nil, note, s.confirmationOf(r, p))
}

// projectWeights règle le poids de chaque abonnement pour un projet : tout est enregistré, ou rien.
func (s *server) projectWeights(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	typed := map[int64]string{}
	values := map[int64]int{}
	bad := ""
	for _, sub := range subs {
		raw := strings.TrimSpace(r.FormValue("w-" + strconv.FormatInt(sub.ID, 10)))
		typed[sub.ID] = raw
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 5 {
			if bad == "" {
				bad = "Poids de « " + sub.Name + " » : « " + raw + " » n'est pas valable. Entre un nombre entier de 0 à 5. Aucun poids n'a été modifié."
			}
			continue
		}
		values[sub.ID] = n
	}
	if bad != "" {
		s.renderBoardWith(w, http.StatusUnprocessableEntity, p, bad, ticketForm{}, typed, "", nil)
		return
	}
	if err := s.d.Store.SetWeights(p.ID, values); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderBoardWith(w, http.StatusUnprocessableEntity, p, err.Error()+" Aucun poids n'a été modifié.", ticketForm{}, typed, "", nil)
		return
	}
	s.d.Engine.Wake() // des tickets attendaient peut-être un abonnement
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10)+"?poids=ok#poids", http.StatusSeeOther)
}

func (s *server) addTicket(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	create := func(parent int64, prio bool, kind, title, description string, autonomous *bool) (store.Ticket, error) {
		if prio {
			return s.d.Store.CreatePrioTicket(p.ID, parent, kind, title, description, autonomous)
		}
		return s.d.Store.CreateChildTicketWithMode(p.ID, parent, kind, title, description, autonomous)
	}
	t, ok := s.newTicket(w, r, create, func(form ticketForm) {
		s.renderBoard(w, http.StatusUnprocessableEntity, p, "", form)
	})
	if ok {
		http.Redirect(w, r, boardDonePath(t, "creer"), http.StatusSeeOther)
	}
}

// createTicketFunc writes the ticket of a checked « Nouveau ticket » window.
type createTicketFunc func(parent int64, prio bool, kind, title, description string, autonomous *bool) (store.Ticket, error)

// newTicket reads a sent « Nouveau ticket » window, checks it, creates the ticket with its attachments and wakes the
// engine. A refusal is shown by refused, which has then answered: newTicket returns false.
func (s *server) newTicket(w http.ResponseWriter, r *http.Request, create createTicketFunc,
	refused func(form ticketForm)) (store.Ticket, bool) {
	var none store.Ticket
	files, unreadable, done := readRequest(w, r)
	defer done()
	form := ticketForm{Kind: r.FormValue("kind"), Title: strings.TrimSpace(r.FormValue("title")),
		Description: strings.TrimSpace(r.FormValue("description")), Prio: r.FormValue("prio") != ""}
	// The ticket gets its own mode only when the box was changed from what the project showed.
	box, shown := r.FormValue("autonome"), r.FormValue("autonome_defaut")
	knownShown := shown == "0" || shown == "1"
	validMode := (box == "" || box == "1") && (shown == "" || knownShown)
	var autonomous *bool
	if knownShown {
		// An invalid box is not shown back: it takes the project's mode again.
		form.AutonomousDefault, form.Autonomous = shown, shown == "1"
		if validMode {
			on := box == "1"
			form.Autonomous = on
			if on != (shown == "1") {
				autonomous = &on
			}
		}
	}
	parent, parentOK := parseParent(r.FormValue("parent"))
	form.Parent = parent
	refuse := func(msg string) {
		if len(files) > 0 {
			msg += " Choisis de nouveau les fichiers à joindre."
		}
		form.Error = msg
		refused(form)
	}
	if unreadable != "" {
		refuse(unreadable)
		return none, false
	}
	names, msg := checkAttachments(files)
	switch {
	case !validKind(form.Kind):
		refuse(badKindMsg)
		return none, false
	case !validMode:
		refuse("Mode autonome invalide.")
		return none, false
	case textError(form.Title, form.Description) != "":
		refuse(textError(form.Title, form.Description))
		return none, false
	case msg != "":
		refuse(msg)
		return none, false
	case !parentOK:
		refuse(badParentMsg)
		return none, false
	}
	// Les fichiers sont d'abord écrits dans un dossier provisoire, sur le même disque que le dossier final.
	stage := ""
	if len(files) > 0 {
		var err error
		if stage, err = s.stagePieces(func(dir string) error { return stageAttachments(files, names, dir) }); err != nil {
			refuse(unsavedFiles(err))
			return none, false
		}
	}
	t, err := create(form.Parent, form.Prio, form.Kind, form.Title, form.Description, autonomous)
	if err != nil {
		if stage != "" {
			os.RemoveAll(stage)
		}
		if errors.Is(err, store.ErrBadParent) {
			form.Parent = 0
			refuse(badParentMsg)
			return none, false
		}
		refuse(err.Error())
		return none, false
	}
	if stage != "" {
		dir := s.d.Engine.PiecesDir(t.ID)
		err := os.MkdirAll(dir, 0o755)
		if err == nil {
			err = os.Rename(stage, filepath.Join(dir, engine.UserPiecesSub))
		}
		if err != nil {
			os.RemoveAll(stage)
			s.d.Engine.Cancel(r.Context(), t.ID) // le ticket n'a pas ses pièces : il est annulé, rien ne part
			refuse(unsavedFiles(err))
			return none, false
		}
	}
	s.d.Engine.Wake() // le ticket part tout seul, selon les priorités et les limites
	return t, true
}

func (s *server) projectAutonomous(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	on, valid := onOff(r.FormValue("on"))
	if !valid {
		s.renderBoard(w, http.StatusUnprocessableEntity, p, "Valeur invalide.", ticketForm{})
		return
	}
	if err := s.d.Engine.SetProjectAutonomous(p.ID, on); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderBoard(w, http.StatusUnprocessableEntity, p, err.Error(), ticketForm{})
		return
	}
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10), http.StatusSeeOther)
}

// mergeMethod règle la méthode de fusion des PR d'un projet.
func (s *server) mergeMethod(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	method := r.FormValue("methode")
	if !slices.Contains(store.MergeMethods, method) {
		s.renderBoard(w, http.StatusUnprocessableEntity, p, "Méthode de fusion inconnue : squash, merge ou rebase.", ticketForm{})
		return
	}
	if err := s.d.Engine.SetMergeMethod(p.ID, method); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderBoard(w, http.StatusUnprocessableEntity, p, err.Error(), ticketForm{})
		return
	}
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10), http.StatusSeeOther)
}

// redoLaunchSheet demande à l'Éclaireur de réécrire la fiche de lancement du projet.
func (s *server) redoLaunchSheet(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := s.d.Engine.RedoLaunchSheet(p.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderBoard(w, http.StatusUnprocessableEntity, p, err.Error(), ticketForm{})
		return
	}
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10), http.StatusSeeOther)
}
