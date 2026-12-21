package runner

// SetAfterPass installe le crochet de test de KillMarked et rend de quoi le retirer.
func SetAfterPass(f func(int)) func() {
	afterPass = f
	return func() { afterPass = nil }
}
