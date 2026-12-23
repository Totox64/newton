package engine_test

import (
	"regexp"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/store"
)

const cutTitle = "# Tentative précédente coupée"

func TestBuildPromptTimedOut(t *testing.T) {
	for _, agent := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"} {
		b := brief(agent)
		if p := engine.BuildPrompt(b); strings.Contains(p, cutTitle) {
			t.Errorf("%s : section présente sans tentative coupée", agent)
		}
		b.TimedOut = &store.Run{DurationMS: 3_611_000}
		p := engine.BuildPrompt(b)
		for _, s := range []string{cutTitle, "coupée après 60 min", "durée maximale", "Ne refais pas la même chose"} {
			if !strings.Contains(p, s) {
				t.Errorf("%s : %q absent de la consigne", agent, s)
			}
		}
	}
}

func TestBuildPromptTimedOutDuration(t *testing.T) {
	after := regexp.MustCompile(`coupée après ([^:]+) :`)
	for ms, want := range map[int64]string{3_611_000: "60 min", 3_820_000: "64 min", 60_000: "1 min", 45_000: "45 s", 400: "1 s", 0: ""} {
		b := brief("testeur")
		b.TimedOut = &store.Run{DurationMS: ms}
		p := engine.BuildPrompt(b)
		got := ""
		if m := after.FindStringSubmatch(p); m != nil {
			got = m[1]
		}
		if got != want || !strings.Contains(p, "a été coupée") {
			t.Errorf("%d ms : durée %q, attendu %q", ms, got, want)
		}
	}
}
