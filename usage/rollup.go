package usage

import (
	"strconv"
	"sync"
	"time"
)

// Ownership model (read before touching this file):
//
//   - Store.Add and Store.Prune are called from exactly one place in
//     production: the Recorder's single writer goroutine (see recorder.go).
//     They still take Store.mu (an exclusive Lock), not because the writer
//     ever races with itself, but because they mutate the same maps that
//     Summary/TimeSeries/Breakdown read concurrently under RLock. Without the
//     lock, a query goroutine reading a map while Add mutates it is a data
//     race even though there is only one writer.
//   - Query methods take a short RLock, copy only the plain values they need
//     into local variables, and release the lock before doing any further
//     work (interpolation, sorting, JSON marshalling). This keeps the lock
//     held for O(buckets-in-range), never for O(marshal size).
const (
	// defaultMaxValuesPerDim bounds the number of distinct keys any single
	// per-bucket breakdown map (ByModel, ByAccount, ByKey, ByEndpoint,
	// ByStatus) may hold. Client-controlled dimensions (model, in principle
	// client label) are the primary DoS surface this guards: a caller
	// spamming unique "model" strings cannot grow a bucket without bound.
	defaultMaxValuesPerDim = 200

	// otherKey is the fold-in key used once a dimension's cardinality cap is
	// reached for a given bucket.
	otherKey = "__other__"
)

// Cell is one row of a breakdown map, or a bucket's Total. All counters are
// simple sums; percentiles are derived separately from the bucket-level
// duration histogram (keeping a histogram per breakdown value would be
// wasteful, per the plan's key insight #4).
type Cell struct {
	Req, Err       int32
	In, Out, Cache int64
	Credits        float64
	DurSum         int64 // sum of DurMs across Req requests; AvgDurMs = DurSum/Req
}

// addRecord folds one Record into c. Shared by Total and every breakdown
// dimension so the definition of "what counts" lives in exactly one place.
func (c *Cell) addRecord(r Record) {
	c.Req++
	if r.ErrClass != "" {
		c.Err++
	}
	c.In += int64(r.InTokens)
	c.Out += int64(r.OutTokens)
	c.Cache += int64(r.CacheRead) + int64(r.CacheWrite)
	c.Credits += r.Credits
	c.DurSum += int64(r.DurMs)
}

// merge accumulates other into c in place (used when combining buckets
// across a query range).
func (c *Cell) merge(other Cell) {
	c.Req += other.Req
	c.Err += other.Err
	c.In += other.In
	c.Out += other.Out
	c.Cache += other.Cache
	c.Credits += other.Credits
	c.DurSum += other.DurSum
}

// Bucket is one hour or one day of aggregated traffic, UTC-aligned. All
// breakdown maps are lazily created (nil until the first key is inserted),
// both to keep an idle bucket cheap and because a bucket reloaded from
// rollups.json may have had an empty (marshaled as null) map.
type Bucket struct {
	Start int64 // unix seconds, UTC-aligned to the start of the hour or day
	Total Cell

	// Hist buckets request duration into 8 bands (ms): <1s, 1-2s, 2-5s,
	// 5-10s, 10-30s, 30-60s, 60-120s, >120s.
	Hist [8]int32

	Stream, Thinking, Tools int32 // requests with Stream/Thinking/ToolCalls>0

	// Src counts InSource occurrences: [0]=upstream, [1]=context_pct,
	// [2]=estimated. Failure records (InSource=="") count toward none.
	Src [3]int32

	ByModel    map[string]*Cell
	ByAccount  map[string]*Cell
	ByKey      map[string]*Cell
	ByEndpoint map[string]*Cell
	ByStatus   map[string]*Cell // keyed by ErrClass on failure, else the HTTP-ish status code
}

// Limits configures Store's cardinality guard.
type Limits struct {
	MaxValuesPerDim int // <=0 => defaultMaxValuesPerDim
}

// Store holds every in-memory hourly and daily rollup bucket. See the
// ownership-model comment at the top of this file before adding a new call
// site that touches hourly/daily/dirty/savedAt.
type Store struct {
	mu sync.RWMutex

	hourly map[int64]*Bucket
	daily  map[int64]*Bucket

	dirty   bool  // true once Add/Prune has mutated state since the last successful Save
	savedAt int64 // unix seconds watermark of the last successful Save; replay resumes strictly after this

	limits Limits
}

// NewStore builds an empty Store. maxValuesPerDim <= 0 uses the default cap
// (200 distinct keys per breakdown dimension per bucket).
func NewStore(maxValuesPerDim int) *Store {
	if maxValuesPerDim <= 0 {
		maxValuesPerDim = defaultMaxValuesPerDim
	}
	return &Store{
		hourly: make(map[int64]*Bucket),
		daily:  make(map[int64]*Bucket),
		limits: Limits{MaxValuesPerDim: maxValuesPerDim},
	}
}

// hourStart truncates ts (unix seconds) down to the start of its UTC hour.
func hourStart(ts int64) int64 {
	t := time.Unix(ts, 0).UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, time.UTC).Unix()
}

// dayStart truncates ts (unix seconds) down to the start of its UTC day.
func dayStart(ts int64) int64 {
	t := time.Unix(ts, 0).UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Unix()
}

// clampFutureTS guards against a clock jump / malicious client-supplied ts:
// anything more than an hour in the future collapses to "now" so a single
// bad record cannot create a bucket far ahead of reality that then lingers
// until retention catches up.
func clampFutureTS(ts int64, now time.Time) int64 {
	if nowUnix := now.Unix(); ts > nowUnix+3600 {
		return nowUnix
	}
	return ts
}

// histIndex maps a duration in milliseconds to one of the 8 histogram bands.
func histIndex(durMs int32) int {
	switch {
	case durMs < 1000:
		return 0
	case durMs < 2000:
		return 1
	case durMs < 5000:
		return 2
	case durMs < 10000:
		return 3
	case durMs < 30000:
		return 4
	case durMs < 60000:
		return 5
	case durMs < 120000:
		return 6
	default:
		return 7
	}
}

// Add folds r into the hourly and daily buckets it belongs to. Intended to be
// called only from the Recorder's single writer goroutine (see the
// ownership-model comment above); still takes the Store's write lock because
// query methods read the same maps concurrently under RLock.
func (s *Store) Add(r Record) {
	ts := clampFutureTS(r.TS, time.Now())

	s.mu.Lock()
	defer s.mu.Unlock()

	s.addToBucket(s.bucketLocked(s.hourly, hourStart(ts)), r)
	s.addToBucket(s.bucketLocked(s.daily, dayStart(ts)), r)
	s.dirty = true
}

// bucketLocked returns the bucket for start in m, creating it if absent.
// Caller must hold s.mu.
func (s *Store) bucketLocked(m map[int64]*Bucket, start int64) *Bucket {
	b, ok := m[start]
	if !ok {
		b = &Bucket{Start: start}
		m[start] = b
	}
	return b
}

// addToBucket folds r into b's total, histogram, flag counters, and every
// breakdown dimension. Caller must hold s.mu.
func (s *Store) addToBucket(b *Bucket, r Record) {
	b.Total.addRecord(r)
	b.Hist[histIndex(r.DurMs)]++

	if r.Stream {
		b.Stream++
	}
	if r.Thinking {
		b.Thinking++
	}
	if r.ToolCalls > 0 {
		b.Tools++
	}
	switch r.InSource {
	case InSourceUpstream:
		b.Src[0]++
	case InSourceContextPct:
		b.Src[1]++
	case InSourceEstimated:
		b.Src[2]++
	}

	limit := s.limits.MaxValuesPerDim
	s.dimCell(&b.ByModel, r.Model, limit).addRecord(r)
	s.dimCell(&b.ByAccount, r.AccountID, limit).addRecord(r)
	s.dimCell(&b.ByKey, r.APIKeyID, limit).addRecord(r)
	s.dimCell(&b.ByEndpoint, r.Endpoint, limit).addRecord(r)
	s.dimCell(&b.ByStatus, statusKey(r), limit).addRecord(r)
}

// statusKey is the ByStatus breakdown key: the ErrClass on failure (so
// "quota", "auth", etc. group together across whatever HTTP-ish status they
// happened to carry), else the numeric status code on success.
func statusKey(r Record) string {
	if r.ErrClass != "" {
		return r.ErrClass
	}
	return strconv.Itoa(int(r.Status))
}

// dimCell returns the *Cell for key in *m (a pointer to one of Bucket's
// breakdown map fields), applying the cardinality guard: once *m already
// holds s.limits.MaxValuesPerDim distinct keys, any new key folds into
// otherKey instead of growing the map further. *m is lazily allocated on
// first use (covers both a brand-new bucket and one reloaded from JSON with
// a null map). Caller must hold s.mu.
func (s *Store) dimCell(m *map[string]*Cell, key string, limit int) *Cell {
	if *m == nil {
		*m = make(map[string]*Cell)
	}
	if limit <= 0 {
		limit = defaultMaxValuesPerDim
	}
	if _, exists := (*m)[key]; !exists && len(*m) >= limit {
		key = otherKey
	}
	c, ok := (*m)[key]
	if !ok {
		c = &Cell{}
		(*m)[key] = c
	}
	return c
}

// Prune deletes hourly buckets older than hourlyDays and daily buckets older
// than dailyDays, relative to now. A bucket exactly at the cutoff is kept
// (only buckets strictly before it are removed).
func (s *Store) Prune(now time.Time, hourlyDays, dailyDays int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if hourlyDays > 0 {
		cutoff := hourStart(now.Add(-time.Duration(hourlyDays) * 24 * time.Hour).Unix())
		for start := range s.hourly {
			if start < cutoff {
				delete(s.hourly, start)
			}
		}
	}
	if dailyDays > 0 {
		cutoff := dayStart(now.Add(-time.Duration(dailyDays) * 24 * time.Hour).Unix())
		for start := range s.daily {
			if start < cutoff {
				delete(s.daily, start)
			}
		}
	}
	s.dirty = true
}
