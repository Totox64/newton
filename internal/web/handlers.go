package web

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"newton/internal/dockerproxy"
	"newton/internal/store"
	"newton/internal/workflow"
)

const (
	maxDescription = 20_000 // caractères
	maxComment     = 10_000
	maxTitle       = 200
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

// act applique une action du moteur à un ticket puis redirige. Une action refusée réaffiche la fiche avec le motif.
func (s *server) act(w http.ResponseWriter, r *http.Request, redirect string, action func(t store.Ticket) error) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := action(t); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			http.NotFound(w, r)
		case errors.Is(err, workflow.ErrNotWaiting):
			s.renderTicket(w, http.StatusUnprocessableEntity, t, "", "Ce ticket n'est pas en attente de cette action. Son état a peut-être changé entre-temps.")
		default:
			s.renderTicket(w, http.StatusUnprocessableEntity, t, "", err.Error())
		}
		return
	}
	if redirect == "" {
		redirect = ticketPath(t.ID)
	}
	// Une action lancée depuis une autre page y ramène.
	if back := safeReturn(r.FormValue("retour")); back != "" {
		redirect = back
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

// text lit un champ de saisie libre et vérifie qu'il n'est ni vide ni trop long.
func text(r *http.Request, field, what string) (string, error) {
	v := strings.TrimSpace(r.FormValue(field))
	switch {
	case v == "":
		return "", errors.New(what + " est vide.")
	case utf8.RuneCountInString(v) > maxComment:
		return "", errors.New(what + " dépasse 10 000 caractères.")
	}
	return v, nil
}

func (s *server) answer(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		v, err := text(r, "answer", "La réponse")
		if err != nil {
			return err
		}
		return s.d.Engine.Answer(t.ID, v)
	})
}

func (s *server) validate(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error { return s.d.Engine.Validate(t.ID) })
}

func (s *server) requestChange(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		v, err := text(r, "comment", "Le commentaire")
		if err != nil {
			return err
		}
		return s.d.Engine.RequestChange(t.ID, r.FormValue("part"), v)
	})
}

func (s *server) sendBack(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		v, err := text(r, "comment", "Le commentaire")
		if err != nil {
			return err
		}
		return s.d.Engine.SendBack(t.ID, v)
	})
}

func (s *server) retry(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error { return s.d.Engine.Retry(t.ID) })
}

func (s *server) allowCIFiles(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error { return s.d.Engine.AllowCIFiles(t.ID) })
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

func (s *server) cancel(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "/", func(t store.Ticket) error { return s.d.Engine.Cancel(r.Context(), t.ID) })
}

type settingsData struct {
	chrome
	Notice        string
	Subscriptions []store.Subscription
	DockerOK      bool   // le Docker réservé aux agents répond
	DockerSock    string // son socket
	Version       string // commit de l'exécutable
}

func (s *server) renderSettings(w http.ResponseWriter, status int, errMsg, notice string) {
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Le token ne quitte jamais le serveur.
	for i := range subs {
		subs[i].Token = ""
	}
	frame, _, err := s.frame("Réglages", "reglages", errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	frame.Path = "/reglages"
	frame.Keep = frame.Keep || notice != ""
	s.render(w, status, "reglages", settingsData{chrome: frame, Notice: notice, Subscriptions: subs,
		DockerOK: s.d.DockerSock != "" && dockerproxy.Available(s.d.DockerSock), DockerSock: s.d.DockerSock,
		Version: s.d.Version})
}

func (s *server) settings(w http.ResponseWriter, _ *http.Request) {
	s.renderSettings(w, http.StatusOK, "", "")
}

func (s *server) addSubscription(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	token := strings.Join(strings.Fields(r.FormValue("token")), "")
	if name == "" || token == "" {
		s.renderSettings(w, http.StatusUnprocessableEntity, "Le nom et le token sont obligatoires.", "")
		return
	}
	if _, err := s.d.Store.CreateSubscription(name, token); err != nil {
		msg := "Enregistrement impossible."
		if errors.Is(err, store.ErrDuplicate) {
			msg = "Un abonnement porte déjà ce nom."
		}
		s.renderSettings(w, http.StatusUnprocessableEntity, msg, "")
		return
	}
	s.d.Engine.Wake() // des tickets attendaient peut-être un abonnement
	http.Redirect(w, r, "/reglages", http.StatusSeeOther)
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
