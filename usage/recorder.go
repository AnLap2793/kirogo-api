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

	// rollupSaveInterval is how often the writer goroutine persists the
	// rollup Store to rollups.json (only when dirty — see Store.Save).
	rollupSaveInterval = 5 * time.Minute

	// retentionInterval is the steady-state cadence of the purge pass
	// (rollup Prune + raw PurgeBefore).
	retentionInterval = time.Hour

	// retentionInitialDelay runs one purge shortly after startup instead of
	// waiting a full retentionInterval, mirroring the existing
	// proxy.Handler.backgroundRefresh pattern (30s warm-up then steady
	// cadence) so a long-idle instance doesn't carry stale data for an hour
	// before its first cleanup.
	retentionInitialDelay = 30 * time.Second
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

	// Aggregator overrides what receives every dequeued Record in addition
	// to the raw JSONL append. Tests use this to observe/control the writer
	// goroutine deterministically (e.g. a blocking Aggregator to force a
	// full-queue drop). Production leaves this nil: New then builds its own
	// rollup Store (loaded from and persisted to Dir/rollups.json) and uses
	// that as the Aggregator, so rollups "just work" without every caller of
	// New needing to construct one.
	Aggregator Aggregator

	// MaxValuesPerDim caps distinct keys per breakdown dimension per bucket
	// in the internally-constructed rollup Store; <=0 => 200. Ignored when
	// Aggregator is set explicitly (there's no internal Store to cap).
	MaxValuesPerDim int

	// RawRetentionDays/HourlyRetentionDays/DailyRetentionDays configure the
	// retention ticker; <=0 falls back to config.GetUsageConfig()'s defaults
	// (7/7/90) so the recorder behaves sanely even if a caller omits them.
	RawRetentionDays    int
	HourlyRetentionDays int
	DailyRetentionDays  int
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

	// rollup is the internally-constructed rollup Store when Options.
	// Aggregator was left nil (the production path); nil when the caller
	// supplied its own Aggregator (the phase 01 test path). Exposed via
	// Rollup() for the query layer (phase 03's admin endpoints).
	rollup *Store

	rawRetentionDays    int
	hourlyRetentionDays int
	dailyRetentionDays  int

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
	rawDays, hourlyDays, dailyDays := normalizeRetention(o.RawRetentionDays, o.HourlyRetentionDays, o.DailyRetentionDays)

	aggregator := o.Aggregator
	var rollup *Store
	if aggregator == nil {
		// Production path: build our own rollup Store, replaying anything
		// written to the raw log since the last save, then pruning whatever
		// is already stale before the first query can see it.
		var err error
		rollup, err = LoadStore(o.Dir, o.MaxValuesPerDim)
		if err != nil {
			logger.Warnf("[usage] rollup load failed, starting empty: %v", err)
			rollup = NewStore(o.MaxValuesPerDim)
		}
		rollup.Prune(time.Now(), hourlyDays, dailyDays)
		aggregator = rollup
	}

	r := &Recorder{
		ch:                  make(chan Record, queueSize),
		store:               newStore(o.Dir, o.MaxRawFileBytes),
		aggregator:          aggregator,
		rollup:              rollup,
		rawRetentionDays:    rawDays,
		hourlyRetentionDays: hourlyDays,
		dailyRetentionDays:  dailyDays,
		stop:                make(chan struct{}),
		done:                make(chan struct{}),
	}
	go r.run(flushInterval)
	return r
}

// Rollup returns the Recorder's internally-managed rollup Store, or nil when
// the caller supplied its own Aggregator via Options (there is then nothing
// for Rollup to expose) or the receiver is nil. The admin query layer (phase
// 03) calls Summary/TimeSeries/Breakdown on the returned Store.
func (r *Recorder) Rollup() *Store {
	if r == nil {
		return nil
	}
	return r.rollup
}

// Requests delegates to the raw JSONL store's filtered, paginated,
// newest-first scan. Nil-receiver safe (returns an empty result rather than
// panicking), matching every other Recorder method.
func (r *Recorder) Requests(f Filter, limit, offset int) ([]Record, int, error) {
	if r == nil {
		return nil, 0, nil
	}
	return r.store.Requests(f, limit, offset)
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
	flushTicker := time.NewTicker(flushInterval)
	defer flushTicker.Stop()
	saveTicker := time.NewTicker(rollupSaveInterval)
	defer saveTicker.Stop()
	retentionTicker := time.NewTicker(retentionInterval)
	defer retentionTicker.Stop()
	// One early purge shortly after startup, then steady-state on
	// retentionTicker; see retentionInitialDelay's doc comment.
	initialRetention := time.NewTimer(retentionInitialDelay)
	defer initialRetention.Stop()

	for {
		select {
		case rec := <-r.ch:
			r.append(rec)
		case <-flushTicker.C:
			if err := r.store.Flush(); err != nil {
				logger.Warnf("[usage] flush failed: %v", err)
			}
		case <-saveTicker.C:
			r.saveRollup()
		case <-initialRetention.C:
			r.runRetention()
		case <-retentionTicker.C:
			r.runRetention()
		case <-r.stop:
			r.drainAndExit()
			return
		}
	}
}

// saveRollup persists the rollup Store if one exists and has unsaved
// changes; a no-op (and no disk I/O) otherwise. Called from the writer
// goroutine only, so it never races with Store.Add.
//
// Drains r.ch first (M1, phase-02 review): a record already enqueued via
// Record() but not yet picked up by run()'s select when the save ticker fires
// would otherwise still sit in the channel while Store.Save stamps SavedAt =
// time.Now(). Since that record's TS is necessarily <= the new watermark, a
// crash before the *next* save would permanently exclude it from replay
// (TailSince only replays ts > SavedAt) even though it does reach the raw
// JSONL log moments later — a silent, permanent aggregate undercount. Folding
// it in first (same append() path as the normal per-record case: raw log +
// aggregator) closes that window down to the microseconds this call takes.
func (r *Recorder) saveRollup() {
	r.drainQueued()
	if r.rollup == nil {
		return
	}
	if err := r.rollup.Save(r.store.dir); err != nil {
		logger.Warnf("[usage] rollup save failed: %v", err)
	}
}

// drainQueued appends every record already sitting in r.ch without blocking
// (bounded by QueueSize, so this always terminates immediately). Shared by
// saveRollup (M1 fix, above) and drainAndExit — both need "flush whatever is
// queued right now" semantics, just at different points in the writer
// goroutine's lifecycle. Callers must be the writer goroutine itself.
func (r *Recorder) drainQueued() {
	for {
		select {
		case rec := <-r.ch:
			r.append(rec)
		default:
			return
		}
	}
}

// runRetention prunes stale rollup buckets and purges expired raw day files.
// Called from the writer goroutine only.
func (r *Recorder) runRetention() {
	now := time.Now()
	if r.rollup != nil {
		r.rollup.Prune(now, r.hourlyRetentionDays, r.dailyRetentionDays)
	}
	if err := r.store.PurgeBefore(rawCutoffDay(now, r.rawRetentionDays)); err != nil {
		logger.Warnf("[usage] raw purge failed: %v", err)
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
	r.drainQueued()
	if err := r.store.Flush(); err != nil {
		logger.Warnf("[usage] final flush failed: %v", err)
	}
	r.saveRollup() // no-op drain (already empty above) + persists if dirty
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
