package runner

// SetAfterPass installe le crochet de test de KillMarked et rend de quoi le retirer.
func SetAfterPass(f func(int)) func() {
	afterPass = f
	return func() { afterPass = nil }
}

// SetReadEnviron installe un crochet sur la lecture de l'environnement : il reçoit la vraie lecture.
// Il rend de quoi le retirer.
func SetReadEnviron(f func(pid int, real func(int) ([]byte, error)) ([]byte, error)) func() {
	orig := readEnviron
	readEnviron = func(pid int) ([]byte, error) { return f(pid, orig) }
	return func() { readEnviron = orig }
}

// TmpPrefix exposes the command prefix of a private /tmp.
var TmpPrefix = tmpPrefix
