// Package agents porte les définitions des agents de Newton et la règle des modèles.
package agents

import (
	"embed"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var (
	// ErrFableReserved : le modèle Fable n'est autorisé que pour l'Analyste.
	ErrFableReserved = errors.New("le modèle fable est réservé à l'Analyste")
	// ErrUnknownAgent : aucun agent de ce nom.
	ErrUnknownAgent = errors.New("agent inconnu")
)

//go:embed defs/*.md
var defs embed.FS

// Def décrit un agent.
type Def struct {
	Name   string
	Part   string   // partie de la fiche qu'il écrit
	Tools  []string // outils de Claude Code autorisés
	Prompt string   // règles communes suivies des consignes de l'agent
}

// Get renvoie la définition d'un agent.
func Get(name string) (Def, error) {
	if name == "" || strings.HasPrefix(name, "_") || strings.ContainsAny(name, "/.\\") {
		return Def{}, fmt.Errorf("%w : %q", ErrUnknownAgent, name)
	}
	raw, err := defs.ReadFile("defs/" + name + ".md")
	if err != nil {
		return Def{}, fmt.Errorf("%w : %q", ErrUnknownAgent, name)
	}
	common, err := defs.ReadFile("defs/_commun.md")
	if err != nil {
		return Def{}, fmt.Errorf("règles communes : %w", err)
	}
	header, body, found := strings.Cut(string(raw), "\n---\n")
	if !found {
		return Def{}, fmt.Errorf("définition de %q : séparateur --- absent", name)
	}
	d := Def{Prompt: strings.TrimSpace(string(common)) + "\n\n" + strings.TrimSpace(body)}
	for _, line := range strings.Split(header, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "name":
			d.Name = value
		case "part":
			d.Part = value
		case "tools":
			for _, tool := range strings.Split(value, ",") {
				if tool = strings.TrimSpace(tool); tool != "" {
					d.Tools = append(d.Tools, tool)
				}
			}
		}
	}
	if name == "auditeur" {
		d.Prompt += "\n\n" + MesuresHint()
	}
	// Only the agents which write a part of a sheet report the defects they see outside their ticket.
	if slices.Contains(Names(), name) {
		rule, err := defs.ReadFile("defs/_findings.md")
		if err != nil {
			return Def{}, fmt.Errorf("consigne de signalement : %w", err)
		}
		d.Prompt += "\n\n" + strings.TrimSpace(string(rule))
	}
	return d, nil
}

// FixReviewModel is the Reviewer's model when it reviews the fix of a CI failure or of a conflict.
const FixReviewModel = "sonnet"

// DefaultModel renvoie le modèle par défaut d'un agent pour un type de ticket ("feature" ou "bug").
func DefaultModel(agent, kind string) string {
	switch agent {
	case "analyste":
		if kind == "bug" {
			return "opus"
		}
		return "fable"
	case "designer", "architecte", "relecteur", "auditeur":
		return "opus"
	case "eclaireur":
		return "haiku"
	}
	return "sonnet"
}

// CacheTTL returns the prompt cache duration of an agent ("5m" or "1h"), or "" to leave the choice to the CLI.
// A 5 minute cache is cheaper to write but every read restarts it, so it only fits agents whose model calls are
// rarely more than 5 minutes apart: developpeur and testeur often run longer commands and keep one hour.
func CacheTTL(agent string) string {
	switch agent {
	case "analyste", "designer", "architecte", "relecteur", "auditeur":
		return "5m"
	case "developpeur", "testeur":
		return "1h"
	}
	return ""
}

// CheckModel refuse le modèle Fable pour tout autre agent que l'Analyste.
func CheckModel(agent, model string) error {
	if model == "fable" && agent != "analyste" {
		return fmt.Errorf("%w (agent %q)", ErrFableReserved, agent)
	}
	return nil
}

// Schema est le schéma JSON du résultat que tout agent doit rendre.
const Schema = `{"type":"object","properties":{"status":{"type":"string","enum":["done","question"]},"section":{"type":"string"},"question":{"type":"string"},"questions":{"type":"array","items":{"type":"string"}},"touches_ui":{"type":"boolean"},"verdict":{"type":"string","enum":["ok","retour"]},"launch_sheet":{"type":"string"},"pr_title":{"type":"string"},"steps":{"type":"integer"},"last_step":{"type":"integer"},"replies":{"type":"array","items":{"type":"object","properties":{"thread":{"type":"integer"},"text":{"type":"string"}},"required":["thread","text"]}},"findings":{"type":"array","items":{"type":"object","properties":{"title":{"type":"string"},"description":{"type":"string"},"existing_ticket":{"type":"integer"}},"required":["title","description"]}}},"required":["status"]}`

// AuditSchema est le schéma du résultat de l'Auditeur : des propositions de tickets à la place d'une partie de fiche.
const AuditSchema = `{"type":"object","properties":{"status":{"type":"string","enum":["done","question"]},"section":{"type":"string"},"proposals":{"type":"array","items":{"type":"object","properties":{"type":{"type":"string","enum":["feature","bug"]},"title":{"type":"string"},"description":{"type":"string"}},"required":["type","title","description"]}}},"required":["status","proposals"]}`

// AuditErgonomieSchema est celui de la passe ergonomie : chaque proposition porte en plus le nom de sa capture.
const AuditErgonomieSchema = `{"type":"object","properties":{"status":{"type":"string","enum":["done","question"]},"section":{"type":"string"},"proposals":{"type":"array","items":{"type":"object","properties":{"type":{"type":"string","enum":["feature","bug"]},"title":{"type":"string"},"description":{"type":"string"},"capture":{"type":"string"}},"required":["type","title","description","capture"]}}},"required":["status","proposals"]}`

// AuditSelectionSchema is the schema of the selection: the numbers of the candidates to propose, most interesting
// first, and of those to drop.
const AuditSelectionSchema = `{"type":"object","properties":{"status":{"type":"string","enum":["done","question"]},"section":{"type":"string"},"selected":{"type":"array","items":{"type":"integer"}},"discarded":{"type":"array","items":{"type":"integer"}}},"required":["status","selected","discarded"]}`

// Names liste les agents du workflow, dans l'ordre où ils interviennent.
func Names() []string {
	return []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"}
}

// MesuresHint rend le texte court de consigne qui annonce la commande « newton mesures ». Seul l'Auditeur le reçoit.
func MesuresHint() string {
	b, err := defs.ReadFile("defs/_mesures.md")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
