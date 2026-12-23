package engine_test

import (
	"context"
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
