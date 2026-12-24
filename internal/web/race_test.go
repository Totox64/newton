//go:build race

package web_test

// The race detector slows SQLite down about 50 times: time budgets are not checked under it.
const raceEnabled = true
