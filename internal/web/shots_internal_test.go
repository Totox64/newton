package web

import (
	"slices"
	"testing"
)

func TestSplitShots(t *testing.T) {
	t.Parallel()
	// Every case has one capture that nothing cites, « autre.png », so that a case citing nothing shows it.
	const other = "autre.png"
	for _, c := range []struct {
		name   string
		report string
		shots  []string
		cited  []string // nil when nothing is cited
	}{
		{"exact name in code", "Preuve : `a.png`.", []string{"a.png"}, []string{"a.png"}},
		{"exact name in plain text", "Voir a.png ici", []string{"a.png"}, []string{"a.png"}},
		{"exact name in bold", "**a.png**", []string{"a.png"}, []string{"a.png"}},
		{"exact name in italics", "_a.png_", []string{"a.png"}, []string{"a.png"}},
		{"end of a sentence", "Voir a.png.", []string{"a.png"}, []string{"a.png"}},
		{"in a table", "| 1 | `a.png` |\n|---|---|\n|b.png|x|", []string{"a.png", "b.png"}, []string{"a.png", "b.png"}},
		{"space and hash", "Voir `bug #12.png`", []string{"bug #12.png"}, []string{"bug #12.png"}},
		{"escaped underscore", `Voir a\_b.png`, []string{"a_b.png"}, []string{"a_b.png"}},
		{"other case", "Voir A.png et a.PNG", []string{"a.png"}, nil},
		{"end of a longer name", "A-critere-1.png", []string{"A-critere-1.png", "critere-1.png"}, []string{"A-critere-1.png"}},
		{"after a dot", "x.a.png", []string{"a.png"}, nil},
		{"after an underscore in a name", "x_a.png", []string{"a.png"}, nil},
		{"start of a longer name", "a.png.bak, a.png-2, a.pngx et a.png_2", []string{"a.png"}, nil},
		{"longer name first, alone later", "`A-critere-1.png` puis `critere-1.png`", []string{"critere-1.png"}, []string{"critere-1.png"}},
		{"pattern in code", "`critere-11-*.png`", []string{"critere-11-a.png", "critere-11-b.png", "critere-1-a.png"}, []string{"critere-11-a.png", "critere-11-b.png"}},
		{"pattern in plain text", "Voir critere-11-*.png.", []string{"critere-11-a.png"}, []string{"critere-11-a.png"}},
		{"two patterns on a line", "a-*.png et b-*.png", []string{"a-1.png", "b-1.png", "c-1.png"}, []string{"a-1.png", "b-1.png"}},
		{"escaped pattern", `critere-11-\*.png`, []string{"critere-11-a.png"}, []string{"critere-11-a.png"}},
		{"pattern in a code block", "```\nls a-*.png b-*.png\n```", []string{"a-1.png", "b-1.png"}, []string{"a-1.png", "b-1.png"}},
		{"pattern in bold", "**critere-11-*.png**", []string{"critere-11-a.png"}, []string{"critere-11-a.png"}},
		{"pattern in italics", "_critere-11-*.png_", []string{"critere-11-a.png"}, []string{"critere-11-a.png"}},
		{"leading star", "Voir *-mobile.png", []string{"a-mobile.png", "a-bureau.png"}, []string{"a-mobile.png"}},
		{"several stars", "`c-*-mobile-*.png`", []string{"c-1-mobile-2.png", "c-1-bureau-2.png"}, []string{"c-1-mobile-2.png"}},
		{"extension in capitals", "a-*.PNG", []string{"a-1.PNG"}, []string{"a-1.PNG"}},
		{"pattern without extension", "`critere-11-*`", []string{"critere-11-a.png"}, []string{"critere-11-a.png"}},
		{"pattern with spaces", "`bug #*.png`  et rien d'autre", []string{"bug #12.png"}, []string{"bug #12.png"}},
		{"pattern with spaces and no match", "`bug #*.png`, `bug *.png` et `a.png`", []string{"a.png", "b.png"}, []string{"a.png"}},
		{"several patterns in a code", "`ls a-*.png b-*.png`", []string{"a-1.png", "b-1.png"}, []string{"a-1.png", "b-1.png"}},
		{"pattern after a path in a code", "`mobile/*-mobile.png`", []string{"a-mobile.png"}, []string{"a-mobile.png"}},
		{"two leading stars in a code", "`critere-1.png`, `*-mobile.png *-bureau.png`", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}},
		{"leading star after a word in a code", "`critere-1.png`, `ls *-mobile.png`", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"a-mobile.png", "critere-1.png"}},
		{"cut by braces in a code", "`critere-1.png`, `zzz-{1,2}*.png`", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"cut by braces in plain text", "`critere-1.png`, zzz-{1,2}*.png", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"cut by brackets in a code", "`critere-1.png`, `zzz-[12]*.png`", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"cut by brackets in plain text", "`critere-1.png`, zzz-[12]*.png", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"cut by parentheses in a code", "`critere-1.png`, `zzz-(1)*.png`", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"cut by parentheses in plain text", "`critere-1.png`, zzz-(1)*.png", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"cut by hash in a code", "`critere-1.png`, `zzz#*.png`", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"cut by hash in plain text", "`critere-1.png`, zzz#*.png", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"cut before a longer tail", "`critere-1.png`, zzz-{1,2}*-mobile.png", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"critere-1.png"}},
		{"pattern after a slash", "pieces/*-mobile.png", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"a-mobile.png"}},
		{"pattern after a parenthesis", "(*-mobile.png)", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"a-mobile.png"}},
		{"pattern after a quote", "\"*-mobile.png\"", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"a-mobile.png"}},
		{"pattern after a guillemet", "«*-mobile.png»", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"a-mobile.png"}},
		{"pattern after a table bar", "|*-mobile.png|", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"a-mobile.png"}},
		{"pattern after a comma", "b-*.png,*-mobile.png", []string{"a-mobile.png", "b-bureau.png", "critere-1.png"}, []string{"a-mobile.png", "b-bureau.png"}},
		{"bracket taken literally", "`a[1]-*.png`", []string{"a[1]-x.png", "a1-x.png"}, []string{"a[1]-x.png"}},
		{"question mark taken literally", "`a?-*.png`", []string{"a?-x.png", "ab-x.png"}, []string{"a?-x.png"}},
		{"pattern without match", "`zzz-*.png` et `b.png`", []string{"a.png", "b.png"}, []string{"b.png"}},
		{"pattern without match next to a citation", "`zzz-*.png` et `a.png`", []string{"a.png", "b.png"}, []string{"a.png"}},
		{"formatting is not a pattern", "**gras** et *italique*\n\n* puce\n* `*` et `a.png`", []string{"a.png", "gras-1.png", "italique.png"}, []string{"a.png"}},
		{"extension in bold is not a pattern", "**.png** et `a.png`", []string{"a.png", "b.png"}, []string{"a.png"}},
		{"bold name is not a pattern", "**critere-1.png** et A-critere-1.png", []string{"A-critere-1.png", "critere-1.png", "x-critere-1.png"}, []string{"A-critere-1.png", "critere-1.png"}},
		{"empty report", "", []string{"a.png"}, nil},
	} {
		shots := append(slices.Clone(c.shots), other)
		shown, others := splitShots(c.report, shots)
		wantShown, wantOthers := shots, []string(nil)
		if c.cited != nil {
			wantShown = c.cited
			for _, s := range shots {
				if !slices.Contains(c.cited, s) {
					wantOthers = append(wantOthers, s)
				}
			}
		}
		if !slices.Equal(shown, wantShown) || !slices.Equal(others, wantOthers) {
			t.Errorf("%s: splitShots(%q) = %q, %q; want %q, %q", c.name, c.report, shown, others, wantShown, wantOthers)
		}
	}
}

func TestSplitShotsAllOrNone(t *testing.T) {
	t.Parallel()
	shown, others := splitShots("b.png puis a.png", []string{"a.png", "b.png"})
	if !slices.Equal(shown, []string{"a.png", "b.png"}) || others != nil {
		t.Errorf("all cited: %q, %q", shown, others)
	}
	if shown, others = splitShots("a.png", nil); shown != nil || others != nil {
		t.Errorf("no capture: %q, %q", shown, others)
	}
}
