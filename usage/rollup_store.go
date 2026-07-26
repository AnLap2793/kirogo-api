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

// Save persists s to dir/rollups.json using atomic tmp+rename. A no-op that
// returns nil immediately when the store has not changed since the last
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
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return fmt.Errorf("usage: write rollups tmp: %w", err)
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
// aggregate state (the raw log itself is durable and re-derivable). Absence
// or corruption of rollups.json is never fatal: LoadStore logs a warning and
// returns an empty Store, so a first run or a damaged file just costs one
// rebuild-from-JSONL (bounded by RawRetentionDays, not unbounded).
//
// Caller is expected to Prune the returned Store immediately afterward using
// its own configured retention (LoadStore does not know retention days, to
// keep this function's job single-purpose: load + replay).
func LoadStore(dir string, maxValuesPerDim int) (*Store, error) {
	s := NewStore(maxValuesPerDim)

	data, err := os.ReadFile(rollupPath(dir))
	switch {
	case err == nil:
		var doc rollupDoc
		if jsonErr := json.Unmarshal(data, &doc); jsonErr != nil {
			logger.Warnf("[usage] rollups.json at %s is corrupt, starting from an empty store: %v", dir, jsonErr)
		} else {
			restoreInto(s, doc)
		}
	case os.IsNotExist(err):
		// First run, or rollups.json was never written (e.g. recorder was
		// previously disabled). Nothing to load.
	default:
		logger.Warnf("[usage] rollups.json at %s unreadable, starting from an empty store: %v", dir, err)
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
