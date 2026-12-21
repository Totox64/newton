package usage

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/store"
)

type fakeSink struct {
	mu      sync.Mutex
	added   []store.Usage
	purges  []time.Time
	failAdd error
	block   chan struct{} // si non nul, AddUsage attend sa fermeture
}

func (f *fakeSink) AddUsage(u store.Usage) error {
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAdd != nil {
		return f.failAdd
	}
	f.added = append(f.added, u)
	return nil
}

func (f *fakeSink) PurgeUsage(before time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purges = append(f.purges, before)
	return 0, nil
}

func (f *fakeSink) nAdded() int  { f.mu.Lock(); defer f.mu.Unlock(); return len(f.added) }
func (f *fakeSink) nPurges() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.purges) }

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("délai dépassé :", what)
}

func TestRecordNeverBlocksEvenWhenSinkIsBlockedAndQueueFull(t *testing.T) {
	sink := &fakeSink{block: make(chan struct{})}
	var logs lockedBuf
	r := Start(sink, slog.New(slog.NewTextHandler(&logs, nil)), Options{})
	done := make(chan struct{})
	go func() {
		for i := 0; i < QueueSize*3; i++ {
			r.Record(store.Usage{Action: store.ActValider})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Record a bloqué")
	}
	if !strings.Contains(logs.String(), "pleine") {
		t.Fatal("abandon non signalé :", logs.String())
	}
	if strings.Count(logs.String(), "pleine") != 1 {
		t.Fatal("un message par épisode :", logs.String())
	}
	close(sink.block)
	r.Stop()
}

func TestFailingSinkLogsWithoutContent(t *testing.T) {
	sink := &fakeSink{failAdd: errors.New("disque plein")}
	var logs lockedBuf
	r := Start(sink, slog.New(slog.NewTextHandler(&logs, nil)), Options{})
	r.Record(store.Usage{Action: store.ActRepondre, Screen: store.ScreenFiche})
	eventually(t, "message d'échec", func() bool { return strings.Contains(logs.String(), "disque plein") })
	r.Stop()
	if !strings.Contains(logs.String(), "écriture des données d'usage impossible") {
		t.Fatal(logs.String())
	}
}

func TestStartPurgesBeforeReturning(t *testing.T) {
	sink := &fakeSink{}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	r := Start(sink, nil, Options{Now: func() time.Time { return now }})
	defer r.Stop()
	if sink.nPurges() != 1 || !sink.purges[0].Equal(now.Add(-90*24*time.Hour)) {
		t.Fatalf("%v", sink.purges)
	}
}

func TestPurgeRunsAgainWithoutRestart(t *testing.T) {
	sink := &fakeSink{}
	var mu sync.Mutex
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	r := Start(sink, nil, Options{Every: 10 * time.Millisecond, Now: clock})
	defer r.Stop()
	mu.Lock()
	now = now.Add(24 * time.Hour)
	mu.Unlock()
	eventually(t, "seconde purge", func() bool { return sink.nPurges() >= 3 })
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if !sink.purges[len(sink.purges)-1].After(sink.purges[0]) {
		t.Fatalf("la purge ne suit pas l'horloge : %v", sink.purges)
	}
}

func TestStopWritesWhatRemains(t *testing.T) {
	sink := &fakeSink{block: make(chan struct{})}
	r := Start(sink, nil, Options{})
	for i := 0; i < 5; i++ {
		r.Record(store.Usage{Action: store.ActValider})
	}
	close(sink.block)
	r.Stop()
	if sink.nAdded() != 5 {
		t.Fatal(sink.nAdded())
	}
	r.Record(store.Usage{}) // après l'arrêt : sans effet ni panique
	r.Stop()
}

func TestRecordSetsDateAtCall(t *testing.T) {
	sink := &fakeSink{}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	r := Start(sink, nil, Options{Now: func() time.Time { return now }})
	r.Record(store.Usage{Action: store.ActValider})
	r.Stop()
	if !sink.added[0].At.Equal(now) {
		t.Fatal(sink.added[0].At)
	}
}
