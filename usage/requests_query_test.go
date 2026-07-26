package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRequestsNewestFirstRespectsOffsetAndLimit is the plan's explicit
// success criterion: Requests returns newest-first and respects
// offset/limit.
func TestRequestsNewestFirstRespectsOffsetAndLimit(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, 0)
	t.Cleanup(func() { _ = s.Close() })

	base := time.Now().UTC().Unix()
	const n = 10
	for i := 0; i < n; i++ {
		if err := s.Append(mkRecord(base+int64(i), "m")); err != nil {
			t.Fatalf("append #%d: %v", i, err)
		}
	}
	if err := s.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	rows, total, err := s.Requests(Filter{}, 3, 0)
	if err != nil {
		t.Fatalf("requests: %v", err)
	}
	if total != n {
		t.Fatalf("expected matchedTotal=%d, got %d", n, total)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(rows))
	}
	wantTS := []int64{base + 9, base + 8, base + 7}
	for i, want := range wantTS {
		if rows[i].TS != want {
			t.Fatalf("row %d: ts=%d want=%d (newest-first)", i, rows[i].TS, want)
		}
	}

	// Next page.
	rows2, total2, err := s.Requests(Filter{}, 3, 3)
	if err != nil {
		t.Fatalf("requests page 2: %v", err)
	}
	if total2 != n {
		t.Fatalf("expected matchedTotal=%d on page 2, got %d", n, total2)
	}
	wantTS2 := []int64{base + 6, base + 5, base + 4}
	for i, want := range wantTS2 {
		if rows2[i].TS != want {
			t.Fatalf("page2 row %d: ts=%d want=%d", i, rows2[i].TS, want)
		}
	}
}

// TestRequestsSkipsCorruptedLineWithoutAborting is the plan's explicit
// success criterion: Requests skips a deliberately corrupted line rather
// than erroring the whole scan.
func TestRequestsSkipsCorruptedLineWithoutAborting(t *testing.T) {
	dir := t.TempDir()
	day := time.Now().UTC().Format("2006-01-02")
	path := filepath.Join(dir, "requests-"+day+".jsonl")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	rec1, _ := json.Marshal(mkRecord(1, "m"))
	rec2, _ := json.Marshal(mkRecord(2, "m"))
	content := string(rec1) + "\n" + "{not valid json at all" + "\n" + string(rec2) + "\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("write: %v", err)
	}

	s := &store{dir: dir}
	rows, total, err := s.Requests(Filter{}, 10, 0)
	if err != nil {
		t.Fatalf("requests: %v", err)
	}
	if total != 2 {
		t.Fatalf("expected the corrupted line to be skipped (2 valid matches), got total=%d rows=%+v", total, rows)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
}

// TestRequestsFiltersByModelAndEndpoint verifies Filter's exact-match fields
// actually narrow results.
func TestRequestsFiltersByModelAndEndpoint(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, 0)
	t.Cleanup(func() { _ = s.Close() })

	base := time.Now().UTC().Unix()
	a := mkRecord(base, "model-a")
	a.Endpoint = EndpointMessages
	b := mkRecord(base+1, "model-b")
	b.Endpoint = EndpointChat
	if err := s.Append(a); err != nil {
		t.Fatalf("append a: %v", err)
	}
	if err := s.Append(b); err != nil {
		t.Fatalf("append b: %v", err)
	}
	if err := s.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	rows, total, err := s.Requests(Filter{Model: "model-a"}, 10, 0)
	if err != nil {
		t.Fatalf("requests: %v", err)
	}
	if total != 1 || len(rows) != 1 || rows[0].Model != "model-a" {
		t.Fatalf("expected exactly 1 model-a match, got total=%d rows=%+v", total, rows)
	}

	rows, total, err = s.Requests(Filter{Endpoint: EndpointChat}, 10, 0)
	if err != nil {
		t.Fatalf("requests: %v", err)
	}
	if total != 1 || len(rows) != 1 || rows[0].Endpoint != EndpointChat {
		t.Fatalf("expected exactly 1 chat-endpoint match, got total=%d rows=%+v", total, rows)
	}
}

// TestRequestsErrOnlyFilter verifies the ErrOnly flag excludes successes.
func TestRequestsErrOnlyFilter(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, 0)
	t.Cleanup(func() { _ = s.Close() })

	base := time.Now().UTC().Unix()
	ok := mkRecord(base, "m")
	fail := mkRecord(base+1, "m")
	fail.ErrClass = ErrClassUpstream
	fail.Status = 500
	if err := s.Append(ok); err != nil {
		t.Fatalf("append ok: %v", err)
	}
	if err := s.Append(fail); err != nil {
		t.Fatalf("append fail: %v", err)
	}
	if err := s.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	rows, total, err := s.Requests(Filter{ErrOnly: true}, 10, 0)
	if err != nil {
		t.Fatalf("requests: %v", err)
	}
	if total != 1 || len(rows) != 1 || rows[0].ErrClass != ErrClassUpstream {
		t.Fatalf("expected exactly 1 failure match, got total=%d rows=%+v", total, rows)
	}
}

// TestRequestsFiltersByMinDurationMs verifies MinDurationMs narrows results
// at the store's own scan (exact matchedTotal, not a post-process
// approximation applied over an already-paginated slice).
func TestRequestsFiltersByMinDurationMs(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, 0)
	t.Cleanup(func() { _ = s.Close() })

	base := time.Now().UTC().Unix()
	fast := mkRecord(base, "m")
	fast.DurMs = 50
	slow := mkRecord(base+1, "m")
	slow.DurMs = 5000
	if err := s.Append(fast); err != nil {
		t.Fatalf("append fast: %v", err)
	}
	if err := s.Append(slow); err != nil {
		t.Fatalf("append slow: %v", err)
	}
	if err := s.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	rows, total, err := s.Requests(Filter{MinDurationMs: 1000}, 10, 0)
	if err != nil {
		t.Fatalf("requests: %v", err)
	}
	if total != 1 || len(rows) != 1 || rows[0].DurMs != 5000 {
		t.Fatalf("expected exactly 1 slow match (total and rows both exact), got total=%d rows=%+v", total, rows)
	}
}

// TestRequestsEmptyDirReturnsEmptyResult ensures a directory with no raw
// files at all (nothing recorded yet) is handled gracefully.
func TestRequestsEmptyDirReturnsEmptyResult(t *testing.T) {
	s := &store{dir: t.TempDir()}
	rows, total, err := s.Requests(Filter{}, 10, 0)
	if err != nil {
		t.Fatalf("requests: %v", err)
	}
	if total != 0 || len(rows) != 0 {
		t.Fatalf("expected empty result, got total=%d rows=%+v", total, rows)
	}
}
