package web

import "time"

// SetDockerTTLForTest change la durée du cache de l'état du Docker réservé et rend de quoi la remettre.
func SetDockerTTLForTest(d time.Duration) func() {
	old := dockerTTL
	dockerTTL = d
	return func() { dockerTTL = old }
}
