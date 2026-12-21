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
	if parent == "" {
		return "newton-" + h + ".slice"
	}
	return strings.TrimSuffix(parent, ".slice") + "-" + h + ".slice"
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

func parseOOMKills(events string) int {
	for _, line := range strings.Split(events, "\n") {
		if rest, ok := strings.CutPrefix(line, "oom_kill "); ok {
			n, _ := strconv.Atoi(strings.TrimSpace(rest))
			return n
		}
	}
	return 0
}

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
	nCPU     int
	memTotal uint64

	mu         sync.Mutex
	applied    bool
	reason     string
	cpu, mem   int
	lastErr    string
	lastErrRun int64
}

// Detect prépare le gestionnaire de l'instance dont le dossier de données est donné.
func Detect(dataDir string) *Manager { return New(Options{DataDir: dataDir}) }

// New est Detect avec des réglages explicites.
func New(o Options) *Manager {
	if o.Exec == nil {
		o.Exec = realExec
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
	m := &Manager{run: o.Exec, nCPU: o.NCPU, instance: SliceName(o.ProcCgroup, o.DataDir)}
	m.reason = m.detect(o)
	m.applied = m.reason == ""
	return m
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
	m.ctl("stop", m.instance)
	m.ctl("revert", m.instance)
}

// Stop est Reset, à l'arrêt de Newton.
func (m *Manager) Stop() { m.Reset() }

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
	return slice, nil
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

// FinishRun lit le nombre de processus tués par le plafond mémoire dans la slice de l'exécution, puis l'arrête :
// tout ce qui reste dedans, détaché ou non, est tué.
func (m *Manager) FinishRun(slice string) int {
	if slice == "" || !m.enabled() {
		return 0
	}
	n := 0
	if b, err := os.ReadFile(filepath.Join(m.root, SlicePath(slice), "memory.events")); err == nil {
		n = parseOOMKills(string(b))
	}
	m.ctl("stop", slice)
	return n
}
