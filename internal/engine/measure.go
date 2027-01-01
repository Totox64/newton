package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"newton/internal/actweight"
	"newton/internal/measure"
	"newton/internal/mesures"
	"newton/internal/quota"
	"newton/internal/store"
	"newton/internal/workflow"
)

// maxCommand is the longest a command runs, from its start: Newton stops it then, with the processes it started.
const maxCommand = 60 * time.Minute

// stopMessage is written on the error output of a command stopped at maxCommand.
var stopMessage = fmt.Sprintf("\nNewton : commande arrêtée au bout de %d min, la durée maximale d'une commande.\n", int(maxCommand/time.Minute))

// measurer reçoit les appels du hook et des commandes des agents (socket de l'instance), et mesure chaque commande
// de l'extérieur : Newton reste hors du groupe plafonné, rien n'est à tuer pour que la mesure survive à un signal,
// au délai de l'outil Bash ou au plafond mémoire.
type measurer struct {
	e    *Engine
	sock string

	mu      sync.Mutex
	ln      net.Listener
	serving chan struct{}
	runs    map[string]measuredRun // par marqueur d'exécution
	pending map[string]pendingCmd  // jetons rendus par le hook, pas encore démarrés
	uses    map[useKey]string      // token of each Bash call whose result has not been followed yet
	notices map[string]*notice     // by token, what to tell the agent once the command has ended
	ctx     context.Context
	cancel  context.CancelFunc
	watches sync.WaitGroup // surveillances de commandes en cours

	// File d'attente et points : tout est en mémoire, un redémarrage de Newton repart d'un état vide.
	queue      []*waiter            // commandes pesées qui attendent des points libres
	counted    map[string]*cmdState // commandes pesées passées et pas finies, par jeton
	served     map[int64]int64      // dernier passage par projet, pour le tour de rôle
	stamp      int64
	seq        int64
	version    int64
	quit       chan struct{} // fermé quand le service s'arrête : les hooks en attente sont libérés
	forceAfter time.Duration // attente au bout de laquelle une commande passe de force
	startGrace time.Duration // délai laissé à une commande admise pour démarrer avant de rendre ses points
	maxCommand time.Duration // longest a command runs before Newton stops it (shortened in tests)
	restPoll   time.Duration // interval between two readings of what a command left behind (shortened in tests)

	// movedAt est le dernier mouvement de la file : passage d'une commande pesée, ou file qui cesse d'être vide.
	// stallStep compte les minutes de blocage déjà signalées par la version (0 : file qui avance).
	movedAt    time.Time
	stallStep  int
	stallAfter time.Duration
	// Idle wait: warning threshold, minimal duration of an idle command, reading interval (shortened in tests).
	idleAfter, idleMin, idlePoll time.Duration
	// protectedSeen est le nombre de commandes protégées déjà signalées par la version.
	protectedSeen int

	protectAfter time.Duration // wait after which only higher-priority commands may still pass a command

	// weigh calcule le poids d'une commande ; remplacé dans les tests.
	weigh func(info runInfo, command string) int
}

// runInfo dit à quel projet et à quel ticket appartient une exécution : l'ordre de la file et le poids en dépendent.
type runInfo struct {
	ProjectID   int64
	ProjectName string
	Agent       string // agent d'une exécution de projet (Éclaireur, Auditeur)
	TicketID    int64  // 0 : exécution de projet
	Step        string
	Position    int64
	Prio        bool
	Workdir     string
	// ContextWarning is what the agent is told once when its context goes over contextLimit; "" for nothing.
	ContextWarning string
}

// runWait cumule le temps pendant lequel au moins une commande de l'exécution attend dans la file.
type runWait struct {
	waiting int
	since   time.Time
	total   time.Duration
}

// elapsed is the time during which at least one command of the run has been queued, up to now.
func (w *runWait) elapsed(now time.Time) time.Duration {
	if w.waiting == 0 {
		return w.total
	}
	return w.total + now.Sub(w.since)
}

type measuredRun struct {
	id    int64
	slice string // "" sans plafond
	mark  string
	info  runInfo
	wait  *runWait
	idle  *idleRun
	ctx   *runContext
}

// runContext is the context last read by a run, and whether the run has been told it is too large. Under m.mu.
type runContext struct {
	tokens int64
	warned bool
}

type pendingCmd struct {
	run     measuredRun
	command string
	weight  int              // poids avec lequel la commande a été comptée (0 : non pesée)
	waitMS  int64            // temps passé dans la file d'attente
	origin  actweight.Origin // origine du poids, fixée au passage au hook ("" : inconnue)
	// state : les points tenus par la commande, nil si elle n'en tient pas (non pesée).
	state *cmdState
}

// waiter est une commande pesée qui attend dans le hook.
type waiter struct {
	cmd     workflow.Cmd
	run     measuredRun
	command string
	since   time.Time
	ready   chan struct{} // fermé quand la décision est prise
	token   string        // "" : la commande ne passe pas (exécution arrêtée)
	forced  bool
	origin  actweight.Origin
}

// cmdState est une commande qui tient ou peut tenir des points : une commande pesée passée, attendue par l'agent, puis
// ce qu'elle laisse derrière elle (rest). Elle reste comptée jusqu'à release.
type cmdState struct {
	mark    string
	weight  int
	info    runInfo
	command string
	since   time.Time
	forced  bool
	// rest: the shell has ended, weight follows what the processes left in the group use.
	rest bool
}

func newMeasurer(e *Engine) *measurer {
	return &measurer{e: e, sock: filepath.Join(e.d.RunDir, "hook.sock"), runs: map[string]measuredRun{}, pending: map[string]pendingCmd{},
		uses: map[useKey]string{}, notices: map[string]*notice{},
		counted: map[string]*cmdState{}, served: map[int64]int64{}, forceAfter: measure.HookTimeout - forceMargin, startGrace: startGrace, maxCommand: maxCommand, restPoll: restPoll, stallAfter: StallAfter,
		protectAfter: ProtectAfter, idleAfter: IdleAfter, idleMin: idleMin, idlePoll: idlePoll}
}

// ensureMeasure ouvre le socket de l'instance s'il ne l'est pas.
func (e *Engine) ensureMeasure() error { return e.measure.open() }

func (m *measurer) open() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ln != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.sock), 0o700); err != nil {
		return err
	}
	os.Remove(m.sock)
	ln, err := net.Listen("unix", m.sock)
	if err != nil {
		return err
	}
	os.Chmod(m.sock, 0o600)
	if err := m.writeLauncher(); err != nil {
		ln.Close()
		os.Remove(m.sock)
		return err
	}
	m.ln = ln
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.serving = make(chan struct{})
	m.quit = make(chan struct{})
	m.watches.Add(1)
	go func(ctx context.Context) {
		defer m.watches.Done()
		m.idleLoop(ctx)
	}(m.ctx)
	go func() {
		measure.Serve(ln, m)
		close(m.serving)
	}()
	return nil
}

// launcherDir est le dossier du lanceur « newton » des agents, mis en tête de leur PATH.
func (m *measurer) launcherDir() string { return filepath.Join(m.e.d.RunDir, "bin") }

// writeLauncher écrit le lanceur « newton » : « newton mesures … » appelle lire-mesures sur le socket de cette
// instance, toute autre sous-commande est passée telle quelle à l'exécutable. L'agent n'a pas à connaître le
// chemin d'installation de Newton, et il ne peut pas désigner un autre socket sans réécrire le lanceur.
func (m *measurer) writeLauncher() error {
	dir := m.launcherDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	self := shellQuote(m.e.d.Self)
	script := "#!/bin/sh\nif [ \"$1\" = mesures ]; then\n\tshift\n\texec " + self + " lire-mesures " + shellQuote(m.sock) + " \"$@\"\nfi\nexec " + self + " \"$@\"\n"
	path := filepath.Join(dir, "newton")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(script), 0o700); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Mesures répond à « newton mesures » : seule l'exécution désignée par le dernier élément du marqueur est
// acceptée (il commence par le jeton de l'instance, que seule elle connaît), et seulement si elle est enregistrée.
// Aucun repli sur les éléments précédents : le marqueur d'une exécution d'une autre instance n'ouvre rien ici.
// Rien n'est écrit : ni journal, ni usage, ni erreur journalisée.
func (m *measurer) Mesures(marker string, args []string) measure.Response {
	last := marker[strings.LastIndex(marker, ",")+1:]
	m.mu.Lock()
	r, ok := m.runs[last]
	m.mu.Unlock()
	if !ok || last == "" {
		return measure.Response{Err: "newton mesures : cette exécution n'est pas connue de Newton (instance arrêtée, ou commande lancée hors d'un agent de cette instance)", Code: mesures.CodeNoNews}
	}
	out, errMsg, code := mesures.Answer(m.e.d.Store, args, mesures.Caller{ProjectID: r.info.ProjectID}, time.Now())
	return measure.Response{Out: out, Err: errMsg, Code: code}
}

// close arrête le service : libère les hooks en attente (ils ne rendent aucun jeton, leur commande passe sans
// mesure), abandonne les surveillances en cours (rien n'est écrit pour elles) et les attend.
func (m *measurer) close() {
	m.mu.Lock()
	ln, serving, cancel, quit := m.ln, m.serving, m.cancel, m.quit
	m.ln = nil
	m.mu.Unlock()
	if ln == nil {
		return
	}
	close(quit)
	ln.Close()
	<-serving
	cancel()
	m.watches.Wait()
	os.Remove(m.sock)
	m.mu.Lock()
	m.queue, m.counted = nil, map[string]*cmdState{}
	clear(m.uses)
	clear(m.notices)
	m.version++
	m.mu.Unlock()
}

// register annonce une exécution : ses commandes sont mesurées jusqu'à unregister.
func (m *measurer) register(mark string, runID int64, slice string, info runInfo) {
	m.mu.Lock()
	m.runs[mark] = measuredRun{id: runID, slice: slice, mark: mark, info: info, wait: &runWait{},
		idle: &idleRun{registered: time.Now()}, ctx: &runContext{}}
	m.mu.Unlock()
}

// unregister oublie l'exécution, les jetons qu'elle n'a jamais démarrés et ses commandes en attente, et rend les
// points de ses commandes.
func (m *measurer) unregister(mark string) {
	m.mu.Lock()
	r, ok := m.runs[mark]
	delete(m.runs, mark)
	if !ok {
		m.mu.Unlock()
		return
	}
	for tok, p := range m.pending {
		if p.run.id == r.id && p.run.slice == r.slice {
			delete(m.pending, tok)
		}
	}
	for key := range m.uses {
		if key.mark == mark {
			delete(m.uses, key)
		}
	}
	for tok, n := range m.notices {
		if n.mark == mark {
			delete(m.notices, tok)
		}
	}
	kept := m.queue[:0]
	for _, w := range m.queue {
		if w.run.mark == mark {
			m.endWait(w.run)
			close(w.ready) // sans jeton : la commande ne passe jamais
			continue
		}
		kept = append(kept, w)
	}
	m.queue = kept
	for tok, c := range m.counted {
		if c.mark == mark {
			delete(m.counted, tok)
		}
	}
	m.version++
	m.mu.Unlock()
	m.e.Wake()
	m.admit()
}

// setContext keeps the context of the last turn of a run.
func (m *measurer) setContext(mark string, tokens int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.runs[mark]; ok {
		r.ctx.tokens = tokens
	}
}

// Warning gives a run whose context is over contextLimit its warning, once.
func (m *measurer) Warning(marker string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runLocked(marker)
	if !ok || r.ctx.warned || r.ctx.tokens <= contextLimit || r.info.ContextWarning == "" {
		return ""
	}
	r.ctx.warned = true
	return r.info.ContextWarning
}

// endWait arrête de compter une commande en attente pour son exécution. Sous m.mu.
func (m *measurer) endWait(r measuredRun) {
	if r.wait == nil || r.wait.waiting == 0 {
		return
	}
	r.wait.waiting--
	if r.wait.waiting == 0 {
		r.wait.total += time.Since(r.wait.since)
	}
}

// waited rend le temps pendant lequel au moins une commande de l'exécution a attendu dans la file.
func (m *measurer) waited(mark string) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[mark]
	if !ok {
		return 0
	}
	return r.wait.elapsed(time.Now())
}

// pointsLocked returns the points held by the running commands and by what commands have left behind. Under m.mu.
func (m *measurer) pointsLocked() int {
	n := 0
	for _, c := range m.counted {
		n += c.weight
	}
	return n
}

// reposition gives the waiting commands of a project the current positions and PRIO tags of their tickets, after a
// move or a change of tag.
func (m *measurer) reposition(projectID int64) {
	tickets, err := m.e.d.Store.TicketsByProject(projectID)
	if err != nil {
		m.e.logErr("lecture des positions des tickets", err)
		return
	}
	current := map[int64]store.Ticket{}
	for _, t := range tickets {
		current[t.ID] = t
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.queue {
		if t, ok := current[w.cmd.TicketID]; ok {
			w.cmd.Position, w.cmd.Prio = t.Position, t.Prio
		}
	}
	m.version++
	m.admitLocked() // a command may no longer be behind a protected one
}

// admit réexamine la file : les commandes qui rentrent dans les points libres passent.
func (m *measurer) admit() {
	m.mu.Lock()
	m.admitLocked()
	m.mu.Unlock()
}

// queueCmds rend la file telle que workflow la lit. Sous m.mu.
func (m *measurer) queueCmds() []workflow.Cmd {
	cmds := make([]workflow.Cmd, len(m.queue))
	for i, w := range m.queue {
		cmds[i] = w.cmd
		cmds[i].Protected = time.Since(w.since) >= m.protectAfter
	}
	return cmds
}

func (m *measurer) admitLocked() {
	if len(m.queue) == 0 {
		return
	}
	for _, c := range workflow.Admit(m.queueCmds(), m.pointsLocked(), m.served) {
		m.passSeq(c.Seq)
	}
	// What commands have left behind never blocks the queue by itself.
	if c, ok := workflow.Unblock(m.queueCmds(), m.foregroundLocked(), m.served); ok {
		m.passSeq(c.Seq)
	}
}

// passSeq lets the queued command of the given arrival number pass. Under m.mu.
func (m *measurer) passSeq(seq int64) {
	for i, w := range m.queue {
		if w.cmd.Seq == seq {
			m.queue = append(m.queue[:i], m.queue[i+1:]...)
			m.pass(w, false)
			return
		}
	}
}

// foregroundLocked returns the points held by the commands whose shell has not ended. Under m.mu.
func (m *measurer) foregroundLocked() int {
	n := 0
	for _, c := range m.counted {
		if !c.rest {
			n += c.weight
		}
	}
	return n
}

// pass laisse passer une commande en attente : jeton rendu, points comptés. Sous m.mu.
func (m *measurer) pass(w *waiter, forced bool) {
	tok := newToken()
	p := pendingCmd{run: w.run, command: w.command, weight: w.cmd.Weight, waitMS: time.Since(w.since).Milliseconds(), origin: w.origin}
	p.state = &cmdState{mark: w.run.mark, weight: w.cmd.Weight, info: w.run.info, command: w.command, since: time.Now(), forced: forced}
	m.counted[tok] = p.state
	time.AfterFunc(m.startGrace, func() { m.expire(tok) })
	m.pending[tok] = p
	if !forced {
		m.stamp++
		m.served[w.cmd.ProjectID] = m.stamp
	}
	m.movedAt, m.stallStep = time.Now(), 0
	m.endWait(w.run)
	w.token, w.forced = tok, forced
	m.version++
	close(w.ready)
}

func newToken() string {
	var raw [12]byte
	rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// release rend les points d'une commande. Sans effet si elle est déjà rendue.
func (m *measurer) release(tok string) {
	m.mu.Lock()
	_, ok := m.counted[tok]
	delete(m.counted, tok)
	if ok {
		m.version++
	}
	m.mu.Unlock()
	if ok {
		m.e.Wake()
		m.admit()
	}
}

// expire rend les points d'une commande admise qui n'a pas démarré à temps (refusée par le CLI, par exemple). Son
// jeton reste : si elle démarre plus tard, Start la recompte et la mesure.
func (m *measurer) expire(tok string) {
	m.mu.Lock()
	// Vérification et retrait sous le même verrou : un Start simultané ne doit pas perdre ses points.
	_, pending := m.pending[tok]
	_, counted := m.counted[tok]
	if !pending || !counted {
		m.mu.Unlock()
		return
	}
	delete(m.counted, tok)
	m.version++
	m.mu.Unlock()
	m.e.Wake()
	m.admit()
}

// defaultWeigh returns the weight of a command in its project and its origin: learned from its action, else
// estimated from the closest measured pieces (which may give 0), else 3; 0 if it is not weighed.
func (m *measurer) defaultWeigh(info runInfo, command string) (int, actweight.Origin) {
	if _, ok := actweight.Normalize(command, info.Workdir); !ok {
		return 0, actweight.OriginNone
	}
	book, err := ProjectBook(m.e.d.Store, m.e.d.DataDir, m.e.QuotaStatus(), store.Project{ID: info.ProjectID, Name: info.ProjectName})
	if err != nil {
		m.e.logErr("poids d'une commande", err)
		return actweight.StartWeight, "" // origine inconnue : des mesures existent peut-être
	}
	return book.Weigh(command, info.Workdir)
}

// runLocked returns the innermost registered run of a marker (the value of NEWTON_RUN). Under m.mu.
func (m *measurer) runLocked(marker string) (measuredRun, bool) {
	parts := strings.Split(marker, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if r, ok := m.runs[parts[i]]; ok {
			return r, true
		}
	}
	return measuredRun{}, false
}

// sleepRefusal is given to the agent whose command mixes « sleep » and other commands.
const sleepRefusal = "Commande non exécutée : elle mélange `sleep` et d'autres commandes, et occuperait la machine pendant l'attente. " +
	"Refais-la en plusieurs appels Bash, avec le `sleep` seul dans le sien. " +
	"Pour une boucle d'attente : vérifie, lance un `sleep` seul, puis revérifie, chaque fois dans un appel séparé."

// backgroundRefusal is given to the agent whose command asks for run_in_background.
const backgroundRefusal = "Commande non exécutée : `run_in_background` n'est pas autorisé. " +
	"Relance-la au premier plan : Newton attend sa fin. " +
	"S'il s'agit d'un serveur à laisser tourner, lance-le avec `&`."

// Refuse sends back a command of a known run that asks for run_in_background, whose work would hold no points, or
// that mixes « sleep » and other commands: it would hold points while waiting. An unknown run is never refused: its
// command runs as it is.
func (m *measurer) Refuse(req measure.Request) string {
	m.mu.Lock()
	_, known := m.runLocked(req.Marker)
	m.mu.Unlock()
	switch {
	case !known:
		return ""
	case req.Background:
		return backgroundRefusal
	case actweight.SleepUse(req.Command) == actweight.SleepMixed:
		return sleepRefusal
	}
	return ""
}

// Hook : le marqueur est la valeur de NEWTON_RUN, une liste séparée par des virgules dont le dernier élément est
// l'exécution la plus intérieure. Rend "" pour une exécution inconnue : la commande n'est pas mesurée.
// Une commande pesée qui ne rentre pas dans les points libres attend ici : le hook de l'agent reste ouvert.
// A command started with run_in_background never gets here: Refuse has rejected it.
func (m *measurer) Hook(ctx context.Context, marker, command string, _ bool) string {
	m.mu.Lock()
	run, found := m.runLocked(marker)
	weigh, quit, forceAfter := m.weigh, m.quit, m.forceAfter
	m.mu.Unlock()
	if !found {
		return ""
	}
	var weight int
	var origin actweight.Origin // inconnue quand le poids est imposé par un test
	if weigh == nil {
		weight, origin = m.defaultWeigh(run.info, command)
	} else {
		weight = weigh(run.info, command)
	}

	// The position and the PRIO tag may have changed since the agent was launched. Read before taking m.mu: never
	// read the database under this lock. The launch values are kept if the read fails.
	position, prio := run.info.Position, run.info.Prio
	if run.info.TicketID != 0 {
		if t, err := m.e.d.Store.Ticket(run.info.TicketID); err != nil {
			m.e.logErr("lecture de la position d'un ticket", err)
		} else {
			position, prio = t.Position, t.Prio
		}
	}

	m.mu.Lock()
	if _, ok := m.runs[run.mark]; !ok { // l'exécution s'est terminée pendant le calcul du poids
		m.mu.Unlock()
		return ""
	}
	if weight <= 0 {
		tok := newToken()
		m.pending[tok] = pendingCmd{run: run, command: command, origin: origin}
		m.mu.Unlock()
		return tok
	}
	m.seq++
	w := &waiter{
		cmd: workflow.Cmd{Seq: m.seq, Weight: weight, Scout: run.info.TicketID == 0, Step: run.info.Step,
			ProjectID: run.info.ProjectID, Position: position, TicketID: run.info.TicketID, Prio: prio},
		run: run, command: command, since: time.Now(), ready: make(chan struct{}), origin: origin,
	}
	if len(m.queue) == 0 {
		m.movedAt, m.stallStep = w.since, 0
	}
	m.queue = append(m.queue, w)
	if run.wait.waiting == 0 {
		run.wait.since = w.since
	}
	run.wait.waiting++
	m.version++
	m.admitLocked()
	m.mu.Unlock()

	timer := time.NewTimer(forceAfter)
	defer timer.Stop()
	for {
		select {
		case <-w.ready:
			return w.token
		case <-timer.C:
			m.mu.Lock()
			forced := m.dequeue(w)
			var waited time.Duration
			if forced {
				m.pass(w, true)
				waited = time.Since(w.since)
				m.admitLocked() // elle pouvait être celle qui retenait les autres
			}
			m.mu.Unlock()
			if forced {
				// Le texte de la commande n'est pas écrit : seulement la durée et le poids.
				m.e.event(store.Event{Kind: store.EventCommandeForcee, RunID: w.run.id,
					Message: fmt.Sprintf("Commande passée de force après %d ms d'attente (poids %d)", waited.Milliseconds(), w.cmd.Weight)})
			}
		case <-ctx.Done():
			return m.abandon(w)
		case <-quit:
			return m.abandon(w)
		}
	}
}

// dequeue retire w de la file. Rend faux s'il n'y était plus. Sous m.mu.
func (m *measurer) dequeue(w *waiter) bool {
	for i, x := range m.queue {
		if x == w {
			m.queue = append(m.queue[:i], m.queue[i+1:]...)
			return true
		}
	}
	return false
}

// abandon : le hook a disparu (tué, ou Newton s'arrête) avant ou juste après la décision. Rend "".
func (m *measurer) abandon(w *waiter) string {
	m.mu.Lock()
	if m.dequeue(w) {
		m.endWait(w.run)
		m.version++
	} else if w.token != "" {
		// Passée au dernier instant : personne ne la lancera, ses points sont rendus.
		delete(m.pending, w.token)
		delete(m.counted, w.token)
		m.version++
	}
	m.mu.Unlock()
	m.e.Wake()
	m.admit()
	return ""
}

// Start : la commande démarre dans le shell pid. At the end of the shell, the points come back, or follow what the
// processes left in the group use (followRest) ; la mesure attend le sous-groupe vide. Le shell est placé dans le sous-groupe de la commande avant de
// rendre la main, puis la mesure se poursuit seule. Un jeton inconnu ou déjà démarré est ignoré.
func (m *measurer) Start(token string, pid int) {
	m.mu.Lock()
	p, ok := m.pending[token]
	delete(m.pending, token)
	ctx, limit := m.ctx, m.maxCommand
	if ok {
		m.watches.Add(1)
		// Démarrage après la restitution des points : la commande tourne, elle est recomptée même si la capacité
		// est dépassée.
		if p.state != nil && m.counted[token] == nil {
			p.state.since = time.Now()
			m.counted[token] = p.state
			m.version++
		}
	}
	m.mu.Unlock()
	if !ok || pid <= 0 {
		if ok {
			m.watches.Done()
			m.release(token)
		}
		return
	}
	began := time.Now()
	var g *quota.Group
	if g = m.e.d.Quota.CommandGroup(p.run.slice, "cmd-"+token); g != nil {
		if err := g.Join(pid); err != nil {
			m.e.d.Log.Warn("commande hors du sous-groupe : durée seule", "exécution", p.run.id, "erreur", err)
			g.Remove()
			g = nil
		}
	}
	// The idle wait follows the commands the agent waits for and whose CPU can be read.
	var idle *idleCmd
	// The stops of the memory cap are followed from now to the end of the shell, for the notice given to the agent.
	var kills *quota.KillTracker
	var note *notice
	if g != nil {
		idle = m.idleStart(p.run, g)
		kills, note = g.TrackKills(), &notice{mark: p.run.mark, done: make(chan struct{})}
		m.mu.Lock()
		if _, ok := m.runs[p.run.mark]; ok {
			m.notices[token] = note
		}
		m.mu.Unlock()
	}
	// read is closed once the CPU has been read at the end of the shell: the group is not removed before.
	read := make(chan struct{})
	// gone is closed once the group is empty, or given up.
	gone := make(chan struct{})
	if g != nil {
		m.watches.Add(1)
		go func() {
			defer m.watches.Done()
			defer close(read)
			err := m.waitShell(ctx, p.run.id, pid, g, began.Add(limit))
			// Before leaveBehind and before read is closed: the group still exists.
			n := kills.Stop()
			if err == nil && n > 0 {
				note.text = m.e.memoryNotice(n, g.Peak())
			}
			close(note.done)
			if err != nil {
				m.release(token)
				return
			}
			left := g.Populated() && m.leaveBehind(token, p)
			if !left {
				m.release(token)
			}
			if idle != nil {
				m.idleStop(p.run, idle)
			}
			if left {
				m.followRest(ctx, token, g, gone)
			}
		}()
	}
	go func() {
		defer m.watches.Done()
		if g != nil {
			defer func() {
				<-read
				g.Remove()
			}()
		}
		defer m.release(token) // fin normale, signal, arrêt au délai, plafond mémoire, mesure abandonnée
		wait, weight := p.waitMS, p.weight
		meas := store.CommandMeasure{RunID: p.run.id, Command: p.command, StartedAt: began, WaitMS: &wait, Weight: &weight, Origin: string(p.origin)}
		if g != nil {
			u, err := g.Wait(ctx)
			close(gone)
			if err != nil {
				return // mesure abandonnée : jamais partielle ni fausse
			}
			meas.PeakBytes, meas.CPUMS, meas.OOMKills = u.PeakBytes, u.CPUMS, u.OOMKills
		} else if err := m.waitShell(ctx, p.run.id, pid, nil, began.Add(limit)); err != nil {
			return
		}
		meas.DurationMS = time.Since(began).Milliseconds()
		m.e.logErr("enregistrement de la mesure d'une commande", m.e.d.Store.AddCommandMeasure(meas))
	}()
}

// waitShell waits for the end of the shell of a command, and stops the command when it is still running at deadline.
// A shell that ends before is never targeted, whatever it leaves behind. It fails only when ctx is cancelled.
func (m *measurer) waitShell(ctx context.Context, runID int64, pid int, g *quota.Group, deadline time.Time) error {
	bounded, cancel := context.WithDeadline(ctx, deadline)
	err := measure.WaitPid(bounded, pid)
	cancel()
	if err == nil || ctx.Err() != nil {
		return err
	}
	// The shell may have ended since the last reading.
	if measure.Running(pid) {
		m.e.d.Log.Info("commande arrêtée à la durée maximale", "exécution", runID)
		// Written before the kill: the output of the shell cannot be opened once it is dead.
		if err := measure.WriteStderr(pid, stopMessage); err != nil {
			m.e.d.Log.Warn("message d'arrêt non écrit", "exécution", runID, "erreur", err)
		}
		killed := false
		if g != nil {
			if err := g.Kill(); err != nil {
				m.e.d.Log.Warn("groupe de la commande non arrêté", "exécution", runID, "erreur", err)
			} else {
				killed = true
			}
		}
		if !killed {
			measure.KillShell(pid)
		}
	}
	return measure.WaitPid(ctx, pid)
}

// snapshot rend l'état des points pour l'écran.
func (m *measurer) snapshot() SchedState {
	agents := m.e.agentCount()
	// Lue avant de prendre m.mu : aucune lecture de la base sous ce verrou.
	limit, err := m.e.d.Store.MaxAgents()
	if err != nil {
		m.e.logErr("lecture de la limite d'agents", err)
		limit = store.DefaultMaxAgents
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cmdPoints := m.pointsLocked()
	st := SchedState{Capacity: actweight.Capacity, Used: cmdPoints, Free: workflow.Free(cmdPoints), Agents: agents, MaxAgents: limit}
	st.Stalled = m.stalledLocked()
	st.Idle = m.idleLocked()
	// Devenir protégée ne libère aucune place : aucun minuteur, mais la version change pour les pages ouvertes.
	cmds, protected := m.queueCmds(), 0
	for _, c := range cmds {
		if c.Protected {
			protected++
		}
	}
	if protected != m.protectedSeen {
		m.protectedSeen = protected
		m.version++
	}
	st.Version = m.version
	st.Over = st.Used > st.Capacity
	for _, c := range m.counted {
		if c.rest && c.weight == 0 {
			continue // an idle server is not listed
		}
		st.Running = append(st.Running, SchedCmd{TicketID: c.info.TicketID, ProjectID: c.info.ProjectID, Scout: c.info.TicketID == 0,
			Agent: c.info.Agent, Command: c.command, Weight: c.weight, Since: c.since, Forced: c.forced, Rest: c.rest})
	}
	sort.Slice(st.Running, func(i, j int) bool { return st.Running[i].Since.Before(st.Running[j].Since) })
	bySeq := map[int64]*waiter{}
	for _, w := range m.queue {
		bySeq[w.cmd.Seq] = w
	}
	for _, c := range workflow.Order(cmds, m.served) {
		w := bySeq[c.Seq]
		st.Queue = append(st.Queue, SchedCmd{TicketID: c.TicketID, ProjectID: c.ProjectID, Scout: c.Scout, Agent: w.run.info.Agent, Command: w.command, Weight: c.Weight, Since: w.since, Protected: c.Protected, Prio: c.Prio})
	}
	return st
}

// stalledLocked rend la durée du blocage de la file, 0 si elle avance. Le blocage apparaît sans événement : la
// version augmente au franchissement du seuil puis à chaque minute entière, pour que les pages ouvertes se mettent à
// jour (elles lisent l'état toutes les 2 s, aucun minuteur n'est nécessaire). Sous m.mu.
func (m *measurer) stalledLocked() time.Duration {
	var since time.Duration
	step := 0
	if len(m.queue) > 0 {
		if d := time.Since(m.movedAt); d >= m.stallAfter {
			since, step = d, 1+int((d-m.stallAfter)/time.Minute)
		}
	}
	if step != m.stallStep {
		m.stallStep = step
		m.version++
	}
	return since
}

// agentPath rend la variable PATH des agents : le dossier du lanceur « newton » d'abord. Dans os/exec, la dernière
// valeur d'une variable l'emporte : elle remplace celle de l'environnement hérité, dont elle reprend le contenu.
func (e *Engine) agentPath() string {
	return "PATH=" + e.measure.launcherDir() + ":" + os.Getenv("PATH")
}
