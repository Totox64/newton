package web_test

import (
	"encoding/xml"
	"strings"
	"testing"
)

// The tab icon is only shown when it is served with an image type and is well-formed SVG.
func TestFaviconServed(t *testing.T) {
	t.Parallel()
	h, _, _, _ := app(t)
	rec := do(h, "GET", "/static/favicon.svg", nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/svg+xml") {
		t.Fatal("type :", ct)
	}
	var root struct{ XMLName xml.Name }
	if err := xml.Unmarshal(rec.Body.Bytes(), &root); err != nil {
		t.Fatal(err)
	}
	if root.XMLName.Local != "svg" {
		t.Fatal("racine :", root.XMLName.Local)
	}
}
