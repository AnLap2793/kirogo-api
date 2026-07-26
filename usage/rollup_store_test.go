package usage

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// TestSaveLoadRoundTripPreservesAggregates is the plan's explicit success
// criterion: save -> load reproduces the same aggregate exactly (no crash,
// no replay needed — this isolates the persistence format itself).
func TestSaveLoadRoundTripPreservesAggregates(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(0)
	ts := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()
	for i := 0; i < 5; i++ {
		rec := mkRecord(ts, "m")
		rec.OutTokens = 2
		s.Add(rec)
	}

	if err := s.Save(dir); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := LoadStore(dir, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	rg := Range{From: ts, To: ts, Gran: "hour"}
	want := s.Summary(rg).Current
	got := loaded.Summary(rg).Current
	if got != want {
		t.Fatalf("summary mismatch after save/load:\n got  %+v\n want %+v", got, want)
	}

	// Second Save (no mutation since the first) must be a cheap no-op: dirty
	// was cleared by the first Save.
	if s.dirty {
		t.Fatal("expected dirty to be cleared after a successful Save")
	}
}

// TestSaveIsNoopWhenNotDirty verifies Save never touches disk for an
// untouched store (the "written ... only when dirty" requirement).
func TestSaveIsNoopWhenNotDirty(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(0)
	if err := s.Save(dir); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := os.Stat(rollupPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("expected no rollups.json to be written for a never-dirtied store, stat err=%v", err)
	}
}

// TestLoadStoreMissingFileStartsEmpty verifies absence of rollups.json is
// never fatal.
func TestLoadStoreMissingFileStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	s, err := LoadStore(dir, 0)
	if err != nil {
		t.Fatalf("expected no error for a missing rollups.json, got %v", err)
	}
	if len(s.hourly) != 0 || len(s.daily) != 0 {
		t.Fatalf("expected an empty store, got hourly=%d daily=%d", len(s.hourly), len(s.daily))
	}
}

// TestLoadStoreCorruptFileStartsEmpty verifies a corrupted rollups.json logs
// a warning and falls back to an empty store rather than failing startup.
func TestLoadStoreCorruptFileStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(rollupPath(dir), []byte("{not json"), 0600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	s, err := LoadStore(dir, 0)
	if err != nil {
		t.Fatalf("expected LoadStore to tolerate corruption, got error %v", err)
	}
	if len(s.hourly) != 0 || len(s.daily) != 0 {
		t.Fatalf("expected an empty store after corrupt-file fallback, got hourly=%d daily=%d", len(s.hourly), len(s.daily))
	}
}

// TestSaveFsyncsBeforeRenameAndRotatesBackup verifies the M3 fix's plumbing
// directly: Save fsyncs the tmp file (implicitly, via writeFileFsync not
// erroring) and, on a second Save, rotates the previously-committed file to
// rollups.json.bak rather than discarding it.
func TestSaveFsyncsBeforeRenameAndRotatesBackup(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(0)
	ts := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()
	s.Add(mkRecord(ts, "m"))

	if err := s.Save(dir); err != nil {
		t.Fatalf("first save: %v", err)
	}
	if _, err := os.Stat(rollupPath(dir) + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("expected no .bak after the very first save, stat err=%v", err)
	}

	s.Add(mkRecord(ts, "m2"))
	if err := s.Save(dir); err != nil {
		t.Fatalf("second save: %v", err)
	}
	if _, err := os.Stat(rollupPath(dir) + ".bak"); err != nil {
		t.Fatalf("expected rollups.json.bak to exist after a second save, stat err: %v", err)
	}
}

// TestLoadStoreFallsBackToBackupWhenPrimaryCorrupt is the M3 regression test
// (phase-02 review): Save rotates the previous good rollups.json to
// rollups.json.bak before committing the new one; if the primary file is
// later found corrupt (e.g. a torn write from a power loss with no fsync),
// LoadStore must recover from the backup rather than silently starting
// empty.
func TestLoadStoreFallsBackToBackupWhenPrimaryCorrupt(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(0)
	ts := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Unix()
	s.Add(mkRecord(ts, "m"))

	if err := s.Save(dir); err != nil {
		t.Fatalf("first save: %v", err)
	}
	// Second save rotates the good first-save file into rollups.json.bak.
	s.Add(mkRecord(ts, "m2"))
	if err := s.Save(dir); err != nil {
		t.Fatalf("second save: %v", err)
	}
	if _, err := os.Stat(rollupPath(dir) + ".bak"); err != nil {
		t.Fatalf("expected rollups.json.bak to exist after a second save, stat err: %v", err)
	}

	// Corrupt the primary file (simulating a torn write surviving a power loss).
	if err := os.WriteFile(rollupPath(dir), []byte("{not json"), 0600); err != nil {
		t.Fatalf("corrupt primary: %v", err)
	}

	loaded, err := LoadStore(dir, 0)
	if err != nil {
		t.Fatalf("expected LoadStore to recover from backup, got error %v", err)
	}
	rg := Range{From: hourStart(ts), To: hourStart(ts) + 3599, Gran: "hour"}
	// The backup only reflects the first save's state (1 request): the
	// corruption hit the primary file written by the *second* save, so
	// falling back to .bak recovers the snapshot as of the first save, not
	// the second's addition.
	if got := loaded.Summary(rg).Current.Requests; got != 1 {
		t.Fatalf("expected fallback to the .bak snapshot (1 request), got %d", got)
	}
}

// TestReplaySinceReproducesPreCrashAggregate is the plan's explicit success
// criterion: save -> mutate (simulated: append post-save records only to
// the raw log, as a crash would) -> load -> ReplaySince (invoked internally
// by LoadStore) reproduces the pre-crash aggregate exactly, without double-
// counting the already-saved records.
//
// The rollups.json watermark is written directly (rather than going through
// a real Store.Save, which stamps SavedAt from the wall clock) so the test
// can assert record ordering deterministically without sleeping for a real
// clock tick between "save" and "crash".
func TestReplaySinceReproducesPreCrashAggregate(t *testing.T) {
	dir := t.TempDir()
	raw := newStore(dir, 0)
	t.Cleanup(func() { _ = raw.Close() })

	// Anchor comfortably in the past (2h before "now") so every timestamp
	// below stays within one hour bucket and never trips Store.Add's
	// future-clamp guard, regardless of when this test happens to run.
	now := time.Now().UTC()
	anchor := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 30, 0, 0, time.UTC).Add(-2 * time.Hour)
	savedAt := anchor.Unix()

	preSave := []Record{
		withInTokens(mkRecord(savedAt-120, "m"), 1),
		withInTokens(mkRecord(savedAt-60, "m"), 2),
	}
	postSave := []Record{
		withInTokens(mkRecord(savedAt+60, "m"), 4),
		withInTokens(mkRecord(savedAt+120, "m"), 8),
	}

	// Pre-crash in-memory state: only preSave has been folded in when the
	// (simulated) save happens.
	s := NewStore(0)
	for _, r := range preSave {
		if err := raw.Append(r); err != nil {
			t.Fatalf("append preSave: %v", err)
		}
		s.Add(r)
	}
	doc := rollupDoc{V: rollupSchemaVersion, SavedAt: savedAt, Hourly: cloneBuckets(s.hourly), Daily: cloneBuckets(s.daily)}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal rollup doc: %v", err)
	}
	if err := os.WriteFile(rollupPath(dir), data, 0600); err != nil {
		t.Fatalf("write rollups.json: %v", err)
	}

	// Crash: postSave records only ever reach the durable raw log, never
	// the in-memory aggregate that was already saved above.
	for _, r := range postSave {
		if err := raw.Append(r); err != nil {
			t.Fatalf("append postSave: %v", err)
		}
	}
	if err := raw.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	// What the running process's in-memory Store would hold had the crash
	// never happened.
	expected := NewStore(0)
	for _, r := range append(append([]Record{}, preSave...), postSave...) {
		expected.Add(r)
	}

	loaded, err := LoadStore(dir, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	rg := Range{From: hourStart(savedAt), To: hourStart(savedAt) + 3599, Gran: "hour"}
	want := expected.Summary(rg).Current
	got := loaded.Summary(rg).Current
	if got != want {
		t.Fatalf("replay mismatch:\n got  %+v\n want %+v", got, want)
	}
	if want := int64(len(preSave) + len(postSave)); got.Requests != want {
		t.Fatalf("expected %d requests after replay (no double-count, no loss), got %d", want, got.Requests)
	}
}

// TestReplaySinceIsNotDoubleCountedOnASecondLoad guards the "no
// double-counting" risk explicitly: loading twice from the same on-disk
// state must not accumulate replayed records across independent Store
// instances (each LoadStore call starts from a fresh, empty Store).
func TestReplaySinceIsNotDoubleCountedOnASecondLoad(t *testing.T) {
	dir := t.TempDir()
	raw := newStore(dir, 0)
	t.Cleanup(func() { _ = raw.Close() })

	now := time.Now().UTC()
	anchor := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 30, 0, 0, time.UTC).Add(-2 * time.Hour)
	ts := anchor.Unix()
	rec := mkRecord(ts, "m")
	if err := raw.Append(rec); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := raw.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	first, err := LoadStore(dir, 0)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	second, err := LoadStore(dir, 0)
	if err != nil {
		t.Fatalf("second load: %v", err)
	}

	rg := Range{From: hourStart(ts), To: hourStart(ts) + 3599, Gran: "hour"}
	if got := first.Summary(rg).Current.Requests; got != 1 {
		t.Fatalf("first load: expected 1 request, got %d", got)
	}
	if got := second.Summary(rg).Current.Requests; got != 1 {
		t.Fatalf("second load: expected 1 request (independent store, not accumulated), got %d", got)
	}
}

func withInTokens(r Record, tokens int32) Record {
	r.InTokens = tokens
	return r
}
