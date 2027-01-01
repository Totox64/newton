// Package measure relie les commandes Bash des agents à Newton : le hook du CLI (PreToolUse) ajoute une ligne
// devant la commande, cette ligne signale à Newton le début de la commande, et Newton la mesure de l'extérieur.
// Le protocole est une ligne JSON par requête et par réponse, sur un socket Unix propre à l'instance.
package measure

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"time"
)

// ReachTimeout borne l'attente de Newton par le hook et par la ligne ajoutée : au-delà, la commande passe
// sans mesure plutôt que de rester bloquée.
const ReachTimeout = 3 * time.Second

const (
	// HookTimeout est le délai du hook PreToolUse des commandes Bash, écrit dans les réglages du CLI : une commande
	// peut attendre des points libres bien plus longtemps que ReachTimeout.
	HookTimeout = 24 * time.Hour
	// HookWait est ce que le hook attend la réponse de Newton : un peu moins que HookTimeout, pour sortir lui-même
	// (sans rien rendre) avant que le CLI ne le coupe.
	HookWait = HookTimeout - time.Minute
)

// Request est ce que le hook ou la ligne ajoutée dit à Newton.
type Request struct {
	Op      string `json:"op"`                // "hook", "start", "after" ou "mesures"
	Marker  string `json:"marker,omitempty"`  // hook : NEWTON_RUN de l'environnement du CLI
	Command string `json:"command,omitempty"` // hook : commande d'origine
	// Background : hook, la commande est lancée avec run_in_background : l'agent n'attend pas sa fin.
	Background bool `json:"background,omitempty"`
	// Use: « hook » and « after », tool_use_id of the CLI, the same before and after a command.
	Use   string `json:"use,omitempty"`
	Token string `json:"token,omitempty"` // start : jeton rendu au hook
	PID   int    `json:"pid,omitempty"`   // start : shell qui exécute la commande
	// Args : mesures, arguments de la commande « newton mesures ». Marker est alors le dernier élément de NEWTON_RUN.
	Args []string `json:"args,omitempty"`
}

// Response est la réponse de Newton. Token est vide quand la commande ne doit pas être mesurée.
type Response struct {
	Token string `json:"token,omitempty"`
	// Deny: reply to « hook », the command must not run; the text is given to the agent.
	Deny string `json:"deny,omitempty"`
	// Notice: reply to « after », the text to give to the agent with the result of the command, "" if none.
	Notice string `json:"notice,omitempty"`
	// Context: reply to « hook », a text the agent reads next to the result of its command, which runs all the same.
	Context string `json:"context,omitempty"`
	// Wait : accusé de réception d'un « hook », envoyé tout de suite ; la décision suit, peut-être bien plus tard.
	// Un Newton qui n'accuse pas réception dans ReachTimeout est tenu pour injoignable.
	Wait bool `json:"wait,omitempty"`
	// Réponse à « mesures » : la sortie, le message d'erreur et le code de retour de la commande.
	Out  string `json:"out,omitempty"`
	Err  string `json:"err,omitempty"`
	Code int    `json:"code,omitempty"`
}

// Handler traite les requêtes. Hook rend le jeton de la commande ("" : exécution inconnue), et peut attendre
// longtemps : ctx est annulé quand le hook ferme sa connexion (hook tué). Start est appelé quand la commande
// démarre, et ne rend qu'une fois le shell pris en charge.
type Handler interface {
	Hook(ctx context.Context, marker, command string, background bool) string
	Start(token string, pid int)
}

// Refuser rejects a command before anything else happens to it: a non-empty result is the message given to the
// agent, and Hook is not called. Optional interface of the handler. Refuse must not wait.
type Refuser interface {
	Refuse(req Request) string
}

// Noticer has something to tell the agent once a command has ended. Bind is called after Hook has given a token, and
// before the hook is answered: use is the tool_use_id of the command. After gives the text for that command, "" when
// there is none; it must answer well within ReachTimeout. Optional interface of the handler.
type Noticer interface {
	Bind(marker, use, token string)
	After(marker, use string) string
}

// Warner has something to tell the agent of a run, along with a command which runs. Optional interface of the
// handler: it is only asked for a command which got a token, while its hook is still there. Warning must not wait.
type Warner interface {
	Warning(marker string) string
}

// MesuresHandler est la lecture des mesures par un agent. Interface facultative du gestionnaire : un gestionnaire
// qui ne l'a pas répond par une erreur. Mesures ne doit jamais attendre longtemps ni rien écrire.
type MesuresHandler interface {
	Mesures(marker string, args []string) Response
}

// Serve répond aux connexions de l'écouteur jusqu'à sa fermeture, puis attend les réponses en cours.
func Serve(ln net.Listener, h Handler) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer c.Close()
			c.SetDeadline(time.Now().Add(30 * time.Second))
			br := bufio.NewReaderSize(c, 1<<20)
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var req Request
			if json.Unmarshal(line, &req) != nil {
				return
			}
			var resp Response
			switch req.Op {
			case "hook":
				// Le client n'écrit plus rien : une lecture qui rend la main dit qu'il a fermé sa connexion.
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				c.SetDeadline(time.Now().Add(HookTimeout))
				ack, _ := json.Marshal(Response{Wait: true})
				if _, err := c.Write(append(ack, '\n')); err != nil {
					return
				}
				go func() {
					io.Copy(io.Discard, br)
					cancel()
				}()
				if rf, ok := h.(Refuser); ok {
					resp.Deny = rf.Refuse(req)
				}
				if resp.Deny != "" {
					// Refused: no token, no queue, no measure.
				} else {
					resp.Token = h.Hook(ctx, req.Marker, req.Command, req.Background)
				}
				if ctx.Err() != nil {
					return
				}
				if n, ok := h.(Noticer); ok && resp.Token != "" && req.Use != "" {
					n.Bind(req.Marker, req.Use, resp.Token)
				}
				if w, ok := h.(Warner); ok && resp.Token != "" {
					resp.Context = w.Warning(req.Marker)
				}
			case "start":
				h.Start(req.Token, req.PID)
			case "after":
				if n, ok := h.(Noticer); ok {
					resp.Notice = n.After(req.Marker, req.Use)
				}
			case "mesures":
				if mh, ok := h.(MesuresHandler); ok {
					resp = mh.Mesures(req.Marker, req.Args)
				} else {
					resp = Response{Err: "newton mesures : non pris en charge par cette instance", Code: 1}
				}
			}
			b, _ := json.Marshal(resp)
			c.Write(append(b, '\n'))
		}()
	}
}

// call envoie une requête à Newton et lit sa réponse. La connexion et l'envoi sont bornés par ReachTimeout ;
// la réponse à « hook » peut attendre jusqu'à HookWait, les autres sont bornées par ReachTimeout.
func call(sock string, req Request) (Response, error) {
	var resp Response
	c, err := net.DialTimeout("unix", sock, ReachTimeout)
	if err != nil {
		return resp, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(ReachTimeout))
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return resp, err
	}
	br := bufio.NewReader(c)
	line, err := br.ReadBytes('\n')
	if err != nil {
		return resp, err
	}
	if err := json.Unmarshal(line, &resp); err != nil || !resp.Wait {
		return resp, err
	}
	c.SetDeadline(time.Now().Add(HookWait))
	resp = Response{}
	if line, err = br.ReadBytes('\n'); err != nil {
		return resp, err
	}
	return resp, json.Unmarshal(line, &resp)
}

// CallMesures envoie une requête « mesures » et lit la réponse. La connexion, l'envoi et la lecture
// partagent une seule échéance de total : au-delà, l'appel échoue.
func CallMesures(sock string, req Request, total time.Duration) (Response, error) {
	var resp Response
	end := time.Now().Add(total)
	c, err := net.DialTimeout("unix", sock, total)
	if err != nil {
		return resp, err
	}
	defer c.Close()
	c.SetDeadline(end)
	req.Op = "mesures"
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return resp, err
	}
	line, err := bufio.NewReaderSize(c, 8<<20).ReadBytes('\n')
	if err != nil {
		return resp, err
	}
	return resp, json.Unmarshal(line, &resp)
}
