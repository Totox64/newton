package mesures

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"newton/internal/measure"
)

// ClientTimeout est le délai total de l'appel à Newton, connexion comprise : au-delà, la commande échoue
// plutôt que de bloquer l'agent.
const ClientTimeout = 4 * time.Second

const notFromAgent = "newton mesures : se lance depuis un agent de Newton (cette commande lit les mesures de l'instance qui a lancé l'agent)"

// Client est la commande « newton mesures » côté agent. sock est le socket de l'instance, écrit dans le lanceur ;
// environ l'environnement de l'agent. Le mode d'emploi et les erreurs de syntaxe sont traités sur place, sans
// contacter Newton. La sortie va sur stdout, les messages sur stderr ; rend le code de retour.
func Client(sock string, args []string, environ []string, stdout, stderr io.Writer) int {
	if q, err := Parse(args, time.Now()); err != nil {
		msg := "newton mesures : " + err.Error()
		if errors.Is(err, ErrView) {
			msg += "\n" + Usage
		}
		fmt.Fprintln(stderr, msg)
		return CodeUsage
	} else if q.Help {
		fmt.Fprintln(stdout, Usage)
		return CodeOK
	}
	marker := ""
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "NEWTON_RUN="); ok {
			marker = v
		}
	}
	if marker == "" || sock == "" {
		fmt.Fprintln(stderr, notFromAgent)
		return CodeNoNews
	}
	// Seul le dernier élément compte : l'exécution la plus intérieure, celle de l'agent qui appelle.
	marker = marker[strings.LastIndex(marker, ",")+1:]
	resp, err := measure.CallMesures(sock, measure.Request{Marker: marker, Args: args}, ClientTimeout)
	if err != nil {
		fmt.Fprintln(stderr, "newton mesures : Newton ne répond pas (arrêté, en redémarrage ou trop lent) ; réessayer plus tard")
		return CodeNoNews
	}
	if resp.Out != "" {
		io.WriteString(stdout, resp.Out)
	}
	if resp.Err != "" {
		fmt.Fprintln(stderr, strings.TrimRight(resp.Err, "\n"))
	}
	return resp.Code
}
