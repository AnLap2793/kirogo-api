package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeDayFile creates an (empty, content doesn't matter for PurgeBefore)
// raw day file named for day ("2006-01-02") directly, bypassing Append's
// real-wall-clock day selection so purge behavior can be tested against
// arbitrary historical/future dates deterministically.
func writeDayFile(t *testing.T, dir, day string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "requests-"+day+".jsonl")
	if err := os.WriteFile(path, []byte(`{"ts":1}`+"\n"), 0600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// TestPurgeBeforeDeletesOnlyExpiredDayFiles is the plan's explicit success
// criterion (retention purge for raw files): PurgeBefore removes files
// strictly older than the cutoff and keeps the boundary and newer files.
func TestPurgeBeforeDeletesOnlyExpiredDayFiles(t *testing.T) {
	dir := t.TempDir()
	old := writeDayFile(t, dir, "2026-01-01")
	boundary := writeDayFile(t, dir, "2026-01-08")
	recent := writeDayFile(t, dir, "2026-01-09")
	stray := filepath.Join(dir, "not-a-usage-file.txt")
	if err := os.WriteFile(stray, []byte("ignore me"), 0600); err != nil {
		t.Fatalf("write stray file: %v", err)
	}

	s := &store{dir: dir}
	if err := s.PurgeBefore("2026-01-08"); err != nil {
		t.Fatalf("purge: %v", err)
	}

	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("expected %s to be purged, stat err=%v", old, err)
	}
	if _, err := os.Stat(boundary); err != nil {
		t.Errorf("expected boundary file %s to survive, got %v", boundary, err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Errorf("expected recent file %s to survive, got %v", recent, err)
	}
	if _, err := os.Stat(stray); err != nil {
		t.Errorf("expected non-matching file %s to be left alone, got %v", stray, err)
	}
}

// TestPurgeBeforeOnMissingDirIsNotAnError covers the "recorder never wrote
// anything yet" startup case.
func TestPurgeBeforeOnMissingDirIsNotAnError(t *testing.T) {
	s := &store{dir: filepath.Join(t.TempDir(), "does-not-exist")}
	if err := s.PurgeBefore("2026-01-01"); err != nil {
		t.Fatalf("expected no error for a missing dir, got %v", err)
	}
}

// TestScanRangeVisitsOnlyOverlappingDayFiles verifies ScanRange's file
// pre-filter actually skips files whose whole day is outside [from,to].
func TestScanRangeVisitsOnlyOverlappingDayFiles(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, 0)
	t.Cleanup(func() { _ = s.Close() })

	day1 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

	// Force two distinct day files by writing them directly (Append always
	// uses the real wall clock for the file name, which we don't want here).
	rec1, err := json.Marshal(mkRecord(day1.Unix(), "m"))
	if err != nil {
		t.Fatalf("marshal day1: %v", err)
	}
	rec2, err := json.Marshal(mkRecord(day2.Unix(), "m"))
	if err != nil {
		t.Fatalf("marshal day2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "requests-2026-01-01.jsonl"), append(rec1, '\n'), 0600); err != nil {
		t.Fatalf("write day1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "requests-2026-01-02.jsonl"), append(rec2, '\n'), 0600); err != nil {
		t.Fatalf("write day2: %v", err)
	}

	var seen []int64
	err = s.ScanRange(day1.Unix(), day1.Unix()+1, func(r Record) bool {
		seen = append(seen, r.TS)
		return true
	})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(seen) != 1 || seen[0] != day1.Unix() {
		t.Fatalf("expected only day1's record, got %v", seen)
	}
}
