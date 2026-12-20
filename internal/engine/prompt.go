package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"newton/internal/store"
)

// AnalystSchema est le schéma JSON du résultat que l'Analyste doit rendre.
const AnalystSchema = `{"type":"object","properties":{"status":{"type":"string","enum":["done","question"]},"section":{"type":"string"},"question":{"type":"string"},"touches_ui":{"type":"boolean"}},"required":["status"]}`

// BuildPrompt rédige la consigne d'une exécution à partir du ticket.
func BuildPrompt(p store.Project, t store.Ticket) string {
	return fmt.Sprintf("Projet : %s\nTicket #%d (%s) : %s\n\nDemande de l'utilisateur :\n%s\n",
		p.Name, t.ID, t.Kind, t.Title, t.Description)
}

// outcome est le résultat structuré rendu par un agent.
type outcome struct {
	Status   string `json:"status"`
	Section  string `json:"section"`
	Question string `json:"question"`
}

// parseOutcome lit et valide le résultat structuré d'un agent.
func parseOutcome(raw json.RawMessage) (outcome, error) {
	var o outcome
	if len(raw) == 0 {
		return o, errors.New("aucun résultat structuré")
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return o, errors.New("résultat structuré illisible")
	}
	switch o.Status {
	case "done":
		if strings.TrimSpace(o.Section) == "" {
			return o, errors.New("statut done sans contenu")
		}
	case "question":
		if strings.TrimSpace(o.Question) == "" {
			return o, errors.New("statut question sans question")
		}
	default:
		return o, fmt.Errorf("statut %q inconnu", o.Status)
	}
	return o, nil
}
