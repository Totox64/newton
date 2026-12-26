package engine_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/store"
)

// toCI amène un ticket autonome jusqu'à l'attente de sa CI, avec un Développeur qui commite un fichier.
func (b *bench) toCI(t *testing.T, title string) store.Ticket { return b.toCIWith(t, title, "") }

// toCIWith est toCI, avec des champs de plus (devExtra) dans le résultat du Développeur.
func (b *bench) toCIWith(t *testing.T, title, devExtra string) store.Ticket {
	t.Helper()
	gitIdentity(t)
	b.happy()
	b.f.set("developpeur", out(devExtra))
	b.s.SetProjectAutonomous(1, true)
	n := 0
	b.f.do("developpeur", func(dir string) { n++; commitFile(t, dir, "code.txt", fmt.Sprintf("%s %d\n", title, n)) })
	tk := b.ticket(t, "feature", title)
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "integration" || got.State != "ci" {
		t.Fatalf("ticket pas en attente de CI : %+v", got)
	}
	return got
}

// poll avance l'horloge d'un délai de lecture de la CI puis fait tourner le moteur.
func (b *bench) poll() {
	b.advance(30 * time.Second)
	b.drain()
}

func remoteHas(t *testing.T, b *bench, branch string) bool {
	t.Helper()
	out, err := exec.Command("git", "-C", filepath.Join(b.data, "repos", "boutique"), "ls-remote", "--heads", "origin", branch).CombinedOutput()
	if err != nil {
		t.Fatal(string(out))
	}
	return strings.TrimSpace(string(out)) != ""
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestIntegrationGreenMerges(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pending"), open("pass"))
	tk := b.toCI(t, "Filtre")
	if b.ff.count("OpenPR création newton/1-filtre main feat: filtre") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
	if body := b.ff.bodies[0]; !strings.Contains(body, "PARTIE") || strings.Contains(body, "Ticket Newton") {
		t.Fatal(body)
	}
	if !remoteHas(t, b, tk.Branch) {
		t.Fatal("branche non poussée")
	}
	if got, _ := b.s.Ticket(tk.ID); got.PRNumber != 1 || got.PRURL != "https://github.com/a/b/pull/1" || got.CISince != b.clock().Unix() {
		t.Fatalf("%+v", got)
	}
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || b.ff.count("Merge") != 0 {
		t.Fatalf("fusion avant la fin de la CI : %+v", got)
	}
	b.poll()
	if b.ff.count("Merge 1 squash h1") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "termine" || got.Branch != "" || got.State != "idle" {
		t.Fatalf("%+v", got)
	}
	if exists(filepath.Join(b.data, "worktrees", "boutique", "1")) || remoteHas(t, b, tk.Branch) {
		t.Fatal("worktree ou branche distante restés")
	}
	if out, _ := exec.Command("git", "-C", filepath.Join(b.data, "repos", "boutique"), "branch", "--list", tk.Branch).Output(); len(out) != 0 {
		t.Fatal("branche locale restée")
	}
	if p, _ := b.s.Project(1); p.NoCI {
		t.Fatal("projet marqué sans CI")
	}
}

func TestIntegrationUsesProjectMergeMethod(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.s.SetMergeMethod(1, "rebase")
	b.ff.set(open("pass"))
	b.toCI(t, "Filtre")
	b.poll()
	if b.ff.count("AutoMerge 1 rebase") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
}

func TestIntegrationDoesNotUseAgentSlots(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	for _, title := range []string{"a", "b"} {
		tk := b.ticket(t, "feature", title)
		// Deux intégrations en train de pousser ou de fusionner.
		b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Paused = "integration", "running", true })
	}
	b.ticket(t, "feature", "c")
	b.ticket(t, "feature", "d")
	b.e.Tick(context.Background())
	b.e.Wait()
	if n := len(b.f.callsOf("analyste")); n != 2 {
		t.Fatalf("%d analystes lancés au lieu de 2", n)
	}
}

func TestPollingIsThrottled(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	b.toCI(t, "Filtre")
	b.poll()
	before, _ := b.s.Changes()
	calls := b.ff.count("Status")
	for i := 0; i < 3; i++ {
		b.advance(5 * time.Second)
		b.drain()
	}
	if n := b.ff.count("Status"); n != calls {
		t.Fatalf("%d lectures en moins de 30 s", n-calls)
	}
	b.poll()
	if n := b.ff.count("Status"); n != calls+1 {
		t.Fatal("pas de lecture après 30 s")
	}
	if after, _ := b.s.Changes(); after != before {
		t.Fatalf("la base change pendant l'attente de la CI (%d → %d)", before, after)
	}
}

func TestRedCIGoesBackThenReturns(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.logs = "JOURNAL-CI : test cassé"
	b.ff.set(forge.Status{State: "OPEN", Mergeable: "MERGEABLE", HeadSHA: "sha-rouge",
		Checks: []forge.Check{{Name: "test", Bucket: "fail"}}}, open("pass"))
	tk := b.toCI(t, "Filtre")
	b.poll()
	dev := b.f.callsOf("developpeur")
	if len(dev) != 2 || !strings.Contains(dev[1].Prompt, "JOURNAL-CI : test cassé") || !strings.Contains(dev[1].Prompt, "Échec de la CI") {
		t.Fatalf("%d appels du développeur, journaux absents", len(dev))
	}
	rev := b.f.callsOf("relecteur")
	if len(rev) != 2 || !strings.Contains(rev[1].Prompt, "git diff sha-rouge..HEAD") {
		t.Fatal("le relecteur ne relit pas le correctif seul")
	}
	if n := len(b.f.callsOf("testeur")); n != 1 {
		t.Fatal("recette refaite", n)
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "ci" || got.CIFix || b.ff.count("OpenPR création") != 1 || b.ff.count("OpenPR reprise") != 1 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
	b.ff.set(forge.Status{State: "MERGED"})
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "termine" {
		t.Fatalf("%+v", got)
	}
}

// The same red CI, four times in a row, always goes back to the Developer.
func TestRedCIAgainAndAgainGoesBack(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("fail"))
	tk := b.toCI(t, "Filtre")
	for range 4 {
		b.poll()
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "ci" || got.Error != "" || len(b.f.callsOf("developpeur")) != 5 {
		t.Fatalf("%+v, %d développeurs", got, len(b.f.callsOf("developpeur")))
	}
	expect(t, b.returns(t, tk.ID), store.ReturnCI, store.ReturnCI, store.ReturnCI, store.ReturnCI)
}

func TestConflictGoesBack(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(forge.Status{State: "OPEN", Mergeable: "CONFLICTING"}, open("pass"))
	tk := b.toCI(t, "Filtre")
	b.poll()
	dev := b.f.callsOf("developpeur")
	if len(dev) != 2 || !strings.Contains(dev[1].Prompt, "en conflit avec origin/main") {
		t.Fatal("consigne de conflit absente")
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" {
		t.Fatalf("%+v", got)
	}
}

func TestNoChecksMergesAfterGrace(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open())
	tk := b.toCI(t, "Filtre")
	b.poll()
	if b.ff.count("Merge") != 0 {
		t.Fatal("fusion sans attendre le délai")
	}
	b.advance(3 * time.Minute)
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "termine" {
		t.Fatalf("%+v", got)
	}
	if p, _ := b.s.Project(1); !p.NoCI {
		t.Fatal("projet non marqué sans CI")
	}
	// Une PR suivante avec des contrôles enlève la marque.
	b.ff.existing = nil
	b.ff.set(open("pass"))
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "autre.txt", "x\n") })
	b.ticket(t, "feature", "Suivant")
	b.drain()
	b.poll()
	if p, _ := b.s.Project(1); p.NoCI {
		t.Fatal("marque « sans CI » gardée")
	}
}

func TestNoCommitStops(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	tk := b.ticket(t, "feature", "Rien")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "aucun commit") || b.ff.count("OpenPR") != 0 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestPausedDuringCIDoesNotMerge(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"))
	tk := b.toCI(t, "Filtre")
	b.e.SetPaused(tk.ID, true)
	b.poll()
	if b.ff.count("Merge") != 0 {
		t.Fatal("fusion d'un ticket en pause")
	}
	b.e.SetPaused(tk.ID, false)
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "termine" {
		t.Fatalf("%+v", got)
	}
}

func TestMergedOutside(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(forge.Status{State: "MERGED"})
	tk := b.toCI(t, "Filtre")
	b.poll()
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "termine" || got.Branch != "" || b.ff.count("Merge") != 0 || remoteHas(t, b, tk.Branch) {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestClosedOutsideThenRetry(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(forge.Status{State: "CLOSED"})
	tk := b.toCI(t, "Filtre")
	b.poll()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "fermée hors de Newton") {
		t.Fatalf("%+v", got)
	}
	b.ff.existing = nil
	b.ff.set(open("pending"))
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || got.PRNumber != 2 || b.ff.count("OpenPR création") != 2 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestRestartDuringIntegration(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	// Nouveau moteur pendant la CI : il reprend la lecture sans rouvrir de PR.
	b.e = engine.New(b.deps())
	b.drain()
	if b.ff.count("OpenPR") != 1 || b.ff.count("Status") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
	// Arrêt brutal au milieu d'une fusion : le ticket est resté « en cours ».
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "running" })
	b.ff.set(forge.Status{State: "MERGED"})
	b.e = engine.New(b.deps())
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	b.drain()
	b.poll()
	got, _ := b.s.Ticket(tk.ID)
	// La PR déjà fusionnée est reconnue : aucune PR n'est reprise ni recréée.
	if got.Step != "termine" || b.ff.count("OpenPR") != 1 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestOpenPRErrorStops(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "code.txt", "x\n") })
	b.ff.openErr = errors.New("gh pr list : HTTP 401: Bad credentials")
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "Bad credentials") || b.ff.count("OpenPR erreur") != 2 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestStatusErrorsStop(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	b.ff.statusErr = errors.New("réseau coupé")
	for i := 0; i < 9; i++ {
		b.poll()
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" {
		t.Fatalf("arrêté avant 10 erreurs : %+v", got)
	}
	for i := 0; i < 30; i++ {
		b.poll()
		if got, _ := b.s.Ticket(tk.ID); got.State == "failed" {
			if !strings.Contains(got.Error, "réseau coupé") {
				t.Fatal(got.Error)
			}
			return
		}
	}
	t.Fatal("jamais arrêté malgré les erreurs")
}

func TestCancelClosesPR(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain() // le nettoyage se fait en tâche de fond
	got, _ := b.s.Ticket(tk.ID)
	if b.ff.count("Close 1") != 1 || got.Branch != "" || remoteHas(t, b, tk.Branch) || exists(filepath.Join(b.data, "worktrees", "boutique", "1")) {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestCancelCleanupRetried(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	b.ff.closeErr = errors.New("gh pr close : réseau coupé")
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Branch == "" || !got.Archived {
		t.Fatalf("%+v", got)
	}
	b.ff.closeErr = nil
	b.poll()
	if b.ff.count("Close") != 1 {
		t.Fatal("nouvel essai avant 10 minutes")
	}
	b.advance(10 * time.Minute)
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Branch != "" || b.ff.count("Close") != 2 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

// Review Focus 1 : la PR a été fusionnée, mais Newton n'a pas pu le noter (arrêt brutal pendant la fusion).
func TestRestartAfterMergeDoesNotReopen(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "running" })
	b.ff.set(forge.Status{State: "MERGED"})
	b.e = engine.New(b.deps())
	b.e.Recover()
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "termine" || b.ff.count("OpenPR") != 1 || got.Branch != "" {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

// gh rend une erreur alors que la fusion a eu lieu (coupure réseau, délai dépassé).
func TestMergeErrorButMerged(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"), forge.Status{State: "MERGED"})
	tk := b.toCI(t, "Filtre")
	b.ff.mergeErr = errors.New("gh pr merge : délai de 2m0s dépassé")
	b.poll()
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "termine" || b.ff.count("OpenPR") != 1 || got.Error != "" {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

// Méthode « merge » : après une fusion non notée, la branche n'a plus d'avance sur main ; ce n'est pas « aucun commit ».
func TestRestartAfterMergeWithMergeMethod(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	repo := filepath.Join(b.data, "repos", "boutique")
	git(t, repo, "push", "origin", tk.Branch+":main") // la fusion a eu lieu sur le dépôt distant
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "idle" })
	b.ff.set(forge.Status{State: "MERGED"})
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "termine" {
		t.Fatalf("%+v", got)
	}
}

// Review Focus 3 : un commit poussé par quelqu'un d'autre sur la branche du ticket n'est jamais écrasé.
func TestForeignCommitIsNotOverwritten(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	other := filepath.Join(t.TempDir(), "autre")
	git(t, "", "clone", "-q", "--branch", tk.Branch, filepath.Join(b.data, "repos", "boutique", ".git"), other)
	remote, _ := exec.Command("git", "-C", filepath.Join(b.data, "repos", "boutique"), "remote", "get-url", "origin").Output()
	git(t, other, "remote", "set-url", "origin", strings.TrimSpace(string(remote)))
	commitFile(t, other, "etranger.txt", "à garder\n")
	git(t, other, "push", "-q", "origin", "HEAD:"+tk.Branch)
	foreign, _ := exec.Command("git", "-C", other, "rev-parse", "HEAD").Output()
	// Le ticket repart à l'intégration (relance après un refus de fusion, par exemple).
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "idle" })
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "ne viennent pas de Newton") {
		t.Fatalf("%+v", got)
	}
	out, _ := exec.Command("git", "-C", other, "ls-remote", "origin", "refs/heads/"+tk.Branch).Output()
	if !strings.HasPrefix(string(out), strings.TrimSpace(string(foreign))) {
		t.Fatal("le commit étranger a été écrasé")
	}
}

// Arrêt juste après un push, avant qu'il soit noté : la branche distante est déjà à jour, rien n'est refusé.
func TestRepushAfterCrashIsAccepted(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State, x.PushedSHA = "idle", "" })
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || got.PushedSHA == "" {
		t.Fatalf("%+v", got)
	}
}

// Avant de renvoyer un conflit au Développeur, Newton met à jour origin/main : sinon l'agent intègre une version périmée.
func TestConflictFetchesMainFirst(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	b.toCI(t, "Filtre")
	other := filepath.Join(t.TempDir(), "autre")
	remote, _ := exec.Command("git", "-C", filepath.Join(b.data, "repos", "boutique"), "remote", "get-url", "origin").Output()
	git(t, "", "clone", "-q", strings.TrimSpace(string(remote)), other)
	commitFile(t, other, "nouveau-main.txt", "x\n")
	git(t, other, "push", "-q", "origin", "HEAD:main")
	mainHead, _ := exec.Command("git", "-C", other, "rev-parse", "HEAD").Output()
	b.ff.set(forge.Status{State: "OPEN", Mergeable: "CONFLICTING"}, open("pending"))
	var seen []byte
	b.f.do("developpeur", func(dir string) {
		seen, _ = exec.Command("git", "-C", dir, "rev-parse", "origin/main").Output()
		commitFile(t, dir, "correctif.txt", "x\n")
	})
	b.poll()
	if strings.TrimSpace(string(seen)) != strings.TrimSpace(string(mainHead)) {
		t.Fatal("origin/main pas à jour quand le Développeur reprend le conflit")
	}
}

// Un ticket annulé entre la lecture des tickets par la boucle et le lancement de son intégration n'est pas intégré.
func TestCancelledBeforeIntegrationIsNotIntegrated(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	repo := filepath.Join(b.data, "repos", "boutique")
	git(t, repo, "push", "-q", "origin", "--delete", tk.Branch)
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State, x.PRNumber, x.PRURL = "idle", 0, "" })
	opens := b.ff.count("OpenPR")
	stale, _ := b.s.ActiveTickets()
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	b.e.IntegrationJobsForTest(context.Background(), stale)
	b.e.Wait()
	got, _ := b.s.Ticket(tk.ID)
	if b.ff.count("OpenPR") != opens || remoteHas(t, b, tk.Branch) || got.State == "running" {
		t.Fatalf("ticket annulé intégré : %+v %v", got, b.ff.calls)
	}
}

// toCIAfterOneFailure amène un ticket à sa CI après un premier push raté : Retries vaut 1 avant l'ouverture.
func (b *bench) toCIAfterOneFailure(t *testing.T) store.Ticket {
	t.Helper()
	b.local = true
	gitIdentity(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "code.txt", "x\n") })
	b.ff.openFails = 1
	b.ff.set(open("pass"))
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "integration" || got.State != "ci" || b.ff.count("OpenPR erreur") != 1 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
	return got
}

// Un push raté puis réussi ne laisse pas de relance consommée : un échec de fusion est relancé une fois.
func TestRetriesResetOnOpenedPRMerge(t *testing.T) {
	// Not parallel: toCIAfterOneFailure changes the environment of the process.
	b := newBench(t)
	tk := b.toCIAfterOneFailure(t)
	if tk.Retries != 0 {
		t.Fatalf("Retries = %d après l'ouverture", tk.Retries)
	}
	b.ff.mergeErr = errors.New("gh pr merge : refusé")
	b.advance(30 * time.Second)
	b.e.Tick(context.Background())
	b.e.Wait()
	if got, _ := b.s.Ticket(tk.ID); got.State != "idle" || got.Retries != 1 {
		t.Fatalf("pas de relance après le premier échec de fusion : %+v", got)
	}
	b.drain()
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.State != "failed" {
		t.Fatalf("pas arrêté au second échec : %+v", got)
	}
}

// Une PR mise à jour après une CI rouge : un premier échec puis la réussite rendent la relance, comme pour une PR nouvelle.
func TestRetriesResetOnPushAfterRedCI(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	red := forge.Status{State: "OPEN", Mergeable: "MERGEABLE", HeadSHA: "sha-rouge",
		Checks: []forge.Check{{Name: "test", Bucket: "fail"}}}
	b.ff.set(red, open("pass"))
	tk := b.toCI(t, "Filtre")
	b.ff.openFails = 1
	b.ff.mergeErr = errors.New("gh pr merge : refusé")
	b.poll() // CI rouge, correctif, ouverture ratée de la PR, reprise, puis premier échec de fusion
	b.drain()
	b.advance(30 * time.Second)
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || got.Retries != 1 {
		t.Fatalf("pas de relance après l'échec de fusion : %+v %v", got, b.ff.calls)
	}
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.State != "failed" {
		t.Fatalf("pas arrêté au second échec : %+v", got)
	}
}

func TestRetriesResetOnOpenedPRStatusErrors(t *testing.T) {
	// Not parallel: toCIAfterOneFailure changes the environment of the process.
	b := newBench(t)
	tk := b.toCIAfterOneFailure(t)
	b.ff.statusErr = errors.New("réseau coupé")
	for i := 0; i < 10; i++ {
		b.advance(30 * time.Second)
		b.e.Tick(context.Background())
		b.e.Wait()
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "idle" || got.Retries != 1 {
		t.Fatalf("arrêt immédiat au lieu d'une relance : %+v", got)
	}
}

// Newton s'arrête pendant la lecture des journaux d'une CI rouge : rien n'est appliqué, la CI est relue au redémarrage.
func TestShutdownDuringRedCIApplyingNothing(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("fail"))
	tk := b.toCI(t, "Filtre")
	b.ff.logsBlock = make(chan struct{})
	ctx, stop := context.WithCancel(context.Background())
	b.advance(30 * time.Second)
	b.e.Tick(ctx)
	for i := 0; i < 500 && b.ff.count("FailedLogs") == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	b.e.Wait()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "ci" || got.Feedback != "" || got.Step != "integration" {
		t.Fatalf("%+v", got)
	}
	reads := b.ff.count("Status")
	b.ff.logsBlock = nil
	b.poll()
	if b.ff.count("Status") <= reads {
		t.Fatal("la CI n'est pas relue au redémarrage")
	}
}

// Une CI « en attente » depuis plus de 2 heures arrête le ticket, sans relance automatique ; « Relancer » repart à zéro.
func TestCIPendingForeverStops(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	b.advance(2*time.Hour + time.Minute)
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || got.Retries != 0 || !strings.Contains(got.Error, "2 heures") || !strings.Contains(got.Error, "runner") {
		t.Fatalf("%+v", got)
	}
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	got, _ = b.s.Ticket(tk.ID)
	if got.State != "ci" || got.CISince != b.clock().Unix() {
		t.Fatalf("%+v", got)
	}
	b.advance(time.Hour)
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" {
		t.Fatalf("arrêté trop tôt : %+v", got)
	}
}

// Un appel gh lent pour un ticket ne bloque pas les opérations git d'un autre ticket du même projet.
func TestSlowForgeDoesNotHoldCloneLock(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	a := b.toCI(t, "A")
	b.ff.existing = nil
	c := b.toCI(t, "B")
	if a.PRNumber != 1 || c.PRNumber != 2 {
		t.Fatalf("PR %d %d", a.PRNumber, c.PRNumber)
	}
	b.ff.blockPR, b.ff.blockCh = 1, make(chan struct{})
	b.s.UpdateTicket(c.ID, func(x *store.Ticket) { x.State = "idle" })
	b.advance(30 * time.Second)
	b.e.Tick(context.Background())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := b.s.Ticket(c.ID); got.State == "ci" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := b.s.Ticket(c.ID)
	close(b.ff.blockCh)
	b.e.Wait()
	if got.State != "ci" {
		t.Fatalf("l'intégration du ticket B attend l'appel gh du ticket A : %+v", got)
	}
}

// logBuffer est un tampon de journal sûr entre goroutines.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Quand la partie distante échoue, le worktree et la branche locale sont quand même supprimés.
func TestCleanupLocalPartDespiteRemoteFailure(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for name, set := range map[string]func(*fakeForge){
		"état illisible":  func(f *fakeForge) { f.stateErr = errors.New("dépôt introuvable") },
		"fermeture ratée": func(f *fakeForge) { f.closeErr = errors.New("gh pr close : réseau coupé") },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.ff.set(open("pending"))
			tk := b.toCI(t, "Filtre")
			set(b.ff)
			if err := b.e.Cancel(context.Background(), tk.ID); err != nil {
				t.Fatal(err)
			}
			b.drain()
			got, _ := b.s.Ticket(tk.ID)
			repo := filepath.Join(b.data, "repos", "boutique")
			if out, _ := exec.Command("git", "-C", repo, "branch", "--list", tk.Branch).Output(); len(out) != 0 {
				t.Fatal("branche locale restée")
			}
			if exists(filepath.Join(b.data, "worktrees", "boutique", "1")) || got.Branch == "" || got.CleanupTries != 1 {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// La partie distante est retentée toutes les 10 minutes, 6 essais au plus ; Newton abandonne alors, une seule fois.
func TestCleanupRemoteGivesUpAfterSixTries(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	logs := &logBuffer{}
	d := b.deps()
	d.Log = slog.New(slog.NewTextHandler(logs, nil))
	b.e = engine.New(d)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	b.ff.closeErr = errors.New("gh pr close : dépôt supprimé")
	b.e.Cancel(context.Background(), tk.ID)
	b.drain()
	for i := 0; i < 5; i++ {
		if got, _ := b.s.Ticket(tk.ID); got.Branch == "" {
			t.Fatalf("abandon après %d essais", i+1)
		}
		b.advance(10 * time.Minute)
		b.drain()
	}
	got, _ := b.s.Ticket(tk.ID)
	if n := b.ff.count("Close"); n != 6 || got.Branch != "" {
		t.Fatalf("%d fermetures, %+v", n, got)
	}
	if strings.Count(logs.String(), "abandonne") != 1 || !strings.Contains(logs.String(), "#1") {
		t.Fatalf("message d'abandon : %s", logs.String())
	}
	before := logs.String()
	for i := 0; i < 2; i++ {
		b.advance(10 * time.Minute)
		b.drain()
	}
	if b.ff.count("Close") != 6 || logs.String() != before {
		t.Fatal("nouvel essai ou nouvelle ligne de journal après l'abandon")
	}
}

// Le nettoyage ne lit que l'état de la PR : pas de lecture des contrôles.
func TestCleanupReadsOnlyPRState(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	reads := b.ff.count("Status")
	b.e.Cancel(context.Background(), tk.ID)
	b.drain()
	if b.ff.count("Status") != reads || b.ff.count("PRState 1") != 1 || b.ff.count("Close 1") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
}

// Les tables en mémoire sont vidées une fois le ticket terminé ou annulé, et nettoyé.
func TestMemoryForgottenWhenDone(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"))
	merged := b.toCI(t, "A")
	b.poll()
	if got, _ := b.s.Ticket(merged.ID); got.Step != "termine" || b.e.MemoryEntriesForTest(merged.ID) {
		t.Fatalf("ticket fusionné : %+v, entrées %v", got, b.e.MemoryEntriesForTest(merged.ID))
	}
	b.ff.existing = nil
	b.ff.set(open("pending"))
	cancelled := b.toCI(t, "B")
	if !b.e.MemoryEntriesForTest(cancelled.ID) {
		t.Fatal("test sans objet : aucune entrée avant l'annulation")
	}
	b.e.Cancel(context.Background(), cancelled.ID)
	b.drain()
	if b.e.MemoryEntriesForTest(cancelled.ID) {
		t.Fatal("entrées gardées pour un ticket annulé")
	}
}

// L'annulation rend la main sans attendre la plateforme ni git ; le nettoyage se fait ensuite en tâche de fond.
func TestCancelDoesNotWaitForForge(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	b.ff.stateCh, b.ff.closeCh = make(chan struct{}), make(chan struct{})
	start := time.Now()
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second || b.ff.count("PRState") != 0 || b.ff.count("Close") != 0 {
		t.Fatalf("annulation lente ou appel de la plateforme : %v %v", time.Since(start), b.ff.calls)
	}
	b.e.Tick(context.Background()) // le nettoyage démarre et bloque sur la plateforme
	close(b.ff.stateCh)
	close(b.ff.closeCh)
	b.e.Wait()
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if b.ff.count("Close 1") != 1 || got.Branch != "" || exists(filepath.Join(b.data, "worktrees", "boutique", "1")) {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

// Le Relecteur d'un correctif de conflit ne relit que les fichiers du ticket, pas ce qui arrive de main.
func TestConflictReviewLimitedToTicketFiles(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	b.toCI(t, "Filtre")
	other := filepath.Join(t.TempDir(), "autre")
	remote, _ := exec.Command("git", "-C", filepath.Join(b.data, "repos", "boutique"), "remote", "get-url", "origin").Output()
	git(t, "", "clone", "-q", strings.TrimSpace(string(remote)), other)
	commitFile(t, other, "sans-rapport.txt", "x\n")
	git(t, other, "push", "-q", "origin", "HEAD:main")
	b.ff.set(forge.Status{State: "OPEN", Mergeable: "CONFLICTING"}, open("pending"))
	b.f.do("developpeur", func(dir string) {
		git(t, dir, "merge", "-q", "--no-edit", "origin/main")
		commitFile(t, dir, "correctif.txt", "x\n")
	})
	b.poll()
	rev := b.f.callsOf("relecteur")
	if len(rev) != 2 {
		t.Fatalf("%d relectures", len(rev))
	}
	p := rev[1].Prompt
	if !strings.Contains(p, "code.txt") || !strings.Contains(p, "correctif.txt") || strings.Contains(p, "sans-rapport.txt") {
		t.Fatalf("fichiers à relire : %s", p)
	}
}

// Un ticket arrêté faute de commit repart au Développeur avec un commentaire, puis suit le chemin normal.
func TestNoCommitSentBackToDeveloper(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	tk := b.ticket(t, "feature", "Rien")
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "failed" || !strings.Contains(got.Error, "aucun commit") {
		t.Fatalf("%+v", got)
	}
	gitIdentity(t)
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "code.txt", "x\n") })
	b.ff.set(open("pass"))
	if err := b.e.SendBack(tk.ID, "il faut commiter"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	dev := b.f.callsOf("developpeur")
	if len(dev) != 2 || !strings.Contains(dev[1].Prompt, "il faut commiter") {
		t.Fatalf("%d appels du développeur", len(dev))
	}
	if n := len(b.f.callsOf("relecteur")); n != 2 {
		t.Fatalf("%d relectures", n)
	}
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "termine" {
		t.Fatalf("%+v", got)
	}
}

// La proposition de titre du Développeur ouvre la PR, puis sert de message à la fusion.
func TestIntegrationUsesAgentPRTitle(t *testing.T) {
	// Not parallel: toCIWith changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"))
	b.toCIWith(t, "Filtre", `,"pr_title":"ci(lint): corrige la config"`)
	if b.ff.count("OpenPR création newton/1-filtre main ci(lint): corrige la config") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
	b.poll()
	if len(b.ff.mergeMessages) != 1 || b.ff.mergeMessages[0] != "ci(lint): corrige la config" {
		t.Fatalf("%v", b.ff.mergeMessages)
	}
}

// Une proposition invalide donne le titre de secours, sans échec du ticket.
func TestIntegrationInvalidPRTitleFallsBack(t *testing.T) {
	// Not parallel: toCIWith changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"))
	tk := b.toCIWith(t, "Filtre", `,"pr_title":"#1 Filtre"`)
	if b.ff.count("OpenPR création newton/1-filtre main feat: filtre") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.State == "failed" || len(b.ff.mergeMessages) != 1 || b.ff.mergeMessages[0] != "feat: filtre" {
		t.Fatalf("%+v %v", got, b.ff.mergeMessages)
	}
}

// La date de fusion est notée à l'heure de l'horloge, que Newton fusionne ou que la PR l'ait été sans lui.
func TestMergeDateIsNoted(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for name, status := range map[string]forge.Status{"par Newton": open("pass"), "hors de Newton": {State: "MERGED"}} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.local = true
			b.ff.set(status)
			tk := b.toCI(t, "Filtre")
			if tk.MergedAt != 0 {
				t.Fatalf("date notée avant la fusion : %+v", tk)
			}
			b.poll()
			got, _ := b.s.Ticket(tk.ID)
			if got.Step != "termine" || got.MergedAt != b.clock().Unix() {
				t.Fatalf("date de fusion attendue %d : %+v", b.clock().Unix(), got)
			}
		})
	}
}

// Le nettoyage retenté après la fusion ne déplace pas la date de fusion.
func TestCleanupKeepsMergeDate(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"))
	tk := b.toCI(t, "Filtre")
	repo := filepath.Join(b.data, "repos", "boutique")
	url, err := exec.Command("git", "-C", repo, "remote", "get-url", "origin").Output()
	if err != nil {
		t.Fatal(err)
	}
	origin := strings.TrimSpace(string(url))
	git(t, origin, "config", "receive.denyDeletes", "true")
	b.poll()
	merged, _ := b.s.Ticket(tk.ID)
	if merged.Step != "termine" || merged.Branch == "" || merged.MergedAt != b.clock().Unix() {
		t.Fatalf("fusion avec nettoyage distant raté attendue : %+v", merged)
	}
	git(t, origin, "config", "receive.denyDeletes", "false")
	b.advance(10 * time.Minute)
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.Branch != "" || got.MergedAt != merged.MergedAt {
		t.Fatalf("branche vidée et date inchangée attendues : %+v", got)
	}
}
