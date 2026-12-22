package measure_test

import (
	"context"
	"testing"
	"time"

	"newton/internal/measure"
)

type requestHandler struct {
	fakeHandler
	requests chan measure.Request
}

func (r *requestHandler) HookRequest(_ context.Context, req measure.Request) string {
	r.requests <- req
	return "abc123"
}

// Critères 6 et 9 : le hook transmet à Newton le délai réel de l'appel Bash.
func TestHookSendsBashTimeout(t *testing.T) {
	const ms = time.Millisecond
	for _, c := range []struct {
		name, field string
		env         []string
		want        time.Duration
	}{
		{"sans timeout", "", nil, 120_000 * ms},
		{"timeout demandé", `,"timeout":600000`, nil, 600_000 * ms},
		{"court", `,"timeout":5000`, nil, 5_000 * ms},
		{"au-dessus du plafond", `,"timeout":900000`, nil, 600_000 * ms},
		{"nul", `,"timeout":0`, nil, 120_000 * ms},
		{"null", `,"timeout":null`, nil, 120_000 * ms},
		{"illisible", `,"timeout":{"a":1}`, nil, 120_000 * ms},
		{"défaut réglé", "", []string{"BASH_DEFAULT_TIMEOUT_MS=30000"}, 30_000 * ms},
		{"plafond réglé", `,"timeout":900000`, []string{"BASH_MAX_TIMEOUT_MS=1200000"}, 900_000 * ms},
		{"plafond sous le défaut", `,"timeout":900000`, []string{"BASH_DEFAULT_TIMEOUT_MS=700000", "BASH_MAX_TIMEOUT_MS=1000"}, 700_000 * ms},
		{"variables illisibles", "", []string{"BASH_DEFAULT_TIMEOUT_MS=abc", "BASH_MAX_TIMEOUT_MS=-1"}, 120_000 * ms},
	} {
		h := &requestHandler{requests: make(chan measure.Request, 1)}
		sock := serve(t, h)
		in := `{"tool_name":"Bash","tool_input":{"command":"make"` + c.field + `}}`
		_, out := hook(t, sock, in, append([]string{"NEWTON_RUN=a-1"}, c.env...)...)
		if out == "" {
			t.Errorf("%s : la commande n'est pas mesurée", c.name)
			continue
		}
		req := <-h.requests
		if got := time.Duration(req.TimeoutMS) * ms; got != c.want || req.Command != "make" || req.Marker != "a-1" {
			t.Errorf("%s : délai %s, attendu %s (%+v)", c.name, got, c.want, req)
		}
	}
}
