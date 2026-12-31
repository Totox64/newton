package engine_test

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"newton/internal/agents"
	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/skill"
)

// designSkill stands for the copy of the skill; it counts how often the engine asks for it.
type designSkill struct {
	mu    sync.Mutex
	text  string
	state skill.State
	asked int
}

func (d *designSkill) get() (string, skill.State) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked++
	return d.text, d.state
}

func (d *designSkill) set(text string, state skill.State) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.text, d.state = text, state
}

// skillBench is a bench whose engine reads the skill from d, and whose tickets all go through the Designer.
func skillBench(t *testing.T, d *designSkill) *bench {
	t.Helper()
	b := newBench(t)
	deps := b.deps()
	deps.DesignSkill = d.get
	b.e = engine.New(deps)
	b.happy()
	b.f.set("analyste", out(`,"touches_ui":true`))
	return b
}

func TestDesignerReceivesTheSkill(t *testing.T) {
	t.Parallel()
	d := &designSkill{text: "SKILL-V1", state: skill.Current}
	b := skillBench(t, d)
	b.ticket(t, "feature", "A")
	b.drain()
	d.set("SKILL-V2", skill.Current)
	b.ticket(t, "feature", "B")
	b.drain()
	calls := b.f.callsOf("designer")
	if len(calls) != 2 || !strings.Contains(calls[0].Prompt, "SKILL-V1") || !strings.Contains(calls[1].Prompt, "SKILL-V2") {
		t.Fatalf("%d lancements du Designer", len(calls))
	}
}

// An old or missing skill never stops the ticket, and no other agent receives it.
func TestSkillNeverStopsTheTicket(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		state skill.State
		text  string
		want  string
	}{
		{"ancienne version", skill.Stale, "SKILL-TEXTE", "n'était pas à jour"},
		{"indisponible", skill.Missing, "", "n'était pas disponible"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := &designSkill{text: c.text, state: c.state}
			b := skillBench(t, d)
			tk := b.ticket(t, "feature", "A")
			b.drain()
			if err := b.e.Validate(tk.ID); err != nil {
				t.Fatal(err)
			}
			b.drain()
			if p := b.f.callsOf("designer"); len(p) != 1 || !strings.Contains(p[0].Prompt, c.want) {
				t.Fatalf("Designer sans la phrase %q", c.want)
			}
			if len(b.f.callsOf("architecte")) != 1 || d.asked != 1 {
				t.Fatalf("Architecte non lancé, ou skill demandé %d fois", d.asked)
			}
			for _, call := range b.f.all() {
				agent := agentOf(call)
				def, err := agents.Get(agent)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(call.Tools, def.Tools) || slices.Contains(call.Tools, "Skill") {
					t.Errorf("%s : outils %v", agent, call.Tools)
				}
				if agent != "designer" && strings.Contains(call.Prompt, "Skill frontend-design") {
					t.Errorf("%s reçoit le skill", agent)
				}
			}
		})
	}
}

// Without a way to read it, the skill is unavailable.
func TestNoDesignSkillSource(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", out(`,"touches_ui":true`))
	b.ticket(t, "feature", "A")
	b.drain()
	if p := b.f.callsOf("designer"); len(p) != 1 || !strings.Contains(p[0].Prompt, "n'était pas disponible") {
		t.Fatal("le Designer doit savoir que le skill manque")
	}
}

// A resumed session keeps the skill it started with: nothing is read again.
func TestResumedDesignerDoesNotReadTheSkillAgain(t *testing.T) {
	t.Parallel()
	d := &designSkill{text: "SKILL-TEXTE", state: skill.Current}
	b := skillBench(t, d)
	b.f.set("designer", runner.Result{SessionID: "s-design",
		Structured: json.RawMessage(`{"status":"question","question":"Quel écran ?"}`)}, out(""))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.Answer(tk.ID, "L'accueil."); err != nil {
		t.Fatal(err)
	}
	b.drain()
	calls := b.f.callsOf("designer")
	if len(calls) != 2 || calls[1].Resume != "s-design" || calls[1].Prompt != "L'accueil." || d.asked != 1 {
		t.Fatalf("%d lancements, skill demandé %d fois", len(calls), d.asked)
	}
}
