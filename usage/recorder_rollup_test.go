package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRecorderDefaultAggregatorFeedsInternalRollup verifies that when
// Options.Aggregator is left nil (the production path — proxy.NewHandler
// does not set it), Recorder builds its own rollup Store and Rollup()
// exposes live aggregates without any extra wiring.
func TestRecorderDefaultAggregatorFeedsInternalRollup(t *testing.T) {
	dir := t.TempDir()
	r := New(Options{Dir: dir, Enabled: true, FlushInterval: time.Hour})
	if r == nil {
		t.Fatal("expected non-nil Recorder")
	}
	if r.Rollup() == nil {
		t.Fatal("expected a non-nil internal rollup Store when no external Aggregator is supplied")
	}

	ts := time.Now().UTC().Unix()
	r.Record(mkRecord(ts, "m"))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}

	rg := Range{From: hourStart(ts), To: hourStart(ts), Gran: "hour"}
	if got := r.Rollup().Summary(rg).Current.Requests; got != 1 {
		t.Fatalf("expected the recorded request to reach the internal rollup, got %d requests", got)
	}

	if _, err := os.Stat(filepath.Join(dir, rollupFileName)); err != nil {
		t.Fatalf("expected Close to persist rollups.json, stat err: %v", err)
	}
}

// TestRecorderExternalAggregatorIsNotOverridden guards the design invariant
// phase 01's tests depend on: an explicitly supplied Options.Aggregator must
// still be the one and only thing append() feeds — Recorder must not also
// wire in its own rollup Store on top of it.
func TestRecorderExternalAggregatorIsNotOverridden(t *testing.T) {
	dir := t.TempDir()
	agg := newBlockingAggregator()
	close(agg.unblock) // don't actually block for this test

	r := New(Options{Dir: dir, Enabled: true, FlushInterval: time.Hour, Aggregator: agg})
	if r == nil {
		t.Fatal("expected non-nil Recorder")
	}
	if r.Rollup() != nil {
		t.Fatal("expected Rollup() to be nil when an external Aggregator was supplied")
	}

	r.Record(mkRecord(time.Now().Unix(), "m"))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}

	select {
	case rec := <-agg.added:
		if rec.Model != "m" {
			t.Fatalf("unexpected record reached the external aggregator: %+v", rec)
		}
	default:
		t.Fatal("expected the external aggregator to have received the record")
	}
}

// TestRecorderRunRetentionPurgesRawAndPrunesRollup exercises the retention
// pass directly (rather than waiting a real hour for the ticker) to verify
// Recorder wires Store.Prune and store.PurgeBefore correctly end to end.
func TestRecorderRunRetentionPurgesRawAndPrunesRollup(t *testing.T) {
	dir := t.TempDir()
	r := New(Options{Dir: dir, Enabled: true, FlushInterval: time.Hour, RawRetentionDays: 7, HourlyRetentionDays: 7, DailyRetentionDays: 90})
	if r == nil {
		t.Fatal("expected non-nil Recorder")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Close(ctx)
	})

	// A stale raw day file that PurgeBefore should remove.
	stalePath := writeDayFile(t, dir, "2000-01-01")

	// A stale rollup bucket that Prune should remove, injected directly
	// (under the store's own lock, to stay race-detector-clean even though
	// the writer goroutine is idle at this point) since Add/Prune are
	// otherwise exclusively the writer goroutine's job.
	staleStart := hourStart(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Unix())
	r.rollup.mu.Lock()
	r.rollup.hourly[staleStart] = &Bucket{Start: staleStart}
	r.rollup.mu.Unlock()

	r.runRetention()

	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Errorf("expected stale raw file to be purged, stat err=%v", err)
	}
	r.rollup.mu.RLock()
	_, ok := r.rollup.hourly[staleStart]
	r.rollup.mu.RUnlock()
	if ok {
		t.Error("expected stale rollup bucket to be pruned")
	}
}
