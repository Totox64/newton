package web

import (
	"strings"
	"testing"
)

var testPieces = newPieceSet(7, []string{"cahier.pdf", "a|b.png"}, []string{"critere-1.png", "bug #12.png", "a&b.png", "c d.png"})

func TestPartMarkdownLinksPieces(t *testing.T) {
	t.Parallel()
	const attrs = `" target="_blank" rel="noopener" data-usage="ouvrir_piece"`
	image := func(href, name string) string {
		return `<a class="piece" href="/tickets/7/pieces/` + href + attrs + ` data-image><code>` + name + `</code></a>`
	}
	for src, want := range map[string]string{
		"Voir `critere-1.png`.":                    image("critere-1.png", "critere-1.png"),
		"`cahier.pdf`":                             `<a class="piece" href="/tickets/7/pieces/cahier.pdf` + attrs + `><code>cahier.pdf</code></a>`,
		"| Preuve |\n|---|\n| `critere-1.png` |\n": "<td>" + image("critere-1.png", "critere-1.png") + "</td>",
		"`bug #12.png`":                            image("bug%20%2312.png", "bug #12.png"),
		"`a&b.png`":                                image("a&amp;b.png", "a&amp;b.png"),
		"| Preuve |\n|---|\n| `a\\|b.png` |\n":     image("a%7Cb.png", "a|b.png"),
		"`c\nd.png`":                               image("c%20d.png", "c d.png"),
		"**`critere-1.png`**":                      "<strong>" + image("critere-1.png", "critere-1.png") + "</strong>",
	} {
		if out := string(partMarkdown(src, testPieces)); !strings.Contains(out, want) {
			t.Errorf("%q : %q absent de :\n%s", src, want, out)
		}
	}
}

func TestPartMarkdownLeavesOtherTextAlone(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"`Critere-1.png`",
		"`critere-3-*.png`",
		"`voir critere-1.png`",
		"`inconnu.png`",
		"```\ncritere-1.png\n```",
		"    critere-1.png",
		"critere-1.png",
		"![`critere-1.png`](x.png)",
	} {
		if out := string(partMarkdown(src, testPieces)); strings.Contains(out, "<a ") {
			t.Errorf("%q : lien inattendu :\n%s", src, out)
		}
	}
}

func TestPartMarkdownKeepsExistingLinks(t *testing.T) {
	t.Parallel()
	out := string(partMarkdown("[la preuve `critere-1.png`](https://exemple.invalid/x)", testPieces))
	if strings.Count(out, "<a ") != 1 || !strings.Contains(out, `href="https://exemple.invalid/x"`) || strings.Contains(out, "/pieces/") {
		t.Fatal(out)
	}
}

func TestPartMarkdownIsSafe(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"<script>alert(1)</script>",
		"avant <img src=x onerror=alert(1)> après",
		"[clique](javascript:alert(1))",
		"[clique](data:text/html,<script>alert(1)</script>)",
		"![capture du critère](https://exemple.invalid/a.png)",
		"![capture du critère](critere-1.png)",
		"<iframe src=//exemple.invalid></iframe>",
		"<a href=\"javascript:alert(1)\">x</a>",
		"<div onclick=\"alert(1)\">x</div>",
		"`<img src=x>`",
	} {
		out := strings.ToLower(string(partMarkdown(src, testPieces)))
		for _, bad := range []string{"<script", "<img", "<iframe", "href=\"javascript:", "href=\"data:", "<div onclick", "exemple.invalid/a.png"} {
			if strings.Contains(out, bad) {
				t.Errorf("%q laisse passer %q :\n%s", src, bad, out)
			}
		}
	}
}

func TestMarkdownNeverLinksPieces(t *testing.T) {
	t.Parallel()
	if out := string(markdown("`critere-1.png`")); strings.Contains(out, "<a ") {
		t.Fatal(out)
	}
}
