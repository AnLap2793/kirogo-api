package usage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"kiro-go/logger"
)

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
		_ = s.writer.Flush()
	}
	if s.file != nil {
		_ = s.file.Close()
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

// NOTE: ScanRange(from, to, filter, limit, offset) and PurgeBefore(day) are
// intentionally not implemented in phase 01. The plan documents them living
// in this file, but their exact filter/pagination shape is only pinned down
// once phase 02 (rollups + retention + query layer) defines its query needs;
// adding them speculatively now would risk an API that has to be reshaped
// immediately after. Phase 02 extends this file with those functions.
