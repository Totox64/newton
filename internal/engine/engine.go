// Package engine fait avancer les tickets en lançant les agents.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"newton/internal/agents"
	"newton/internal/forge"
	"newton/internal/gocache"
	"newton/internal/journal"
	"newton/internal/measure"
	"newton/internal/navigateur"
	"newton/internal/quota"
	"newton/internal/runner"
	"newton/internal/skill"
	"newton/internal/store"
	"newton/internal/subpick"
	"newton/internal/workflow"
)

// RunFunc lance une exécution du CLI et attend son résultat.
type RunFunc func(context.Context, runner.Spec) (runner.Result, error)

// Deps regroupe ce dont le moteur a besoin.
type Deps struct {
	Store      *store.Store
	DataDir    string
	ClaudeBin  string
	Run        RunFunc
	Now        func() time.Time // nil = time.Now
	Log        *slog.Logger     // nil = slog.Default()
	DockerSock string           // socket du Docker réservé aux agents
	RunDir     string           // dossier des sockets des exécutions ; "" = $XDG_RUNTIME_DIR/newton, sinon <données>/run
	// ModelFor choisit le modèle d'un agent pour un type de ticket. nil = agents.DefaultModel.
	ModelFor func(agent, kind string) string
	// Forge rend la plateforme d'un dépôt distant. nil = forge.For(remoteURL, "gh").
	Forge func(remoteURL string) forge.Forge
	// Quota plafonne les agents à la part de machine réglée. nil = pas de plafond.
	Quota *quota.Manager
	// Self est le chemin de l'exécutable newton, appelé par le hook et par les commandes des agents.
	// "" = l'exécutable courant.
	Self string
	// NoAutoAudit coupe l'audit automatique (instance de test).
	NoAutoAudit bool
	// OpenCopy fabrique dans dir la copie isolée de l'instance et la sert sur addr, pour la passe ergonomie ;
	// stop l'arrête. nil : la passe échoue.
	OpenCopy func(dir, addr string) (stop func(), err error)
	// Merged est appelé après la fusion d'un ticket du projet Newton : une nouvelle version est sur main.
	Merged func()
	// ChromeBin est l'exécutable de Chrome de la passe ergonomie ; "" : cherché sur le PATH.
	ChromeBin string
	// DesignSkill gives the frontend-design skill of the Designer's brief. nil: it is unavailable.
	DesignSkill func() (string, skill.State)
}

// tickInterval est le délai entre deux passages quand rien ne réveille la boucle :
// c'est lui qui fait repartir les tickets à la fin d'une pause de quota.
const tickInterval = 5 * time.Second

// quotaRetry est l'attente avant de réessayer quand le quota est atteint sans heure de réinitialisation connue.
const quotaRetry = 15 * time.Minute

// Engine choisit les tickets à faire avancer, lance leurs agents et applique leurs résultats.
type Engine struct {
	d    Deps
	wake chan struct{}
	wg   sync.WaitGroup // exécutions en cours

	tick   sync.Mutex // un seul passage d'ordonnancement à la fois
	frozen bool       // plus aucun lancement : Newton va redémarrer (sous tick)
	// held stops new agent launches while an update waits (see Hold). Atomic: the updater sets it under its own
	// lock, without waiting for a tick.
	held atomic.Bool

	mu    sync.Mutex
	runs  map[int64]running // exécution ou travail d'intégration en cours, par ticket
	stamp int64             // dernier horodatage de service donné à un projet

	polled     map[int64]time.Time // dernière lecture de la CI, par ticket
	pollErrors map[int64]int       // lectures ratées de suite de l'état d'une PR, par ticket
	cleaned    map[int64]time.Time // dernière tentative de nettoyage, par ticket
	// mergeChecked is when each ticket was last found free of conflict with the main branch, until its agent starts.
	mergeChecked map[int64]time.Time

	repoLocks map[string]*sync.Mutex // opérations git qui modifient un clone, une à la fois par clone
	portMu    sync.Mutex             // une attribution de plage de ports à la fois
	heldPorts map[int]bool           // plages tenues hors tickets (Éclaireur), sous portMu

	instance  string // jeton de l'instance, préfixe des marqueurs d'exécution
	ownRunDir bool   // le dossier des sockets est propre à l'instance : supprimé à l'arrêt
	runBase   string // parent de RunDir quand il est propre à l'instance

	settingsMu   sync.Mutex // fichier de réglages des agents, écrit une fois (réessayé après une erreur)
	settingsPath string

	measure *measurer // mesure des commandes des agents

	goCache *gocache.Cache // Go build cache reserved for the agents
	// trimGoCache reduces goCache (replaced in tests). It runs in the background, one at a time.
	trimGoCache func(context.Context) (int64, error)
	trimCtx     context.Context // cancelled when Newton stops
	stopTrim    context.CancelFunc
	trimMu      sync.Mutex
	trimming    bool      // a reduction is running, under trimMu
	trimAgain   bool      // another one was asked for meanwhile, under trimMu
	expireAt    time.Time // when to look again for an unused cache, zero: not to, under trimMu
	tmpOnce     sync.Once // whether agents can have their own /tmp is found out once
	tmpPrivate  bool

	journal *journal.Recorder // journal technique (nul sans base)

	cleanMu   sync.Mutex
	toClean   map[int64]bool // closed tickets whose files are to be cleaned, under cleanMu
	cleaning  bool           // a cleaning is running, under cleanMu
	lastSweep int64          // when all the closed tickets were last noted, in Unix seconds, under cleanMu

	scouting   map[int64]bool // Éclaireurs en cours, par projet
	scoutTries map[int64]int  // relances de l'Éclaireur, par projet
	auditing   int            // passes d'audit en cours
}

// running permet d'arrêter l'exécution en cours d'un ticket et d'attendre sa fin.
type running struct {
	cancel context.CancelFunc
	done   chan struct{}
	agent  bool // une exécution d'agent (compte dans les points) et non un travail d'intégration
}

// New construit le moteur.
func New(d Deps) *Engine {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	// Jeton propre à cette instance de Newton : les numéros d'exécution repartent de 1 dans chaque base
	// (instance de test, tests), le marqueur des processus et le dossier des sockets ne doivent pas coïncider.
	var raw [8]byte
	rand.Read(raw[:])
	instance := hex.EncodeToString(raw[:])
	ownRunDir := d.RunDir == ""
	runBase := ""
	if ownRunDir {
		base := filepath.Join(d.DataDir, "run")
		if x := os.Getenv("XDG_RUNTIME_DIR"); x != "" {
			base = filepath.Join(x, "newton")
		}
		runBase = base
		d.RunDir = filepath.Join(base, instance)
	}
	if d.ModelFor == nil {
		d.ModelFor = agents.DefaultModel
	}
	if d.Forge == nil {
		d.Forge = func(remoteURL string) forge.Forge { return forge.For(remoteURL, "gh") }
	}
	if d.Self == "" {
		d.Self = measure.Self()
	}
	var jr *journal.Recorder
	if d.Store != nil {
		// Le logger du moteur recopie ses erreurs dans le journal technique ; le logger d'origine reste sur la sortie d'erreur.
		jr = journal.New(d.Store, d.Log)
		d.Log = slog.New(journal.Handler(d.Log.Handler(), jr))
	}
	e := &Engine{d: d, journal: jr, instance: instance, ownRunDir: ownRunDir, runBase: runBase, wake: make(chan struct{}, 1), runs: map[int64]running{},
		polled: map[int64]time.Time{}, pollErrors: map[int64]int{}, cleaned: map[int64]time.Time{},
		mergeChecked: map[int64]time.Time{}, toClean: map[int64]bool{},
		repoLocks: map[string]*sync.Mutex{}, scouting: map[int64]bool{}, scoutTries: map[int64]int{}}
	e.measure = newMeasurer(e)
	e.goCache = newGoCache(d.DataDir, goCacheLimit)
	e.trimGoCache = func(ctx context.Context) (int64, error) { return e.goCache.Trim(ctx) }
	e.trimCtx, e.stopTrim = context.WithCancel(context.Background())
	return e
}

func (e *Engine) subDir(id int64) string {
	return filepath.Join(e.d.DataDir, "subs", strconv.FormatInt(id, 10))
}
func (e *Engine) repoDir(p store.Project) string { return filepath.Join(e.d.DataDir, "repos", p.Name) }

// lockRepo réserve le clone d'un projet pour une opération git qui le modifie (worktree, fetch, push, branches) :
// deux opérations simultanées se disputeraient ses verrous (.git/config). Rend de quoi le libérer.
func (e *Engine) lockRepo(p store.Project) (unlock func()) {
	e.mu.Lock()
	m, ok := e.repoLocks[p.Name]
	if !ok {
		m = &sync.Mutex{}
		e.repoLocks[p.Name] = m
	}
	e.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// forget oublie les entrées en mémoire d'un ticket terminé ou annulé, et nettoyé.
func (e *Engine) forget(id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.polled, id)
	delete(e.pollErrors, id)
	delete(e.cleaned, id)
	delete(e.mergeChecked, id)
}

// lockForge réserve le clone pour les opérations d'une plateforme locale, qui passent par git. Avec GitHub,
// les appels gh ne touchent pas au clone : aucun verrou, un gh lent ne bloque pas les autres tickets.
func (e *Engine) lockForge(p store.Project) (unlock func()) {
	if _, local := e.forgeOf(p).(forge.Local); local {
		return e.lockRepo(p)
	}
	return func() {}
}

func (e *Engine) worktreeDir(p store.Project, ticketID int64) string {
	return WorktreeDir(e.d.DataDir, p.Name, ticketID)
}

// WorktreeDir est le dossier de travail d'un ticket ; le ticket 0 est l'Éclaireur du projet.
func WorktreeDir(dataDir, project string, ticketID int64) string {
	if ticketID == 0 {
		return filepath.Join(dataDir, "worktrees", project, "eclaireur")
	}
	return filepath.Join(dataDir, "worktrees", project, strconv.FormatInt(ticketID, 10))
}

// PiecesDir renvoie le dossier des pièces jointes d'un ticket (maquettes, captures).
func (e *Engine) PiecesDir(ticketID int64) string {
	return filepath.Join(e.d.DataDir, "pieces", strconv.FormatInt(ticketID, 10))
}

// ensureSubDir crée le dossier de configuration de l'abonnement, lisible par l'utilisateur seul.
func (e *Engine) ensureSubDir(id int64) (string, error) {
	dir := e.subDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, os.Chmod(dir, 0o700)
}

// Run fait tourner la boucle d'ordonnancement : un passage à chaque réveil et à intervalle régulier.
// Rend la main après l'annulation de ctx et la fin des exécutions en cours.
func (e *Engine) Run(ctx context.Context) {
	e.logErr("socket de mesure des commandes", e.ensureMeasure())
	for ctx.Err() == nil {
		e.Tick(ctx)
		select {
		case <-ctx.Done():
		case <-e.wake:
		case <-time.After(tickInterval):
		}
	}
	// A reduction does not delay a restart: Recover asks for it again.
	e.stopTrim()
	e.Wait()
	e.measure.close()
	e.d.Quota.Stop()
	if e.ownRunDir {
		e.logErr("suppression du dossier des sockets", os.RemoveAll(e.d.RunDir))
	}
}

// mark rend le marqueur des processus d'une exécution, unique entre instances de Newton.
func (e *Engine) mark(runID int64) string { return e.instance + "-" + strconv.FormatInt(runID, 10) }

// Wake demande un passage d'ordonnancement. Ne bloque jamais.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Wait attend la fin des exécutions lancées.
func (e *Engine) Wait() { e.wg.Wait() }

// Tick fait un passage d'ordonnancement et renvoie le nombre d'exécutions et de travaux d'intégration lancés.
func (e *Engine) Tick(ctx context.Context) int {
	e.tick.Lock()
	defer e.tick.Unlock()
	if e.frozen {
		return 0
	}
	// A cleaning is not a run: it does not count in what Tick returns.
	e.startCleaning()
	e.checkGoCacheTerm()
	st := e.d.Store

	tickets, err := st.ActiveTickets()
	if err != nil {
		e.logErr("lecture des tickets", err)
		return 0
	}
	projects, err := st.Projects()
	if err != nil {
		e.logErr("lecture des projets", err)
		return 0
	}
	byID := map[int64]store.Project{}
	lastServed := map[int64]int64{}
	for _, p := range projects {
		byID[p.ID] = p
		lastServed[p.ID] = p.LastServedAt
	}

	// Les tickets en attente à un point d'arrêt repartent dès qu'ils sont devenus autonomes.
	running := 0
	for i, t := range tickets {
		// First, so that neither the validation nor the integration below takes a ticket with a defect still to be fixed.
		// Covers whatever put it back to "idle": answer, retry, end of a pause, CI files allowed, quota, restart.
		t = e.takeFindings(t)
		tickets[i] = t
		if t.State == "validation" && workflow.Autonomous(t, byID[t.ProjectID]) {
			p := byID[t.ProjectID]
			sent := false
			if next, err := st.UpdateTicket(t.ID, func(x *store.Ticket) {
				if !workflow.Autonomous(*x, p) {
					return
				}
				if v, err := workflow.Validate(*x); err == nil {
					*x, sent = workflow.TakeFindings(v)
				}
			}); err == nil {
				tickets[i] = next
				if sent {
					e.returnForFindings(t.ID)
				}
			} else {
				e.logErr("reprise d'un ticket devenu autonome", err)
			}
		}
		// L'intégration n'est pas un agent : elle ne prend pas de place dans la limite.
		if tickets[i].State == "running" && tickets[i].Step != "integration" {
			running++
		}
	}
	launched := e.integrationJobs(ctx, tickets)

	subs, err := st.Subscriptions()
	if err != nil {
		e.logErr("lecture des abonnements", err)
		return launched
	}
	if len(subs) == 0 {
		return launched
	}
	weights, err := st.AllWeights()
	if err != nil {
		e.logErr("lecture des poids", err)
		return launched
	}
	now := e.d.Now()
	// Un épuisement dont l'heure de reprise est passée est levé en base : les écrans s'en aperçoivent,
	// et les tickets du projet repartent seuls.
	for i, s := range subs {
		if s.ExhaustedUntil > 0 && s.ExhaustedUntil <= now.Unix() {
			if err := st.SetExhaustedUntil(s.ID, 0); err != nil {
				e.logErr("fin de la pause de quota", err)
				continue
			}
			e.resumeSub(s)
			subs[i].ExhaustedUntil = 0
		}
	}
	// Une fenêtre au seuil dont la réinitialisation est passée est remise à 0 en base : la fin de la rareté
	// change la base, les écrans s'en aperçoivent.
	for i, s := range subs {
		five, seven := subpick.Elapsed(s, now)
		if five {
			if err := st.ClearWindow(s.ID, "five_hour"); err != nil {
				e.logErr("fin d'une fenêtre de 5 heures", err)
			} else {
				subs[i].FiveHourUtil = 0
			}
		}
		if seven {
			if err := st.ClearWindow(s.ID, "seven_day"); err != nil {
				e.logErr("fin d'une fenêtre de 7 jours", err)
			} else {
				subs[i].SevenDayUtil = 0
			}
		}
	}
	// Held: nothing below may be claimed or created, so that everything waits untouched.
	if e.held.Load() {
		return launched
	}
	pending := workflow.Pending(tickets)
	var projectRuns []int64
	for _, p := range projects {
		if p.LaunchState == "" {
			projectRuns = append(projectRuns, p.ID)
		}
	}
	e.autoAudit(projects, subs, weights, now)
	// La passe d'audit en attente demande, elle aussi, un abonnement.
	if a, ok, err := st.OpenAudit(); err != nil {
		e.logErr("lecture de l'audit", err)
	} else if ok && a.State == store.AuditIdle && byID[a.ProjectID].IsNewton {
		projectRuns = append(projectRuns, a.ProjectID)
	}
	// Près de la limite d'un abonnement (rareté), ses tokens restants vont d'abord aux projets de plus gros poids
	// dont le prochain lancement irait dessus ; un projet plus faible se replie sur un autre abonnement, ou attend.
	claims := subpick.Demand(pending, projectRuns, subs, weights, now)
	// L'abonnement de chaque projet est choisi à chaque passage ; rien n'est réservé.
	choice := map[int64]store.Subscription{}
	for _, p := range projects {
		if s, ok := subpick.ChooseOpen(subs, weights[p.ID], claims, now); ok {
			choice[p.ID] = s
		}
	}
	choose := func(projectID int64) (store.Subscription, bool) {
		s, ok := choice[projectID]
		return s, ok
	}

	// Les Éclaireurs passent avant les tickets non PRIO : les Testeurs partiront de leur fiche. Ils comptent comme agents.
	running += e.scouts() + e.audits()
	// La limite est relue à chaque tour : un réglage s'applique sans redémarrer. Illisible, aucun agent ne part.
	limit, err := st.MaxAgents()
	if err != nil {
		e.logErr("lecture de la limite d'agents", err)
		return launched
	}
	// Chaque ticket candidat reçoit son abonnement. Un ticket sans abonnement utilisable n'est pas candidat :
	// il ne prend pas de place dans la limite d'agents. Une exécution coupée par le quota suit la règle d'un
	// lancement : elle reprend sa session sur l'abonnement choisi (le sien ou un autre), et attend sinon.
	assigned := map[int64]store.Subscription{}
	usable := func(t store.Ticket) bool {
		// A background work still running on the ticket, or a branch not checked yet: not now.
		if e.busy(t.ID) || e.mergeCheckDue(t) {
			return false
		}
		s, ok := choose(t.ProjectID)
		if ok {
			assigned[t.ID] = s
		}
		return ok
	}
	launched += e.mergeCheckJobs(ctx, tickets, choose)
	// start lance les tickets candidats acceptés par want, dans la limite de slots.
	start := func(slots int, want func(store.Ticket) bool) {
		ok := func(t store.Ticket) bool { return want(t) && usable(t) }
		for _, t := range workflow.PickWhere(tickets, lastServed, slots, ok) {
			if claimed, err := st.Claim(t.ID, "idle"); err != nil || !claimed {
				e.logErr("prise d'un ticket", err)
				continue
			}
			// Le tour de rôle du passage suivant tient compte de ce lancement.
			lastServed[t.ProjectID] = e.nextStamp()
			e.logErr("tour de rôle des projets", st.TouchProject(t.ProjectID, lastServed[t.ProjectID]))
			e.launch(ctx, t.ID, assigned[t.ID])
			running++
			launched++
		}
	}
	// Les tickets PRIO partent d'abord, avant les Éclaireurs et l'audit, sans plafond de places.
	start(len(tickets), func(t store.Ticket) bool { return t.Prio })
	n := e.scoutJobs(ctx, projects, choose, workflow.AgentSlots(running, limit))
	running += n
	launched += n
	// La passe d'audit part après les Éclaireurs et avant les autres tickets. Elle compte comme un agent.
	n = e.auditJobs(ctx, projects, choose, workflow.AgentSlots(running, limit))
	running += n
	launched += n
	start(workflow.AgentSlots(running, limit), func(t store.Ticket) bool { return !t.Prio })
	return launched
}

// takeFindings sends a ticket which is not paused to the Developer if a defect to be fixed waits for it, and returns
// the ticket as it now is.
func (e *Engine) takeFindings(t store.Ticket) store.Ticket {
	if _, ok := workflow.TakeFindings(t); !ok || t.Paused {
		return t
	}
	sent := false
	next, err := e.d.Store.UpdateTicket(t.ID, func(x *store.Ticket) {
		if x.Paused {
			return
		}
		var n store.Ticket
		if n, sent = workflow.TakeFindings(*x); sent {
			*x = n
		}
	})
	if err != nil {
		e.logErr("renvoi au Développeur pour un défaut à traiter", err)
		return t
	}
	if sent {
		e.returnForFindings(t.ID)
	}
	return next
}

// nextStamp rend un horodatage strictement croissant, pour servir les projets à tour de rôle
// même quand plusieurs lancements tombent au même instant.
func (e *Engine) nextStamp() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stamp = max(e.stamp+1, e.d.Now().UnixNano())
	return e.stamp
}

// launch démarre l'exécution d'un ticket déjà pris, dans une goroutine suivie.
func (e *Engine) launch(ctx context.Context, ticketID int64, sub store.Subscription) {
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	e.mu.Lock()
	e.runs[ticketID] = running{cancel: cancel, done: done, agent: true}
	e.mu.Unlock()
	e.forgetMergeCheck(ticketID)
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer e.Wake()
		defer func() {
			e.mu.Lock()
			delete(e.runs, ticketID)
			e.mu.Unlock()
			cancel()
			close(done)
		}()
		e.execute(runCtx, ticketID, sub)
	}()
}

// Recover remet en attente les tickets dont l'exécution a été coupée par un arrêt de Newton.
// Après un arrêt brutal, des agents ont pu survivre : ils sont arrêtés d'abord, pour qu'un ticket
// ne reparte jamais avec deux agents dans le même espace de travail.
// À n'appeler qu'au démarrage, en tenant le verrou du dossier de données.
func (e *Engine) Recover() error {
	// Le groupe de l'instance est arrêté d'abord, avec tout ce que les exécutions précédentes y ont laissé,
	// puis recréé avec la part enregistrée.
	e.d.Quota.Reset()
	// Puis les groupes des instances disparues sans arrêt propre (instances de test tuées).
	e.d.Quota.Sweep()
	defer e.applyShare()
	if e.ownRunDir {
		cleanRunDirs(e.runBase, e.d.RunDir)
	}
	if e.d.DockerSock != "" {
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.sweepDocker()
		}()
	}
	if _, err := runner.KillOrphans(filepath.Join(e.d.DataDir, "subs")); err != nil {
		return err
	}
	e.privateTmp() // tried at startup, so that the warning shows then
	e.killTmps()
	// No orphan agent is left: the Go cache can be brought back under its limit.
	e.requestTrim()
	// La copie d'une passe ergonomie coupée par un arrêt brutal.
	e.logErr("suppression du dossier de l'audit", navigateur.Remove(e.auditRoot()))
	// Le journal technique ne garde que EventRetention : purge une fois, au démarrage.
	e.logErr("purge du journal technique", e.purgeEvents())
	if _, err := e.d.Store.InterruptRunning(); err != nil {
		return err
	}
	e.cleanTmps()
	// The files of the closed tickets are removed by the first Tick: the pages do not wait for it.
	e.queueClosedTickets()
	return nil
}

func (e *Engine) purgeEvents() error {
	_, err := e.d.Store.PurgeEvents(e.d.Now().Add(-store.EventRetention))
	return err
}

// TestSubscription vérifie qu'un abonnement fonctionne par une exécution minimale, hors de tout ticket.
func (e *Engine) TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error) {
	sub, err := e.d.Store.Subscription(subscriptionID)
	if err != nil {
		return runner.Result{}, err
	}
	configDir, err := e.ensureSubDir(sub.ID)
	if err != nil {
		return runner.Result{}, err
	}
	workDir, err := os.MkdirTemp("", "newton-essai-*")
	if err != nil {
		return runner.Result{}, fmt.Errorf("dossier temporaire : %w", err)
	}
	defer os.RemoveAll(workDir)
	res, err := e.d.Run(ctx, runner.Spec{
		Binary: e.d.ClaudeBin, WorkDir: workDir, ConfigDir: configDir, Token: sub.Token,
		Model: "haiku", Prompt: "Réponds seulement OK", Timeout: 2 * time.Minute,
	})
	e.recordQuota(sub.ID, res)
	if err == nil && !res.IsError {
		// Un essai réussi prouve que le quota est de nouveau disponible.
		err := e.d.Store.SetExhaustedUntil(sub.ID, 0)
		e.logErr("fin de la pause de quota", err)
		if err == nil && sub.ExhaustedUntil > 0 {
			e.resumeSub(sub)
		}
		e.Wake()
	}
	return res, err
}

func (e *Engine) recordQuota(subscriptionID int64, res runner.Result) {
	if res.Quota == nil {
		return
	}
	e.logErr("enregistrement du quota", e.d.Store.UpdateQuota(subscriptionID, store.QuotaUpdate{
		Status:       res.Quota.Status,
		FiveHourUtil: res.Quota.FiveHour.Utilization, FiveHourResetsAt: res.Quota.FiveHour.ResetsAt,
		SevenDayUtil: res.Quota.SevenDay.Utilization, SevenDayResetsAt: res.Quota.SevenDay.ResetsAt,
	}))
}
