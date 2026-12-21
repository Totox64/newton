// Package journal écrit le journal technique de Newton dans la base. Il ne recopie rien : les messages sont
// rédigés par Newton. Seule exception, les erreurs internes du serveur, dont les tokens d'abonnement sont masqués.
package journal

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"newton/internal/store"
)

// Masque remplace un token d'abonnement dans un texte.
const Masque = "[token masqué]"

// Recorder écrit les événements dans la base. Un échec d'écriture est signalé une fois sur le logger d'origine,
// qui ne recopie rien dans le journal : pas de boucle.
type Recorder struct {
	st  *store.Store
	raw *slog.Logger
}

// New construit un Recorder. raw est le logger d'origine, non enveloppé par Handler.
func New(st *store.Store, raw *slog.Logger) *Recorder { return &Recorder{st: st, raw: raw} }

// Record enregistre un événement. Ne renvoie jamais d'erreur : Newton continue de fonctionner.
func (r *Recorder) Record(e store.Event) {
	if err := r.st.AddEvent(e); err != nil {
		r.raw.Error("écriture du journal technique impossible", "erreur", err)
	}
}

// ServerError enregistre une erreur interne du serveur, tokens d'abonnement masqués.
func (r *Recorder) ServerError(msg string) {
	// Si les tokens sont illisibles, on n'écrit pas le texte : il pourrait en contenir un.
	tokens, err := r.st.SubscriptionTokens()
	if err != nil {
		r.raw.Error("écriture du journal technique impossible", "erreur", err)
		return
	}
	r.Record(store.Event{Kind: store.EventErreurServeur, Message: Mask(msg, tokens)})
}

// Mask remplace la valeur exacte de chaque token non vide, les plus longs d'abord.
func Mask(text string, tokens []string) string {
	sorted := make([]string, 0, len(tokens))
	for _, t := range tokens {
		if t != "" {
			sorted = append(sorted, t)
		}
	}
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, t := range sorted {
		text = strings.ReplaceAll(text, t, Masque)
	}
	return text
}

type handler struct {
	next slog.Handler
	r    *Recorder
	// attrs : attributs posés par WithAttrs, déjà préfixés par les groupes ouverts.
	attrs  []string
	groups string
}

// Handler transmet tout à next, puis recopie dans le journal les enregistrements de niveau Error ou plus.
func Handler(next slog.Handler, r *Recorder) slog.Handler { return &handler{next: next, r: r} }

func (h *handler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h *handler) Handle(ctx context.Context, rec slog.Record) error {
	err := h.next.Handle(ctx, rec)
	if rec.Level >= slog.LevelError {
		parts := append([]string{rec.Message}, h.attrs...)
		rec.Attrs(func(a slog.Attr) bool {
			parts = append(parts, h.format(a))
			return true
		})
		h.r.ServerError(strings.Join(parts, " "))
	}
	return err
}

func (h *handler) format(a slog.Attr) string {
	return fmt.Sprintf("%s%s=%v", h.groups, a.Key, a.Value.Resolve().Any())
}

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	c := *h
	c.next = h.next.WithAttrs(as)
	c.attrs = append([]string{}, h.attrs...)
	for _, a := range as {
		c.attrs = append(c.attrs, h.format(a))
	}
	return &c
}

func (h *handler) WithGroup(name string) slog.Handler {
	c := *h
	c.next = h.next.WithGroup(name)
	if name != "" {
		c.groups = h.groups + name + "."
	}
	return &c
}
