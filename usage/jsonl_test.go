package usage

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreAppendAndReadBack(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, 0)
	t.Cleanup(func() { _ = s.Close() })

	want := []Record{
		{TS: 1, Endpoint: EndpointMessages, ModelReq: "m1", Model: "m1", InTokens: 1, OutTokens: 2, InSource: InSourceUpstream, Status: 200},
		{TS: 2, Endpoint: EndpointChat, ModelReq: "m2", Model: "m2", InTokens: 3, OutTokens: 4, InSource: InSourceEstimated, Status: 200},
	}
	for _, rec := range want {
		if err := s.Append(rec); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	got := readAllRecords(t, s.currentPath())
	if len(got) != len(want) {
		t.Fatalf("expected %d lines, got %d: %+v", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("record %d mismatch: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestStoreByteCapStopsAppendWithoutError(t *testing.T) {
	dir := t.TempDir()
	// A single marshaled Record is well over 10 bytes, so this cap allows at
	// most one record through before capping.
	s := newStore(dir, 10)
	t.Cleanup(func() { _ = s.Close() })

	for i := 0; i < 50; i++ {
		if err := s.Append(Record{TS: int64(i), Endpoint: EndpointMessages, ModelReq: "m", Model: "m", Status: 200}); err != nil {
			t.Fatalf("append #%d returned error instead of silently capping: %v", i, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	info, err := os.Stat(s.currentPath())
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	// Bounded: at most a couple records got through before the cap engaged,
	// nowhere near the 50 attempted.
	if info.Size() > 200 {
		t.Fatalf("expected file size to stay bounded by the byte cap, got %d bytes", info.Size())
	}
}

// TestStoreRollLogicRecoversWithoutDataLoss exercises the day-roll branch in
// Append (there's no injectable clock, so a real midnight rollover can't be
// simulated deterministically here) by desyncing the tracked `day` field and
// verifying the store transparently reopens the correct file and neither
// errors nor loses the record already written.
func TestStoreRollLogicRecoversWithoutDataLoss(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, 0)
	t.Cleanup(func() { _ = s.Close() })

	if err := s.Append(Record{TS: 1, Endpoint: EndpointMessages, ModelReq: "m", Model: "m", Status: 200}); err != nil {
		t.Fatalf("append: %v", err)
	}

	// Desync the tracked day so the next Append takes the roll branch.
	s.mu.Lock()
	s.day = "2000-01-01"
	s.mu.Unlock()

	if err := s.Append(Record{TS: 2, Endpoint: EndpointMessages, ModelReq: "m", Model: "m", Status: 200}); err != nil {
		t.Fatalf("append after forced roll: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	got := readAllRecords(t, s.currentPath())
	if len(got) != 2 {
		t.Fatalf("expected both records preserved across the roll, got %d: %+v", len(got), got)
	}
}

// readAllRecords reads path line-by-line and unmarshals each into a Record,
// skipping a trailing partial/empty line (crash-safety: the scanner should
// never choke on an incomplete last line).
func readAllRecords(t *testing.T, path string) []Record {
	t.Helper()
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()

	var out []Record
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("unmarshal line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return out
}
