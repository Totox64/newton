package web

import (
	"regexp"
	"strings"
	"testing"
)

func TestMarkdownRendersStructure(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// Un lien dangereux déguisé par un encodage : le navigateur le décoderait avant de le suivre.
func TestMarkdownRefusesDisguisedLinks(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"[x](&#106;avascript:alert(1))",
		"[x](&#x6A;avascript:alert(1))",
		"[x](javascript&colon;alert(1))",
		"[x](javascript\\:alert(1))",
		"[x](java&Tab;script:alert(1))",
		"[x](&#1;javascript:alert(1))",
		"[x][1]\n\n[1]: &#106;avascript:alert(1)",
		"[x](&#118;bscript:msgbox(1))",
		"[x](&#100;ata:text/html,<script>alert(1)</script>)",
		"<javascript:alert(1)>",
		"<file:///etc/passwd>",
		"[x](file:///etc/passwd)",
		"[x](JAVASCRIPT:alert(1))",
	} {
		out := string(markdown(src))
		m := hrefAttr.FindStringSubmatch(out)
		if m == nil {
			t.Errorf("%q : pas de lien dans %s", src, out)
			continue
		}
		if m[1] != "" {
			t.Errorf("%q : adresse %q gardée", src, m[1])
		}
	}
	// Ce qui reste permis : le web, le courrier, et les adresses relatives.
	for src, want := range map[string]string{
		"[x](https://exemple.invalid/a)": "https://exemple.invalid/a",
		"[x](HTTP://exemple.invalid)":    "HTTP://exemple.invalid",
		"[x](mailto:a@exemple.invalid)":  "mailto:a@exemple.invalid",
		"[x](/tickets/3)":                "/tickets/3",
		"[x](#critere-2)":                "#critere-2",
		"[x](docs/a.md?v=1:2)":           "docs/a.md?v=1:2",
	} {
		if m := hrefAttr.FindStringSubmatch(string(markdown(src))); m == nil || m[1] != want {
			t.Errorf("%q : %v, attendu %q", src, m, want)
		}
	}
}

var hrefAttr = regexp.MustCompile(`<a href="([^"]*)"`)

func TestMarkdownAutoLinks(t *testing.T) {
	t.Parallel()
	out := string(markdown("voir https://exemple.invalid/a?b=1&c=2 et <https://exemple.invalid/z>"))
	if strings.Count(out, `rel="noopener noreferrer"`) != 2 || !strings.Contains(out, `href="https://exemple.invalid/a?b=1&amp;c=2"`) {
		t.Fatal(out)
	}
}
