package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// DefaultTimeout est la durée maximale d'une commande gh.
const DefaultTimeout = 2 * time.Minute

// GitHub pilote les PR par le CLI gh, lancé dans le clone du projet.
type GitHub struct {
	Bin     string
	Timeout time.Duration // 0 = DefaultTimeout
}

// run lance gh et rend sa sortie standard, sa sortie d'erreur et son code de sortie.
// err n'est rempli que si gh n'a pas pu tourner jusqu'au bout (absent, délai dépassé).
func (g GitHub) run(ctx context.Context, dir, stdin string, args ...string) (stdout, stderr string, code int, err error) {
	timeout := g.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.Bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "NO_COLOR=1", "GH_NO_UPDATE_NOTIFIER=1")
	cmd.Stdin = strings.NewReader(stdin)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	runErr := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", "", -1, fmt.Errorf("gh %s : délai de %s dépassé", strings.Join(args[:min(2, len(args))], " "), timeout)
	}
	var exit *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		return "", "", -1, fmt.Errorf("gh introuvable ou impossible à lancer (%s) : %w", g.Bin, runErr)
	}
	return out.String(), errOut.String(), cmd.ProcessState.ExitCode(), nil
}

// call lance gh et rend une erreur portant sa sortie d'erreur si le code de sortie n'est pas nul.
func (g GitHub) call(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	out, errOut, code, err := g.run(ctx, dir, stdin, args...)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("gh %s : %s", strings.Join(args[:min(2, len(args))], " "), strings.TrimSpace(errOut))
	}
	return out, nil
}

var prNumber = regexp.MustCompile(`/pull/(\d+)\s*$`)

func (g GitHub) OpenPR(ctx context.Context, repoDir, branch, base, title, body string) (PR, error) {
	out, err := g.call(ctx, repoDir, "", "pr", "list", "--head", branch, "--state", "open", "--json", "number,url")
	if err != nil {
		return PR{}, err
	}
	var open []struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal([]byte(out), &open); err != nil {
		return PR{}, fmt.Errorf("gh pr list : réponse illisible : %w", err)
	}
	if len(open) > 0 {
		return PR{Number: open[0].Number, URL: open[0].URL}, nil
	}
	out, err = g.call(ctx, repoDir, body, "pr", "create", "--head", branch, "--base", base, "--title", title, "--body-file", "-")
	if err != nil {
		return PR{}, err
	}
	url := strings.TrimSpace(out)
	if lines := strings.Split(url, "\n"); len(lines) > 1 {
		url = strings.TrimSpace(lines[len(lines)-1])
	}
	m := prNumber.FindStringSubmatch(url)
	if m == nil {
		return PR{}, fmt.Errorf("gh pr create : adresse de PR illisible : %q", url)
	}
	n, _ := strconv.Atoi(m[1])
	return PR{Number: n, URL: url}, nil
}

func (g GitHub) Status(ctx context.Context, repoDir string, pr PR, _, _ string) (Status, error) {
	n := strconv.Itoa(pr.Number)
	out, err := g.call(ctx, repoDir, "", "pr", "view", n, "--json", "state,mergeable,headRefOid")
	if err != nil {
		return Status{}, err
	}
	var v struct {
		State, Mergeable string
		HeadRefOid       string `json:"headRefOid"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return Status{}, fmt.Errorf("gh pr view : réponse illisible : %w", err)
	}
	s := Status{State: v.State, Mergeable: v.Mergeable, HeadSHA: v.HeadRefOid}
	// gh pr checks sort en 8 quand des contrôles sont en attente et en 1 quand l'un échoue : le JSON fait foi.
	out, errOut, _, err := g.run(ctx, repoDir, "", "pr", "checks", n, "--json", "name,bucket,link")
	if err != nil {
		return Status{}, err
	}
	if strings.TrimSpace(out) == "" {
		if strings.Contains(errOut, "no checks reported") {
			return s, nil
		}
		return Status{}, fmt.Errorf("gh pr checks : %s", strings.TrimSpace(errOut))
	}
	if err := json.Unmarshal([]byte(out), &s.Checks); err != nil {
		return Status{}, fmt.Errorf("gh pr checks : réponse illisible : %w", err)
	}
	return s, nil
}

var runID = regexp.MustCompile(`/actions/runs/(\d+)`)

func (g GitHub) FailedLogs(ctx context.Context, repoDir string, checks []Check) (string, error) {
	var b strings.Builder
	seen := map[string]bool{}
	for _, c := range checks {
		if c.Bucket != "fail" && c.Bucket != "cancel" {
			continue
		}
		m := runID.FindStringSubmatch(c.Link)
		if m == nil {
			fmt.Fprintf(&b, "== %s : échec, sans journal lisible (%s)\n", c.Name, c.Link)
			continue
		}
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		out, err := g.call(ctx, repoDir, "", "run", "view", m[1], "--log-failed")
		if err != nil {
			if ctx.Err() != nil {
				return "", err
			}
			// Une exécution illisible ne doit pas faire perdre les journaux des autres.
			out = "Journal illisible : " + err.Error()
		}
		fmt.Fprintf(&b, "== %s (exécution %s)\n%s\n", c.Name, m[1], strings.TrimRight(out, "\n"))
	}
	return tailLog(b.String()), nil
}

func (g GitHub) Rerun(ctx context.Context, repoDir string, checks []Check) error {
	var runs []string
	for _, c := range checks {
		if c.Bucket != "fail" && c.Bucket != "cancel" {
			continue
		}
		m := runID.FindStringSubmatch(c.Link)
		if m == nil {
			return ExternalCheckError{Name: c.Name}
		}
		if !slices.Contains(runs, m[1]) {
			runs = append(runs, m[1])
		}
	}
	for _, id := range runs {
		if _, err := g.call(ctx, repoDir, "", "run", "rerun", id, "--failed"); err != nil {
			return err
		}
	}
	return nil
}

func (g GitHub) PRState(ctx context.Context, repoDir string, pr PR) (string, error) {
	out, err := g.call(ctx, repoDir, "", "pr", "view", strconv.Itoa(pr.Number), "--json", "state")
	if err != nil {
		return "", err
	}
	var v struct{ State string }
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return "", fmt.Errorf("gh pr view : réponse illisible : %w", err)
	}
	return v.State, nil
}

func (g GitHub) Merge(ctx context.Context, repoDir string, pr PR, _, _, method, headSHA, title string) error {
	switch method {
	case "squash", "merge", "rebase":
	default:
		return fmt.Errorf("méthode de fusion %q inconnue", method)
	}
	args := []string{"pr", "merge", strconv.Itoa(pr.Number), "--" + method, "--match-head-commit", headSHA}
	if method != "rebase" {
		args = append(args, "--subject", title) // une fusion rebase ne crée pas de commit de fusion
	}
	_, err := g.call(ctx, repoDir, "", args...)
	return err
}

func (g GitHub) Close(ctx context.Context, repoDir string, pr PR) error {
	_, err := g.call(ctx, repoDir, "", "pr", "close", strconv.Itoa(pr.Number))
	return err
}
