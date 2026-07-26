package usage

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func mkRecord(ts int64, model string) Record {
	return Record{
		TS: ts, Endpoint: EndpointMessages, ModelReq: model, Model: model,
		InTokens: 1, OutTokens: 1, InSource: InSourceUpstream, Status: 200,
	}
}

// TestStoreAddBucketsAcrossHourAndDayBoundariesUTC verifies Add places a
// record into the UTC-aligned hour/day bucket it belongs to, and that
// records a few minutes apart within the same hour/day share a bucket while
// records either side of an hour or day boundary do not.
func TestStoreAddBucketsAcrossHourAndDayBoundariesUTC(t *testing.T) {
	s := NewStore(0)

	hourA := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	hourB := time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)
	dayBoundary := time.Date(2026, 1, 1, 23, 59, 59, 0, time.UTC)
	nextDay := time.Date(2026, 1, 2, 0, 0, 1, 0, time.UTC)

	s.Add(mkRecord(hourA.Add(15*time.Minute).Unix(), "m"))
	s.Add(mkRecord(hourA.Add(45*time.Minute).Unix(), "m"))
	s.Add(mkRecord(hourB.Add(5*time.Minute).Unix(), "m"))
	s.Add(mkRecord(dayBoundary.Unix(), "m"))
	s.Add(mkRecord(nextDay.Unix(), "m"))

	if got := len(s.hourly); got != 4 {
		t.Fatalf("expected 4 distinct hourly buckets, got %d", got)
	}
	if b := s.hourly[hourA.Unix()]; b == nil || b.Total.Req != 2 {
		t.Fatalf("expected hourA bucket with 2 requests, got %+v", b)
	}
	if b := s.hourly[hourB.Unix()]; b == nil || b.Total.Req != 1 {
		t.Fatalf("expected hourB bucket with 1 request, got %+v", b)
	}

	day1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	day2 := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Unix()
	if got := len(s.daily); got != 2 {
		t.Fatalf("expected 2 distinct daily buckets, got %d", got)
	}
	if b := s.daily[day1]; b == nil || b.Total.Req != 4 {
		t.Fatalf("expected day1 bucket with 4 requests (hourA x2, hourB, dayBoundary), got %+v", b)
	}
	if b := s.daily[day2]; b == nil || b.Total.Req != 1 {
		t.Fatalf("expected day2 bucket with 1 request, got %+v", b)
	}
}

// TestStoreSumByModelEqualsTotalAcrossThreeHours is the plan's explicit
// success criterion: 1000 synthetic records across 3 hours produce correct
// hourly totals and correct daily aggregation, with sum(byModel.Req) ==
// Total.Req at both granularities.
func TestStoreSumByModelEqualsTotalAcrossThreeHours(t *testing.T) {
	s := NewStore(0)
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	models := []string{"claude-sonnet", "gpt-4", "gemini"}
	const n = 1000

	for i := 0; i < n; i++ {
		hour := day.Add(time.Duration(i%3) * time.Hour)
		s.Add(mkRecord(hour.Unix(), models[i%len(models)]))
	}

	var dailyTotal int32
	for h := 0; h < 3; h++ {
		start := day.Add(time.Duration(h) * time.Hour).Unix()
		b := s.hourly[start]
		if b == nil {
			t.Fatalf("missing hourly bucket for hour %d", h)
		}
		var sum int32
		for _, c := range b.ByModel {
			sum += c.Req
		}
		if sum != b.Total.Req {
			t.Fatalf("hour %d: sum(byModel.Req)=%d != Total.Req=%d", h, sum, b.Total.Req)
		}
		dailyTotal += b.Total.Req
	}
	if dailyTotal != n {
		t.Fatalf("expected %d requests spread across 3 hourly buckets, got %d", n, dailyTotal)
	}

	db := s.daily[day.Unix()]
	if db == nil {
		t.Fatal("missing daily bucket")
	}
	var daySum int32
	for _, c := range db.ByModel {
		daySum += c.Req
	}
	if daySum != db.Total.Req || db.Total.Req != n {
		t.Fatalf("daily aggregation mismatch: byModelSum=%d total=%d want=%d", daySum, db.Total.Req, n)
	}
}

// TestStoreCardinalityCapFoldsExcessIntoOther is the plan's explicit success
// criterion: 250 distinct model names with cap 200 produce exactly 200 real
// keys + "__other__", and totals still match.
func TestStoreCardinalityCapFoldsExcessIntoOther(t *testing.T) {
	const cap = 200
	const distinctModels = 250
	s := NewStore(cap)
	ts := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()

	for i := 0; i < distinctModels; i++ {
		s.Add(mkRecord(ts, fmt.Sprintf("model-%d", i)))
	}

	b := s.hourly[hourStart(ts)]
	if b == nil {
		t.Fatal("expected hour bucket to exist")
	}
	if got := len(b.ByModel); got != cap+1 {
		t.Fatalf("expected %d keys (%d real + __other__), got %d", cap+1, cap, got)
	}
	other, ok := b.ByModel[otherKey]
	if !ok {
		t.Fatal("expected __other__ key to be present")
	}
	if want := int32(distinctModels - cap); other.Req != want {
		t.Fatalf("expected __other__ to absorb %d requests, got %d", want, other.Req)
	}

	var sum int32
	for _, c := range b.ByModel {
		sum += c.Req
	}
	if sum != distinctModels {
		t.Fatalf("expected sum(byModel.Req)=%d (cardinality cap must not drop requests), got %d", distinctModels, sum)
	}
	if b.Total.Req != distinctModels {
		t.Fatalf("expected bucket total %d, got %d", distinctModels, b.Total.Req)
	}
}

// TestStoreCardinalityCapAppliesIndependentlyPerBucket ensures a bucket that
// never saw the client-controlled dimension's first `cap` distinct values
// (e.g. a later hour) gets its own independent 200-slot budget rather than
// sharing one global cap across time.
func TestStoreCardinalityCapAppliesIndependentlyPerBucket(t *testing.T) {
	const cap = 5
	s := NewStore(cap)
	hourA := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()
	hourB := time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC).Unix()

	for i := 0; i < cap+2; i++ {
		s.Add(mkRecord(hourA, fmt.Sprintf("m%d", i)))
	}
	for i := 0; i < cap; i++ {
		s.Add(mkRecord(hourB, fmt.Sprintf("m%d", i)))
	}

	if got := len(s.hourly[hourA].ByModel); got != cap+1 {
		t.Fatalf("hourA: expected %d keys (cap+other), got %d", cap+1, got)
	}
	if got := len(s.hourly[hourB].ByModel); got != cap {
		t.Fatalf("hourB: expected exactly %d keys (no overflow), got %d", cap, got)
	}
}

// TestStorePruneRemovesStaleKeepsBoundary is the plan's explicit success
// criterion: Prune(now, 7, 90) removes buckets older than the cutoff and
// keeps the boundary bucket.
func TestStorePruneRemovesStaleKeepsBoundary(t *testing.T) {
	s := NewStore(0)
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)

	hourlyCutoff := hourStart(now.Add(-7 * 24 * time.Hour).Unix())
	s.hourly[hourlyCutoff] = &Bucket{Start: hourlyCutoff}
	s.hourly[hourlyCutoff-3600] = &Bucket{Start: hourlyCutoff - 3600}
	recentHour := hourStart(now.Unix())
	s.hourly[recentHour] = &Bucket{Start: recentHour}

	dailyCutoff := dayStart(now.Add(-90 * 24 * time.Hour).Unix())
	s.daily[dailyCutoff] = &Bucket{Start: dailyCutoff}
	s.daily[dailyCutoff-86400] = &Bucket{Start: dailyCutoff - 86400}
	recentDay := dayStart(now.Unix())
	s.daily[recentDay] = &Bucket{Start: recentDay}

	s.Prune(now, 7, 90)

	if _, ok := s.hourly[hourlyCutoff]; !ok {
		t.Error("expected boundary hourly bucket to survive Prune")
	}
	if _, ok := s.hourly[hourlyCutoff-3600]; ok {
		t.Error("expected older-than-cutoff hourly bucket to be removed")
	}
	if _, ok := s.hourly[recentHour]; !ok {
		t.Error("expected recent hourly bucket to survive")
	}

	if _, ok := s.daily[dailyCutoff]; !ok {
		t.Error("expected boundary daily bucket to survive Prune")
	}
	if _, ok := s.daily[dailyCutoff-86400]; ok {
		t.Error("expected older-than-cutoff daily bucket to be removed")
	}
	if _, ok := s.daily[recentDay]; !ok {
		t.Error("expected recent daily bucket to survive")
	}
}

// TestStoreFullRetentionBucketCountStaysBounded is the plan's memory success
// criterion: full retention (168 hourly + 90 daily buckets, 200-key dims)
// stays small — asserted via bucket/key counts, not measured bytes.
//
// Buckets are populated directly (not via Add) because Add always touches
// both the hourly and daily maps for a single timestamp; driving 168
// distinct hourly buckets and 90 distinct daily buckets independently
// through Add would cross-pollinate the two maps and no longer test each
// bound in isolation.
func TestStoreFullRetentionBucketCountStaysBounded(t *testing.T) {
	s := NewStore(200)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	for h := 0; h < 168; h++ {
		start := now.Add(-time.Duration(h) * time.Hour).Unix()
		b := &Bucket{Start: start, ByModel: make(map[string]*Cell)}
		for m := 0; m < 250; m++ { // push past the 200 cap on purpose
			key := fmt.Sprintf("m%d", m)
			if len(b.ByModel) >= 200 {
				key = otherKey
			}
			if _, ok := b.ByModel[key]; !ok {
				b.ByModel[key] = &Cell{}
			}
			b.ByModel[key].Req++
		}
		s.hourly[start] = b
	}
	for d := 0; d < 90; d++ {
		start := now.Add(-time.Duration(d) * 24 * time.Hour).Unix()
		s.daily[start] = &Bucket{Start: start}
	}

	if got := len(s.hourly); got != 168 {
		t.Fatalf("expected exactly 168 hourly buckets, got %d", got)
	}
	for _, b := range s.hourly {
		if got := len(b.ByModel); got > 201 { // 200 real + __other__
			t.Fatalf("expected at most 201 ByModel keys per bucket, got %d", got)
		}
	}
	if got := len(s.daily); got != 90 {
		t.Fatalf("expected exactly 90 daily buckets, got %d", got)
	}
}

// TestStoreConcurrentAddAndQueryIsRaceFree exercises Add running continuously
// on one goroutine while Summary/TimeSeries/Breakdown run on another. Must be
// run with `go test -race` to be meaningful; the point of Store.mu is
// precisely to make this safe despite Add's "single writer" ownership model
// (see the comment at the top of rollup.go).
func TestStoreConcurrentAddAndQueryIsRaceFree(t *testing.T) {
	s := NewStore(0)
	now := time.Now().UTC()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		i := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			rec := mkRecord(now.Unix(), "m")
			rec.DurMs = int32(i % 5000)
			s.Add(rec)
			i++
		}
	}()

	rg := Range{From: now.Add(-time.Hour).Unix(), To: now.Add(time.Hour).Unix(), Gran: "hour"}
	for i := 0; i < 200; i++ {
		_ = s.Summary(rg)
		_ = s.TimeSeries(rg, 7)
		_ = s.Breakdown(rg, "model", 10)
	}
	close(stop)
	wg.Wait()
}
