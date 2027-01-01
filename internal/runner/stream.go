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

// Kinds of cost. "" means the cost is known.
const (
	CostUnknown = "inconnu" // cut before any result: CostUSD is 0 but the run was not free
	CostMinimum = "minimum" // cut during a later turn: CostUSD misses what followed the last result
)

// Result est ce qu'une exécution du CLI a rendu.
type Result struct {
	SessionID  string
	IsError    bool
	Text       string
	Structured json.RawMessage // vide si le CLI n'a pas rendu de partie structurée
	DurationMS int64           // lue par ParseStream sur le dernier tour ; Run la remplace par la durée qu'il mesure
	CostUSD    float64         // cumulé par le CLI sur tous les tours et, sur une reprise, sur toute la session ; Usage ne couvre que cette exécution
	Usage      Usage
	CostKind   string // how far CostUSD can be trusted: "", CostUnknown or CostMinimum
	Quota      *Quota // nil si aucun événement de quota
}

type window struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    int64   `json:"resetsAt"`
}

// tokenCounts is the "usage" object of a result or of a message.
type tokenCounts struct {
	Input         int64 `json:"input_tokens"`
	Output        int64 `json:"output_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
	CacheCreation int64 `json:"cache_creation_input_tokens"`
}

// message is a model message, in an "assistant" event or in a "message_start" stream event.
type message struct {
	ID    string      `json:"id"`
	Usage tokenCounts `json:"usage"`
}

type event struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`

	// "assistant" and "stream_event" events. Kept raw: other events use the same names with other shapes.
	Message json.RawMessage `json:"message"`
	Event   json.RawMessage `json:"event"`
	Parent  string          `json:"parent_tool_use_id"` // set for a sub-agent's events

	// Événement "result".
	IsError    bool            `json:"is_error"`
	Result     string          `json:"result"`
	Structured json.RawMessage `json:"structured_output"`
	DurationMS int64           `json:"duration_ms"`
	CostUSD    float64         `json:"total_cost_usd"`
	Usage      tokenCounts     `json:"usage"`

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

// currentTurn follows the messages that no result covers yet, so that a cut run keeps what it consumed.
type currentTurn struct {
	pending map[string]tokenCounts // highest counters received for each message
	covered map[string]bool        // messages already counted by a result
	last    map[string]string      // message being streamed, by parent_tool_use_id: "message_delta" names none
	open    bool                   // a turn started after the last result
}

func newTurn() *currentTurn {
	return &currentTurn{pending: map[string]tokenCounts{}, covered: map[string]bool{}, last: map[string]string{}}
}

// see records the counters of a message. They only grow: the highest ones win.
func (c *currentTurn) see(id string, u tokenCounts) {
	if id == "" || c.covered[id] {
		return
	}
	c.open = true
	old := c.pending[id]
	c.pending[id] = tokenCounts{max(old.Input, u.Input), max(old.Output, u.Output),
		max(old.CacheRead, u.CacheRead), max(old.CacheCreation, u.CacheCreation)}
}

// tellContext tells onContext the tokens read for a message of the main thread. A message without any was made up by the
// CLI.
func tellContext(onContext func(int64), parent string, u tokenCounts) {
	if n := u.Input + u.CacheRead + u.CacheCreation; onContext != nil && parent == "" && n > 0 {
		onContext(n)
	}
}

// read takes in an "assistant" or "stream_event" event.
func (c *currentTurn) read(ev event, onContext func(int64)) {
	var m message
	if ev.Type == "assistant" {
		if json.Unmarshal(ev.Message, &m) == nil {
			c.see(m.ID, m.Usage)
			tellContext(onContext, ev.Parent, m.Usage)
		}
		return
	}
	var s struct {
		Type    string      `json:"type"`
		Message message     `json:"message"`
		Usage   tokenCounts `json:"usage"`
	}
	if json.Unmarshal(ev.Event, &s) != nil {
		return
	}
	switch s.Type {
	case "message_start":
		c.last[ev.Parent] = s.Message.ID
		c.see(s.Message.ID, s.Message.Usage)
		tellContext(onContext, ev.Parent, s.Message.Usage)
	case "message_delta":
		c.see(c.last[ev.Parent], s.Usage)
	}
}

// close forgets the pending messages: a result has just counted them.
func (c *currentTurn) close() {
	for id := range c.pending {
		c.covered[id] = true
	}
	clear(c.pending)
	c.open = false
}

// settle adds the pending messages to the tokens of the results and says how far the cost can be trusted.
func (c *currentTurn) settle(res *Result, found bool) {
	switch {
	case !found:
		res.CostKind = CostUnknown
	case c.open:
		res.CostKind = CostMinimum
	}
	u := &res.Usage
	for _, m := range c.pending {
		u.Input += m.Input
		u.Output += m.Output
		u.CacheRead += m.CacheRead
		u.CacheCreation += m.CacheCreation
	}
}

// ParseStream lit le flux stream-json du CLI jusqu'au bout. Le dernier événement de résultat
// et le dernier événement de quota font foi. Seuls les tokens s'additionnent d'un événement de résultat à l'autre :
// chacun ne compte que son tour. After the last result, the tokens of the messages received are added too, so that
// a cut stream keeps them. Les lignes illisibles ou inconnues sont ignorées.
func ParseStream(r io.Reader) (Result, error) { return parseStream(r, nil) }

// parseStream is ParseStream, telling onContext the context of each turn as it is read.
func parseStream(r io.Reader, onContext func(int64)) (Result, error) {
	var (
		res   Result
		found bool
		turn  = newTurn()
	)
	br := bufio.NewReader(r)
	for {
		// ReadBytes n'a pas de limite de longueur, contrairement à bufio.Scanner.
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var ev event
			if json.Unmarshal(line, &ev) == nil {
				switch ev.Type {
				case "system":
					turn.open = turn.open || ev.Subtype == "init"
				case "assistant", "stream_event":
					turn.read(ev, onContext)
				case "rate_limit_event":
					res.Quota = &Quota{
						Status:   ev.RateLimit.Status,
						Type:     ev.RateLimit.Type,
						ResetsAt: ev.RateLimit.ResetsAt,
						FiveHour: Window(ev.RateLimit.Windows.FiveHour),
						SevenDay: Window(ev.RateLimit.Windows.SevenDay),
					}
				case "result":
					turn.close()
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
			turn.settle(&res, found)
			return res, err
		}
	}
	turn.settle(&res, found)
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
