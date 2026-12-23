package quota

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Essais réels des deux sortes d'arrêts : une instance A, celle du test, et une instance B lancée dans une de ses
// exécutions, chacune avec son plafond.

// TestOOMHelperProcess est l'instance imbriquée : il n'a d'effet que relancé par ces tests.
func TestOOMHelperProcess(t *testing.T) {
	dir := os.Getenv("OOM_HELPER_DATA")
	if dir == "" {
		t.Skip("aide : lancée par les autres tests")
	}
	m := Detect(dir)
	if err := m.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	defer m.Stop() // l'instance retire sa slice avant la fin de l'exécution qui l'a lancée
	setProps(t, m, "MemoryMax="+os.Getenv("OOM_HELPER_MAX"), "MemorySwapMax=0")
	slice, err := m.StartRun(1)
	if err != nil {
		t.Fatal(err)
	}
	err = victim(m, slice).Run()
	m.FinishRun(slice)
	fmt.Println("KILLED", err != nil)
}

// victim lance dans slice une allocation de 600 Mo, désignée au noyau comme première victime : sans cela, sous un
// petit plafond, il peut tuer à sa place le processus d'aide qui l'attend.
func victim(m *Manager, slice string) *exec.Cmd {
	argv := append(m.Wrap(slice), "sh", "-c", `echo 1000 >/proc/self/oom_score_adj; exec "$@"`, "victime",
		os.Args[0], "-test.run=^TestHelperProcess$")
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "QUOTA_HELPER=alloc", "QUOTA_ARGS=600")
	return cmd
}

// capped rend une instance dont le plafond mémoire est max.
func capped(t *testing.T, max string) *Manager {
	t.Helper()
	m := requireCap(t)
	if err := m.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	setProps(t, m, "MemoryMax="+max, "MemorySwapMax=0")
	return m
}

// killNested lance, dans l'exécution slice de m, une instance au plafond max dont un processus est tué.
func killNested(t *testing.T, m *Manager, slice, max string) {
	t.Helper()
	argv := append(m.Wrap(slice), os.Args[0], "-test.run=^TestOOMHelperProcess$", "-test.v")
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "OOM_HELPER_DATA="+t.TempDir(), "OOM_HELPER_MAX="+max)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "KILLED true") {
		t.Fatalf("aucun processus tué dans l'instance imbriquée : %v\n%s", err, out)
	}
}

// killNestedByParentCap starts, in the run slice of a parent instance, a nested instance capped at 1G, one
// process of which is killed by the parent's lower cap. The test process drives the nested instance from outside
// the parent's slice: the victim is alone under that cap, so the kernel cannot kill a helper after it.
func killNestedByParentCap(t *testing.T, slice string) {
	t.Helper()
	nested := New(Options{DataDir: t.TempDir(), ProcCgroup: "0::/" + SlicePath(slice) + "\n"})
	if st := nested.Status(); !st.Applied {
		t.Fatalf("plafond impossible pour l'instance imbriquée : %s", st.Reason)
	}
	if !strings.HasPrefix(nested.Slice(), strings.TrimSuffix(slice, ".slice")+"-") {
		t.Fatalf("instance %s hors de l'exécution %s", nested.Slice(), slice)
	}
	defer nested.Stop() // before the parent's FinishRun, as a real nested instance does
	if err := nested.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	setProps(t, nested, "MemoryMax=1G", "MemorySwapMax=0")
	run, err := nested.StartRun(1)
	if err != nil {
		t.Fatal(err)
	}
	out, err := victim(nested, run).CombinedOutput()
	// Read the counter before FinishRun, which removes the slice.
	if n := runKills(nested, run); err == nil || n < 1 {
		t.Fatalf("aucun processus tué dans l'instance imbriquée (%d) : %v\n%s", n, err, out)
	}
	if n := nested.FinishRun(run); n != 0 {
		t.Fatalf("arrêt dû au plafond de l'instance imbriquée, pas à celui de la parente : %d", n)
	}
}

// runKills est le compteur brut du noyau pour l'exécution, toutes causes confondues.
func runKills(m *Manager, slice string) int {
	b, _ := os.ReadFile(filepath.Join(m.root, SlicePath(slice), "memory.events"))
	return parseOOMKills(string(b))
}

// Critères 1 et 2 : le plafond de l'instance imbriquée ne compte pas, même une fois sa slice retirée.
func TestCapNestedCapKillNotCounted(t *testing.T) {
	m := capped(t, "1G")
	slice, _ := m.StartRun(30)
	killNested(t, m, slice, "200M")
	if n := runKills(m, slice); n < 1 {
		t.Fatalf("le noyau ne voit aucun arrêt dans l'exécution : l'essai ne prouve rien (%d)", n)
	}
	if n := m.FinishRun(slice); n != 0 {
		t.Fatalf("arrêt de l'instance imbriquée compté sur l'exécution : %d", n)
	}
}

// Critère 7 : un processus de l'instance imbriquée tué par le plafond de l'instance parente est compté.
func TestCapParentCapKillInNestedCounted(t *testing.T) {
	m := capped(t, "200M")
	slice, _ := m.StartRun(31)
	killNestedByParentCap(t, slice)
	if n := m.FinishRun(slice); n < 1 {
		t.Fatalf("arrêts = %d, attendu au moins 1", n)
	}
}

// Critère 8 : des deux sortes d'arrêts dans une même exécution, seul le nôtre est compté.
func TestCapBothKindsOfKills(t *testing.T) {
	m := capped(t, "400M")
	slice, _ := m.StartRun(32)
	killNested(t, m, slice, "200M")
	if err := victim(m, slice).Run(); err == nil {
		t.Fatal("la commande aurait dû être tuée")
	}
	if n := runKills(m, slice); n < 2 {
		t.Fatalf("le noyau voit %d arrêt(s), attendu 2", n)
	}
	if n := m.FinishRun(slice); n != 1 {
		t.Fatalf("arrêts = %d, attendu 1", n)
	}
}

// Critères 4 et 9 : le plafond commun tue une commande d'une exécution ; l'autre, en cours, n'en compte aucun.
func TestCapOwnCapKillCountedOnItsRunOnly(t *testing.T) {
	m := capped(t, "200M")
	hit, _ := m.StartRun(33)
	other, _ := m.StartRun(34)
	argv := append(m.Wrap(other), "sleep", "30")
	sleeper := exec.Command(argv[0], argv[1:]...)
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sleeper.Process.Kill(); sleeper.Wait() })
	if err := victim(m, hit).Run(); err == nil {
		t.Fatal("la commande aurait dû être tuée")
	}
	if n := m.FinishRun(hit); n < 1 {
		t.Fatalf("arrêts de l'exécution touchée = %d", n)
	}
	if n := m.FinishRun(other); n != 0 {
		t.Fatalf("arrêts de l'exécution voisine = %d", n)
	}
}
