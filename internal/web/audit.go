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

// passChips rend les trois passes d'un audit : faites, courante, à venir ou non lancées.
func passChips(a store.Audit) []passChip {
	current := slices.Index(store.AuditPasses, a.Pass)
	out := make([]passChip, len(store.AuditPasses))
	for i, pass := range store.AuditPasses {
		c := passChip{Name: capitalize(store.PassName(pass)), State: "à venir"}
		switch {
		case i < current || (i == current && a.State == store.AuditDone):
			c.Class, c.State = "done", "faite"
		case i == current && a.State == store.AuditRunning:
			c.Class, c.State = "now", "en cours"
		case i == current && (a.State == store.AuditFailed || a.State == store.AuditAbandoned):
			c.Class, c.State = "fail", "en échec"
		case i > current && !a.Open(), i > current && a.State == store.AuditFailed:
			c.Class, c.State = "skip", "non lancée"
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

	Audit      *store.Audit // nil : jamais d'audit
	Kind       string       // "running", "waiting", "done", "failed" ou "abandoned"
	Badge      string
	BadgeClass string
	When       string
	Pass       string // nom de la passe courante
	Passes     []passChip
	Why        string // ce que la passe attend
	WhyClass   string
	Capped     bool
	Max        int
}

// auditBlock prépare le bloc « Audit » du projet Newton.
func (s *server) auditBlock(p store.Project, wc waitCtx) (*auditView, error) {
	v := &auditView{Max: engine.MaxAuditProposals}
	open, ok, err := s.d.Store.OpenAudit()
	if err != nil {
		return nil, err
	}
	if ok {
		switch open.State {
		case store.AuditRunning:
			v.Disabled = "Un audit est déjà en cours."
		case store.AuditIdle:
			v.Disabled = "Un audit est déjà en attente."
		default:
			v.Disabled = "Un audit est arrêté : relance-le ou abandonne-le dans « À traiter »."
		}
	}
	a, ok, err := s.d.Store.LastAudit(p.ID)
	if err != nil || !ok {
		return v, err
	}
	v.Audit, v.Pass, v.Passes = &a, store.PassName(a.Pass), passChips(a)
	date := func(verb string, t time.Time) string { return verb + " le " + t.Local().Format("02/01 à 15:04") }
	switch a.State {
	case store.AuditRunning:
		v.Kind, v.Badge, v.BadgeClass, v.When = "running", "en cours", "ok", date("lancé", a.StartedAt)
	case store.AuditIdle:
		v.Kind, v.Badge, v.BadgeClass, v.When = "waiting", "en attente", "pause", date("lancé", a.StartedAt)
		v.Why, v.WhyClass = wc.auditWait(p)
	case store.AuditDone:
		v.Kind, v.Badge, v.BadgeClass, v.When = "done", "terminé", "ok", date("terminé", a.EndedAt)
		v.Capped = a.Created >= engine.MaxAuditProposals && a.Pass != store.AuditPasses[len(store.AuditPasses)-1]
	case store.AuditFailed:
		v.Kind, v.Badge, v.BadgeClass, v.When = "failed", "arrêté", "stopf", date("arrêté", a.EndedAt)
	default:
		v.Kind, v.Badge, v.BadgeClass, v.When = "abandoned", "abandonné", "pause", date("abandonné", a.EndedAt)
	}
	return v, nil
}

// auditWait dit ce qu'attend la passe en attente du projet, avec les mêmes raisons qu'un ticket ; "" si elle
// part au prochain passage.
func (c waitCtx) auditWait(p store.Project) (why, class string) {
	if len(c.subs) == 0 {
		return "aucun abonnement configuré", "blocked"
	}
	for _, w := range []waitView{c.project(p), c.scarceWait(p), pointsWait(c.sched)} {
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

func (s *server) retryAudit(w http.ResponseWriter, r *http.Request) {
	s.auditAction(w, r, s.d.Engine.RetryAudit)
}

func (s *server) abandonAudit(w http.ResponseWriter, r *http.Request) {
	s.auditAction(w, r, s.d.Engine.AbandonAudit)
}
