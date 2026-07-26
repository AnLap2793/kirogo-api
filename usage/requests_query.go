package usage

import (
	"path/filepath"

	"kiro-go/logger"
)

// Filter narrows Requests to matching records. The zero value matches every
// record. All fields other than the ts range, MinDurationMs, and ErrOnly are
// exact-match.
type Filter struct {
	From, To      int64  // unix seconds; 0 = unbounded on that side
	Endpoint      string // "" = any
	Model         string // matches either the requested or resolved model; "" = any
	AccountID     string // "" = any
	APIKeyID      string // "" = any
	Client        string // "" = any
	ErrClass      string // "" = any (does not imply success-only; use ErrOnly for that)
	Status        int16  // 0 = any
	ErrOnly       bool   // true = only records with a non-empty ErrClass
	MinDurationMs int32  // 0 = any; keeps only records with DurMs >= this, applied during the scan so matchedTotal/pagination stay exact
}

func (f Filter) match(r Record) bool {
	switch {
	case f.From != 0 && r.TS < f.From,
		f.To != 0 && r.TS > f.To,
		f.Endpoint != "" && r.Endpoint != f.Endpoint,
		f.Model != "" && r.Model != f.Model && r.ModelReq != f.Model,
		f.AccountID != "" && r.AccountID != f.AccountID,
		f.APIKeyID != "" && r.APIKeyID != f.APIKeyID,
		f.Client != "" && r.Client != f.Client,
		f.ErrClass != "" && r.ErrClass != f.ErrClass,
		f.Status != 0 && r.Status != f.Status,
		f.ErrOnly && r.ErrClass == "",
		f.MinDurationMs != 0 && r.DurMs < f.MinDurationMs:
		return false
	default:
		return true
	}
}

const (
	defaultRequestsLimit = 50
	maxRequestsLimit     = 500
)

// Requests returns up to limit records matching f, newest-first, skipping
// the first offset matches, plus matchedTotal — the number of matches found
// across every scanned day file (bounded by raw retention, so this is always
// a small number of files, never the full history). limit is clamped to
// [1, maxRequestsLimit] and offset to >= 0.
//
// Memory is bounded to O(offset+limit) records regardless of file size or
// how permissive f is: within each day file (processed newest file first),
// only the most recent (offset+limit) matches are ever retained, so a filter
// crafted to match everything in a large raw file cannot make this allocate
// proportionally to that file's size. The reverse (newest-first) order is
// achieved without reading any file backwards: files are visited
// newest-day-first, and within a file the last-seen matches are kept (a
// small bounded buffer that evicts its oldest entry once full) then reversed
// before being spliced into the result, since every record in an
// already-processed (newer) file necessarily outranks every record in a
// file still to be scanned.
func (s *store) Requests(f Filter, limit, offset int) ([]Record, int, error) {
	if limit <= 0 {
		limit = defaultRequestsLimit
	}
	if limit > maxRequestsLimit {
		limit = maxRequestsLimit
	}
	if offset < 0 {
		offset = 0
	}
	need := offset + limit

	names, err := s.dayFiles() // ascending
	if err != nil {
		return nil, 0, err
	}

	matchedTotal := 0
	candidates := make([]Record, 0, need) // newest-first, re-trimmed to `need` after every file

	for i := len(names) - 1; i >= 0; i-- { // newest day file first
		name := names[i]
		fileMatches := make([]Record, 0, need+1) // chronological order, capped to the newest `need`

		_, scanErr := scanFile(filepath.Join(s.dir, name), func(r Record) bool {
			if !f.match(r) {
				return true
			}
			matchedTotal++
			fileMatches = append(fileMatches, r)
			if len(fileMatches) > need {
				fileMatches = fileMatches[1:] // evict the oldest kept match
			}
			return true
		})
		if scanErr != nil {
			logger.Warnf("[usage] requests scan %s: %v", name, scanErr)
		}

		// This file is entirely newer than every file left to scan, so its
		// matches (newest-first) belong ahead of whatever is already in
		// candidates.
		for j := len(fileMatches) - 1; j >= 0; j-- {
			candidates = append(candidates, fileMatches[j])
		}
		if len(candidates) > need {
			candidates = candidates[:need]
		}
	}

	if offset >= len(candidates) {
		return []Record{}, matchedTotal, nil
	}
	end := offset + limit
	if end > len(candidates) {
		end = len(candidates)
	}
	return candidates[offset:end], matchedTotal, nil
}
