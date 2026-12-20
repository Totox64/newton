package web

import (
	"strings"
	"testing"
)

func TestMarkdownRendersStructure(t *testing.T) {
	src := "## Besoin\n\nUn **filtre** avec `debut` et ~~fin~~.\n\n- un\n- deux\n\n```js\nconst a = 1 < 2;\n```\n\n| Cas | Attendu |\n|---|---|\n| vide | tout |\n"
	out := string(markdown(src))
	for _, want := range []string{"<h2>Besoin</h2>", "<strong>filtre</strong>", "<code>debut</code>", "<del>fin</del>",
		"<li>un</li>", "<pre><code", "1 &lt; 2", "<table>", "<td>vide</td>"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q absent de :\n%s", want, out)
		}
	}
}

// Review Focus 1 : une partie de fiche est écrite par un agent, donc jamais digne de confiance.
func TestMarkdownIsSafe(t *testing.T) {
	hostile := []string{
		"<script>alert(1)</script>",
		"avant <img src=x onerror=alert(1)> après",
		"[clique](javascript:alert(1))",
		"[clique](JaVaScRiPt:alert(1))",
		"[clique](data:text/html,<script>alert(1)</script>)",
		"![capture du critère](https://exemple.invalid/a.png)",
		"![capture du critère](critere-1.png)",
		"<iframe src=//exemple.invalid></iframe>",
		"<a href=\"javascript:alert(1)\">x</a>",
		"<div onclick=\"alert(1)\">x</div>",
	}
	for _, src := range hostile {
		out := strings.ToLower(string(markdown(src)))
		for _, bad := range []string{"<script", "onerror", "onclick", "javascript:", "data:text", "<img", "<iframe", "exemple.invalid/a.png"} {
			if strings.Contains(out, bad) {
				t.Errorf("%q laisse passer %q :\n%s", src, bad, out)
			}
		}
	}
	// Le texte alternatif d'une image reste lisible.
	if out := string(markdown("![capture du critère](critere-1.png)")); !strings.Contains(out, "capture du critère") {
		t.Fatal(out)
	}
	// Un lien ordinaire reste un lien, sans donner la main à la page ouverte.
	out := string(markdown("voir [la doc](https://exemple.invalid/doc)"))
	if !strings.Contains(out, `href="https://exemple.invalid/doc"`) || !strings.Contains(out, `rel="noopener noreferrer"`) || !strings.Contains(out, ">la doc</a>") {
		t.Fatal(out)
	}
	if out := string(markdown("")); strings.TrimSpace(out) != "" {
		t.Fatal(out)
	}
}

func TestMarkdownAutoLinks(t *testing.T) {
	out := string(markdown("voir https://exemple.invalid/a?b=1&c=2 et <https://exemple.invalid/z>"))
	if strings.Count(out, `rel="noopener noreferrer"`) != 2 || !strings.Contains(out, `href="https://exemple.invalid/a?b=1&amp;c=2"`) {
		t.Fatal(out)
	}
}
