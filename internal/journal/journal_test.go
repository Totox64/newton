package journal_test

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/journal"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

func setup(t *testing.T) (*store.Store, *bytes.Buffer, *slog.Logger) {
	t.Helper()
	s, err := storetest.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	buf := &bytes.Buffer{}
	raw := slog.New(slog.NewTextHandler(buf, nil))
	return s, buf, slog.New(journal.Handler(raw.Handler(), journal.New(s, raw)))
}

func TestMask(t *testing.T) {
	got := journal.Mask("a sk-longtoken-123 b sk-long c", []string{"sk-long", "", "sk-longtoken-123"})
	if got != "a "+journal.Masque+" b "+journal.Masque+" c" {
		t.Fatal(got)
	}
}

func TestErrorWithTokenIsMaskedAndStillOnStderr(t *testing.T) {
	s, buf, log := setup(t)
	s.CreateSubscription("a", "sk-secret-token")
	log.With("k", "v").Error("boum", "erreur", "échec avec sk-secret-token dedans")
	log.Info("info", "x", 1)
	log.Warn("avert")
	evs, _ := s.Events()
	if len(evs) != 1 || evs[0].Kind != store.EventErreurServeur {
		t.Fatalf("%+v", evs)
	}
	if strings.Contains(evs[0].Message, "sk-secret-token") || !strings.Contains(evs[0].Message, "boum") || !strings.Contains(evs[0].Message, "k=v") {
		t.Fatal(evs[0].Message)
	}
	out := buf.String()
	if !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "level=INFO") || !strings.Contains(out, "level=WARN") {
		t.Fatal(out)
	}
}

func TestClosedStoreDoesNotLoop(t *testing.T) {
	s, buf, log := setup(t)
	s.Close()
	log.Error("boum")
	n := strings.Count(buf.String(), "écriture du journal technique impossible")
	if n != 1 {
		t.Fatalf("%d lignes :\n%s", n, buf.String())
	}
}
