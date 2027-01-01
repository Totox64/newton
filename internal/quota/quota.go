// Package quota plafonne ce que les agents consomment : une part du CPU et de la RAM de la machine,
// posée par le systemd de l'utilisateur sur un groupe de processus (cgroups v2). Newton lui-même reste hors
// du groupe. Sans systemd utilisateur ou sans contrôleurs cpu et memory délégués, le gestionnaire est « sans
// plafond » : rien n'est posé, et la raison est donnée à l'écran des réglages.
package quota

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Bornes de la part de machine, en pourcentage.
const (
	MinShare = 10
	MaxShare = 90
)

// ValidShare lit une part en pourcentage : un entier de 10 à 90, rien d'autre.
func ValidShare(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("valeur vide : indiquez un entier de 10 à 90")
	}
	if !regexp.MustCompile(`^[0-9]{1,3}$`).MatchString(s) {
		return 0, fmt.Errorf("%q n'est pas un entier : indiquez un entier de 10 à 90", s)
	}
	n, _ := strconv.Atoi(s)
	if n < MinShare || n > MaxShare {
		return 0, fmt.Errorf("%d %% est hors des bornes : indiquez un entier de 10 à 90", n)
	}
	return n, nil
}

// Limits donne les propriétés systemd d'un plafond : le CPU est une part de tous les cœurs, la RAM une part
// de la mémoire physique. Le swap est toujours interdit : sans cela, un plafond mémoire ne tuerait rien.
func Limits(cpuPct, memPct, nCPU int, memTotal uint64) []string {
	return []string{
		fmt.Sprintf("CPUQuota=%d%%", cpuPct*nCPU),
		fmt.Sprintf("MemoryMax=%d", memTotal/100*uint64(memPct)+memTotal%100*uint64(memPct)/100),
		"MemorySwapMax=0",
	}
}

// GB écrit une taille en Go, à la française : « 7,8 Go », « 16 Go ».
func GB(b uint64) string {
	s := strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return strings.Replace(s, ".", ",", 1) + " Go"
}

func dirHash(dataDir string) string {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	sum := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(sum[:4])
}

var instanceSlice = regexp.MustCompile(`^newton-[0-9a-f]{8}(-[0-9A-Za-z]+)*\.slice$`)

// SliceName donne le nom de la slice de l'instance. procCgroup est le contenu de /proc/self/cgroup. Si Newton
// tourne déjà dans une slice d'instance (lancé par un agent), la sienne est imbriquée dans celle-là : elle
// reste soumise au plafond de l'instance parente.
func SliceName(procCgroup, dataDir string) string {
	h := dirHash(dataDir)
	parent := parentSlice(procCgroup)
	if parent == "" {
		return "newton-" + h + ".slice"
	}
	return strings.TrimSuffix(parent, ".slice") + "-" + h + ".slice"
}

// slicePrefix est le début du nom de toute slice d'instance que celle-ci a le droit de ranger : « newton- » au
// premier niveau, « <slice de l'exécution englobante>- » si elle est imbriquée.
func slicePrefix(procCgroup string) string {
	if parent := parentSlice(procCgroup); parent != "" {
		return strings.TrimSuffix(parent, ".slice") + "-"
	}
	return "newton-"
}

// parentSlice rend la slice d'instance la plus profonde où tourne le processus, ou "".
func parentSlice(procCgroup string) string {
	parent := ""
	for _, line := range strings.Split(procCgroup, "\n") {
		if i := strings.LastIndex(line, "::"); i >= 0 {
			for _, part := range strings.Split(line[i+2:], "/") {
				if instanceSlice.MatchString(part) {
					parent = part
				}
			}
		}
	}
	return parent
}

// SlicePath donne le chemin d'une slice sous la racine du gestionnaire utilisateur : systemd range
// newton-a-b.slice dans newton-a.slice, lui-même dans newton.slice.
func SlicePath(name string) string {
	parts := strings.Split(strings.TrimSuffix(name, ".slice"), "-")
	var out []string
	for i := 1; i <= len(parts); i++ {
		out = append(out, strings.Join(parts[:i], "-")+".slice")
	}
	return filepath.Join(out...)
}

func parseMemInfo(s string) (uint64, error) {
	for _, line := range strings.Split(s, "\n") {
		if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			f := strings.Fields(rest)
			if len(f) >= 1 {
				n, err := strconv.ParseUint(f[0], 10, 64)
				if err == nil {
					return n * 1024, nil
				}
			}
		}
	}
	return 0, errors.New("MemTotal introuvable dans /proc/meminfo")
}

// MachineMemory rend la mémoire physique de la machine, en octets.
func MachineMemory() (uint64, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	return parseMemInfo(string(b))
}

func parseOOMKills(events string) int { return eventField(events, "oom_kill") }

// Exec lance une commande et rend sa sortie. Remplaçable dans les tests.
type Exec func(ctx context.Context, name string, args ...string) ([]byte, error)

func realExec(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%w : %s", err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// Options règle un Manager. Tout est facultatif sauf DataDir ; les valeurs vides sont celles de la machine.
type Options struct {
	DataDir    string
	Exec       Exec
	Sysfs      string // racine des cgroups, défaut /sys/fs/cgroup
	MemInfo    string // défaut /proc/meminfo
	NCPU       int    // défaut runtime.NumCPU()
	ProcCgroup string // contenu de /proc/self/cgroup, lu si vide
	// LockDir est le dossier des verrous de groupe. Vide : celui de l'utilisateur, sauf si Exec est injecté
	// (tests sur faux systemd), où il n'y a alors ni verrou ni ménage.
	LockDir string
}

// Status décrit l'état du plafond pour l'écran des réglages.
type Status struct {
	Applied    bool   // le plafond est posable sur cette machine
	Reason     string // pourquoi il ne l'est pas
	NCPU       int
	MemTotal   uint64
	CPU, Mem   int    // part réglée, en pourcentage (0 tant que rien n'est appliqué)
	LastErr    string // dernière erreur de systemd
	LastErrRun int64  // exécution concernée (0 : le réglage lui-même)
}

// Manager pose le plafond. Sans plafond posable, toutes ses méthodes ne font rien.
type Manager struct {
	run      Exec
	root     string // cgroup du gestionnaire utilisateur, sous Sysfs
	instance string // nom de la slice de l'instance
	prefix   string // début des noms de slices que Sweep peut retirer
	lockDir  string // dossier des verrous de groupe, vide : pas de verrou
	lock     *os.File
	nCPU     int
	memTotal uint64

	mu         sync.Mutex
	applied    bool
	reason     string
	cpu, mem   int
	lastErr    string
	lastErrRun int64
	stopped    bool
	runs       map[string]*oomTracker // suivi des arrêts de chaque exécution en cours, par slice
}

// Detect prépare le gestionnaire de l'instance dont le dossier de données est donné.
func Detect(dataDir string) *Manager { return New(Options{DataDir: dataDir}) }

// New est Detect avec des réglages explicites.
func New(o Options) *Manager {
	if o.Exec == nil {
		o.Exec = realExec
		if o.LockDir == "" {
			o.LockDir = defaultLockDir()
		}
	}
	if o.Sysfs == "" {
		o.Sysfs = "/sys/fs/cgroup"
	}
	if o.MemInfo == "" {
		o.MemInfo = "/proc/meminfo"
	}
	if o.NCPU == 0 {
		o.NCPU = runtime.NumCPU()
	}
	if o.ProcCgroup == "" {
		if b, err := os.ReadFile("/proc/self/cgroup"); err == nil {
			o.ProcCgroup = string(b)
		}
	}
	m := &Manager{run: o.Exec, nCPU: o.NCPU, instance: SliceName(o.ProcCgroup, o.DataDir),
		prefix: slicePrefix(o.ProcCgroup), lockDir: o.LockDir}
	m.reason = m.detect(o)
	m.applied = m.reason == ""
	return m
}

// defaultLockDir est le dossier des verrous de groupe propre à l'utilisateur.
func defaultLockDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "newton-slices")
	}
	return filepath.Join(os.TempDir(), "newton-slices-"+strconv.Itoa(os.Getuid()))
}

// lockSlice prend le verrou du groupe de l'instance, avant de le créer : tant que l'instance vit, aucun ménage
// ne touche à son groupe, même vide ; le noyau libère le verrou à sa mort, SIGKILL compris. Si un autre
// gestionnaire vivant le tient encore au bout de 2 s, on continue sans verrou plutôt que de bloquer.
func (m *Manager) lockSlice() {
	if m.lockDir == "" || m.lock != nil {
		return
	}
	if os.MkdirAll(m.lockDir, 0o700) != nil {
		return
	}
	path := filepath.Join(m.lockDir, m.instance)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
			if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
				// Un ménage a pu supprimer le fichier entre l'ouverture et le verrou.
				a, errA := f.Stat()
				b, errB := os.Stat(path)
				if errA == nil && errB == nil && os.SameFile(a, b) {
					m.lock = f
					return
				}
			}
			f.Close()
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// unlockSlice supprime le fichier de verrou puis le relâche.
func (m *Manager) unlockSlice() {
	if m.lock == nil {
		return
	}
	os.Remove(filepath.Join(m.lockDir, m.instance))
	m.lock.Close()
	m.lock = nil
}

// Sweep retire les groupes d'instances disparues sans arrêt propre. Un groupe n'est retiré que si son nom est
// celui d'un groupe d'instance sous le préfixe de celle-ci, si son verrou est libre (l'instance est morte :
// un groupe vide ne le prouve pas) et si aucun processus n'y reste, sous-groupes compris. Un groupe sans
// fichier de verrou n'est jamais touché.
func (m *Manager) Sweep() {
	if !m.enabled() || m.lockDir == "" {
		return
	}
	entries, err := os.ReadDir(m.lockDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if name == m.instance || !instanceSlice.MatchString(name) || !strings.HasPrefix(name, m.prefix) {
			continue
		}
		path := filepath.Join(m.lockDir, name)
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			b, err := os.ReadFile(filepath.Join(m.root, SlicePath(name), "cgroup.events"))
			if (err == nil && !populated(string(b))) || errors.Is(err, os.ErrNotExist) {
				m.ctl("stop", name)
				m.ctl("revert", name)
				os.Remove(path)
			}
		}
		f.Close()
	}
}

func (m *Manager) detect(o Options) string {
	// La mémoire de la machine sert aussi à traduire les pourcentages quand le plafond n'est pas posable.
	var memErr error
	if mi, err := os.ReadFile(o.MemInfo); err != nil {
		memErr = err
	} else {
		m.memTotal, memErr = parseMemInfo(string(mi))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := m.run(ctx, "systemctl", "--user", "show", "-p", "ControlGroup", "--value")
	cg := strings.TrimSpace(string(out))
	if err != nil || cg == "" {
		return "systemd utilisateur absent"
	}
	m.root = filepath.Join(o.Sysfs, cg)
	b, err := os.ReadFile(filepath.Join(m.root, "cgroup.controllers"))
	if err != nil {
		return "cgroups v2 du systemd utilisateur illisibles (" + err.Error() + ")"
	}
	have := strings.Fields(string(b))
	for _, need := range []string{"cpu", "memory"} {
		found := false
		for _, c := range have {
			found = found || c == need
		}
		if !found {
			return "contrôleur " + need + " non délégué"
		}
	}
	if memErr != nil {
		return "mémoire de la machine illisible (" + memErr.Error() + ")"
	}
	return ""
}

// Status rend l'état courant.
func (m *Manager) Status() Status {
	if m == nil {
		return Status{Reason: "plafond non configuré"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return Status{Applied: m.applied, Reason: m.reason, NCPU: m.nCPU, MemTotal: m.memTotal,
		CPU: m.cpu, Mem: m.mem, LastErr: m.lastErr, LastErrRun: m.lastErrRun}
}

func (m *Manager) enabled() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applied
}

func (m *Manager) ctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := m.run(ctx, "systemctl", append([]string{"--user"}, args...)...)
	return err
}

func (m *Manager) keepErr(run int64, what string, err error) error {
	err = fmt.Errorf("%s : %w", what, err)
	m.mu.Lock()
	m.lastErr, m.lastErrRun = err.Error(), run
	m.mu.Unlock()
	return err
}

// Apply pose les limites sur la slice de l'instance. Sur une slice active, elles valent tout de suite pour
// tout ce qu'elle contient, exécutions en cours comprises.
func (m *Manager) Apply(cpuPct, memPct int) error {
	if !m.enabled() {
		return nil
	}
	m.mu.Lock()
	m.stopped = false
	m.mu.Unlock()
	m.lockSlice()
	if err := m.ctl("start", m.instance); err != nil {
		return m.keepErr(0, "démarrage de la slice "+m.instance, err)
	}
	args := append([]string{"set-property", "--runtime", m.instance}, Limits(cpuPct, memPct, m.nCPU, m.memTotal)...)
	if err := m.ctl(args...); err != nil {
		return m.keepErr(0, "pose du plafond sur "+m.instance, err)
	}
	m.mu.Lock()
	m.cpu, m.mem = cpuPct, memPct
	m.mu.Unlock()
	return nil
}

// Reset arrête la slice de l'instance et tout ce qu'elle contient, puis oublie ses limites : au démarrage,
// il ne reste rien d'une instance précédente tuée net.
func (m *Manager) Reset() {
	if !m.enabled() {
		return
	}
	m.mu.Lock()
	runs := m.runs
	m.runs = nil
	m.mu.Unlock()
	for _, t := range runs {
		t.halt()
	}
	m.ctl("stop", m.instance)
	m.ctl("revert", m.instance)
}

// Stop est Reset, à l'arrêt de Newton. Un second appel ne fait rien, tant qu'Apply n'a pas recréé le groupe.
func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	done := m.stopped
	m.stopped = true
	m.mu.Unlock()
	if !done {
		m.Reset()
		m.unlockSlice()
	}
}

// StartRun crée la slice d'une exécution : elle reste en place, même vide, jusqu'à FinishRun. Sans plafond,
// rend "" sans erreur. Sur une erreur de systemd, rend "" et l'erreur, gardée pour les réglages.
func (m *Manager) StartRun(runID int64) (string, error) {
	if !m.enabled() {
		return "", nil
	}
	slice := strings.TrimSuffix(m.instance, ".slice") + "-r" + strconv.FormatInt(runID, 10) + ".slice"
	if err := m.ctl("start", slice); err != nil {
		return "", m.keepErr(runID, "démarrage de la slice "+slice, err)
	}
	m.track(slice)
	return slice, nil
}

// runTracker prépare le suivi d'une slice d'exécution ; own est le compteur de l'instance à son départ.
func (m *Manager) runTracker(slice string, own int) *oomTracker {
	return newOOMTracker(filepath.Join(m.root, SlicePath(slice)), filepath.Join(m.root, SlicePath(m.instance)), own)
}

func (m *Manager) track(slice string) {
	own, _ := ownOOM(filepath.Join(m.root, SlicePath(m.instance)))
	t := m.runTracker(slice, own)
	go t.follow()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runs == nil {
		m.runs = map[string]*oomTracker{}
	}
	m.runs[slice] = t
}

// Slice rend le nom de la slice de l'instance.
func (m *Manager) Slice() string { return m.instance }

// Wrap rend le préfixe de commande qui lance un programme dans la slice : le pid ne change pas (scope),
// le programme reste donc un enfant direct de Newton. Nil sans slice.
func (m *Manager) Wrap(slice string) []string {
	if slice == "" {
		return nil
	}
	return []string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "-p", "OOMPolicy=continue", "--slice=" + slice, "--"}
}

// FinishRun rend le nombre de processus de l'exécution tués par le plafond mémoire de l'instance (ceux qu'une
// instance imbriquée a tués avec son propre plafond n'en sont pas), puis arrête sa slice : tout ce qui reste
// dedans, détaché ou non, est tué.
func (m *Manager) FinishRun(slice string) int {
	if slice == "" || !m.enabled() {
		return 0
	}
	m.mu.Lock()
	t := m.runs[slice]
	delete(m.runs, slice)
	m.mu.Unlock()
	if t != nil {
		t.halt()
	} else {
		t = m.runTracker(slice, 0)
	}
	t.sample() // avant l'arrêt de la slice, qui fait disparaître ses compteurs
	m.ctl("stop", slice)
	return t.tally.total
}

// agentScript prépare le scope du CLI pour que Newton y crée un sous-groupe par commande : le CLI se range dans
// agent/ (un groupe qui contient des processus ne peut pas activer de contrôleur pour ses enfants), puis le
// contrôleur memory est activé pour les enfants du scope. Une étape qui échoue n'empêche pas le CLI de partir :
// la mesure de la mémoire sera simplement inconnue. exec garde le pid du CLI.
const agentScript = `c=/sys/fs/cgroup$(sed -n 's/^0:://p' /proc/self/cgroup)
mkdir "$c/agent" 2>/dev/null && echo $$ >"$c/agent/cgroup.procs" 2>/dev/null && echo +memory >"$c/cgroup.subtree_control" 2>/dev/null
exec "$@"`

func agentScope(slice string) string { return strings.TrimSuffix(slice, ".slice") + "-agent.scope" }

// WrapAgent est Wrap pour le CLI d'un agent : le scope est délégué à l'utilisateur et porte un nom fixe, ce qui
// permet à Newton d'y créer le groupe de chaque commande (CommandGroup). Les limites de la slice s'appliquent à
// tout le sous-arbre. Nil sans slice.
func (m *Manager) WrapAgent(slice string) []string {
	if slice == "" {
		return nil
	}
	return []string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "-p", "OOMPolicy=continue", "-p", "Delegate=yes",
		"--unit=" + strings.TrimSuffix(agentScope(slice), ".scope"), "--slice=" + slice, "--", "sh", "-c", agentScript, "newton-agent"}
}

// Usage est ce qu'une commande a consommé. Un pointeur nul veut dire « inconnu » : ce n'est pas zéro.
type Usage struct {
	PeakBytes *int64 // pic de RAM de tous ses processus
	CPUMS     *int64 // temps CPU de tous ses processus
	OOMKills  *int   // processus tués par le plafond mémoire
}

// Group est le groupe de processus d'une commande, dans le scope de son agent.
// instance is the directory of the slice of the instance, whose cap tells which stops are ours (TrackKills).
type Group struct{ dir, instance string }

// CommandGroup rend le groupe nommé name dans le scope de l'agent de la slice. Nil sans plafond.
func (m *Manager) CommandGroup(slice, name string) *Group {
	if slice == "" || !m.enabled() {
		return nil
	}
	return &Group{dir: filepath.Join(m.root, SlicePath(slice), agentScope(slice), name),
		instance: filepath.Join(m.root, SlicePath(m.instance))}
}

// Join crée le groupe et y place le processus : ses futurs enfants y restent.
func (g *Group) Join(pid int) error {
	if err := os.Mkdir(g.dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return os.WriteFile(filepath.Join(g.dir, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0o644)
}

// groupPoll est l'intervalle entre deux lectures de cgroup.events.
const groupPoll = 50 * time.Millisecond

func populated(events string) bool {
	for _, line := range strings.Split(events, "\n") {
		if rest, ok := strings.CutPrefix(line, "populated "); ok {
			return strings.TrimSpace(rest) != "0"
		}
	}
	return true
}

func parseUsageUsec(stat string) (int64, bool) {
	for _, line := range strings.Split(stat, "\n") {
		if rest, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// Populated tells whether processes are left in the group, false when it cannot be read.
func (g *Group) Populated() bool {
	b, err := os.ReadFile(filepath.Join(g.dir, "cgroup.events"))
	return err == nil && populated(string(b))
}

// Wait attend que le groupe soit vide (tous les processus de la commande ont fini, arrière-plan compris) puis
// le relève. Rend une erreur si ctx est annulé ou si le groupe a disparu : aucune mesure partielle.
func (g *Group) Wait(ctx context.Context) (Usage, error) {
	for {
		b, err := os.ReadFile(filepath.Join(g.dir, "cgroup.events"))
		if err != nil {
			return Usage{}, err
		}
		if !populated(string(b)) {
			break
		}
		select {
		case <-ctx.Done():
			return Usage{}, ctx.Err()
		case <-time.After(groupPoll):
		}
	}
	u := Usage{PeakBytes: g.Peak()}
	b, err := os.ReadFile(filepath.Join(g.dir, "cpu.stat"))
	if err != nil {
		return Usage{}, err
	}
	if us, ok := parseUsageUsec(string(b)); ok {
		ms := us / 1000
		u.CPUMS = &ms
	}
	if b, err := os.ReadFile(filepath.Join(g.dir, "memory.events")); err == nil {
		n := parseOOMKills(string(b))
		u.OOMKills = &n
	}
	// Le dossier doit encore exister : sinon la lecture ci-dessus était celle d'un groupe qui disparaît.
	if _, err := os.Stat(g.dir); err != nil {
		return Usage{}, err
	}
	return u, nil
}

// Peak reads the highest memory the processes of the group have held together, nil when it cannot be read.
func (g *Group) Peak() *int64 {
	b, err := os.ReadFile(filepath.Join(g.dir, "memory.peak"))
	if err != nil {
		return nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// CPU reads the CPU time used so far by the processes of the group, false when it cannot be read.
func (g *Group) CPU() (time.Duration, bool) {
	b, err := os.ReadFile(filepath.Join(g.dir, "cpu.stat"))
	if err != nil {
		return 0, false
	}
	us, ok := parseUsageUsec(string(b))
	return time.Duration(us) * time.Microsecond, ok
}

// RAM reads the memory the processes of the group hold now, false when it cannot be read. The file cache is left out,
// as the kernel can take it back: an idle server would otherwise weigh for the files it once read. It is counted when
// memory.stat cannot be read.
func (g *Group) RAM() (int64, bool) {
	b, err := os.ReadFile(filepath.Join(g.dir, "memory.current"))
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, false
	}
	if stat, err := os.ReadFile(filepath.Join(g.dir, "memory.stat")); err == nil {
		n -= int64(eventField(string(stat), "inactive_file")) + int64(eventField(string(stat), "active_file"))
	}
	return max(0, n), true
}

// Kill stops every process of the group. It fails on a system without cgroup.kill: the file is never created.
func (g *Group) Kill() error {
	f, err := os.OpenFile(filepath.Join(g.dir, "cgroup.kill"), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString("1")
	return errors.Join(err, f.Close())
}

// Remove supprime le groupe, vide.
func (g *Group) Remove() { os.Remove(g.dir) }
