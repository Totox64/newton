package dockerproxy

import "time"

// SetRequestTimeoutForTest change le délai de chaque requête de nettoyage et rend de quoi le remettre.
func SetRequestTimeoutForTest(d time.Duration) func() {
	old := requestTimeout
	requestTimeout = d
	return func() { requestTimeout = old }
}

// SetPendingWaitForTest changes how long Close waits for creations in flight and returns how to restore it.
func SetPendingWaitForTest(d time.Duration) func() {
	old := pendingWait
	pendingWait = d
	return func() { pendingWait = old }
}
