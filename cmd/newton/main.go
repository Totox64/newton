// Commande newton : orchestrateur local d'agents Claude Code.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"newton/internal/claudecli"
	"newton/internal/config"
	"newton/internal/copie"
	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/gitops"
	"newton/internal/measure"
	"newton/internal/mesures"
	"newton/internal/navigateur"
	"newton/internal/quota"
	"newton/internal/runner"
	"newton/internal/self"
	"newton/internal/skill"
	"newton/internal/store"
	"newton/internal/testmode"
	"newton/internal/update"
	"newton/internal/usage"
	"newton/internal/verrou"
	"newton/internal/web"
)

// Inscrits par make build (-ldflags -X) : commit de l'exécutable et dépôt source, pour l'avis de mise à jour.
var (
	commit    string
	sourceDir string
)

func main() {
	// Appelés par le CLI des agents, jamais à la main. Toujours 0 et muets : une erreur ici ne doit ni bloquer
	// ni changer la commande de l'agent.
	if len(os.Args) >= 2 {
		switch os.Args[1] {
		case "hook":
			sock := ""
			if len(os.Args) >= 3 {
				sock = os.Args[2]
			}
			measure.Hook(os.Stdin, os.Stdout, sock, os.Environ(), measure.Self())
			os.Exit(0)
		case "after-hook":
			sock := ""
			if len(os.Args) >= 3 {
				sock = os.Args[2]
			}
			measure.AfterHook(os.Stdin, os.Stdout, sock, os.Environ())
			os.Exit(0)
		case "lire-mesures", "mesures":
			// Lecture des mesures par un agent. lire-mesures est appelé par le lanceur « newton » de l'instance
			// (avec son socket) ; « mesures » seul, lancé directement, n'a aucune instance à lire.
			sock, rest := "", os.Args[2:]
			if os.Args[1] == "lire-mesures" {
				if len(rest) == 0 {
					os.Exit(mesures.CodeNoNews)
				}
				sock, rest = rest[0], rest[1:]
			}
			os.Exit(mesures.Client(sock, rest, os.Environ(), os.Stdout, os.Stderr))
		case "navigateur":
			// Le navigateur de l'Auditeur, sur la copie isolée de la passe ergonomie.
			os.Exit(navigateur.Command(os.Args[2:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
		case "start-cmd":
			if len(os.Args) >= 4 {
				measure.StartCmd(os.Args[2], os.Args[3])
			}
			os.Exit(0)
		}
	}
	command := ""
	if len(os.Args) >= 2 {
		command = os.Args[1]
	}
	switch command {
	case "version":
		fmt.Println(commit)
		return
	case "serve", "lanceur", "installer", "rejeu":
	default:
		fmt.Fprintln(os.Stderr, "usage : newton serve|lanceur|installer|rejeu|version [--data dossier] [--addr 127.0.0.1:7777] [--test]")
		os.Exit(2)
	}
	cfg, err := config.Load(os.Args[2:], os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "newton :", err)
		os.Exit(2)
	}
	switch command {
	case "rejeu":
		if err := replay(cfg, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "newton :", err)
			os.Exit(1)
		}
		return
	case "installer":
		if err := install(cfg, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "newton :", err)
			os.Exit(1)
		}
		return
	case "lanceur":
		code, err := launch(os.Args[2:], cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, "newton :", err)
		}
		os.Exit(code)
	}
	// SIGHUP compris : fermer le terminal doit arrêter les agents, pas les laisser tourner seuls.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ready := make(chan string, 1)
	go func() {
		if addr, ok := <-ready; ok {
			fmt.Printf("Newton écoute sur http://%s\n", addr)
		}
	}()
	cfg.Commit, cfg.SourceDir = commit, sourceDir
	cfg.KeepClaude = !cfg.Test
	cfg.KeepDesignSkill = !cfg.Test
	sup := supervisionFromEnv()
	if sup != nil {
		// Si le lanceur meurt, sa sortie se ferme : sans cet abonnement, le premier message écrit tuerait Newton
		// avant son arrêt propre. Les processus lancés retrouvent le comportement par défaut.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	}
	err = runSupervised(ctx, cfg, ready, sup)
	switch {
	case errors.Is(err, errUpdate):
		stop()
		os.Exit(update.ExitUpdate)
	case err != nil:
		fmt.Fprintln(os.Stderr, "newton :", err)
		os.Exit(1)
	}
}

// errUpdate : Newton s'arrête pour que le lanceur mette la nouvelle version en service.
var errUpdate = errors.New("redémarrage pour mise à jour")

// unavailable dit pourquoi Newton ne fait que signaler les nouvelles versions, "" s'il peut se mettre à jour.
func unavailable(cfg config.Config, sup *supervision) string {
	switch {
	case cfg.Test:
		return "Instance de test."
	case cfg.Commit == "" || cfg.SourceDir == "":
		return "Construit sans « make build » : voir le README."
	case sup == nil:
		return "Démarré sans le lanceur : voir le README."
	}
	return ""
}

// run démarre Newton, envoie l'adresse d'écoute réelle sur ready, puis sert jusqu'à l'annulation de ctx.
func run(ctx context.Context, cfg config.Config, ready chan<- string) error {
	return runSupervised(ctx, cfg, ready, nil)
}

// runSupervised est run sous un lanceur quand sup n'est pas nil.
func runSupervised(ctx context.Context, cfg config.Config, ready chan<- string, sup *supervision) (err error) {
	defer close(ready)
	ctx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	// Enregistré avant tout le reste : joué quand la base est fermée, les agents arrêtés et le verrou rendu.
	var restart atomic.Bool
	defer func() {
		if err == nil && restart.Load() {
			err = errUpdate
		}
	}()
	var controlling atomic.Bool
	var confirmed chan struct{} // nil hors du contrôle : sa branche du select ne s'ouvre jamais
	if sup != nil {
		controlling.Store(sup.control)
		if sup.control {
			confirmed = make(chan struct{})
		}
		ch := confirmed
		confirm := sync.OnceFunc(func() {
			if ch != nil {
				close(ch)
			}
		})
		go sup.watch(confirm, cancelRun)
	}
	cleanTestDirs(os.TempDir())
	if cfg.TempData {
		dir, err := os.MkdirTemp("", "newton-test-")
		if err != nil {
			return fmt.Errorf("dossier de données temporaire : %w", err)
		}
		// Enregistré en premier : supprimé après tout le reste, base fermée et agents arrêtés.
		defer os.RemoveAll(dir)
		cfg.DataDir = dir
	}
	if cfg.Test && cfg.ClaudeBin == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		cfg.ClaudeBin = filepath.Join(filepath.Dir(exe), "fakeclaude")
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("dossier de données : %w", err)
	}
	if err := os.Chmod(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("dossier de données : %w", err)
	}
	// Une seule instance par dossier de données : une seconde rendrait relançables des tickets
	// dont les agents tournent encore, et les ferait partir en double.
	unlock, err := lockDataDir(cfg.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := store.Open(filepath.Join(cfg.DataDir, "newton.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	// Données d'usage de l'interface : purgées ici (90 jours), puis une fois par jour. Arrêté avant la fermeture de la base.
	usageRec := usage.Start(st, slog.New(slog.NewTextHandler(os.Stderr, nil)), usage.Options{})
	defer usageRec.Stop()
	if cfg.Test {
		if err := prepareTest(cfg, st); err != nil {
			return fmt.Errorf("instance de test : %w", err)
		}
	}

	// Le dépôt de Newton : les projets qui le suivent montrent les propositions.
	src := self.New(ctx, cfg.SourceDir)
	isNewton := src.IsLocal // l'instance de test juge le dépôt donné, avant sa copie, et garde le résultat
	if !cfg.Test {
		isNewton = func(_ context.Context, address string) bool { return src.IsRemote(address) }
		if err := markNewton(ctx, st, isNewton); err != nil {
			return fmt.Errorf("reconnaissance du projet Newton : %w", err)
		}
	}

	pilot := &update.Pilot{Store: st, Dir: update.DirOf(cfg.DataDir), Commit: cfg.Commit, Unavailable: unavailable(cfg, sup),
		Check:   update.Checker{SourceDir: cfg.SourceDir, Commit: cfg.Commit}.Check,
		Build:   update.Builder{Dir: update.DirOf(cfg.DataDir), SourceDir: cfg.SourceDir}.Build,
		Restart: func() { restart.Store(true); cancelRun() },
	}
	if !cfg.Test { // l'instance de test n'appelle jamais gh
		pilot.CI = update.NewCI(cfg.SourceDir, cfg.Commit, cfg.GhBin)
	}

	// Le groupe est créé par Recover : toute sortie en erreur d'ici là doit le retirer (Stop est idempotent).
	q := quota.Detect(cfg.DataDir)
	defer q.Stop()
	// The engine always reads the copy of the Designer's skill; only startWork may install and update it.
	designSkill := &skill.Keeper{Bin: cfg.ClaudeBin, DataDir: cfg.DataDir, Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	eng := engine.New(engine.Deps{Store: st, DataDir: cfg.DataDir, ClaudeBin: cfg.ClaudeBin, Run: runner.Run,
		Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
		Forge: func(remoteURL string) forge.Forge {
			if cfg.Test {
				return forge.Local{} // l'instance de test n'appelle jamais gh
			}
			return forge.For(remoteURL, cfg.GhBin)
		},
		DockerSock: cfg.DockerSock,
		Merged:     pilot.Notify,
		// Sans systemd utilisateur ou sans contrôleurs délégués, le gestionnaire est « sans plafond » :
		// Newton démarre quand même, et les réglages le disent.
		Quota: q,
		// L'instance de test ne lance un audit qu'à la demande : sinon il partirait dès l'ajout du projet Newton.
		NoAutoAudit: cfg.Test,
		ChromeBin:   cfg.ChromeBin,
		DesignSkill: designSkill.Skill,
		OpenCopy:    func(dir, addr string) (func(), error) { return copie.Open(st, cfg.DataDir, dir, addr) }})
	pilot.Engine = eng
	// La boucle du moteur fait avancer les tickets. À l'arrêt, les agents en cours sont arrêtés
	// et la base n'est fermée qu'après leur dernier enregistrement.
	engineCtx, stopEngine := context.WithCancel(context.Background())
	engineDone := make(chan struct{})
	started := false
	defer func() {
		stopEngine()
		if started {
			<-engineDone
		}
	}()
	pilotDone := make(chan struct{})
	close(pilotDone)
	defer func() {
		cancelRun()
		<-pilotDone
	}()
	// Le gardien tient le CLI Claude à jour. Comme le pilote, il est attendu avant la fermeture de la base.
	var keeper *claudecli.Keeper // nil : ce Newton ne touche pas au CLI
	var cli web.ClaudeCLI
	if cfg.KeepClaude && !cfg.Test {
		keeper = &claudecli.Keeper{Bin: cfg.ClaudeBin, Tokens: func() ([]string, error) { return tokens(st) },
			Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
		cli = keeper
	}
	keeperDone := make(chan struct{})
	close(keeperDone)
	defer func() {
		cancelRun()
		<-keeperDone
	}()
	skillDone := make(chan struct{})
	close(skillDone)
	defer func() {
		cancelRun()
		<-skillDone
	}()
	// startWork lance tout ce qui agit. En contrôle, il attend la confirmation.
	startWork := func() error {
		// Les exécutions coupées par un arrêt précédent rendent leurs tickets relançables,
		// et les agents qui auraient survécu à un arrêt brutal sont arrêtés.
		if err := eng.Recover(); err != nil {
			return fmt.Errorf("reprise au démarrage : %w", err)
		}
		started = true
		go func() {
			eng.Run(engineCtx)
			close(engineDone)
		}()
		// Le résultat d'une mise à jour laissé par le lanceur, puis la veille de main.
		pilot.Record()
		pilotDone = make(chan struct{})
		go func(done chan struct{}) {
			defer close(done)
			pilot.Run(ctx)
		}(pilotDone)
		if keeper != nil {
			keeperDone = make(chan struct{})
			go func(done chan struct{}) {
				defer close(done)
				keeper.Run(ctx)
			}(keeperDone)
		}
		if cfg.KeepDesignSkill && !cfg.Test {
			skillDone = make(chan struct{})
			go func(done chan struct{}) {
				defer close(done)
				designSkill.Run(ctx)
			}(skillDone)
		}
		return nil
	}
	if confirmed == nil {
		if err := startWork(); err != nil {
			return err
		}
	}

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("écoute sur %s : %w", cfg.Addr, err)
	}
	srv := &http.Server{
		Handler: web.New(web.Deps{Store: st, Engine: eng, DataDir: cfg.DataDir, Clone: gitops.Clone, Mirror: gitops.Mirror, DockerSock: cfg.DockerSock,
			Test: cfg.Test, TempData: cfg.TempData, Control: controlling.Load, Version: cfg.Commit, Update: pilot.Newer, Updates: pilot, ClaudeCLI: cli, Usage: usageRec, IsNewton: isNewton}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ready <- ln.Addr().String()

	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	for waiting := true; waiting; {
		select {
		case err := <-served:
			return err
		case <-confirmed:
			confirmed = nil
			if err := startWork(); err != nil {
				return err
			}
			controlling.Store(false)
		case <-ctx.Done():
			waiting = false
		}
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

// tokens rend les tokens d'abonnement, à masquer dans ce qui est affiché ou journalisé.
func tokens(st *store.Store) ([]string, error) {
	subs, err := st.Subscriptions()
	if err != nil {
		return nil, err
	}
	out := make([]string, len(subs))
	for i, sub := range subs {
		out[i] = sub.Token
	}
	return out, nil
}

// markNewton recalcule, pour chaque projet enregistré, s'il est celui de Newton.
func markNewton(ctx context.Context, st *store.Store, isNewton func(context.Context, string) bool) error {
	projects, err := st.Projects()
	if err != nil {
		return err
	}
	for _, p := range projects {
		if on := isNewton(ctx, p.RemoteURL); on != p.IsNewton {
			if err := st.SetNewton(p.ID, on); err != nil {
				return err
			}
		}
	}
	return nil
}

// lockDataDir prend le verrou du dossier de données, partagé avec le lanceur.
var lockDataDir = verrou.DataDir

// cleanTestDirs supprime les dossiers de données newton-test-* qu'aucune instance n'utilise : ceux d'une
// instance de test tuée (SIGKILL) avant son nettoyage. Un dossier est utilisé quand son verrou est tenu.
// Sans fichier verrou, il n'est supprimé qu'au bout d'une minute : une instance peut être en train de naître.
func cleanTestDirs(tmp string) {
	dirs, _ := filepath.Glob(filepath.Join(tmp, "newton-test-*"))
	for _, dir := range dirs {
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		f, err := os.OpenFile(filepath.Join(dir, "newton.lock"), os.O_RDWR, 0)
		if err != nil {
			if os.IsNotExist(err) && time.Since(fi.ModTime()) > time.Minute {
				os.RemoveAll(dir)
			}
			continue
		}
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			os.RemoveAll(dir) // le verrou est libéré à la fermeture du fichier
		}
		f.Close()
	}
}

// prepareTest prépare l'instance de test : le scénario du faux CLI et un abonnement d'essai.
func prepareTest(cfg config.Config, st *store.Store) error {
	dir, err := testmode.Prepare(cfg.DataDir)
	if err != nil {
		return err
	}
	if os.Getenv("FAKECLAUDE_SCRIPT_DIR") == "" {
		if err := os.Setenv("FAKECLAUDE_SCRIPT_DIR", dir); err != nil {
			return err
		}
	}
	// Un projet qui pointe hors du dossier de l'instance (copie des données réelles) recevrait de vrais commits.
	projects, err := st.Projects()
	if err != nil {
		return err
	}
	for _, p := range projects {
		if !strings.HasPrefix(p.RemoteURL, cfg.DataDir+string(filepath.Separator)) {
			return fmt.Errorf("le projet %q pointe hors des données de l'instance de test (%s) : l'instance de test refuse ces données", p.Name, p.RemoteURL)
		}
	}
	subs, err := st.Subscriptions()
	if err != nil {
		return err
	}
	// Deux abonnements d'essai : une bascule de l'un à l'autre se rejoue sans consommer de token.
	have := map[string]bool{}
	for _, s := range subs {
		have[s.Name] = true
	}
	if len(subs) == 0 {
		_, err = st.CreateSubscription("essai", "faux")
		have["essai"] = true
	}
	if err == nil && have["essai"] && !have["essai 2"] {
		_, err = st.CreateSubscription("essai 2", "faux-2")
	}
	// Chaque appel du faux CLI est enregistré (arguments, token, dossier de configuration) : on vérifie ainsi les reprises.
	if calls := filepath.Join(dir, "appels"); err == nil && slices.Contains([]string{"", calls}, os.Getenv("FAKECLAUDE_RECORD_DIR")) {
		if err = os.MkdirAll(calls, 0o700); err == nil {
			err = os.Setenv("FAKECLAUDE_RECORD_DIR", calls)
		}
	}
	if err == nil {
		fmt.Fprintf(os.Stderr, "Instance de test : données dans %s, faux CLI %s\n", cfg.DataDir, cfg.ClaudeBin)
	}
	return err
}
