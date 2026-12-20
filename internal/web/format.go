package web

import (
	"fmt"
	"html/template"
	"math"
	"strings"
	"time"
)

var funcs = template.FuncMap{
	"percent":  percent,
	"duration": duration,
	"cost":     cost,
	"clock":    clock,
	"state":    func(s string) string { return label(stateLabels, s) },
	"step":     func(s string) string { return label(stepLabels, s) },
	"tokens":   func(in, out int64) string { return fmt.Sprintf("%d / %d", in, out) },
}

var stateLabels = map[string]string{
	"idle": "en attente", "running": "en cours", "question": "question", "failed": "échec", "done": "terminé",
	"interrupted": "interrompu",
}

var stepLabels = map[string]string{
	"backlog": "Backlog", "specification": "Spécification", "developpement": "Développement",
	"revue": "Revue", "recette": "Recette", "integration": "Intégration", "termine": "Terminé",
}

func label(m map[string]string, key string) string {
	if v, ok := m[key]; ok {
		return v
	}
	return key
}

// percent affiche une part de 0 à 1 en pourcentage entier : 0.05 → "5 %".
func percent(v float64) string { return fmt.Sprintf("%d %%", int(math.Round(v*100))) }

// duration affiche des millisecondes : 65000 → "1 min 05 s", 5672 → "6 s".
func duration(ms int64) string {
	sec := int64(math.Round(float64(ms) / 1000))
	if sec < 60 {
		return fmt.Sprintf("%d s", sec)
	}
	return fmt.Sprintf("%d min %02d s", sec/60, sec%60)
}

// cost affiche un coût en dollars à la française : 0.1234 → "0,12 $".
func cost(usd float64) string {
	return strings.Replace(fmt.Sprintf("%.2f $", usd), ".", ",", 1)
}

// clock affiche une heure de réinitialisation, ou un tiret si elle est inconnue.
func clock(unix int64) string {
	if unix == 0 {
		return "—"
	}
	return time.Unix(unix, 0).Format("02/01 15:04")
}
