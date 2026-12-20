package web_test

import (
	"net/http/httptest"
	"testing"

	"newton/internal/web"
)

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	web.New(web.Deps{}).ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
}
