package usage

import (
	"math"
	"sort"
	"time"
)

// Range selects a window of buckets to aggregate. Gran picks which bucket
// map to read: "day" reads daily buckets, anything else (including "")
// defaults to "hour". From/To are unix seconds and are compared against each
// bucket's Start, so callers should align them to hour/day boundaries
// themselves for exact results (a misaligned window still works, it just
// includes/excludes on a bucket-start basis rather than sub-bucket
// precision — acceptable for an admin dashboard, not for billing).
type Range struct {
	From, To int64
	Gran     string // "hour" | "day"
}

func (rg Range) granularity() string {
	if rg.Gran == "day" {
		return "day"
	}
	return "hour"
}

// bucketsLocked returns the bucket map Range selects. Caller must hold at
// least s.mu.RLock.
func (s *Store) bucketsLocked(gran string) map[int64]*Bucket {
	if gran == "day" {
		return s.daily
	}
	return s.hourly
}

// SummaryTotals is one window's worth of aggregated totals, derived from
// every bucket whose Start falls in the requested Range.
type SummaryTotals struct {
	Requests, Errors                 int64
	InTokens, OutTokens, CacheTokens int64
	Credits                          float64
	AvgDurMs                         float64
	P95ApproxMs                      float64 // named "Approx" deliberately: linear interpolation over 8 histogram bands, not an exact percentile
	StreamRequests                   int64
	ThinkingRequests                 int64
	ToolCallRequests                 int64
	SourceUpstream                   int64 // InTokens source breakdown, for the dashboard's "est." badge
	SourceContextPct                 int64
	SourceEstimated                  int64
}

// SummaryResult pairs the requested window's totals with the immediately
// preceding, equal-length window, so the UI can show a delta ("+12% vs
// previous 7 days") without a second round trip.
type SummaryResult struct {
	Current  SummaryTotals
	Previous SummaryTotals
}

// Summary aggregates every bucket in rg, plus the equal-length window
// immediately preceding it (Previous), for delta display.
func (s *Store) Summary(rg Range) SummaryResult {
	current := s.aggregateRange(rg)

	span := rg.To - rg.From
	prevRg := Range{From: rg.From - span - 1, To: rg.From - 1, Gran: rg.Gran}
	previous := s.aggregateRange(prevRg)

	return SummaryResult{Current: current, Previous: previous}
}

func (s *Store) aggregateRange(rg Range) SummaryTotals {
	gran := rg.granularity()

	var total Cell
	var hist [8]int32
	var stream, thinking, tools int32
	var src [3]int32

	s.mu.RLock()
	for start, b := range s.bucketsLocked(gran) {
		if start < rg.From || start > rg.To {
			continue
		}
		total.merge(b.Total)
		for i := range hist {
			hist[i] += b.Hist[i]
		}
		stream += b.Stream
		thinking += b.Thinking
		tools += b.Tools
		for i := range src {
			src[i] += b.Src[i]
		}
	}
	s.mu.RUnlock()

	return SummaryTotals{
		Requests:         int64(total.Req),
		Errors:           int64(total.Err),
		InTokens:         total.In,
		OutTokens:        total.Out,
		CacheTokens:      total.Cache,
		Credits:          total.Credits,
		AvgDurMs:         avgDurMs(total),
		P95ApproxMs:      p95ApproxMs(hist, total.Req),
		StreamRequests:   int64(stream),
		ThinkingRequests: int64(thinking),
		ToolCallRequests: int64(tools),
		SourceUpstream:   int64(src[0]),
		SourceContextPct: int64(src[1]),
		SourceEstimated:  int64(src[2]),
	}
}

func avgDurMs(c Cell) float64 {
	if c.Req == 0 {
		return 0
	}
	return float64(c.DurSum) / float64(c.Req)
}

// histLowerMs/histUpperMs are the millisecond boundaries of each of the 8
// histogram bands (see Bucket.Hist's doc comment). The last band is
// open-ended; histUpperMs reuses its lower bound as an honest floor rather
// than fabricating an upper bound to interpolate against.
var histLowerMs = [8]float64{0, 1000, 2000, 5000, 10000, 30000, 60000, 120000}
var histUpperMs = [8]float64{1000, 2000, 5000, 10000, 30000, 60000, 120000, 120000}

// p95ApproxMs estimates the 95th percentile request duration from a combined
// histogram, assuming a uniform distribution within whichever band contains
// the target rank. This is an approximation (hence the field name
// "P95ApproxMs", not "P95Ms") — exact percentiles would require keeping
// every individual duration, which the plan explicitly rejects as wasteful
// (key insight #4).
func p95ApproxMs(hist [8]int32, total int32) float64 {
	if total == 0 {
		return 0
	}
	target := int32(math.Ceil(0.95 * float64(total)))
	if target < 1 {
		target = 1
	}

	var cumulative int32
	for i, count := range hist {
		cumulative += count
		if cumulative < target {
			continue
		}
		if i == len(hist)-1 || count == 0 {
			return histUpperMs[i]
		}
		countBeforeBand := cumulative - count
		posInBand := target - countBeforeBand // 1..count
		frac := float64(posInBand) / float64(count)
		return histLowerMs[i] + frac*(histUpperMs[i]-histLowerMs[i])
	}
	return histUpperMs[len(histUpperMs)-1]
}

// Point is one tick of a TimeSeries: either a real bucket's totals, or a
// zero-filled placeholder for a bucket that never received a record.
type Point struct {
	TS                               int64
	Requests, Errors                 int64
	InTokens, OutTokens, CacheTokens int64
	Credits                          float64
	AvgDurMs                         float64
}

// TimeSeriesResult carries the dense, zero-filled point list plus the
// granularity actually used — which may differ from the Range's requested
// Gran if it was silently downgraded (see TimeSeries's doc comment).
type TimeSeriesResult struct {
	Points      []Point
	Granularity string
	Downgraded  bool // true if "hour" was requested but downgraded to "day"
}

// TimeSeries returns one Point per bucket-sized step from rg.From to rg.To
// inclusive, zero-filling any step with no bucket so the chart never shows a
// false gap. hourlyRetentionDays is the caller's currently configured hourly
// retention (usually config.GetUsageConfig().RetentionHourlyDays): if an
// "hour" granularity request reaches back further than that retention
// window, TimeSeries transparently serves "day" granularity instead and sets
// Downgraded, rather than returning bucket-less gaps for a window the hourly
// store was never going to have.
func (s *Store) TimeSeries(rg Range, hourlyRetentionDays int) TimeSeriesResult {
	gran := rg.granularity()
	downgraded := false

	if gran == "hour" && hourlyRetentionDays > 0 {
		cutoff := hourStart(time.Now().Add(-time.Duration(hourlyRetentionDays) * 24 * time.Hour).Unix())
		if rg.From < cutoff {
			gran = "day"
			downgraded = true
		}
	}

	step := int64(3600)
	align := hourStart
	if gran == "day" {
		step = 86400
		align = dayStart
	}
	from := align(rg.From)
	to := align(rg.To)

	var points []Point
	if to >= from {
		points = make([]Point, 0, (to-from)/step+1)
	}

	s.mu.RLock()
	buckets := s.bucketsLocked(gran)
	for t := from; t <= to; t += step {
		if b, ok := buckets[t]; ok {
			points = append(points, Point{
				TS:          t,
				Requests:    int64(b.Total.Req),
				Errors:      int64(b.Total.Err),
				InTokens:    b.Total.In,
				OutTokens:   b.Total.Out,
				CacheTokens: b.Total.Cache,
				Credits:     b.Total.Credits,
				AvgDurMs:    avgDurMs(b.Total),
			})
		} else {
			points = append(points, Point{TS: t})
		}
	}
	s.mu.RUnlock()

	return TimeSeriesResult{Points: points, Granularity: gran, Downgraded: downgraded}
}

// BreakdownRow is one dimension value's aggregated totals within a Range,
// e.g. one model's request/token/credit totals.
type BreakdownRow struct {
	Key                              string
	Requests, Errors                 int64
	InTokens, OutTokens, CacheTokens int64
	Credits                          float64
	AvgMs                            float64 // DurSum/Requests for this key, 0 when Requests==0; same formula as SummaryTotals.AvgDurMs / Point.AvgDurMs
}

// dimMap returns the breakdown map b holds for dim, or nil for an unknown
// dimension name (Breakdown then simply contributes nothing for that range).
func dimMap(b *Bucket, dim string) map[string]*Cell {
	switch dim {
	case "model":
		return b.ByModel
	case "account":
		return b.ByAccount
	case "apikey":
		return b.ByKey
	case "endpoint":
		return b.ByEndpoint
	case "status":
		return b.ByStatus
	default:
		return nil
	}
}

// Breakdown aggregates dim (one of "model", "account", "apikey", "endpoint",
// "status") across every bucket in rg, sorted by request count descending.
// When there are more than limit distinct keys, the lowest-volume remainder
// is folded into a single "__other__" row rather than truncated away, so
// Sum(rows.Requests) always equals the dimension's true total. limit <= 0
// means "no limit" (return every key).
//
// The fold keeps working in terms of *Cell (which already carries DurSum —
// see addRecord/merge) all the way through sorting and folding, converting to
// the flatter BreakdownRow shape only at the very end. This is what lets the
// folded "__other__" row's AvgMs be the true sum/count of everything it
// absorbed, rather than an approximation reconstructed from already-rounded
// per-key averages.
func (s *Store) Breakdown(rg Range, dim string, limit int) []BreakdownRow {
	gran := rg.granularity()
	agg := make(map[string]*Cell)

	s.mu.RLock()
	for start, b := range s.bucketsLocked(gran) {
		if start < rg.From || start > rg.To {
			continue
		}
		for k, c := range dimMap(b, dim) {
			dst, ok := agg[k]
			if !ok {
				dst = &Cell{}
				agg[k] = dst
			}
			dst.merge(*c)
		}
	}
	s.mu.RUnlock()

	keys := make([]string, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := agg[keys[i]], agg[keys[j]]
		if a.Req != b.Req {
			return a.Req > b.Req
		}
		return keys[i] < keys[j] // stable tie-break for deterministic output
	})

	if limit > 0 && len(keys) > limit {
		other := &Cell{}
		for _, k := range keys[limit:] {
			other.merge(*agg[k])
		}
		keys = keys[:limit]
		if other.Req > 0 || other.Err > 0 {
			agg[otherKey] = other
			keys = append(keys, otherKey)
		}
	}

	rows := make([]BreakdownRow, len(keys))
	for i, k := range keys {
		c := agg[k]
		rows[i] = BreakdownRow{
			Key: k, Requests: int64(c.Req), Errors: int64(c.Err),
			InTokens: c.In, OutTokens: c.Out, CacheTokens: c.Cache, Credits: c.Credits,
			AvgMs: avgDurMs(*c),
		}
	}
	return rows
}
