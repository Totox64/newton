package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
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
	PhaseCI       = "ci" // requested, and waiting for the CI: nothing is suspended
	PhaseBuilding = "construction"
	PhaseStopping = "arret"
	PhaseControl  = "controle"
)

// stepEvery est l'écart entre deux passages du pilote : c'est lui qui voit venir le moment calme.
const stepEvery = 2 * time.Second

// SuspendAfter is how long an update may wait for a calm moment before no new agent is launched.
const SuspendAfter = 10 * time.Minute

// Bounds, in hours, of the delay between two suspensions for automatic updates; 0 means no delay.
const (
	MinSuspendDelay = 0
	MaxSuspendDelay = 24
)

// ValidSuspendDelay reads what the user typed as that delay.
func ValidSuspendDelay(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < MinSuspendDelay || n > MaxSuspendDelay {
		return 0, fmt.Errorf("Indique un nombre entier d'heures, de %d à %d.", MinSuspendDelay, MaxSuspendDelay)
	}
	return n, nil
}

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
	// SuspendFrom is when Newton may suspend the launches for the waiting automatic update, zero when the delay
	// between two suspensions does not hold it back.
	SuspendFrom time.Time
	Last        *store.Update

	// The following fields stay empty when no CI is read.
	HeadCI     string // state of the CI of Newer, "" while not read
	CIReason   string // why the CI cannot be read
	CILink     string // page of the CI of Newer
	Goal       string // commit that will be installed, "" if none
	GoalFailed bool   // Goal has already failed
	Confirm    string // commit whose install needs a confirmation, "" when none is due
	Dropped    bool   // a request was dropped: the CI is green on no recent commit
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
	// CI reads the CI of main from its head. With it, the newest green commit is installed instead of the head.
	// nil: there is no CI to read.
	CI      func(ctx context.Context, head string) (History, error)
	Build   func(ctx context.Context, commit string) error
	Restart func() // arrête Newton avec ExitUpdate
	Log     *slog.Logger
	Now     func() time.Time // nil: time.Now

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
	upcoming  time.Time // end of the delay still to come at the last pass: pages reload when it expires
	logged    bool      // the start of the suspension is in the journal and its end is not yet

	ci           ciReading
	seen         map[string]time.Time // when Newton first saw each candidate
	postponedFor string               // commit whose build was postponed
	forced       string               // commit to install despite its CI, "" if none
	dropped      string               // head of main when a request was dropped for lack of a green commit
}

// ciReading is what the last reading of main said of its CI. Its zero value: nothing read.
type ciReading struct {
	head    string
	commits []candidate // newest first
	hasCI   bool
	err     string // why the CI could not be read
}

// goal returns the commit to install when head is the newest commit of main, "" if none. Called under p.mu.
func (p *Pilot) goal(head string) string {
	switch {
	case p.CI == nil:
		return head
	case p.forced != "":
		return p.forced
	case p.ci.head != head || p.ci.err != "":
		return ""
	}
	return newestGreen(p.ci.commits, p.ci.hasCI)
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

// recheckRunning is how often the CI is read again while a candidate is running.
const recheckRunning = time.Minute

// NextCheck is how long after a reading of main the next one is due.
func (p *Pilot) NextCheck() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ci.err == "" && anyRunning(p.ci.commits) {
		return recheckRunning
	}
	return Interval
}

// Recheck reads main and its CI again between two full checks: a postponed build stays so for the same target.
func (p *Pilot) Recheck(ctx context.Context) { p.read(ctx, false) }

// Run regarde main au démarrage puis toutes les Interval, plus souvent tant qu'une CI est en cours, et fait avancer
// la mise à jour.
func (p *Pilot) Run(ctx context.Context) {
	wake := p.channel()
	var full, last time.Time
	for ctx.Err() == nil {
		p.mu.Lock()
		due := p.checkNow || time.Since(full) >= Interval
		p.checkNow = false
		p.mu.Unlock()
		switch {
		case due:
			p.CheckNow(ctx)
			full, last = time.Now(), time.Now()
		case time.Since(last) >= p.NextCheck():
			p.Recheck(ctx)
			last = time.Now()
		}
		p.Step(ctx)
		select {
		case <-ctx.Done():
		case <-wake:
		case <-time.After(stepEvery):
		}
	}
	// Launches stay held: agents must not start only to be cut.
	p.mu.Lock()
	defer p.mu.Unlock()
	p.logEnd("arrêt de Newton")
}

// unreadable says the last reading does not tell the state of the CI. Called under p.mu.
func (p *Pilot) unreadable() bool {
	return p.ci.err != "" || len(p.ci.commits) > 0 && p.ci.commits[0].State == CIUnreadable
}

// toConfirm is the head of main when installing it needs a confirmation, "" when none is due: there is no commit to
// install and none is expected to turn green. Called under p.mu.
func (p *Pilot) toConfirm() string {
	head := p.notice.Get()
	switch {
	case p.CI == nil || p.Unavailable != "" || head == "" || p.ci.head != head || p.goal(head) != "":
		return ""
	case p.phase != "" && p.phase != PhaseCI:
		return ""
	case !p.unreadable() && anyRunning(p.ci.commits):
		return ""
	}
	return head
}

// settle keeps a request consistent with the last reading of the CI. Called under p.mu.
func (p *Pilot) settle(head string) {
	if p.CI == nil || p.ci.head != head || p.ci.err != "" {
		return
	}
	if p.forced != "" {
		// The agreement ends when the commit leaves main or a newer one turns green.
		i := slices.IndexFunc(p.ci.commits, func(c candidate) bool { return c.SHA == p.forced })
		if i < 0 || newestGreen(p.ci.commits[:i], true) != "" {
			p.forced = ""
		}
	}
	if p.requested && p.goal(head) == "" && !p.unreadable() && !anyRunning(p.ci.commits) {
		p.requested, p.dropped = false, head
	}
}

// CheckNow regarde main et sa CI. Sans CI à lire, une erreur (pas de réseau) est journalisée et laisse l'avis
// tel quel ; avec une CI, elle la rend illisible.
func (p *Pilot) CheckNow(ctx context.Context) { p.read(ctx, true) }

// read looks at main. A full check also tries a postponed build again; a partial one only if the target changed.
func (p *Pilot) read(ctx context.Context, full bool) {
	follow := p.CI != nil && p.Unavailable == ""
	var reading ciReading
	newer, err := p.Check(ctx)
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return
		}
		p.logger().Warn("vérification de la version", "erreur", err)
		newer = p.notice.Get()
		if !follow || newer == "" {
			return
		}
		full = false
		reading = ciReading{head: newer, err: "Dépôt distant injoignable : " + err.Error()}
	case follow && newer != "":
		history, err := p.CI(ctx, newer)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			p.logger().Warn("lecture de la CI de main", "erreur", err)
			reading = ciReading{head: newer, err: err.Error()}
		default:
			reading = p.readingOf(newer, history)
		}
	}
	p.change(func() {
		p.notice.Set(newer)
		p.ci = reading
		// une construction reportée est retentée à la vérification suivante
		if goal := p.goal(newer); full || (goal != "" && goal != p.postponedFor) {
			p.postponed = ""
		}
	})
}

func (p *Pilot) readingOf(head string, h History) ciReading {
	if len(h.Commits) == 0 {
		return ciReading{head: head, err: "aucun commit à examiner sur main"}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	seen := make(map[string]time.Time, len(h.Commits))
	for _, c := range h.Commits {
		at, ok := p.seen[c.SHA]
		if !ok {
			at = now
		}
		seen[c.SHA] = at
	}
	p.seen = seen
	age := func(sha string) time.Duration { return now.Sub(seen[sha]) }
	return ciReading{head: head, commits: candidates(h, age), hasCI: h.HasCI}
}

// change applique fn sous le verrou et signale un changement s'il y en a un de visible.
func (p *Pilot) change(fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	view := func() string {
		return fmt.Sprint(p.notice.Get(), p.requested, p.phase, p.target, p.waiting, p.postponed, p.broken, p.suspended, p.ci,
			p.forced, p.dropped, p.upcoming)
	}
	before := view()
	fn()
	// The only way out of a suspension besides Resume and SetAuto: no update waits for a calm moment any more.
	if p.phase == "" || p.phase == PhaseCI {
		p.release("plus aucune mise à jour en attente")
	}
	if p.phase != PhaseWaiting {
		p.upcoming = time.Time{}
	}
	if view() != before {
		p.revision.Add(1)
	}
}

// release forgets the wait and lets agents start again; cause goes to the journal. Called under p.mu.
func (p *Pilot) release(cause string) {
	p.logEnd(cause)
	p.since = time.Time{}
	if p.suspended {
		p.suspended = false
		p.Engine.Hold(false)
	}
}

// logStart notes the suspension in the technical journal. Called under p.mu.
func (p *Pilot) logStart(target string) {
	p.logged = p.addEvent(store.EventSuspensionDebut,
		"La mise à jour vers "+store.ShortSHA(target)+" attend un moment calme.")
}

// logEnd notes the end of the suspension, once. Called under p.mu.
func (p *Pilot) logEnd(cause string) {
	if !p.logged {
		return
	}
	p.logged = false
	p.addEvent(store.EventSuspensionFin, "Lancements repris : "+cause+".")
}

// addEvent writes to the technical journal. A failure is logged and changes nothing to the suspension.
func (p *Pilot) addEvent(kind, message string) bool {
	if err := p.Store.AddEvent(store.Event{At: p.now(), Kind: kind, Message: message}); err != nil {
		p.logger().Error("écriture au journal technique", "erreur", err)
		return false
	}
	return true
}

// Resume lets agents start again at once. The update stays pending, and suspends them again after SuspendAfter
// without a calm moment. Without effect when nothing is suspended or the build has started (stale page).
func (p *Pilot) Resume() {
	p.change(func() {
		if p.suspended && p.phase == PhaseWaiting {
			p.release("« Reprendre les lancements »")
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

// suspendFrom is when the delay since the last successful automatic update ends, zero when there is no delay.
func (p *Pilot) suspendFrom() (time.Time, error) {
	hours, err := p.Store.SuspendDelay()
	if err != nil || hours == 0 {
		return time.Time{}, err
	}
	last, ok, err := p.Store.LastAutoUpdate()
	if err != nil || !ok {
		return time.Time{}, err
	}
	return last.Add(time.Duration(hours) * time.Hour), nil
}

func (p *Pilot) wait(target string, a engine.Activity) {
	// Read at each pass, so that a new setting applies at once. Unreadable: nothing is suspended at this pass.
	from, err := p.suspendFrom()
	if err != nil {
		p.logger().Error("lecture du délai entre deux suspensions", "erreur", err)
	}
	p.change(func() {
		p.phase, p.target, p.waiting = PhaseWaiting, target, waitingText(a)
		if p.since.IsZero() {
			p.since = p.now()
		}
		now := p.now()
		p.upcoming = time.Time{}
		if !p.requested && from.After(now) {
			p.upcoming = from
		}
		// An update asked for by the button ignores the delay.
		due := p.requested || err == nil && !now.Before(from)
		if !p.suspended && due && now.Sub(p.since) >= SuspendAfter {
			p.suspended = true
			p.Engine.Hold(true)
			p.logStart(target)
		}
	})
}

// Step fait avancer la mise à jour d'un cran. Appelé par Run seulement (et par les tests) : jamais deux à la fois.
func (p *Pilot) Step(ctx context.Context) {
	newer := p.notice.Get()
	p.mu.Lock()
	stopping := p.phase == PhaseStopping
	p.mu.Unlock()
	if stopping {
		return
	}
	var target string
	var requested, postponed, broken bool
	p.change(func() {
		if newer == "" {
			p.requested, p.forced, p.dropped = false, "", ""
		}
		p.settle(newer)
		target, requested, postponed, broken = p.goal(newer), p.requested, p.postponed != "", p.broken
	})
	if p.Unavailable != "" || broken || newer == "" || postponed {
		p.idle()
		return
	}
	// Without a target, nothing waits for a calm moment: launches are never suspended.
	if target == "" {
		if requested {
			p.change(func() { p.phase, p.target, p.waiting = PhaseCI, "", "" })
		} else {
			p.idle()
		}
		return
	}
	if !p.wanted(target) {
		p.idle()
		return
	}
	if a := p.Engine.Activity(); !a.Calm() {
		p.wait(target, a)
		return
	}
	started := time.Now()
	if p.built != target {
		p.change(func() { p.phase, p.target, p.waiting = PhaseBuilding, target, "" })
		if err := p.Build(ctx, target); err != nil {
			p.buildFailed(ctx, target, started, err)
			return
		}
		p.built = target
		if s, err := p.Dir.State(); err == nil {
			if err := p.Dir.Prune(s.Previous); err != nil {
				p.logger().Warn("ménage des anciennes versions", "erreur", err)
			}
		}
	}
	a, ok := p.Engine.Freeze()
	// Switched off during the build: nothing leaves, and a refused freeze must not show a wait again.
	if !p.wanted(target) {
		if ok {
			p.Engine.Thaw()
		}
		p.idle()
		return
	}
	if !ok {
		p.wait(target, a)
		return
	}
	s, err := p.Dir.State()
	if err == nil {
		id := attempt()
		p.markAuto(id)
		s.Pending = &Pending{Attempt: id, Commit: target, From: p.Commit, Started: started}
		err = p.Dir.SaveState(s)
	}
	if err != nil {
		p.logger().Error("préparation de la mise à jour", "erreur", err)
		p.Engine.Thaw()
		p.change(func() {
			p.postponed, p.postponedFor, p.phase = "Dossier de mise à jour inaccessible.", target, ""
			p.release("mise à jour reportée")
		})
		return
	}
	p.change(func() {
		p.phase, p.target, p.waiting = PhaseStopping, target, ""
		// Written before Newton stops; launches stay held until then.
		p.logEnd("la mise à jour vers " + store.ShortSHA(target) + " part")
	})
	p.Restart()
}

// markAuto remembers that attempt was not asked for by the button: only such an update starts a delay. Kept in the
// database because an older launcher would drop an unknown field of the state file.
func (p *Pilot) markAuto(attempt string) {
	p.mu.Lock()
	requested := p.requested
	p.mu.Unlock()
	if requested {
		return
	}
	if err := p.Store.MarkAutoAttempt(attempt); err != nil {
		p.logger().Error("enregistrement de la mise à jour automatique", "erreur", err)
	}
}

func (p *Pilot) buildFailed(ctx context.Context, commit string, started time.Time, err error) {
	var postponed Postponed
	var failed BuildError
	switch {
	case ctx.Err() != nil:
		return // Newton is stopping: releasing now would start agents only to cut them
	case errors.As(err, &postponed):
		p.logger().Warn("mise à jour reportée", "erreur", err)
		p.change(func() {
			p.postponed, p.postponedFor, p.phase, p.target = postponed.Reason, commit, "", ""
			p.release("mise à jour reportée")
		})
		return
	default:
		text := err.Error()
		if errors.As(err, &failed) {
			text = failed.Output
		}
		p.record(store.Update{Attempt: attempt(), Commit: commit, From: p.Commit, Stage: store.StageConstruction,
			Error: text, Started: started, At: time.Now()})
		p.change(func() {
			p.requested, p.forced = false, ""
			p.release("la mise à jour vers " + store.ShortSHA(commit) + " a échoué à la construction")
		})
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
	p.closeLeftOpen()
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

// closeLeftOpen ends, in the journal, a suspension a brutal stop left open.
func (p *Pilot) closeLeftOpen() {
	open, err := p.Store.SuspensionOpen()
	if err != nil {
		p.logger().Error("lecture du journal technique", "erreur", err)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if open && !p.logged {
		p.addEvent(store.EventSuspensionFin, "Lancements repris : Newton a redémarré.")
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
				p.release("« Mise à jour automatique » coupée")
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
	case st.Confirm != "":
		return errors.New("La CI de main n'est pas verte : confirme l'installation.")
	}
	phase, target := PhaseWaiting, st.Newer
	if p.CI != nil {
		if target = st.Goal; target == "" {
			phase = PhaseCI
		}
	}
	p.change(func() {
		p.requested, p.postponed, p.dropped = true, "", ""
		// Affichée tout de suite comme demandée, sans attendre le passage du pilote.
		p.phase, p.target = phase, target
	})
	p.poke()
	return nil
}

// Force asks for commit to be installed despite its CI. It refuses any other commit than the one the warning
// announced, and everything when no warning is due.
func (p *Pilot) Force(commit string) error {
	err := errors.New("Aucune confirmation n'est attendue pour ce commit : recharge la page.")
	p.change(func() {
		if commit == "" || p.toConfirm() != commit {
			return
		}
		p.requested, p.forced, p.postponed, p.dropped = true, commit, "", ""
		p.phase, p.target, err = PhaseWaiting, commit, nil
	})
	p.poke()
	return err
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
	st.Phase, st.Target, st.Waiting, st.Postponed = p.phase, p.target, p.waiting, p.postponed
	st.Suspended = p.suspended
	p.describeCI(&st)
	st.Confirm = p.toConfirm()
	st.Dropped = st.Newer != "" && p.dropped == st.Newer && st.Goal == ""
	requested := p.requested
	p.mu.Unlock()
	if st.Phase == PhaseWaiting && !requested && !st.Suspended {
		from, err := p.suspendFrom()
		if err != nil {
			return Status{}, err
		}
		if from.After(p.now()) {
			st.SuspendFrom = from
		}
	}
	if st.Goal != "" {
		if st.GoalFailed, err = p.Store.FailedUpdate(st.Goal); err != nil {
			return Status{}, err
		}
	}
	return st, nil
}

// describeCI fills in what the settings show of the CI. Called under p.mu.
func (p *Pilot) describeCI(st *Status) {
	if p.CI == nil || st.Newer == "" || p.ci.head != st.Newer {
		return
	}
	st.Goal = p.goal(st.Newer)
	if p.ci.err != "" {
		st.HeadCI, st.CIReason = CIUnreadable, p.ci.err
		return
	}
	head := p.ci.commits[0]
	st.HeadCI, st.CILink = head.State, head.Link
	if head.State == CIUnreadable {
		st.CIReason = "plus de 100 contrôles : la liste est incomplète."
	}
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
