package engine_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
)

// contextAgents is a bench whose agents read a context of a given size, then run two Bash commands.
type contextAgents struct {
	*bench
	mu     sync.Mutex
	size   func(agent string, run int) int64 // run counts the runs of the agent, from 0
	runs   map[string][][]string             // by agent, the texts given to each of its runs
	marker string                            // file each command appends a line to
}

func newContextAgents(t *testing.T, steps int, size func(agent string, run int) int64) (*contextAgents, store.Ticket) {
	t.Helper()
	b, tk := splitBench(t, steps)
	c := &contextAgents{bench: b, size: size, runs: map[string][][]string{}, marker: filepath.Join(t.TempDir(), "commandes")}
	self := newton(t)
	d := b.deps()
	d.Self = self
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		agent := agentOf(sp)
		c.mu.Lock()
		run := len(c.runs[agent])
		c.runs[agent] = append(c.runs[agent], nil)
		c.mu.Unlock()
		sp.OnContext(c.size(agent, run))
		for range 2 {
			out := agentCommand(t, filepath.Join(b.runDir, "hook.sock"), sp.Mark, self, "echo x >> "+c.marker, 0)
			var o struct {
				H struct {
					Context string `json:"additionalContext"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal([]byte(out), &o); err != nil {
				t.Error(agent, err, out)
			}
			if o.H.Context != "" {
				c.mu.Lock()
				c.runs[agent][run] = append(c.runs[agent][run], o.H.Context)
				c.mu.Unlock()
			}
		}
		return b.f.run(ctx, sp)
	}
	b.e = engine.New(d)
	t.Cleanup(b.e.CloseMeasureForTest)
	return c, tk
}

// warnings returns the number of texts given to each run of an agent.
func (c *contextAgents) warnings(agent string) []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	var n []int
	for _, texts := range c.runs[agent] {
		n = append(n, len(texts))
	}
	return n
}

func (c *contextAgents) commands(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(c.marker)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "x")
}

func always(n int64) func(string, int) int64 { return func(string, int) int64 { return n } }

func TestContextAtTheLimitGivesNoWarning(t *testing.T) {
	t.Parallel()
	c, _ := newContextAgents(t, 7, always(150_000))
	c.drain()
	if got := c.warnings("developpeur"); len(got) != 1 || got[0] != 0 {
		t.Fatal(got)
	}
}

// Over the limit, the Developer is warned once and its command runs all the same; no other agent is.
func TestContextOverTheLimitWarnsTheDeveloper(t *testing.T) {
	t.Parallel()
	c, _ := newContextAgents(t, 7, always(150_001))
	c.drain()
	if got := c.warnings("developpeur"); len(got) != 1 || got[0] != 1 {
		t.Fatal(got)
	}
	text := c.runs["developpeur"][0][0]
	for _, s := range []string{"150 000 tokens", "7 étapes", "finis l'étape en cours", "commit, tests et lint verts",
		"ne commence pas la suivante", "`last_step`", "rien ne change"} {
		if !strings.Contains(text, s) {
			t.Errorf("%q absent : %s", s, text)
		}
	}
	total := 0
	for _, agent := range []string{"analyste", "architecte", "developpeur", "relecteur", "testeur"} {
		for _, n := range c.warnings(agent) {
			total += 2
			if agent != "developpeur" && n != 0 {
				t.Errorf("%s averti", agent)
			}
		}
	}
	if got := c.commands(t); got != total {
		t.Fatal(got, total)
	}
}

func TestNoContextWarningWithoutAStepToLeave(t *testing.T) {
	t.Parallel()
	for _, steps := range []int{0, 1} {
		c, _ := newContextAgents(t, steps, always(400_000))
		c.drain()
		if got := c.warnings("developpeur"); len(got) != 1 || got[0] != 0 {
			t.Errorf("%d étapes : %v", steps, got)
		}
	}
}

func TestNoContextWarningForACorrection(t *testing.T) {
	t.Parallel()
	c, _ := newContextAgents(t, 7, always(400_000))
	c.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	c.drain()
	if got := c.warnings("developpeur"); len(got) != 2 || got[0] != 1 || got[1] != 0 {
		t.Fatal(got)
	}
}

// Seven steps: warned, the run stops after the second step and another one does the rest. A run which starts with the
// last step only is not warned.
func TestContextWarningSharesTheSteps(t *testing.T) {
	t.Parallel()
	c, _ := newContextAgents(t, 7, always(200_000))
	c.f.set("developpeur", out(`,"last_step":2`), out(`,"last_step":6`), out(`,"last_step":7`))
	c.drain()
	stepsAsked(t, c.bench, "", "3 à 7 sur 7", "7 à 7 sur 7")
	if got := c.warnings("developpeur"); len(got) != 3 || got[0] != 1 || got[1] != 1 || got[2] != 0 {
		t.Fatal(got)
	}
	if len(c.f.callsOf("relecteur")) != 1 {
		t.Fatal("un seul Relecteur attendu")
	}
}

func TestContextWarningAgainAfterAQuestion(t *testing.T) {
	t.Parallel()
	c, tk := newContextAgents(t, 7, always(200_000))
	question := out("")
	question.Structured = json.RawMessage(`{"status":"question","question":"Lequel ?"}`)
	c.f.set("developpeur", question, out(""))
	c.drain()
	if err := c.e.Answer(tk.ID, "Le premier"); err != nil {
		t.Fatal(err)
	}
	c.drain()
	if calls := c.f.callsOf("developpeur"); len(calls) != 2 || calls[1].Resume != "s" {
		t.Fatal(len(calls))
	}
	if got := c.warnings("developpeur"); len(got) != 2 || got[0] != 1 || got[1] != 1 {
		t.Fatal(got)
	}
}

func TestContextWarningAgainAfterAQuotaStop(t *testing.T) {
	t.Parallel()
	c, _ := newContextAgents(t, 7, always(200_000))
	c.f.set("developpeur", runner.Result{SessionID: "s", IsError: true, Text: "limite",
		Quota: &runner.Quota{Status: "rejected", ResetsAt: c.clock().Unix() + 3600}}, out(""))
	c.drain()
	c.advance(2 * time.Hour)
	c.drain()
	if calls := c.f.callsOf("developpeur"); len(calls) != 2 || calls[1].Resume != "s" {
		t.Fatal(len(calls))
	}
	if got := c.warnings("developpeur"); len(got) != 2 || got[0] != 1 || got[1] != 1 {
		t.Fatal(got)
	}
}
