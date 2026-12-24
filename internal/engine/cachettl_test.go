package engine_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"newton/internal/runner"
)

const cacheTTLVar = "CLAUDE_CODE_PROMPT_CACHE_TTL"

// cacheTTLs returns every value of the cache duration variable in env.
func cacheTTLs(env []string) []string {
	var out []string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, cacheTTLVar+"="); ok {
			out = append(out, v)
		}
	}
	return out
}

// Each ticket agent gets its own duration in the CLI environment, whatever Newton inherited.
func TestAgentsGetCacheTTL(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.f.set("analyste", out(`,"touches_ui":true`))
	if err := b.s.SetProjectAutonomous(1, true); err != nil {
		t.Fatal(err)
	}
	b.ticket(t, "feature", "A")
	b.drain()
	inherited := map[string][]string{
		"none":  {"PATH=/usr/bin"},
		"5m":    {"PATH=/usr/bin", cacheTTLVar + "=5m"},
		"1h":    {"PATH=/usr/bin", cacheTTLVar + "=1h"},
		"other": {"PATH=/usr/bin", cacheTTLVar + "=autre"},
	}
	for _, c := range []struct{ agent, ttl string }{
		{"analyste", "5m"}, {"designer", "5m"}, {"architecte", "5m"},
		{"developpeur", "1h"}, {"relecteur", "5m"}, {"testeur", "1h"},
	} {
		t.Run(c.agent, func(t *testing.T) {
			calls := b.f.callsOf(c.agent)
			if len(calls) == 0 {
				t.Fatal("agent not launched")
			}
			for _, spec := range calls {
				for name, environ := range inherited {
					cmd := runner.Command(context.Background(), spec, environ)
					if got := cacheTTLs(cmd.Env); !slices.Equal(got, []string{c.ttl}) {
						t.Errorf("inherited %s: %q, want %q", name, got, c.ttl)
					}
				}
			}
		})
	}
}

// wantShortCache checks that each call of the Analyste carries the 5 minute duration exactly once.
func (b *bench) wantShortCache(t *testing.T, calls int) []runner.Spec {
	t.Helper()
	c := b.f.callsOf("analyste")
	if len(c) != calls {
		t.Fatalf("%d calls, want %d", len(c), calls)
	}
	for i, spec := range c {
		if got := cacheTTLs(spec.Env); !slices.Equal(got, []string{"5m"}) {
			t.Errorf("call %d: %q", i, got)
		}
	}
	return c
}

func TestCacheTTLOnResumeAfterQuestion(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.f.set("analyste", runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"question","question":"?"}`)}, out(""))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	b.reply(t, tk.ID)
	if c := b.wantShortCache(t, 2); c[1].Resume == "" {
		t.Fatalf("no resume: %+v", c[1])
	}
}

func TestCacheTTLOnFreshSessionAfterRefusedResume(t *testing.T) {
	b, _, _ := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	b.f.set("analyste", runner.Result{IsError: true, Text: "No conversation found with session ID: s-quota"}, out(""))
	b.drain()
	if c := b.wantShortCache(t, 3); c[1].Resume == "" || c[2].Resume != "" {
		t.Fatalf("%q then %q", c[1].Resume, c[2].Resume)
	}
}

// The Éclaireur and the Auditeur keep the CLI default.
func TestCacheTTLNotSetForScoutAndAudit(t *testing.T) {
	scout := newBench(t)
	scout.sheetless()
	scout.f.set("eclaireur", runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"done","section":"## Démarrer\n\nmake run"}`)})
	scout.drain()
	audit := auditBench(t)
	audit.f.set("auditeur", audited())
	audit.start(t)
	audit.drain()
	for agent, b := range map[string]*bench{"eclaireur": scout, "auditeur": audit} {
		calls := b.f.callsOf(agent)
		if len(calls) == 0 {
			t.Fatalf("%s not launched", agent)
		}
		for _, spec := range calls {
			if got := cacheTTLs(spec.Env); len(got) != 0 {
				t.Errorf("%s: %q", agent, got)
			}
		}
	}
}
