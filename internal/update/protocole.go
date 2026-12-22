package update

import "newton/internal/store"

// Dialogue entre le lanceur et Newton. Le lanceur d'une version ancienne parle à une version future : ces noms
// ne changent plus.
const (
	EnvLauncher = "NEWTON_LANCEUR"  // pid du lanceur, accepté seulement s'il est le processus parent
	EnvControl  = "NEWTON_CONTROLE" // "1" : démarrage en contrôle
	ConfirmLine = "confirme"        // écrite sur l'entrée standard de Newton : le contrôle est réussi
	ExitUpdate  = 75                // code de sortie de Newton qui demande au lanceur de basculer
)

// ControlReport est la réponse de GET /controle.
type ControlReport struct {
	Commit string `json:"commit"`
	store.Health
}
