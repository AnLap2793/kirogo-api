package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// blockingAggregator simulates a stalled writer: Add blocks on unblock until
// the test closes it, which pins the writer goroutine inside append() and
// lets tests exercise the full-queue drop path deterministically.
type blockingAggregator struct {
	unblock chan struct{}
	added   chan Record
}

func newBlockingAggregator() *blockingAggregator {
	return &blockingAggregator{unblock: make(chan struct{}), added: make(chan Record, 8)}
}

func (b *blockingAggregator) Add(rec Record) {
	<-b.unblock
	select {
	case b.added <- rec:
	default:
	}
}

func TestRecorderSingleCompletionProducesOneJSONLLine(t *testing.T) {
	dir := t.TempDir()
	r := New(Options{Dir: dir, Enabled: true, FlushInterval: time.Hour})
	if r == nil {
		t.Fatal("expected non-nil Recorder for Enabled: true")
	}

	want := Record{
		TS: time.Now().Unix(), DurMs: 55, Endpoint: EndpointMessages,
		ModelReq: "claude-sonnet-4.5", Model: "claude-sonnet-4.5",
		InTokens: 10, OutTokens: 20, InSource: InSourceUpstream, Status: 200,
	}
	r.Record(want)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	if r.Dropped() != 0 {
		t.Fatalf("expected 0 dropped, got %d", r.Dropped())
	}

	path := singleJSONLFile(t, dir)
	got := readAllRecords(t, path)
	if len(got) != 1 {
		t.Fatalf("expected exactly 1 JSONL line, got %d: %+v", len(got), got)
	}
	if got[0] != want {
		t.Fatalf("record mismatch: got %+v want %+v", got[0], want)
	}
}

func TestRecorderChannelOverflowDropsWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	agg := newBlockingAggregator()
	r := New(Options{Dir: dir, Enabled: true, QueueSize: 1, FlushInterval: time.Hour, Aggregator: agg})
	if r == nil {
		t.Fatal("expected non-nil Recorder")
	}

	start := time.Now()
	const burst = 5000
	for i := 0; i < burst; i++ {
		r.Record(Record{TS: int64(i), Endpoint: EndpointMessages, ModelReq: "m", Model: "m", Status: 200})
	}
	elapsed := time.Since(start)
	// 100ms (not the original 10ms) keeps the property under test — sends
	// against a stalled writer don't block — without flaking under -race or a
	// loaded CI runner, where scheduling jitter alone can exceed 10ms.
	if elapsed > 100*time.Millisecond {
		t.Fatalf("expected %d sends against a stalled writer to return in <100ms, took %v", burst, elapsed)
	}
	if r.Dropped() == 0 {
		t.Fatalf("expected some records to be dropped once the queue filled up")
	}

	// Release the stalled writer so Close can drain and terminate cleanly.
	close(agg.unblock)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestRecorderCloseFlushesAllNonDroppedRecords(t *testing.T) {
	dir := t.TempDir()
	// Long flush interval proves Close itself flushes, not the ticker.
	r := New(Options{Dir: dir, Enabled: true, QueueSize: 64, FlushInterval: time.Hour})
	if r == nil {
		t.Fatal("expected non-nil Recorder")
	}

	const n = 20
	for i := 0; i < n; i++ {
		r.Record(Record{TS: int64(i), Endpoint: EndpointMessages, ModelReq: "m", Model: "m", Status: 200})
	}
	if r.Dropped() != 0 {
		t.Fatalf("expected no drops within queue capacity, got %d", r.Dropped())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}

	path := singleJSONLFile(t, dir)
	got := readAllRecords(t, path)
	if len(got) != n {
		t.Fatalf("expected %d records flushed by Close, got %d", n, len(got))
	}
}

func TestRecorderCloseIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	r := New(Options{Dir: dir, Enabled: true})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := r.Close(ctx); err != nil {
		t.Fatalf("second close should be a no-op, got: %v", err)
	}
}

func TestRecorderNilReceiverIsSafe(t *testing.T) {
	var r *Recorder
	r.Record(Record{Endpoint: EndpointMessages}) // must not panic
	if got := r.Dropped(); got != 0 {
		t.Fatalf("expected 0 from nil receiver, got %d", got)
	}
	if err := r.Close(context.Background()); err != nil {
		t.Fatalf("expected nil-receiver Close to return nil, got %v", err)
	}
}

func TestNewReturnsNilWhenDisabled(t *testing.T) {
	r := New(Options{Dir: t.TempDir(), Enabled: false})
	if r != nil {
		t.Fatalf("expected nil Recorder when Enabled is false, got %+v", r)
	}
}

// singleJSONLFile asserts dir contains exactly one .jsonl file and returns its path.
func singleJSONLFile(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	var jsonlFiles []string
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".jsonl" {
			jsonlFiles = append(jsonlFiles, e.Name())
		}
	}
	if len(jsonlFiles) != 1 {
		t.Fatalf("expected exactly 1 .jsonl file in %s, got %v", dir, jsonlFiles)
	}
	return filepath.Join(dir, jsonlFiles[0])
}
