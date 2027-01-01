package engine

import (
	"fmt"
	"time"

	"newton/internal/quota"
)

// noticeWait is how long the hook that follows a command waits for the end of the tracking of that command: well
// within measure.ReachTimeout.
const noticeWait = 2 * time.Second

// useKey identifies a Bash call of an agent: the CLI gives the same tool_use_id before and after the command.
type useKey struct{ mark, use string }

// notice is what Newton has to tell the agent about a command. done is closed once text is final.
type notice struct {
	mark string
	done chan struct{}
	text string // "": nothing to tell
}

// Bind links a Bash call to the token of its command.
func (m *measurer) Bind(marker, use, token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.runLocked(marker); ok {
		m.uses[useKey{r.mark, use}] = token
	}
}

// After gives the notice of a command once, "" when there is none.
func (m *measurer) After(marker, use string) string {
	m.mu.Lock()
	r, ok := m.runLocked(marker)
	if !ok {
		m.mu.Unlock()
		return ""
	}
	key := useKey{r.mark, use}
	token := m.uses[key]
	delete(m.uses, key)
	n, quit := m.notices[token], m.quit
	delete(m.notices, token)
	m.mu.Unlock()
	if n == nil {
		return ""
	}
	select {
	case <-n.done:
		return n.text
	case <-quit:
	case <-time.After(noticeWait):
	}
	return ""
}

// memoryNotice is the text given to the agent when the cap has stopped processes of its command. peak is nil when the
// highest memory of the command is unknown.
func (e *Engine) memoryNotice(kills int, peak *int64) string {
	used := "inconnu"
	switch {
	case peak == nil:
	case *peak < 1<<30: // quota.GB would write « 0 Go » for a small peak
		used = fmt.Sprintf("%d Mo", *peak>>20)
	default:
		used = quota.GB(uint64(*peak))
	}
	return fmt.Sprintf("Newton : la mémoire a manqué pendant cette commande. "+
		"Processus de la commande tués par le plafond mémoire : %d. Pic de RAM de la commande : %s. "+
		"Part de mémoire commune à tous les agents : %s ; d'autres agents ont pu en utiliser une partie. "+
		"Un échec de cette commande peut donc venir du manque de mémoire et non du code. "+
		"Ne la relance pas à l'identique : réduis d'abord la charge "+
		"(moins de tests ou de processus en parallèle, périmètre plus petit).", kills, used, e.memoryShare())
}
