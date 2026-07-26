package usage

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"kiro-go/logger"
)

const (
	defaultQueueSize     = 1024
	defaultFlushInterval = time.Second
)

// Aggregator receives every Record the writer goroutine successfully
// dequeues, so an in-memory rollup layer (phase 02) can maintain live
// aggregates without re-scanning the JSONL log. Optional: Recorder works
// standalone with a nil Aggregator (phase 01 is testable without phase 02).
type Aggregator interface {
	Add(rec Record)
}

// Options configures a Recorder. Zero values fall back to sane defaults
// except Enabled, which must be explicitly true for New to construct
// anything.
type Options struct {
	Dir             string        // directory holding per-day JSONL files, e.g. data/usage
	Enabled         bool          // false => New returns nil
	MaxRawFileBytes int64         // per-day file byte cap; <=0 => 64<<20
	QueueSize       int           // buffered channel capacity; <=0 => 1024
	FlushInterval   time.Duration // bufio flush cadence; <=0 => 1s
	Aggregator      Aggregator    // optional rollup hook (phase 02)
}

// Recorder is a non-blocking, single-writer-goroutine sink for usage
// Records. Record() never blocks the request path: it is exactly one
// buffered-channel send guarded by select/default, so a full queue drops the
// record and increments a counter instead of stalling the caller.
//
// The zero value is not usable; construct with New. A nil *Recorder is safe
// to call every method on (all become no-ops), so call sites never need to
// branch on whether analytics are enabled — `h.usage.Record(rec)` is always
// valid even when h.usage is nil.
type Recorder struct {
	ch         chan Record
	store      *store
	aggregator Aggregator

	dropped int64 // atomic

	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

// New builds a Recorder from o. Returns nil when o.Enabled is false, so
// construction sites can do `h.usage = usage.New(cfg)` unconditionally and
// every subsequent call site stays branch-free.
func New(o Options) *Recorder {
	if !o.Enabled {
		return nil
	}

	queueSize := o.QueueSize
	if queueSize <= 0 {
		queueSize = defaultQueueSize
	}
	flushInterval := o.FlushInterval
	if flushInterval <= 0 {
		flushInterval = defaultFlushInterval
	}

	r := &Recorder{
		ch:         make(chan Record, queueSize),
		store:      newStore(o.Dir, o.MaxRawFileBytes),
		aggregator: o.Aggregator,
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	go r.run(flushInterval)
	return r
}

// Record enqueues rec for durable append (and rollup, if configured) without
// blocking. Nil receiver is safe and simply drops rec.
func (r *Recorder) Record(rec Record) {
	if r == nil {
		return
	}
	select {
	case r.ch <- rec:
	default:
		atomic.AddInt64(&r.dropped, 1)
	}
}

// Dropped returns the number of records dropped so far because the queue was full.
// Nil receiver returns 0.
func (r *Recorder) Dropped() int64 {
	if r == nil {
		return 0
	}
	return atomic.LoadInt64(&r.dropped)
}

// run is the single writer goroutine. It owns the store exclusively, so
// Append needs no locking against concurrent writers, and periodically
// flushes the underlying bufio.Writer so records survive a crash within one
// flush interval.
func (r *Recorder) run(flushInterval time.Duration) {
	defer close(r.done)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	for {
		select {
		case rec := <-r.ch:
			r.append(rec)
		case <-ticker.C:
			if err := r.store.Flush(); err != nil {
				logger.Warnf("[usage] flush failed: %v", err)
			}
		case <-r.stop:
			r.drainAndExit()
			return
		}
	}
}

// append writes rec to the store and, if configured, feeds the aggregator.
func (r *Recorder) append(rec Record) {
	if err := r.store.Append(rec); err != nil {
		logger.Warnf("[usage] append failed: %v", err)
	}
	if r.aggregator != nil {
		r.aggregator.Add(rec)
	}
}

// drainAndExit flushes every record already sitting in the channel (bounded
// by QueueSize, so this always terminates) and flushes the store. Called
// only from run(), after r.stop has fired.
func (r *Recorder) drainAndExit() {
	for {
		select {
		case rec := <-r.ch:
			r.append(rec)
		default:
			if err := r.store.Flush(); err != nil {
				logger.Warnf("[usage] final flush failed: %v", err)
			}
			return
		}
	}
}

// Close signals the writer goroutine to drain the queue, flush, and stop,
// then closes the underlying file. It blocks until draining completes or
// ctx is done, whichever comes first. Close is idempotent (safe to call more
// than once, e.g. from both a deferred t.Cleanup and an explicit shutdown
// path) and nil-receiver safe.
//
// Callers must ensure no goroutine calls Record concurrently with or after
// Close for those records to be guaranteed persisted — main.go achieves this
// by calling Close only after http.Server.Shutdown has returned, i.e. once
// all in-flight requests have completed.
func (r *Recorder) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.closeOnce.Do(func() { close(r.stop) })

	select {
	case <-r.done:
		return r.store.Close()
	case <-ctx.Done():
		return ctx.Err()
	}
}
