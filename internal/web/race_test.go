//go:build race

package web_test

// Le détecteur de courses ralentit SQLite d'environ 50 fois.
const raceEnabled = true
