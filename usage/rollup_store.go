package usage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"kiro-go/logger"
)

// rollupFileName is the persisted snapshot of Store, sitting next to the raw
// requests-*.jsonl files in the same usage data directory.
const rollupFileName = "rollups.json"

const rollupSchemaVersion = 1

// rollupDoc is the on-disk shape of rollups.json: compact (no indent) JSON,
// atomically written (tmp + rename), matching proxy/responses_store.go's
// pattern. SavedAt is the crash-recovery watermark: on Load, only JSONL
// records with ts > SavedAt are replayed back in, so a clean restart never
// double-counts a record that already made it into a saved bucket.
type rollupDoc struct {
	V       int       `json:"v"`
	SavedAt int64     `json:"savedAt"`
	Hourly  []*Bucket `json:"hourly"`
	Daily   []*Bucket `json:"daily"`
}

func rollupPath(dir string) string {
	return filepath.Join(dir, rollupFileName)
}

// writeFileFsync writes data to path (truncating any existing file) and
// fsyncs it before returning, so the caller's subsequent rename is only ever
// pointed at data that has actually reached disk (M3, phase-02 review: plain
// os.WriteFile+Rename can survive a power loss as a committed rename over
// data that never made it past the OS page cache).
func writeFileFsync(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Save persists s to dir/rollups.json using atomic tmp+fsync+rename, with the
// previously-committed file rotated to rollups.json.bak first (M3, phase-02
// review: without an fsync, a power loss can persist the rename but not the
// data, silently truncating/corrupting the file; the .bak rotation gives
// LoadStore something durable to fall back to when that happens). A no-op
// that returns nil immediately when the store has not changed since the last
// successful Save, per the plan's "written at most every 5 min ... and only
// when dirty" requirement. The snapshot is cloned and marshaled outside the
// lock so a slow disk never blocks Add/Prune or a concurrent query.
func (s *Store) Save(dir string) error {
	s.mu.RLock()
	if !s.dirty {
		s.mu.RUnlock()
		return nil
	}
	doc := rollupDoc{
		V:      rollupSchemaVersion,
		Hourly: cloneBuckets(s.hourly),
		Daily:  cloneBuckets(s.daily),
	}
	s.mu.RUnlock()

	// SavedAt must cover exactly the snapshot just cloned, so it is set here
	// (after the clone, before the write) rather than reused from state that
	// could be mutated concurrently by Add.
	savedAt := time.Now().Unix()
	doc.SavedAt = savedAt

	data, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("usage: marshal rollups: %w", err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("usage: create dir %s: %w", dir, err)
	}
	path := rollupPath(dir)
	tmp := path + ".tmp"
	bak := path + ".bak"
	if err := writeFileFsync(tmp, data, 0600); err != nil {
		return fmt.Errorf("usage: write rollups tmp: %w", err)
	}
	// Rotate the previously-committed file to .bak *before* the new one takes
	// its place, so a main file later found missing/corrupt (M3) can still
	// recover the last-known-good snapshot instead of falling all the way
	// back to an empty store. No prior file (first-ever save) is not an
	// error; any other rotation failure is logged but must not block the new
	// save from committing.
	if err := os.Rename(path, bak); err != nil && !os.IsNotExist(err) {
		logger.Warnf("[usage] rollups.json backup rotation failed: %v", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("usage: commit rollups: %w", err)
	}

	// Clear dirty and record the watermark. If Add ran concurrently between
	// the clone above and here, it already set dirty=true again for us to
	// pick up on the next Save; the very small window where we might
	// overwrite that with false just means that record is picked up on the
	// *next* periodic save instead of this one — harmless, since it is still
	// on disk in the raw JSONL log and would be replayed on a crash in
	// between (ReplaySince is keyed off the watermark actually persisted,
	// not this in-memory flag).
	s.mu.Lock()
	s.dirty = false
	s.savedAt = savedAt
	s.mu.Unlock()
	return nil
}

// cloneBuckets deep-copies m's buckets into a slice suitable for JSON
// marshaling (map iteration order is random; a slice keyed by Bucket.Start
// is stable and simpler to reload). Caller must hold at least s.mu.RLock.
func cloneBuckets(m map[int64]*Bucket) []*Bucket {
	out := make([]*Bucket, 0, len(m))
	for _, b := range m {
		clone := *b // shallow copy of scalars/arrays

		clone.ByModel = cloneCellMap(b.ByModel)
		clone.ByAccount = cloneCellMap(b.ByAccount)
		clone.ByKey = cloneCellMap(b.ByKey)
		clone.ByEndpoint = cloneCellMap(b.ByEndpoint)
		clone.ByStatus = cloneCellMap(b.ByStatus)
		out = append(out, &clone)
	}
	return out
}

func cloneCellMap(m map[string]*Cell) map[string]*Cell {
	if m == nil {
		return nil
	}
	out := make(map[string]*Cell, len(m))
	for k, c := range m {
		cc := *c
		out[k] = &cc
	}
	return out
}

// LoadStore reads dir/rollups.json (if present) and replays any raw JSONL
// records with ts > the file's saved watermark, so a crash between the last
// periodic save and process death loses at most that small window of
// aggregate state (the raw log itself is durable and re-derivable). If the
// primary file is missing or corrupt, LoadStore falls back to
// rollups.json.bak — the previously-committed file, rotated into place by the
// prior Save (M3, phase-02 review) — before giving up and starting empty, so
// a single torn write only costs one save interval's worth of aggregate
// state, not the whole in-memory rollup.
//
// Caller is expected to Prune the returned Store immediately afterward using
// its own configured retention (LoadStore does not know retention days, to
// keep this function's job single-purpose: load + replay).
func LoadStore(dir string, maxValuesPerDim int) (*Store, error) {
	s := NewStore(maxValuesPerDim)

	path := rollupPath(dir)
	doc, ok, err := readRollupDoc(path)
	if err != nil {
		logger.Warnf("[usage] rollups.json at %s is corrupt/unreadable, falling back to rollups.json.bak: %v", dir, err)
	}
	if !ok {
		bakDoc, bakOK, bakErr := readRollupDoc(path + ".bak")
		switch {
		case bakErr != nil:
			logger.Warnf("[usage] rollups.json.bak at %s is also corrupt/unreadable, starting from an empty store: %v", dir, bakErr)
		case bakOK:
			logger.Infof("[usage] recovered rollup snapshot from rollups.json.bak at %s", dir)
		}
		doc, ok = bakDoc, bakOK
	}
	if ok {
		restoreInto(s, doc)
	}

	// Replay: pick up any record appended to the raw log after the
	// watermark, so the crash-recovery window is bounded to (now - savedAt),
	// not the full retention window.
	js := &store{dir: dir}
	replayed := 0
	if replayErr := js.TailSince(s.savedAt, func(r Record) {
		s.Add(r)
		replayed++
	}); replayErr != nil {
		logger.Warnf("[usage] replay since %d failed: %v", s.savedAt, replayErr)
	}
	if replayed > 0 {
		logger.Infof("[usage] replayed %d record(s) written after the last rollup save", replayed)
	}

	return s, nil
}

// readRollupDoc reads and unmarshals one rollups.json candidate file (either
// the primary path or its .bak fallback). ok=false with err=nil means the
// file simply does not exist (a normal, non-error condition for both
// candidates — e.g. no .bak yet on a fresh install); ok=false with err!=nil
// means the file exists but is unreadable or not valid JSON, which the
// caller should log before trying the next fallback.
func readRollupDoc(path string) (doc rollupDoc, ok bool, err error) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if jsonErr := json.Unmarshal(data, &doc); jsonErr != nil {
			return rollupDoc{}, false, jsonErr
		}
		return doc, true, nil
	case os.IsNotExist(err):
		return rollupDoc{}, false, nil
	default:
		return rollupDoc{}, false, err
	}
}

// restoreInto populates s's buckets from doc. Caller must not yet have
// published s to other goroutines (this runs before Store.mu is contended).
func restoreInto(s *Store, doc rollupDoc) {
	for _, b := range doc.Hourly {
		if b != nil {
			s.hourly[b.Start] = b
		}
	}
	for _, b := range doc.Daily {
		if b != nil {
			s.daily[b.Start] = b
		}
	}
	s.savedAt = doc.SavedAt
}
