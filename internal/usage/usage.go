// Package usage enregistre dans la base les actions de l'utilisateur dans l'interface. L'enregistrement ne doit
// jamais gêner l'interface : il se fait dans une goroutine, par une file de capacité fixe, et un échec est seulement
// signalé sur le logger.
package usage

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"newton/internal/store"
)

// QueueSize est la capacité de la file : au-delà, les actions sont abandonnées plutôt que d'attendre.
const QueueSize = 256

// stopWait est le temps laissé à Stop pour écrire ce qui reste dans la file.
const stopWait = 2 * time.Second

// Sink est la base où s'écrivent les données d'usage.
type Sink interface {
	AddUsage(store.Usage) error
	PurgeUsage(before time.Time) (int64, error)
}

// Options règle le Recorder. Les valeurs nulles donnent 24 heures et l'heure courante.
type Options struct {
	Every time.Duration    // intervalle de la purge périodique
	Now   func() time.Time // horloge
}

// Recorder écrit les actions dans le Sink et purge les données de plus de store.UsageRetention.
type Recorder struct {
	sink     Sink
	log      *slog.Logger
	now      func() time.Time
	q        chan store.Usage
	stop     chan struct{}
	done     chan struct{}
	once     sync.Once
	lastFull atomic.Int64 // dernier message « file pleine » (nanosecondes Unix) : au plus un par minute
}

// Start purge d'abord les données trop anciennes (avant de rendre la main), puis lance la goroutine
// qui écrit les actions et repurge toutes les opts.Every.
func Start(sink Sink, log *slog.Logger, opts Options) *Recorder {
	if opts.Every <= 0 {
		opts.Every = 24 * time.Hour
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	r := &Recorder{sink: sink, log: log, now: opts.Now, q: make(chan store.Usage, QueueSize),
		stop: make(chan struct{}), done: make(chan struct{})}
	r.purge()
	go r.run(opts.Every)
	return r
}

func (r *Recorder) purge() {
	if _, err := r.sink.PurgeUsage(r.now().Add(-store.UsageRetention)); err != nil {
		r.log.Error("purge des données d'usage impossible", "erreur", err)
	}
}

func (r *Recorder) write(u store.Usage) {
	if err := r.sink.AddUsage(u); err != nil {
		r.log.Error("écriture des données d'usage impossible", "erreur", err)
	}
}

func (r *Recorder) run(every time.Duration) {
	defer close(r.done)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case u := <-r.q:
			r.write(u)
		case <-tick.C:
			r.purge()
		case <-r.stop:
			for {
				select {
				case u := <-r.q:
					r.write(u)
				default:
					return
				}
			}
		}
	}
}

// Record met une action en file. Il ne bloque jamais : si la file est pleine (base bloquée), l'action est abandonnée.
// La date est celle de l'appel.
func (r *Recorder) Record(u store.Usage) {
	if u.At.IsZero() {
		u.At = r.now()
	}
	select {
	case r.q <- u:
	default:
		now := r.now().UnixNano()
		if last := r.lastFull.Load(); (last == 0 || now-last > int64(time.Minute)) && r.lastFull.CompareAndSwap(last, now) {
			r.log.Error("file des données d'usage pleine : des actions sont abandonnées")
		}
	}
}

// Stop écrit ce qui reste dans la file puis arrête la goroutine. Il n'attend pas plus de quelques secondes
// si la base ne répond pas.
func (r *Recorder) Stop() {
	r.once.Do(func() { close(r.stop) })
	select {
	case <-r.done:
	case <-time.After(stopWait):
		r.log.Error("arrêt des données d'usage : la base ne répond pas, des actions sont perdues")
	}
}
