package web

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/subpick"
	"newton/internal/workflow"
)

const (
	maxDescription = store.MaxDescription
	maxComment     = 10_000
	maxTitle       = store.MaxTitle
)

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func onOff(v string) (on, valid bool) {
	switch v {
	case "1":
		return true, true
	case "0":
		return false, true
	}
	return false, false
}

// apply loads the ticket and applies an engine action to it. A refused action shows the sheet again with the reason;
// apply has then answered, as for a ticket not found, and returns false.
func (s *server) apply(w http.ResponseWriter, r *http.Request, action func(t store.Ticket) error) (store.Ticket, bool) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return t, false
	}
	err := action(t)
	if err == nil {
		return t, true
	}
	refused := sheetState{FromBoard: fromBoard(r), Typed: typedOf(r)}
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
		return t, false
	case errors.Is(err, workflow.ErrNotWaiting):
		refused.Error = "Ce ticket n'est pas en attente de cette action. Son état a peut-être changé entre-temps."
	default:
		refused.Error = err.Error()
	}
	s.renderTicket(w, http.StatusUnprocessableEntity, t, refused)
	return t, false
}

// redirectAfter redirects after an accepted action. An action started from another page goes back to it.
func redirectAfter(w http.ResponseWriter, r *http.Request, to string) {
	if back := safeReturn(r.FormValue("retour")); back != "" {
		to = back
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// act applies a setting, a rejection or a cancellation. With no destination, the sheet stays and keeps its origin.
func (s *server) act(w http.ResponseWriter, r *http.Request, to string, action func(t store.Ticket) error) {
	t, ok := s.apply(w, r, action)
	if !ok {
		return
	}
	if to == "" {
		to = boardSheetPath(t.ID, fromBoard(r))
	}
	redirectAfter(w, r, to)
}

// decide applies a decision. Taken on a sheet opened from the board, it goes back there; key, read from the ticket
// as it was before the decision, tells the board which one it was.
func (s *server) decide(w http.ResponseWriter, r *http.Request, key func(t store.Ticket) string, action func(t store.Ticket) error) {
	t, ok := s.apply(w, r, action)
	if !ok {
		return
	}
	to := ticketPath(t.ID)
	if fromBoard(r) {
		to = boardDonePath(t, key(t))
	}
	redirectAfter(w, r, to)
}

// text lit un champ de saisie libre et vérifie qu'il n'est ni vide ni trop long.
func text(r *http.Request, field, what string) (string, error) {
	return checked(r.FormValue(field), what)
}

// checked trims a free text and checks that it is neither empty nor too long.
func checked(typed, what string) (string, error) {
	switch textFault(typed) {
	case faultEmpty:
		return "", errors.New(what + " est vide.")
	case faultLong:
		return "", errors.New(what + " dépasse 10 000 caractères.")
	}
	return strings.TrimSpace(typed), nil
}

// What can be wrong with a free text.
const (
	faultEmpty = "empty"
	faultLong  = "long"
)

// textFault judges a free text once trimmed: faultEmpty, faultLong or "" if it is fine.
func textFault(typed string) string {
	switch v := strings.TrimSpace(typed); {
	case v == "":
		return faultEmpty
	case utf8.RuneCountInString(v) > maxComment:
		return faultLong
	}
	return ""
}

func (s *server) answer(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, answerKey, func(t store.Ticket) error {
		r.ParseForm()
		pairs := typedAnswers(r)
		// A page opened before the questions had numbers sends a lone answer.
		if len(r.PostForm["question"]) == 0 {
			v, err := text(r, "answer", "La réponse")
			if err != nil {
				return err
			}
			return s.d.Engine.Answer(t.ID, v)
		}
		if pairs == nil {
			return errors.New("Formulaire incomplet : aucune réponse n'a été enregistrée. Recharge la page.")
		}
		// A stale form says so before anything about its texts.
		open, err := s.d.Store.OpenQuestions(t.ID)
		if err != nil {
			return err
		}
		if t.State != "question" || !sameQuestions(pairs, open) {
			return workflow.ErrNotWaiting
		}
		if err := refusedAnswers(pairs, open); err != nil {
			return err
		}
		for i := range pairs {
			pairs[i].Text = strings.TrimSpace(pairs[i].Text)
		}
		return s.d.Engine.AnswerAll(t.ID, pairs)
	})
}

// sameQuestions tells whether answers name exactly the questions, each one once.
func sameQuestions(answers []store.Answer, questions []store.Question) bool {
	if len(answers) != len(questions) {
		return false
	}
	named := map[int64]bool{}
	for _, a := range answers {
		named[a.QuestionID] = true
	}
	return !slices.ContainsFunc(questions, func(q store.Question) bool { return !named[q.ID] })
}

// refusedAnswers says why the answers to the questions cannot be recorded, nil if they can. With several questions it
// names every one at fault, by its rank in the block.
func refusedAnswers(answers []store.Answer, questions []store.Question) error {
	if len(questions) == 1 {
		_, err := checked(answers[0].Text, "La réponse")
		return err
	}
	var empty, long []string
	for i, q := range questions {
		at := slices.IndexFunc(answers, func(a store.Answer) bool { return a.QuestionID == q.ID })
		switch textFault(answers[at].Text) {
		case faultEmpty:
			empty = append(empty, strconv.Itoa(number(i)))
		case faultLong:
			long = append(long, strconv.Itoa(number(i)))
		}
	}
	var said []string
	say := func(numbers []string, one, many string) {
		switch n := len(numbers); {
		case n == 1:
			said = append(said, "La réponse à la question "+numbers[0]+" "+one+".")
		case n > 1:
			said = append(said, "Les réponses aux questions "+strings.Join(numbers[:n-1], ", ")+" et "+numbers[n-1]+" "+many+".")
		}
	}
	say(empty, "est vide", "sont vides")
	say(long, "dépasse 10 000 caractères", "dépassent 10 000 caractères")
	if said == nil {
		return nil
	}
	return errors.New(strings.Join(said, " ") + " Aucune réponse n'a été enregistrée.")
}

// answerKey names the sending of the answers, from the ticket as it was waiting for them.
func answerKey(t store.Ticket) string {
	if t.OpenQuestions > 1 {
		return "repondre-plusieurs"
	}
	return "repondre"
}

// typedAnswers reads the questions and the answers of the form, paired by their order, as typed. It returns nil if they
// do not pair up.
func typedAnswers(r *http.Request) []store.Answer {
	texts := r.PostForm["answer"]
	ids := r.PostForm["question"]
	if len(ids) != len(texts) {
		return nil
	}
	out := make([]store.Answer, len(ids))
	for i, id := range ids {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return nil
		}
		out[i] = store.Answer{QuestionID: n, Text: texts[i]}
	}
	return out
}

func (s *server) validate(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, validationKey, func(t store.Ticket) error { return s.d.Engine.Validate(t.ID) })
}

func (s *server) validateProposal(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, decided("valider-proposition"), func(t store.Ticket) error { return s.d.Engine.ValidateProposal(t.ID) })
}

// rejectProposal archive une proposition : sa fiche n'existe plus, on revient à l'accueil comme après une annulation.
func (s *server) rejectProposal(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "/", func(t store.Ticket) error {
		if strings.TrimSpace(r.FormValue("reason")) == "" {
			return errors.New("Le motif est obligatoire.")
		}
		v, err := text(r, "reason", "Le motif")
		if err != nil {
			return err
		}
		return s.d.Engine.RejectProposal(t.ID, v)
	})
}

func (s *server) requestChange(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, func(store.Ticket) string { return "modifier-" + url.QueryEscape(r.FormValue("part")) }, func(t store.Ticket) error {
		v, err := text(r, "comment", "Le commentaire")
		if err != nil {
			return err
		}
		return s.d.Engine.RequestChange(t.ID, r.FormValue("part"), v)
	})
}

func (s *server) sendBack(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, decided("renvoyer"), func(t store.Ticket) error {
		v, err := text(r, "comment", "Le commentaire")
		if err != nil {
			return err
		}
		return s.d.Engine.SendBack(t.ID, v)
	})
}

func (s *server) retry(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, decided("relancer"), func(t store.Ticket) error { return s.d.Engine.Retry(t.ID) })
}

func (s *server) allowCIFiles(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, decided("autoriser-ci"), func(t store.Ticket) error { return s.d.Engine.AllowCIFiles(t.ID) })
}

func (s *server) pause(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		on, valid := onOff(r.FormValue("on"))
		if !valid {
			return errors.New("Valeur invalide.")
		}
		return s.d.Engine.SetPaused(t.ID, on)
	})
}

func (s *server) ticketAutonomous(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		mode := r.FormValue("mode")
		if mode != "oui" && mode != "non" && mode != "projet" {
			return errors.New("Mode autonome invalide.")
		}
		return s.d.Engine.SetTicketAutonomous(t.ID, mode)
	})
}

func (s *server) moveFirst(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error { return s.d.Engine.MoveFirst(t.ID) })
}

func (s *server) prio(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		on, valid := onOff(r.FormValue("on"))
		if !valid {
			return errors.New("Valeur invalide.")
		}
		return s.d.Engine.SetTicketPrio(t.ID, on)
	})
}

// move handles a card dropped on the Kanban. It is called by newton.js only: no redirection and no page, just a
// status and a short text on refusal.
func (s *server) move(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	before, err := strconv.ParseInt(r.PostFormValue("avant"), 10, 64)
	step := r.PostFormValue("etape")
	if err != nil || before < 0 || step == "" {
		http.Error(w, "déplacement invalide", http.StatusUnprocessableEntity)
		return
	}
	switch err := s.d.Engine.MoveBefore(t.ID, before, step); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, engine.ErrMoveRefused):
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
	default:
		s.log.Error("déplacement d'un ticket", "erreur", err)
		http.Error(w, "déplacement non enregistré", http.StatusInternalServerError)
	}
}

func (s *server) cancel(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "/", func(t store.Ticket) error { return s.d.Engine.Cancel(r.Context(), t.ID) })
}

// subRow est une ligne du tableau des abonnements, avec l'état d'expiration de son token.
type subRow struct {
	store.Subscription
	State string // "", "soon" ou "expired"
	Days  int    // jours restants avant l'expiration (négatif si expiré)
	// Avail : "ok", "scarce" (en rareté, voir Windows), "exhausted" (quota atteint jusqu'à ExhaustedUntil) ou "expired" (écarté).
	Avail   string
	Windows string // fenêtres en rareté et leur taux, pour Avail "scarce"
}

type settingsData struct {
	chrome
	Notice        string
	Subscriptions []subRow
	DockerOK      bool         // le Docker réservé aux agents répond
	DockerSock    string       // son socket
	Version       string       // commit de l'exécutable
	Maj           majView      // mise à jour de Newton
	CLI           cliView      // version et mise à jour du CLI Claude
	DefaultDate   string       // date proposée : un an après aujourd'hui
	AddName       string       // saisie gardée après un ajout refusé
	AddDate       string       // date saisie gardée après un ajout refusé, sinon DefaultDate
	AddOpen       bool         // le formulaire d'ajout reste ouvert
	ReplaceID     int64        // abonnement dont le formulaire de remplacement reste ouvert après un refus
	ReplaceDate   string       // date saisie dans ce formulaire
	Machine       *machineView // section « Part de machine » ; renseignée par un refus, sinon préparée au rendu
	Agents        *agentsView  // section « Agents en même temps » ; même règle que Machine
	Delay         *delayView   // « Suspension des lancements » setting; same rule as Machine
}

func (s *server) renderSettings(w http.ResponseWriter, status int, errMsg, notice string) {
	s.renderSettingsWith(w, status, errMsg, notice, settingsData{})
}

// renderSettingsWith rend les réglages ; form porte ce qu'un formulaire refusé doit retrouver (jamais un token).
func (s *server) renderSettingsWith(w http.ResponseWriter, status int, errMsg, notice string, form settingsData) {
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	now := time.Now()
	rows := make([]subRow, len(subs))
	for i, sub := range subs {
		// Le token ne quitte jamais le serveur.
		sub.Token = ""
		rows[i] = subRow{Subscription: sub}
		rows[i].State, rows[i].Days = expiryOf(sub.ExpiresOn, now)
		switch {
		case rows[i].State == "expired":
			rows[i].Avail = "expired"
		case subpick.Exhausted(sub, now):
			rows[i].Avail = "exhausted"
		case subpick.Scarce(sub, now).Any():
			rows[i].Avail = "scarce"
			rows[i].Windows = scarceWindows(subpick.Scarce(sub, now))
		default:
			rows[i].Avail = "ok"
		}
	}
	frame, _, err := s.frame("Réglages", "reglages", errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	frame.Path = "/reglages"
	frame.usage(store.ScreenReglages, "", 0, 0)
	frame.Keep = frame.Keep || notice != ""
	form.chrome, form.Notice, form.Subscriptions = frame, notice, rows
	form.DockerOK, form.DockerSock, form.Version = s.dockerUp(), s.d.DockerSock, s.d.Version
	if form.Maj, err = s.majView(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	form.CLI = s.cliView()
	if form.Machine == nil {
		m, err := s.machine("", "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		form.Machine = &m
	}
	if form.Agents == nil {
		a, err := s.agents()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		form.Agents = &a
	}
	if form.Delay == nil {
		d, err := s.suspendDelay()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		form.Delay = &d
	}
	form.DefaultDate = defaultExpiry(now)
	if form.AddDate == "" {
		form.AddDate = form.DefaultDate
	}
	if form.ReplaceDate == "" {
		form.ReplaceDate = form.DefaultDate
	}
	s.render(w, status, "reglages", form)
}

func (s *server) settings(w http.ResponseWriter, _ *http.Request) {
	s.renderSettings(w, http.StatusOK, "", "")
}

func (s *server) addSubscription(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	token := strings.Join(strings.Fields(r.FormValue("token")), "")
	// Le token n'est jamais renvoyé : seuls le nom et la date saisis sont gardés.
	refused := settingsData{AddName: name, AddDate: strings.TrimSpace(r.FormValue("expires")), AddOpen: true}
	if name == "" || token == "" {
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, "Le nom et le token sont obligatoires.", "", refused)
		return
	}
	expires, err := parseExpiry(r.FormValue("expires"), time.Now())
	if err != nil {
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, err.Error(), "", refused)
		return
	}
	if _, err := s.d.Store.AddSubscription(name, token, expires); err != nil {
		msg := "Enregistrement impossible."
		if errors.Is(err, store.ErrDuplicate) {
			msg = "Un abonnement porte déjà ce nom."
		}
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, msg, "", refused)
		return
	}
	s.d.Engine.Wake() // des tickets attendaient peut-être un abonnement
	http.Redirect(w, r, "/reglages", http.StatusSeeOther)
}

// replaceToken remplace le token d'un abonnement et sa date d'expiration ; le reste de l'abonnement est conservé.
func (s *server) replaceToken(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	sub, err := s.d.Store.Subscription(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	token := strings.Join(strings.Fields(r.FormValue("token")), "")
	refused := settingsData{ReplaceID: id, ReplaceDate: strings.TrimSpace(r.FormValue("expires"))}
	const unchanged = " L'ancien token et l'ancienne date sont inchangés."
	if token == "" {
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, "Le nouveau token est obligatoire."+unchanged, "", refused)
		return
	}
	expires, err := parseExpiry(r.FormValue("expires"), time.Now())
	if err != nil {
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, err.Error()+unchanged, "", refused)
		return
	}
	if err := s.d.Store.ReplaceToken(id, token, expires); err != nil {
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, "Remplacement impossible."+unchanged, "", refused)
		return
	}
	s.d.Engine.Wake()
	s.renderSettings(w, http.StatusOK, "", "Token de « "+sub.Name+" » remplacé. Nouvelle expiration : "+day(expires)+".")
}

func (s *server) testSubscription(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if _, err := s.d.Store.Subscription(id); err != nil {
		http.NotFound(w, r)
		return
	}
	res, err := s.d.Engine.TestSubscription(r.Context(), id)
	switch {
	case err != nil:
		s.renderSettings(w, http.StatusOK, "Essai échoué : "+err.Error(), "")
	case res.IsError:
		s.renderSettings(w, http.StatusOK, "Essai échoué : "+res.Text, "")
	default:
		s.renderSettings(w, http.StatusOK, "", "Abonnement fonctionnel")
	}
}
