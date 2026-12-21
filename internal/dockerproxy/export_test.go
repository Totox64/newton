package dockerproxy

import "time"

// SetRequestTimeoutForTest change le délai de chaque requête de nettoyage et rend de quoi le remettre.
func SetRequestTimeoutForTest(d time.Duration) func() {
	old := requestTimeout
	requestTimeout = d
	return func() { requestTimeout = old }
}
