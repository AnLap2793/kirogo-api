package usage

import (
	"testing"
	"time"
)

// TestTimeSeriesZeroFillsIdleWindow is the plan's explicit success
// criterion: TimeSeries over an idle window returns dense zero points, not
// an empty array.
func TestTimeSeriesZeroFillsIdleWindow(t *testing.T) {
	s := NewStore(0)
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(5 * time.Hour)

	// hourlyRetentionDays: 0 disables the downgrade check (tested
	// separately below) so this test is only about zero-filling, not
	// interacting with "how old is `from` relative to the real wall clock".
	result := s.TimeSeries(Range{From: from.Unix(), To: to.Unix(), Gran: "hour"}, 0)

	if len(result.Points) != 6 {
		t.Fatalf("expected 6 dense hourly points (0..5h inclusive), got %d", len(result.Points))
	}
	for i, p := range result.Points {
		want := from.Add(time.Duration(i) * time.Hour).Unix()
		if p.TS != want {
			t.Fatalf("point %d: ts=%d want=%d", i, p.TS, want)
		}
		if p.Requests != 0 || p.Errors != 0 {
			t.Fatalf("point %d: expected zero-filled, got %+v", i, p)
		}
	}
	if result.Granularity != "hour" || result.Downgraded {
		t.Fatalf("expected hour granularity, not downgraded, got %+v", result)
	}
}

// TestTimeSeriesReflectsRealBucketsAmongZeroFill checks that a populated
// bucket in the middle of an otherwise idle window is reported correctly
// alongside its zero-filled neighbors.
func TestTimeSeriesReflectsRealBucketsAmongZeroFill(t *testing.T) {
	s := NewStore(0)
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	populated := from.Add(2 * time.Hour)
	s.Add(mkRecord(populated.Unix(), "m"))

	result := s.TimeSeries(Range{From: from.Unix(), To: from.Add(4 * time.Hour).Unix(), Gran: "hour"}, 0)
	if len(result.Points) != 5 {
		t.Fatalf("expected 5 points, got %d", len(result.Points))
	}
	for i, p := range result.Points {
		if i == 2 {
			if p.Requests != 1 {
				t.Fatalf("expected populated bucket at index 2 to have 1 request, got %+v", p)
			}
			continue
		}
		if p.Requests != 0 {
			t.Fatalf("expected zero-filled point at index %d, got %+v", i, p)
		}
	}
}

// TestTimeSeriesDowngradesGranularityBeyondHourlyRetention is the plan's risk
// mitigation: requesting "hour" granularity for a window older than the
// configured hourly retention silently serves "day" instead and flags it.
func TestTimeSeriesDowngradesGranularityBeyondHourlyRetention(t *testing.T) {
	s := NewStore(0)
	now := time.Now().UTC()
	from := now.Add(-10 * 24 * time.Hour) // older than a 7-day hourly retention

	result := s.TimeSeries(Range{From: from.Unix(), To: now.Unix(), Gran: "hour"}, 7)
	if result.Granularity != "day" || !result.Downgraded {
		t.Fatalf("expected downgrade to day granularity, got %+v", result)
	}
}

// TestTimeSeriesDoesNotDowngradeWithinHourlyRetention is the companion case:
// a window fully inside the configured hourly retention must not downgrade.
func TestTimeSeriesDoesNotDowngradeWithinHourlyRetention(t *testing.T) {
	s := NewStore(0)
	now := time.Now().UTC()
	from := now.Add(-2 * 24 * time.Hour)

	result := s.TimeSeries(Range{From: from.Unix(), To: now.Unix(), Gran: "hour"}, 7)
	if result.Granularity != "hour" || result.Downgraded {
		t.Fatalf("expected no downgrade, got %+v", result)
	}
}

// TestBreakdownSortedDescendingAndFoldsRemainderIntoOther is the plan's
// explicit shape: Breakdown returns rows sorted by request count descending,
// truncated to limit, with the remainder folded into "__other__" (never
// silently dropped).
func TestBreakdownSortedDescendingAndFoldsRemainderIntoOther(t *testing.T) {
	s := NewStore(0)
	ts := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()
	counts := map[string]int{"gpt-4": 10, "claude": 7, "gemini": 3, "llama": 1}
	for model, n := range counts {
		for i := 0; i < n; i++ {
			s.Add(mkRecord(ts, model))
		}
	}

	rows := s.Breakdown(Range{From: ts, To: ts, Gran: "hour"}, "model", 2)
	if len(rows) != 3 {
		t.Fatalf("expected top 2 + __other__ = 3 rows, got %d: %+v", len(rows), rows)
	}
	if rows[0].Key != "gpt-4" || rows[0].Requests != 10 {
		t.Fatalf("expected gpt-4 first with 10 requests, got %+v", rows[0])
	}
	if rows[1].Key != "claude" || rows[1].Requests != 7 {
		t.Fatalf("expected claude second with 7 requests, got %+v", rows[1])
	}
	if rows[2].Key != otherKey || rows[2].Requests != 4 {
		t.Fatalf("expected __other__ absorbing gemini+llama=4 requests, got %+v", rows[2])
	}

	var sum int64
	for _, r := range rows {
		sum += r.Requests
	}
	if sum != 21 {
		t.Fatalf("expected folding to preserve the true total of 21, got %d", sum)
	}
}

// TestBreakdownExposesAvgMsIncludingOtherFold verifies BreakdownRow.AvgMs is
// sum(DurMs)/Requests for both a real dimension key and the folded
// "__other__" remainder row (the true sum/count of everything absorbed, not
// an approximation reconstructed from already-rounded per-key averages).
func TestBreakdownExposesAvgMsIncludingOtherFold(t *testing.T) {
	s := NewStore(0)
	ts := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()

	addWithDur := func(model string, durMs int32) {
		r := mkRecord(ts, model)
		r.DurMs = durMs
		s.Add(r)
	}
	addWithDur("gpt-4", 100)
	addWithDur("gpt-4", 300)  // gpt-4 avg = (100+300)/2 = 200
	addWithDur("claude", 50)  // folded into __other__
	addWithDur("gemini", 150) // __other__ avg = (50+150)/2 = 100

	rows := s.Breakdown(Range{From: ts, To: ts, Gran: "hour"}, "model", 1)
	if len(rows) != 2 {
		t.Fatalf("expected top 1 + __other__ = 2 rows, got %d: %+v", len(rows), rows)
	}
	if rows[0].Key != "gpt-4" || rows[0].AvgMs != 200 {
		t.Fatalf("expected gpt-4 AvgMs=200, got %+v", rows[0])
	}
	if rows[1].Key != otherKey || rows[1].AvgMs != 100 {
		t.Fatalf("expected __other__ AvgMs=100 (avg of folded claude+gemini), got %+v", rows[1])
	}
}

// TestBreakdownUnknownDimensionReturnsEmpty guards against a typo'd
// dimension name silently returning garbage instead of an empty result.
func TestBreakdownUnknownDimensionReturnsEmpty(t *testing.T) {
	s := NewStore(0)
	ts := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()
	s.Add(mkRecord(ts, "m"))

	rows := s.Breakdown(Range{From: ts, To: ts, Gran: "hour"}, "not-a-real-dimension", 10)
	if len(rows) != 0 {
		t.Fatalf("expected no rows for an unknown dimension, got %+v", rows)
	}
}

// TestSummaryComputesPreviousPeriodTotals is the plan's explicit
// requirement: Summary returns previous-period totals (same window shifted
// back) alongside the current window's.
func TestSummaryComputesPreviousPeriodTotals(t *testing.T) {
	s := NewStore(0)
	hourA := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()
	hourB := hourA + 3600

	recA := mkRecord(hourA, "m")
	recA.InTokens = 5
	recB := mkRecord(hourB, "m")
	recB.InTokens = 9
	s.Add(recA)
	s.Add(recB)

	// Current window covers exactly hourB's bucket; previous should then
	// resolve to exactly hourA's bucket (an adjacent, equal-length window).
	result := s.Summary(Range{From: hourB, To: hourB + 3599, Gran: "hour"})

	if result.Current.Requests != 1 || result.Current.InTokens != 9 {
		t.Fatalf("expected current window = hourB's record, got %+v", result.Current)
	}
	if result.Previous.Requests != 1 || result.Previous.InTokens != 5 {
		t.Fatalf("expected previous window = hourA's record, got %+v", result.Previous)
	}
}

// TestP95ApproxMsIsMonotonicWithSlowerRequests sanity-checks the histogram
// interpolation: shifting probability mass into slower bands must not
// decrease the derived p95, and it must fall within the containing band's
// bounds.
func TestP95ApproxMsIsMonotonicWithSlowerRequests(t *testing.T) {
	fast := [8]int32{100, 0, 0, 0, 0, 0, 0, 0}
	if got := p95ApproxMs(fast, 100); got < 0 || got > 1000 {
		t.Fatalf("expected p95 within the <1s band, got %v", got)
	}

	mixed := [8]int32{50, 0, 0, 0, 0, 0, 0, 50}
	got := p95ApproxMs(mixed, 100)
	if got < histLowerMs[7] {
		t.Fatalf("expected p95 to land in or above the open-ended >120s band, got %v", got)
	}
}

func TestP95ApproxMsZeroTotalReturnsZero(t *testing.T) {
	if got := p95ApproxMs([8]int32{}, 0); got != 0 {
		t.Fatalf("expected 0 for an empty histogram, got %v", got)
	}
}
