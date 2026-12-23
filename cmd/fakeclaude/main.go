// Commande fakeclaude : faux CLI Claude pour les tests de Newton.
//
// Il lit la consigne sur l'entrée standard, puis joue un script. « --version » et « update » seuls répondent tout de
// suite, sans rien lire ni enregistrer.
//
// Variables d'environnement :
//
//	FAKECLAUDE_SCRIPT      fichier recopié sur la sortie standard (prioritaire)
//	FAKECLAUDE_SCRIPT_DIR  dossier de scripts par agent : <NEWTON_AGENT>.<n>.jsonl pour le n-ième appel
//	                       de cet agent s'il existe, sinon <NEWTON_AGENT>.jsonl ; <agent>.<n>.sh ou <agent>.sh,
//	                       s'il existe, est lancé par sh dans le dossier courant avant d'écrire la sortie
//	                       Avec NEWTON_PASSE (passe d'audit), <agent>.<passe>.jsonl passe avant <agent>.jsonl,
//	                       et <agent>.<passe>.sh avant <agent>.sh.
//	                       The audit selection (NEWTON_PASSE=selection) never uses <agent>.jsonl: without
//	                       auditeur.selection.jsonl, its answer is computed from the prompt. Candidates whose title
//	                       is already listed there, or repeated, are discarded; the first ones are kept, up to the
//	                       number asked.
//	                       Deux témoins de l'Auditeur, valables tant que le fichier existe :
//	                       audit-vide   la passe ne propose rien (the selection is not affected)
//	                       audit-echec  la passe échoue : toutes les passes, ou la seule écrite dans le fichier
//	                                    (the selection is « selection »)
//	                       Deux fichiers témoins posés dans ce dossier, consommés à l'usage :
//	                       coupure  le prochain appel d'un ticket (NEWTON_TICKET, hors Éclaireur) est coupé par le
//	                                quota : session « essai-<agent>-<ticket>-<n> », événement de quota « rejected »,
//	                                résultat en erreur, transcript écrit sous $CLAUDE_CONFIG_DIR/projects/. Le contenu
//	                                du fichier est le nombre de secondes avant la réinitialisation (120 par défaut).
//	                       refus    le prochain appel avec --allow-account-switch est refusé, comme une session
//	                                introuvable : « No conversation found » sur la sortie d'erreur, code 1.
//	FAKECLAUDE_RECORD      fichier où écrire arguments, dossier courant, environnement, consigne et pid
//	FAKECLAUDE_RECORD_DIR  dossier où écrire un enregistrement par appel : <agent>.<n>.json
//	FAKECLAUDE_SHELL       commande lancée par sh -c, sans lui donner la sortie standard ; ce qu'elle met
//	                       en arrière-plan continue après elle
//	FAKECLAUDE_SLEEP_MS    attente avant d'écrire
//	FAKECLAUDE_STDERR      texte écrit sur la sortie d'erreur
//	FAKECLAUDE_EXIT        code de sortie
//	FAKECLAUDE_SELFKILL    non vide : le faux CLI se tue par SIGKILL aussitôt après avoir lu la consigne
//	FAKECLAUDE_ALLOC_MB    mégaoctets de mémoire réellement occupés avant d'écrire, et tenus jusqu'à la fin
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	// Appels de Newton pour mettre le CLI à jour, sans consigne : ni enregistrés ni ralentis.
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--version":
			fmt.Println("0.0.0 (faux CLI)")
			return
		case "update":
			return
		}
	}
	stdin, _ := io.ReadAll(os.Stdin)
	agent := os.Getenv("NEWTON_AGENT")
	call := 0
	if dir := firstSet("FAKECLAUDE_SCRIPT_DIR", "FAKECLAUDE_RECORD_DIR"); dir != "" && agent != "" {
		call = nextCall(dir, agent)
	}

	cwd, _ := os.Getwd()
	env := map[string]string{}
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "NEWTON_AGENT", "NEWTON_TICKET", "NEWTON_PASSE", "NEWTON_COPIE"} {
		if v, ok := os.LookupEnv(k); ok {
			env[k] = v
		}
	}
	record, _ := json.Marshal(map[string]any{"args": os.Args[1:], "cwd": cwd, "env": env, "stdin": string(stdin), "pid": os.Getpid()})
	if path := os.Getenv("FAKECLAUDE_RECORD"); path != "" {
		os.WriteFile(path, record, 0o600)
	}
	if dir := os.Getenv("FAKECLAUDE_RECORD_DIR"); dir != "" && agent != "" {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s.%d.json", agent, call)), record, 0o600)
	}

	if os.Getenv("FAKECLAUDE_SELFKILL") != "" {
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Minute)
	}
	if mb, _ := strconv.Atoi(os.Getenv("FAKECLAUDE_ALLOC_MB")); mb > 0 {
		hog = make([]byte, mb<<20)
		for i := 0; i < len(hog); i += 4096 {
			hog[i] = 1
		}
	}

	if hasArg("--allow-account-switch") && consume("refus") {
		fmt.Fprintln(os.Stderr, "No conversation found with session ID:", resumeArg())
		os.Exit(1)
	}
	if agent != "eclaireur" && os.Getenv("NEWTON_TICKET") != "" {
		if secs, ok := consumeWithContent("coupure"); ok {
			quotaCut(agent, call, cwd, secs)
			os.Exit(1)
		}
	}

	if line := os.Getenv("FAKECLAUDE_SHELL"); line != "" {
		bg := exec.Command("sh", "-c", line)
		if err := bg.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "fakeclaude :", err)
		}
	}
	if ms, _ := strconv.Atoi(os.Getenv("FAKECLAUDE_SLEEP_MS")); ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
	if sh := shellPath(agent, call); sh != "" {
		cmd := exec.Command("sh", sh)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "fakeclaude : script", sh, ":", err)
		}
	}
	if line, ok := auditWitness(agent); ok {
		fmt.Println(line)
	} else if line, ok := auditSelection(agent, call, string(stdin)); ok {
		fmt.Println(line)
	} else if path := scriptPath(agent, call); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fakeclaude :", err)
			os.Exit(64)
		}
		os.Stdout.Write(b)
	}
	if msg := os.Getenv("FAKECLAUDE_STDERR"); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
	}
	code, _ := strconv.Atoi(os.Getenv("FAKECLAUDE_EXIT"))
	if len(hog) > 0 && hog[0] != 1 {
		code = 99
	}
	os.Exit(code)
}

// hog garde la mémoire occupée : sans lecture finale, le compilateur pourrait l'écarter.
var hog []byte

func firstSet(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// scriptPath choisit le script à jouer, ou rien.
func scriptPath(agent string, call int) string {
	if path := os.Getenv("FAKECLAUDE_SCRIPT"); path != "" {
		return path
	}
	dir := os.Getenv("FAKECLAUDE_SCRIPT_DIR")
	if dir == "" || agent == "" {
		return ""
	}
	numbered := filepath.Join(dir, fmt.Sprintf("%s.%d.jsonl", agent, call))
	if _, err := os.Stat(numbered); err == nil {
		return numbered
	}
	if pass := os.Getenv("NEWTON_PASSE"); pass != "" {
		byPass := filepath.Join(dir, agent+"."+pass+".jsonl")
		if _, err := os.Stat(byPass); err == nil {
			return byPass
		}
	}
	return filepath.Join(dir, agent+".jsonl")
}

// auditWitness rend la sortie imposée à l'Auditeur par un fichier témoin, s'il y en a un.
func auditWitness(agent string) (string, bool) {
	dir := os.Getenv("FAKECLAUDE_SCRIPT_DIR")
	if dir == "" || agent != "auditeur" {
		return "", false
	}
	if b, err := os.ReadFile(filepath.Join(dir, "audit-echec")); err == nil {
		if only := strings.TrimSpace(string(b)); only == "" || only == os.Getenv("NEWTON_PASSE") {
			return `{"type":"result","subtype":"success","is_error":true,"result":"échec rejoué par le témoin audit-echec","session_id":"essai-auditeur"}`, true
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "audit-vide")); err == nil && os.Getenv("NEWTON_PASSE") != "selection" {
		return `{"type":"result","subtype":"success","is_error":false,"result":"ok","structured_output":{"status":"done","proposals":[]},"session_id":"essai-auditeur","duration_ms":500,"total_cost_usd":0,"usage":{"input_tokens":0,"output_tokens":0}}`, true
	}
	return "", false
}

// auditSelection computes the answer of the selection from its prompt, when no script gives it.
func auditSelection(agent string, call int, prompt string) (string, bool) {
	dir := os.Getenv("FAKECLAUDE_SCRIPT_DIR")
	if dir == "" || agent != "auditeur" || os.Getenv("NEWTON_PASSE") != "selection" || os.Getenv("FAKECLAUDE_SCRIPT") != "" {
		return "", false
	}
	for _, name := range []string{fmt.Sprintf("%s.%d.jsonl", agent, call), agent + ".selection.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return "", false
		}
	}
	selected, discarded := selectCandidates(prompt)
	line, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "ok",
		"structured_output": map[string]any{"status": "done", "selected": selected, "discarded": discarded},
		"session_id":        "essai-auditeur", "duration_ms": 500, "total_cost_usd": 0,
		"usage": map[string]int{"input_tokens": 0, "output_tokens": 0}})
	return string(line), true
}

var candidateHeading = regexp.MustCompile(`^### Candidat (\d+) — (.*)$`)

// selectCandidates reads the selection prompt: the lists of known subjects, the number asked, then the candidates.
func selectCandidates(prompt string) (selected, discarded []int) {
	selected, discarded = []int{}, []int{}
	seen := map[string]bool{}
	key := func(title string) string { return strings.ToLower(strings.TrimSpace(title)) }
	limit, section := 0, ""
	for _, line := range strings.Split(prompt, "\n") {
		if m := candidateHeading.FindStringSubmatch(line); m != nil {
			id, _ := strconv.Atoi(m[1])
			switch title := key(m[2]); {
			case seen[title]:
				discarded = append(discarded, id)
			case len(selected) < limit:
				selected, seen[title] = append(selected, id), true
			default:
				seen[title] = true
			}
		} else if n, ok := strings.CutPrefix(line, "Propositions à retenir au plus : "); ok {
			limit, _ = strconv.Atoi(n)
		} else if title, ok := strings.CutPrefix(line, "## "); ok {
			section = title
		} else if title, ok := strings.CutPrefix(line, "- "); ok {
			switch section {
			case "Propositions déjà rejetées":
				title, _, _ = strings.Cut(title, " (motif : ")
				seen[key(title)] = true
			case "Propositions en attente", "Tickets ouverts":
				seen[key(title)] = true
			}
		}
	}
	return selected, discarded
}

// shellPath choisit le script shell à lancer avant la sortie, ou rien.
func shellPath(agent string, call int) string {
	dir := os.Getenv("FAKECLAUDE_SCRIPT_DIR")
	if dir == "" || agent == "" {
		return ""
	}
	names := []string{fmt.Sprintf("%s.%d.sh", agent, call)}
	if pass := os.Getenv("NEWTON_PASSE"); pass != "" {
		names = append(names, agent+"."+pass+".sh")
	}
	for _, name := range append(names, agent+".sh") {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return filepath.Join(dir, name)
		}
	}
	return ""
}

// nextCall compte les appels par agent dans un fichier du dossier, sous verrou :
// plusieurs faux CLI peuvent tourner en même temps.
func nextCall(dir, agent string) int {
	f, err := os.OpenFile(filepath.Join(dir, ".compte-"+agent), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 1
	}
	defer f.Close()
	syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	b, _ := io.ReadAll(f)
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	n++
	f.Truncate(0)
	f.Seek(0, 0)
	fmt.Fprint(f, n)
	return n
}

func hasArg(name string) bool {
	for _, a := range os.Args[1:] {
		if a == name {
			return true
		}
	}
	return false
}

// resumeArg rend la valeur de --resume, pour le message de refus.
func resumeArg() string {
	for i, a := range os.Args[1:] {
		if a == "--resume" && i+2 < len(os.Args) {
			return os.Args[i+2]
		}
	}
	return ""
}

// consume supprime le fichier témoin du dossier de scénario et dit s'il existait.
func consume(name string) bool {
	_, ok := consumeWithContent(name)
	return ok
}

func consumeWithContent(name string) (string, bool) {
	dir := os.Getenv("FAKECLAUDE_SCRIPT_DIR")
	if dir == "" {
		return "", false
	}
	path := filepath.Join(dir, name)
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	// Un seul appel emporte le fichier, même si plusieurs faux CLI tournent en même temps.
	if err := os.Remove(path); err != nil {
		return "", false
	}
	return strings.TrimSpace(string(b)), true
}

// quotaCut écrit ce que le vrai CLI écrit quand le quota est atteint, et le transcript de la session.
func quotaCut(agent string, call int, cwd, secs string) {
	n, _ := strconv.Atoi(secs)
	if n <= 0 {
		n = 120
	}
	session := fmt.Sprintf("essai-%s-%s-%d", agent, os.Getenv("NEWTON_TICKET"), call)
	if cfg := os.Getenv("CLAUDE_CONFIG_DIR"); cfg != "" {
		dir := filepath.Join(cfg, "projects", strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				return r
			}
			return '-'
		}, cwd))
		if os.MkdirAll(dir, 0o700) == nil {
			os.WriteFile(filepath.Join(dir, session+".jsonl"),
				[]byte(fmt.Sprintf(`{"type":"user","sessionId":%q}`+"\n", session)), 0o600)
		}
	}
	fmt.Printf(`{"type":"system","subtype":"init","session_id":%q}`+"\n", session)
	fmt.Printf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","resetsAt":%d},"session_id":%q}`+"\n",
		time.Now().Add(time.Duration(n)*time.Second).Unix(), session)
	fmt.Printf(`{"type":"result","subtype":"success","is_error":true,"result":"You've hit your session limit","session_id":%q}`+"\n", session)
}
