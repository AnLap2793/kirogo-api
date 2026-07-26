package usage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kiro-go/logger"
)

// scannerMaxTokenBytes bounds a single JSONL line's size for every reader in
// this file (ScanRange, TailSince, Requests). A record is a few hundred
// bytes; 1 MiB is generous headroom while still guaranteeing a corrupted or
// adversarial line can't make bufio.Scanner grow without bound and abort the
// scan (see TestStoreByteCapStopsAppendWithoutError's sibling tests for the
// append-side cap; this is the read-side equivalent).
const scannerMaxTokenBytes = 1 << 20

// defaultMaxRawFileBytes bounds a single day's raw JSONL file when the caller
// does not specify Options.MaxRawFileBytes.
const defaultMaxRawFileBytes int64 = 64 << 20 // 64 MiB

// writerBufferBytes sizes the bufio.Writer sitting in front of the day file.
// bufio flushes to the underlying file automatically whenever a write would
// overflow this buffer, which is how the "flush on 32 KB" requirement is met
// without extra bookkeeping.
const writerBufferBytes = 32 * 1024

// store is an append-only, per-UTC-day JSONL writer for Records. It owns
// exactly one open file handle (today's file) at a time and rolls to a new
// file automatically the first time Append observes a new UTC day.
//
// store is safe for concurrent use, but in practice only the Recorder's
// single writer goroutine ever calls Append/Flush, so the mutex mostly
// protects Close() racing with a final flush.
type store struct {
	dir      string
	maxBytes int64

	mu        sync.Mutex
	day       string // "2006-01-02", UTC; "" until the first Append/roll
	file      *os.File
	writer    *bufio.Writer
	written   int64 // bytes written to the current day's file so far
	capLogged bool  // true once the byte-cap warning has been logged for `day`
}

// newStore builds a store rooted at dir, applying the default byte cap when
// maxBytes is not positive. The directory is created lazily on first Append
// so constructing a disabled/no-op Recorder never touches disk.
func newStore(dir string, maxBytes int64) *store {
	if maxBytes <= 0 {
		maxBytes = defaultMaxRawFileBytes
	}
	return &store{dir: dir, maxBytes: maxBytes}
}

// Append writes rec as a single JSON line to today's (UTC) file, rolling to a
// new file when the UTC day has changed since the last write. Once the
// current day's file has reached maxBytes, Append silently stops writing
// (logging the cap exactly once) rather than returning an error, so a full
// disk never breaks the request path that feeds this store.
func (s *store) Append(rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	day := time.Now().UTC().Format("2006-01-02")
	if day != s.day || s.writer == nil {
		if err := s.rollLocked(day); err != nil {
			return err
		}
	}
	if s.written >= s.maxBytes {
		if !s.capLogged {
			logger.Warnf("[usage] raw file for %s reached %d bytes; dropping further raw records for today (rollups unaffected)", day, s.maxBytes)
			s.capLogged = true
		}
		return nil
	}

	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("usage: marshal record: %w", err)
	}
	data = append(data, '\n')
	n, werr := s.writer.Write(data)
	s.written += int64(n)
	if werr != nil {
		return fmt.Errorf("usage: append record: %w", werr)
	}
	return nil
}

// rollLocked closes the previous day's file (if any) and opens/creates the
// file for day. Caller must hold s.mu.
func (s *store) rollLocked(day string) error {
	if s.writer != nil {
		if err := s.writer.Flush(); err != nil {
			logger.Warnf("[usage] flush before roll to %s failed (previous day's buffered tail may be lost): %v", day, err)
		}
	}
	if s.file != nil {
		if err := s.file.Close(); err != nil {
			logger.Warnf("[usage] close previous day file before roll to %s failed: %v", day, err)
		}
	}

	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return fmt.Errorf("usage: create dir %s: %w", s.dir, err)
	}
	path := filepath.Join(s.dir, "requests-"+day+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("usage: open %s: %w", path, err)
	}

	written := int64(0)
	if info, statErr := f.Stat(); statErr == nil {
		written = info.Size()
	}

	s.day = day
	s.file = f
	s.writer = bufio.NewWriterSize(f, writerBufferBytes)
	s.written = written
	s.capLogged = written >= s.maxBytes
	return nil
}

// Flush flushes any buffered bytes to the current day's file without closing it.
func (s *store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writer == nil {
		return nil
	}
	return s.writer.Flush()
}

// Close flushes and closes the currently open file, if any. It is idempotent:
// calling Close a second time is a no-op that returns nil.
func (s *store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}

	var flushErr error
	if s.writer != nil {
		flushErr = s.writer.Flush()
	}
	closeErr := s.file.Close()
	s.file = nil
	s.writer = nil

	if flushErr != nil {
		return flushErr
	}
	return closeErr
}

// currentPath returns the path of the file store is currently appending to,
// or "" if nothing has been written yet. Used by tests.
func (s *store) currentPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.day == "" {
		return ""
	}
	return filepath.Join(s.dir, "requests-"+s.day+".jsonl")
}

// dayFromFilename parses "requests-2006-01-02.jsonl" into "2006-01-02",
// reporting ok=false for anything that doesn't match (so a stray file in the
// usage dir is silently ignored rather than breaking a scan/purge).
func dayFromFilename(name string) (string, bool) {
	const prefix, suffix = "requests-", ".jsonl"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return "", false
	}
	day := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return "", false
	}
	return day, true
}

// dayFiles lists the raw day-file names present in s.dir, sorted ascending
// (oldest first) — the "2006-01-02" format sorts lexically in date order, so
// a plain string sort is exact and needs no date parsing to compare.
func (s *store) dayFiles() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("usage: read dir %s: %w", s.dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if _, ok := dayFromFilename(e.Name()); ok {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// scanFile streams path line-by-line, skipping blank lines and any line that
// fails to unmarshal as a Record (crash-safety: a truncated last line, or a
// deliberately corrupted one, must never abort the scan). visit is called
// for each well-formed Record in file order; returning false stops the scan
// of this file early. The returned bool is that same "keep going" signal,
// propagated so a caller scanning multiple files can stop entirely.
func scanFile(path string, visit func(Record) bool) (bool, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return true, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), scannerMaxTokenBytes)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			continue // malformed line: skip, don't abort
		}
		if !visit(rec) {
			return false, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return true, err
	}
	return true, nil
}

// PurgeBefore deletes raw day files strictly older than cutoffDay
// ("2006-01-02", UTC). Delete-by-file: O(number of expired files), no
// rewrite of surviving files. Never touches a file whose day is >= cutoffDay,
// so the currently-open day file is always safe even if cutoffDay is
// (pathologically) today or later.
func (s *store) PurgeBefore(cutoffDay string) error {
	names, err := s.dayFiles()
	if err != nil {
		return err
	}
	for _, name := range names {
		day, ok := dayFromFilename(name)
		if !ok || day >= cutoffDay {
			continue
		}
		full := filepath.Join(s.dir, name)
		if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
			logger.Warnf("[usage] purge %s failed: %v", name, err)
		}
	}
	return nil
}

// ScanRange calls visit for every well-formed record across s.dir's day
// files whose day could contain a ts in [from,to], in ascending (oldest
// first) time order. visit returning false stops the scan immediately.
// Records outside [from,to] within a matching day file are filtered out
// before visit is called, so callers never need to re-check the range.
func (s *store) ScanRange(from, to int64, visit func(Record) bool) error {
	names, err := s.dayFiles()
	if err != nil {
		return err
	}
	fromDay := time.Unix(from, 0).UTC().Format("2006-01-02")
	toDay := time.Unix(to, 0).UTC().Format("2006-01-02")

	for _, name := range names {
		day, ok := dayFromFilename(name)
		if !ok || day < fromDay || day > toDay {
			continue
		}
		cont, err := scanFile(filepath.Join(s.dir, name), func(r Record) bool {
			if r.TS < from || r.TS > to {
				return true
			}
			return visit(r)
		})
		if err != nil {
			logger.Warnf("[usage] scan %s: %v", name, err)
		}
		if !cont {
			return nil
		}
	}
	return nil
}

// TailSince scans only the day files that can hold a record with ts > since
// (since's own day file through today's), calling visit for each. Used by
// rollup replay: since is the rollups.json savedAt watermark, so replay work
// is bounded by "time since the last periodic save", not the full retention
// window.
func (s *store) TailSince(since int64, visit func(Record)) error {
	to := time.Now().UTC().Add(24 * time.Hour).Unix() // generous upper bound; exact filtering happens in ScanRange
	return s.ScanRange(since+1, to, func(r Record) bool {
		visit(r)
		return true
	})
}

// NOTE: Filter and Requests (the filtered, paginated, newest-first request
// log used by the recent-requests admin view) live in requests_query.go,
// which is large enough on its own to warrant a separate file.
