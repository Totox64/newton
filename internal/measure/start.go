package measure

import (
	"os"
	"strings"
)

// quote met un mot entre guillemets simples pour le shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Prefix rend la ligne ajoutée devant la commande d'origine. Elle s'exécute dans le shell qui exécutera la
// commande (pas de sous-shell), sans rien écrire ni lire. Elle finit par « ; » et pas par un retour à la
// ligne : la commande d'origine démarre sur la même ligne, pour que les numéros de ligne de bash (messages
// d'erreur, $LINENO) restent ceux de la commande d'origine.
func Prefix(self, sock, token string) string {
	return quote(self) + " start-cmd " + quote(sock) + " " + token + " </dev/null >/dev/null 2>&1; "
}

// StartCmd annonce à Newton le début de la commande : son jeton et le pid de son parent, le shell qui exécute
// la commande. Rend après la prise en charge du shell par Newton, ou après ReachTimeout. Ne rend jamais
// d'erreur : la commande passe, mesurée ou non.
func StartCmd(sock, token string) {
	call(sock, Request{Op: "start", Token: token, PID: os.Getppid()})
}
