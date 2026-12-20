// Package web sert les pages de Newton.
package web

import (
	"io"
	"net/http"
)

// Deps regroupe ce dont les pages ont besoin.
type Deps struct{}

// New construit le routeur HTTP.
func New(d Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "ok")
	})
	return mux
}
