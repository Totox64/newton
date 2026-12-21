// Package measure relie les commandes Bash des agents à Newton : le hook du CLI (PreToolUse) ajoute une ligne
// devant la commande, cette ligne signale à Newton le début de la commande, et Newton la mesure de l'extérieur.
// Le protocole est une ligne JSON par requête et par réponse, sur un socket Unix propre à l'instance.
package measure

import (
	"bufio"
	"encoding/json"
	"net"
	"sync"
	"time"
)

// ReachTimeout borne l'attente de Newton par le hook et par la ligne ajoutée : au-delà, la commande passe
// sans mesure plutôt que de rester bloquée.
const ReachTimeout = 3 * time.Second

// Request est ce que le hook ou la ligne ajoutée dit à Newton.
type Request struct {
	Op      string `json:"op"`                // "hook" ou "start"
	Marker  string `json:"marker,omitempty"`  // hook : NEWTON_RUN de l'environnement du CLI
	Command string `json:"command,omitempty"` // hook : commande d'origine
	Token   string `json:"token,omitempty"`   // start : jeton rendu au hook
	PID     int    `json:"pid,omitempty"`     // start : shell qui exécute la commande
}

// Response est la réponse de Newton. Token est vide quand la commande ne doit pas être mesurée.
type Response struct {
	Token string `json:"token,omitempty"`
}

// Handler traite les requêtes. Hook rend le jeton de la commande ("" : exécution inconnue) ; Start est appelé
// quand la commande démarre, et ne rend qu'une fois le shell pris en charge.
type Handler interface {
	Hook(marker, command string) string
	Start(token string, pid int)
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
			line, err := bufio.NewReaderSize(c, 1<<20).ReadBytes('\n')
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
				resp.Token = h.Hook(req.Marker, req.Command)
			case "start":
				h.Start(req.Token, req.PID)
			}
			b, _ := json.Marshal(resp)
			c.Write(append(b, '\n'))
		}()
	}
}

// call envoie une requête à Newton et lit sa réponse, le tout borné par ReachTimeout.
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
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return resp, err
	}
	return resp, json.Unmarshal(line, &resp)
}
