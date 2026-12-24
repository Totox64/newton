package web

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"newton/internal/engine"
	"newton/internal/store"
)

// passChip est une passe affichée en pastille.
type passChip struct{ Name, Class, State string }

// stepLabel names a step of an audit: « passe tokens » or « sélection ».
func stepLabel(pass string) string {
	if pass == store.PassSelection {
		return store.PassName(pass)
	}
	return "passe " + store.PassName(pass)
}

// passChips renders the steps of an audit: done, current (running, waiting or failed), to come or not run.
// An audit closed before the selection existed only shows its passes; a selection alone only shows its selection.
func passChips(a store.Audit) []passChip {
	steps := store.AuditPasses
	if a.WithSelection {
		steps = append(slices.Clone(steps), store.PassSelection)
	}
	if a.SelectionOnly {
		steps = []string{store.PassSelection}
	}
	current := slices.Index(steps, a.Pass)
	out := make([]passChip, len(steps))
	for i, pass := range steps {
		c := passChip{Name: capitalize(store.PassName(pass)), State: "à venir"}
		switch {
		case i < current || (i == current && a.State == store.AuditDone):
			c.Class, c.State = "done", "faite"
		case i == current && a.State == store.AuditRunning:
			c.Class, c.State = "now", "en cours"
		case i == current && a.State == store.AuditIdle:
			c.Class, c.State = "wait", "en attente"
		case i == current:
			c.Class, c.State = "fail", "en échec"
		case !a.Open() || a.State == store.AuditFailed:
			c.Class, c.State = "skip", "non lancée"
		}
		if pass == store.PassSelection && !a.SelectionOnly { // « sel » draws the arrow after the passes
			c.Class = strings.TrimSpace(c.Class + " sel")
		}
		out[i] = c
	}
	return out
}

func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// auditView est le bloc « Audit » de la page du projet Newton et le bouton qui le lance.
type auditView struct {
	Disabled string // pourquoi le bouton est désactivé ; "" : il est actif
	// SelectionDisabled says why the button of the selection alone is disabled; "": enabled.
	SelectionDisabled string

	Audit      *store.Audit // nil : jamais d'audit
	Kind       string       // "running", "waiting", "done", "failed" ou "abandoned"
	Badge      string
	BadgeClass string
	When       string
	Pass       string // nom de la passe courante
	Selection  bool   // the current step is the selection
	Passes     []passChip
	Why        string // ce que la passe attend
	WhyClass   string
	Capped     bool // audits closed before the selection existed only
	Found      int  // candidates found by this audit
	Reserved   int  // candidates left in reserve by earlier audits
}

// auditBlock prépare le bloc « Audit » du projet Newton.
func (s *server) auditBlock(p store.Project, wc waitCtx) (*auditView, error) {
	v := &auditView{}
	open, ok, err := s.d.Store.OpenAudit()
	if err != nil {
		return nil, err
	}
	if ok {
		v.Disabled = openReason(open)
	}
	v.SelectionDisabled = v.Disabled
	if !ok {
		n, err := s.d.Store.ReserveCount(p.ID)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			v.SelectionDisabled = "La réserve est vide."
		}
	}
	a, ok, err := s.d.Store.LastAudit(p.ID)
	if err != nil || !ok {
		return v, err
	}
	v.Audit, v.Pass, v.Passes = &a, store.PassName(a.Pass), passChips(a)
	v.Selection = a.Pass == store.PassSelection
	if v.Found, v.Reserved, err = s.d.Store.CandidateCounts(a.ID); err != nil {
		return nil, err
	}
	date := func(verb string, t time.Time) string { return verb + " le " + t.Local().Format("02/01 à 15:04") }
	e := "" // « sélection » is feminine
	if a.SelectionOnly {
		e = "e"
	}
	switch a.State {
	case store.AuditRunning:
		v.Kind, v.Badge, v.BadgeClass, v.When = "running", "en cours", "ok", date("lancé"+e, a.StartedAt)
	case store.AuditIdle:
		v.Kind, v.Badge, v.BadgeClass, v.When = "waiting", "en attente", "pause", date("lancé"+e, a.StartedAt)
		v.Why, v.WhyClass = wc.auditWait(p)
	case store.AuditDone:
		v.Kind, v.Badge, v.BadgeClass, v.When = "done", "terminé"+e, "ok", date("terminé"+e, a.EndedAt)
		v.Capped = !a.WithSelection && a.Created >= engine.MaxAuditProposals && a.Pass != store.AuditPasses[len(store.AuditPasses)-1]
	case store.AuditFailed:
		v.Kind, v.Badge, v.BadgeClass, v.When = "failed", "arrêté"+e, "stopf", date("arrêté"+e, a.EndedAt)
	default:
		v.Kind, v.Badge, v.BadgeClass, v.When = "abandoned", "abandonné"+e, "pause", date("abandonné"+e, a.EndedAt)
	}
	return v, nil
}

// openReason says why nothing else can start while this audit, or selection alone, is open.
func openReason(a store.Audit) string {
	what, stopped := "Un audit", "arrêté : relance-le ou abandonne-le"
	if a.SelectionOnly {
		what, stopped = "Une sélection", "arrêtée : relance-la ou abandonne-la"
	}
	switch a.State {
	case store.AuditRunning:
		return what + " est déjà en cours."
	case store.AuditIdle:
		return what + " est déjà en attente."
	}
	return what + " est " + stopped + " dans « À traiter »."
}

// auditWait dit ce qu'attend la passe en attente du projet, avec les mêmes raisons qu'un ticket ; "" si elle
// part au prochain passage.
func (c waitCtx) auditWait(p store.Project) (why, class string) {
	if len(c.subs) == 0 {
		return "aucun abonnement configuré", "blocked"
	}
	for _, w := range []waitView{c.project(p), c.scarceWait(p), agentsWait(c.sched)} {
		if !w.blocked() {
			continue
		}
		text := w.Label
		if text == "" {
			text = w.Hint
		}
		return strings.TrimPrefix(strings.TrimPrefix(text, "attend : "), "attend "), w.Class
	}
	return "", ""
}

// auditAction joue une action d'audit d'un projet, puis revient à la page demandée.
func (s *server) auditAction(w http.ResponseWriter, r *http.Request, act func(projectID int64) error) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := act(p.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderBoard(w, http.StatusUnprocessableEntity, p, err.Error(), ticketForm{})
		return
	}
	to := safeReturn(r.FormValue("retour"))
	if to == "" {
		to = "/projets/" + strconv.FormatInt(p.ID, 10)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *server) startAudit(w http.ResponseWriter, r *http.Request) {
	s.auditAction(w, r, s.d.Engine.StartAudit)
}

func (s *server) startSelection(w http.ResponseWriter, r *http.Request) {
	s.auditAction(w, r, s.d.Engine.StartSelection)
}

func (s *server) retryAudit(w http.ResponseWriter, r *http.Request) {
	s.auditAction(w, r, s.d.Engine.RetryAudit)
}

func (s *server) abandonAudit(w http.ResponseWriter, r *http.Request) {
	s.auditAction(w, r, s.d.Engine.AbandonAudit)
}
