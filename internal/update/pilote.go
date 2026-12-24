package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
)

// Calm est ce que le pilote demande au moteur.
type Calm interface {
	Activity() engine.Activity
	Freeze() (engine.Activity, bool)
	Thaw()
	Hold(on bool)
}

// Phases d'une mise à jour vue de Newton. La sauvegarde et le démarrage se font pendant qu'il est arrêté.
const (
	PhaseWaiting  = "attente"
	PhaseBuilding = "construction"
	PhaseStopping = "arret"
	PhaseControl  = "controle"
)

// stepEvery est l'écart entre deux passages du pilote : c'est lui qui voit venir le moment calme.
const stepEvery = 2 * time.Second

// SuspendAfter is how long an update may wait for a calm moment before no new agent is launched.
const SuspendAfter = 10 * time.Minute

// Status est ce que les réglages montrent de la mise à jour.
type Status struct {
	Unavailable string // raison pour laquelle Newton ne fait que signaler, "" si la mise à jour est possible
	Auto        bool
	Newer       string // commit de main plus récent que la version en service
	NewerFailed bool   // ce commit a déjà échoué
	Phase       string
	Target      string // version visée par la mise à jour en attente ou en cours
	Waiting     string // ce qui empêche le moment calme
	Postponed   string // pourquoi la construction n'a pas pu être tentée
	Suspended   bool   // no new agent is launched: the update has waited too long
	Last        *store.Update
}

// Busy dit qu'une mise à jour est demandée ou en cours : le bouton n'a rien à ajouter.
func (s Status) Busy() bool { return s.Phase != "" }

// Pilot décide des mises à jour : nouvelle version, moment calme, construction, puis demande de redémarrage.
// Le reste appartient au lanceur.
type Pilot struct {
	Store  *store.Store
	Engine Calm
	Dir    Dir
	Commit string // version en service
	// Unavailable : raison pour laquelle rien n'est construit ni remplacé, "" si la mise à jour est possible.
	Unavailable string
	Check       func(ctx context.Context) (string, error) // commit plus récent sur main, "" sinon
	Build       func(ctx context.Context, commit string) error
	Restart     func() // arrête Newton avec ExitUpdate
	Log         *slog.Logger
	Now         func() time.Time // nil: time.Now

	notice   Notice
	revision atomic.Int64

	mu        sync.Mutex
	requested bool   // demandée par le bouton ; oubliée au redémarrage
	phase     string // voir les phases
	target    string
	waiting   string
	postponed string
	built     string // version construite, gardée tant qu'elle attend le calme
	broken    bool   // un résultat n'a pas pu être enregistré : plus de mise à jour, pour ne pas boucler
	wake      chan struct{}
	checkNow  bool
	since     time.Time // when the update started waiting; zero when nothing waits
	suspended bool      // launches are held (Engine.Hold)
}

func (p *Pilot) now() time.Time {
	if p.Now == nil {
		return time.Now()
	}
	return p.Now()
}

func (p *Pilot) logger() *slog.Logger {
	if p.Log == nil {
		return slog.Default()
	}
	return p.Log
}

// Newer rend le commit plus récent sur main, "" si Newton est à jour.
func (p *Pilot) Newer() string { return p.notice.Get() }

// Revision change à chaque changement de l'état gardé en mémoire : les pages s'en servent pour se recharger.
func (p *Pilot) Revision() int64 { return p.revision.Load() }

func (p *Pilot) channel() chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.wake == nil {
		p.wake = make(chan struct{}, 1)
	}
	return p.wake
}

func (p *Pilot) poke() {
	select {
	case p.channel() <- struct{}{}:
	default:
	}
}

// Notify fait regarder main sans attendre : un ticket de Newton vient d'être fusionné.
func (p *Pilot) Notify() {
	p.mu.Lock()
	p.checkNow = true
	p.mu.Unlock()
	p.poke()
}

// Run regarde main au démarrage puis toutes les Interval, et fait avancer la mise à jour.
func (p *Pilot) Run(ctx context.Context) {
	wake := p.channel()
	var last time.Time
	for ctx.Err() == nil {
		p.mu.Lock()
		due := p.checkNow || time.Since(last) >= Interval
		p.checkNow = false
		p.mu.Unlock()
		if due {
			p.CheckNow(ctx)
			last = time.Now()
		}
		p.Step(ctx)
		select {
		case <-ctx.Done():
		case <-wake:
		case <-time.After(stepEvery):
		}
	}
}

// CheckNow regarde main. Une erreur (pas de réseau) est journalisée et laisse l'avis tel quel.
func (p *Pilot) CheckNow(ctx context.Context) {
	newer, err := p.Check(ctx)
	if err != nil {
		if ctx.Err() == nil {
			p.logger().Warn("vérification de la version", "erreur", err)
		}
		return
	}
	p.change(func() {
		p.notice.Set(newer)
		p.postponed = "" // une construction reportée est retentée à la vérification suivante
	})
}

// change applique fn sous le verrou et signale un changement s'il y en a un de visible.
func (p *Pilot) change(fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	view := func() string {
		return fmt.Sprint(p.notice.Get(), p.requested, p.phase, p.target, p.waiting, p.postponed, p.broken, p.suspended)
	}
	before := view()
	fn()
	// The only way out of a suspension besides Resume and SetAuto: no update is pending any more.
	if p.phase == "" {
		p.release()
	}
	if view() != before {
		p.revision.Add(1)
	}
}

// release forgets the wait and lets agents start again. Called under p.mu.
func (p *Pilot) release() {
	p.since = time.Time{}
	if p.suspended {
		p.suspended = false
		p.Engine.Hold(false)
	}
}

// Resume lets agents start again at once. The update stays pending, and suspends them again after SuspendAfter
// without a calm moment. Without effect when nothing is suspended or the build has started (stale page).
func (p *Pilot) Resume() {
	p.change(func() {
		if p.suspended && p.phase == PhaseWaiting {
			p.release()
		}
	})
	p.poke()
}

// wanted dit si la version newer doit être installée : demandée, ou interrupteur activé et jamais en échec.
func (p *Pilot) wanted(newer string) bool {
	p.mu.Lock()
	requested := p.requested
	p.mu.Unlock()
	if requested {
		return true
	}
	auto, err := p.Store.AutoUpdate()
	if err != nil || !auto {
		return false
	}
	failed, err := p.Store.FailedUpdate(newer)
	return err == nil && !failed
}

func (p *Pilot) idle() {
	p.change(func() { p.phase, p.target, p.waiting = "", "", "" })
}

func (p *Pilot) wait(target string, a engine.Activity) {
	p.change(func() {
		p.phase, p.target, p.waiting = PhaseWaiting, target, waitingText(a)
		if p.since.IsZero() {
			p.since = p.now()
		}
		if !p.suspended && p.now().Sub(p.since) >= SuspendAfter {
			p.suspended = true
			p.Engine.Hold(true)
		}
	})
}

// Step fait avancer la mise à jour d'un cran. Appelé par Run seulement (et par les tests) : jamais deux à la fois.
func (p *Pilot) Step(ctx context.Context) {
	newer := p.notice.Get()
	p.mu.Lock()
	stopping, postponed, broken := p.phase == PhaseStopping, p.postponed != "", p.broken
	p.mu.Unlock()
	if stopping {
		return
	}
	if newer == "" {
		p.change(func() { p.requested = false })
	}
	if p.Unavailable != "" || broken || newer == "" || postponed || !p.wanted(newer) {
		p.idle()
		return
	}
	if a := p.Engine.Activity(); !a.Calm() {
		p.wait(newer, a)
		return
	}
	started := time.Now()
	if p.built != newer {
		p.change(func() { p.phase, p.target, p.waiting = PhaseBuilding, newer, "" })
		if err := p.Build(ctx, newer); err != nil {
			p.buildFailed(ctx, newer, started, err)
			return
		}
		p.built = newer
		if s, err := p.Dir.State(); err == nil {
			if err := p.Dir.Prune(s.Previous); err != nil {
				p.logger().Warn("ménage des anciennes versions", "erreur", err)
			}
		}
	}
	a, ok := p.Engine.Freeze()
	// Switched off during the build: nothing leaves, and a refused freeze must not show a wait again.
	if !p.wanted(newer) {
		if ok {
			p.Engine.Thaw()
		}
		p.idle()
		return
	}
	if !ok {
		p.wait(newer, a)
		return
	}
	s, err := p.Dir.State()
	if err == nil {
		s.Pending = &Pending{Attempt: attempt(), Commit: newer, From: p.Commit, Started: started}
		err = p.Dir.SaveState(s)
	}
	if err != nil {
		p.logger().Error("préparation de la mise à jour", "erreur", err)
		p.Engine.Thaw()
		p.change(func() { p.postponed, p.phase = "Dossier de mise à jour inaccessible.", "" })
		return
	}
	p.change(func() { p.phase, p.target, p.waiting = PhaseStopping, newer, "" })
	p.Restart()
}

func (p *Pilot) buildFailed(ctx context.Context, commit string, started time.Time, err error) {
	var postponed Postponed
	var failed BuildError
	switch {
	case ctx.Err() != nil:
		return // Newton is stopping: releasing now would start agents only to cut them
	case errors.As(err, &postponed):
		p.logger().Warn("mise à jour reportée", "erreur", err)
		p.change(func() { p.postponed, p.phase, p.target = postponed.Reason, "", "" })
		return
	default:
		text := err.Error()
		if errors.As(err, &failed) {
			text = failed.Output
		}
		p.record(store.Update{Attempt: attempt(), Commit: commit, From: p.Commit, Stage: store.StageConstruction,
			Error: text, Started: started, At: time.Now()})
		p.change(func() { p.requested = false })
	}
	p.idle()
}

func (p *Pilot) record(u store.Update) bool {
	if err := p.Store.RecordUpdate(u); err != nil {
		p.logger().Error("enregistrement du résultat de la mise à jour", "erreur", err)
		p.change(func() { p.broken = true })
		return false
	}
	p.revision.Add(1)
	return true
}

// Record enregistre en base le résultat laissé par le lanceur. À appeler avant Run.
func (p *Pilot) Record() {
	s, err := p.Dir.State()
	if err != nil {
		p.logger().Error("lecture du résultat de la mise à jour", "erreur", err)
		p.change(func() { p.broken = true })
		return
	}
	if s.Result == nil || !p.record(*s.Result) {
		return
	}
	// La version en échec est plus récente que celle en service : le dire sans attendre la vérification de main,
	// qui corrigera si main a bougé depuis.
	if r := s.Result; !r.OK && r.Commit != p.Commit {
		p.change(func() { p.notice.Set(r.Commit) })
	}
	s.Result = nil
	if err := p.Dir.SaveState(s); err != nil {
		p.logger().Error("état de la mise à jour", "erreur", err)
	}
}

// SetAuto active ou coupe la mise à jour automatique.
func (p *Pilot) SetAuto(on bool) error {
	if p.Unavailable != "" {
		return errors.New("Mise à jour automatique indisponible : " + p.Unavailable)
	}
	if err := p.Store.SetAutoUpdate(on); err != nil {
		return err
	}
	if !on {
		// This version will not be installed, unless the button asked for it.
		p.change(func() {
			if !p.requested {
				p.release()
			}
		})
	}
	p.poke()
	return nil
}

// Request demande la mise à jour, quel que soit l'interrupteur. Elle part au premier moment calme.
func (p *Pilot) Request() error {
	st, err := p.Status()
	switch {
	case err != nil:
		return err
	case st.Unavailable != "":
		return errors.New("Mise à jour indisponible : " + st.Unavailable)
	case st.Newer == "":
		return errors.New("Newton est à jour.")
	case st.Busy():
		return errors.New("Une mise à jour est déjà demandée.")
	}
	p.change(func() {
		p.requested, p.postponed = true, ""
		// Affichée tout de suite comme demandée, sans attendre le passage du pilote.
		p.phase, p.target = PhaseWaiting, st.Newer
	})
	p.poke()
	return nil
}

// Status rend l'état affiché par les réglages.
func (p *Pilot) Status() (Status, error) {
	auto, err := p.Store.AutoUpdate()
	if err != nil {
		return Status{}, err
	}
	st := Status{Unavailable: p.Unavailable, Auto: auto, Newer: p.notice.Get()}
	if st.Newer != "" {
		if st.NewerFailed, err = p.Store.FailedUpdate(st.Newer); err != nil {
			return Status{}, err
		}
	}
	last, ok, err := p.Store.LastUpdate()
	if err != nil {
		return Status{}, err
	}
	if ok {
		st.Last = &last
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st.Phase, st.Target, st.Waiting, st.Postponed = p.phase, p.target, p.waiting, p.postponed
	st.Suspended = p.suspended
	return st, nil
}

func waitingText(a engine.Activity) string {
	var parts []string
	for _, c := range []struct {
		n           int
		one, plural string
	}{
		{a.Agents, "agent en cours", "agents en cours"},
		{a.Queued, "commande en attente", "commandes en attente"},
		{a.Integrations, "intégration en cours", "intégrations en cours"},
	} {
		switch {
		case c.n == 1:
			parts = append(parts, "1 "+c.one)
		case c.n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.plural))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ") + "."
}

func attempt() string {
	var raw [6]byte
	rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}
