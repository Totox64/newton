package measure

import (
	"os"
	"strings"
)

// quote met un mot entre guillemets simples pour le shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Prefix returns the line added before the original command. It runs in the shell that will run the command (no
// subshell) and writes nothing. It ends with "; " and not with a newline: the original command starts on the same
// line, so that bash line numbers (error messages, $LINENO) stay those of the original command.
//
// The final "exec </dev/null" gives the whole command an empty standard input. The one of the agent's shell is a
// socket nobody closes: a command reading it would block until stopped. Heredocs, pipes and redirections of the
// command apply afterwards and win. It is separated by ";" so that it runs even when Newton is unreachable.
func Prefix(self, sock, token string) string {
	return quote(self) + " start-cmd " + quote(sock) + " " + token + " </dev/null >/dev/null 2>&1; exec </dev/null; "
}

// StartCmd annonce à Newton le début de la commande : son jeton et le pid de son parent, le shell qui exécute
// la commande. Rend après la prise en charge du shell par Newton, ou après ReachTimeout. Ne rend jamais
// d'erreur : la commande passe, mesurée ou non.
func StartCmd(sock, token string) {
	call(sock, Request{Op: "start", Token: token, PID: os.Getppid()})
}
