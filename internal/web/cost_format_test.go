package web

import "testing"

func TestRunCost(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		usd        float64
		kind, want string
	}{
		{0, "", "0,00 $"},
		{0.57, "", "0,57 $"},
		{0, "inconnu", "inconnu"},
		{0.35, "minimum", "au moins 0,35 $"},
	} {
		if got := runCost(c.usd, c.kind); got != c.want {
			t.Errorf("%v %q: %q, want %q", c.usd, c.kind, got, c.want)
		}
	}
}

func TestTotalCost(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		usd                    float64
		runs, unknown, minimum int64
		want                   string
	}{
		"complete":     {3.42, 4, 0, 0, "3,42 $"},
		"real zero":    {0, 2, 0, 0, "0,00 $"},
		"empty":        {0, 0, 0, 0, "0,00 $"},
		"one unknown":  {3.42, 4, 1, 0, "au moins 3,42 $ (1 coût inconnu)"},
		"one minimum":  {3.42, 1, 0, 1, "au moins 3,42 $ (1 coût inconnu)"},
		"both":         {3.42, 4, 1, 1, "au moins 3,42 $ (2 coûts inconnus)"},
		"all unknown":  {0, 2, 2, 0, "inconnu"},
		"unknown+zero": {0, 2, 1, 0, "au moins 0,00 $ (1 coût inconnu)"},
	} {
		if got := totalCost(c.usd, c.runs, c.unknown, c.minimum); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
