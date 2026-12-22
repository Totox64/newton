// Package runner lance le CLI Claude et lit ce qu'il renvoie.
package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// ErrNoResult : le flux s'est terminé sans événement de résultat.
var ErrNoResult = errors.New("le CLI n'a pas rendu de résultat")

// Window est l'état d'une fenêtre de quota.
type Window struct {
	Utilization float64 // part consommée, de 0 à 1
	ResetsAt    int64   // secondes Unix
}

// Quota est l'état de quota de l'abonnement, rapporté par le CLI.
type Quota struct {
	Status             string // "allowed", "allowed_warning" ou "rejected"
	Type               string // fenêtre concernée par le statut, par exemple "five_hour"
	ResetsAt           int64  // réinitialisation de cette fenêtre, secondes Unix, 0 si inconnue
	FiveHour, SevenDay Window
}

// Usage compte les tokens d'une exécution, tous tours confondus.
type Usage struct{ Input, Output, CacheRead, CacheCreation int64 }

// Result est ce qu'une exécution du CLI a rendu.
type Result struct {
	SessionID  string
	IsError    bool
	Text       string
	Structured json.RawMessage // vide si le CLI n'a pas rendu de partie structurée
	DurationMS int64           // lue par ParseStream sur le dernier tour ; Run la remplace par la durée qu'il mesure
	CostUSD    float64         // cumulé par le CLI sur tous les tours et, sur une reprise, sur toute la session ; Usage ne couvre que cette exécution
	Usage      Usage
	Quota      *Quota // nil si aucun événement de quota
}

type window struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    int64   `json:"resetsAt"`
}

type event struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`

	// Événement "result".
	IsError    bool            `json:"is_error"`
	Result     string          `json:"result"`
	Structured json.RawMessage `json:"structured_output"`
	DurationMS int64           `json:"duration_ms"`
	CostUSD    float64         `json:"total_cost_usd"`
	Usage      struct {
		Input         int64 `json:"input_tokens"`
		Output        int64 `json:"output_tokens"`
		CacheRead     int64 `json:"cache_read_input_tokens"`
		CacheCreation int64 `json:"cache_creation_input_tokens"`
	} `json:"usage"`

	// Événement "rate_limit_event".
	RateLimit struct {
		Status   string `json:"status"`
		Type     string `json:"rateLimitType"`
		ResetsAt int64  `json:"resetsAt"`
		Windows  struct {
			FiveHour window `json:"five_hour"`
			SevenDay window `json:"seven_day"`
		} `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
}

// ParseStream lit le flux stream-json du CLI jusqu'au bout. Le dernier événement de résultat
// et le dernier événement de quota font foi. Seuls les tokens s'additionnent d'un événement de résultat à l'autre :
// chacun ne compte que son tour. Les lignes illisibles ou inconnues sont ignorées.
func ParseStream(r io.Reader) (Result, error) {
	var (
		res   Result
		found bool
	)
	br := bufio.NewReader(r)
	for {
		// ReadBytes n'a pas de limite de longueur, contrairement à bufio.Scanner.
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var ev event
			if json.Unmarshal(line, &ev) == nil {
				switch ev.Type {
				case "rate_limit_event":
					res.Quota = &Quota{
						Status:   ev.RateLimit.Status,
						Type:     ev.RateLimit.Type,
						ResetsAt: ev.RateLimit.ResetsAt,
						FiveHour: Window(ev.RateLimit.Windows.FiveHour),
						SevenDay: Window(ev.RateLimit.Windows.SevenDay),
					}
				case "result":
					found = true
					res.IsError = ev.IsError
					res.Text = ev.Result
					res.Structured = nil
					if len(ev.Structured) > 0 && string(ev.Structured) != "null" {
						res.Structured = ev.Structured
					}
					res.DurationMS = ev.DurationMS
					res.CostUSD = ev.CostUSD
					res.Usage.Input += ev.Usage.Input
					res.Usage.Output += ev.Usage.Output
					res.Usage.CacheRead += ev.Usage.CacheRead
					res.Usage.CacheCreation += ev.Usage.CacheCreation
				}
				if ev.SessionID != "" {
					res.SessionID = ev.SessionID
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return res, err
		}
	}
	if !found {
		return res, ErrNoResult
	}
	return res, nil
}

// QuotaExhausted dit si l'exécution n'a pas pu se faire parce que le quota de l'abonnement est atteint.
// Le statut vient de l'événement de quota ; à défaut, le message d'erreur du CLI suffit.
func (r Result) QuotaExhausted() bool {
	if !r.IsError {
		return false
	}
	if r.Quota != nil && r.Quota.Status == "rejected" {
		return true
	}
	text := strings.ToLower(r.Text)
	return strings.Contains(text, "hit your") && strings.Contains(text, "limit")
}
