# Phase 02 — Rollups, retention, query layer

## Context Links
- Overview: [plan.md](plan.md) · Depends on: [phase 01](phase-01-metrics-core-record-and-recorder.md)
- Atomic-write precedent: `proxy/responses_store.go:68-82`
- TTL purge precedent: `proxy/responses_store.go:117-142`

## Overview
- **Priority:** P1
- **Status:** completed (see reports/phase-02-implementation-report.md)
- **Effort:** ~4h
- Turn the raw record stream into hour/day rollups held in memory and persisted to
  `data/usage/rollups.json`; add retention purging; expose the in-process query functions the
  admin endpoints (phase 03) call.

## Key Insights
1. Aggregate queries must **never** scan JSONL — the dashboard polls, and a 30-day scan would be
   tens of MB per request. Rollups in memory answer in O(buckets).
2. `model` and `client` are client-supplied → per-bucket per-dimension cardinality cap is
   **mandatory**, not a nicety. Overflow folds into `"__other__"`.
3. Crash between rollup saves loses aggregates that the JSONL still has. Fix cheaply: persist
   `savedAt` in `rollups.json` and on startup replay only JSONL lines with `ts > savedAt`.
   Bounded work (≤ save interval of data, normally seconds).
4. Latency percentiles need a histogram; keeping one per (dimension,value) is wasteful. Keep the
   duration histogram **only on the bucket total**.
5. Buckets are UTC-aligned. The UI converts to local time. Any other choice breaks on DST.

## Requirements
### Functional
- Hourly buckets (retention default 7d) and daily buckets (default 90d).
- Per bucket: totals + 5 breakdown maps — `model`, `account`, `apikey`, `endpoint`, `status`.
- Per entry: `requests, errors, inTokens, outTokens, cacheTokens, credits, durMsSum`.
- Per bucket total additionally: 8-bucket duration histogram, `streamRequests`, `thinkingRequests`,
  `toolCallRequests`, and an `inSource` counter triple (for the "estimated" badge).
- Query funcs: `Summary`, `TimeSeries`, `Breakdown`, `Requests`.
- Retention purge: raw JSONL files, hourly buckets, daily buckets — independent day counts.

### Non-functional
- Rollup mutation happens **only on the single writer goroutine** → no lock on the write path.
  Queries take a short `RLock` over a copy-on-read snapshot.
- `rollups.json` written at most every 5 min and on `Close`, and only when dirty; compact JSON
  (no `MarshalIndent`) — target < 5 MB at full retention.

## Architecture

### Types (`usage/rollup.go`)
```go
type Cell struct {
    Req, Err       int32
    In, Out, Cache int64
    Credits        float64
    DurSum         int64
}
type Bucket struct {
    Start    int64                       // unix sec, UTC-aligned to hour or day
    Total    Cell
    Hist     [8]int32                    // <1,1-2,2-5,5-10,10-30,30-60,60-120,>120 s
    Stream, Thinking, Tools int32
    Src      [3]int32                    // upstream, context_pct, estimated
    ByModel, ByAccount, ByKey, ByEndpoint, ByStatus map[string]*Cell
}
type Store struct {
    mu     sync.RWMutex
    hourly map[int64]*Bucket
    daily  map[int64]*Bucket
    dirty  bool
    savedAt int64
    limits Limits // MaxValuesPerDim (default 200)
}
func (s *Store) Add(r Record)           // writer goroutine only
func (s *Store) Prune(now time.Time, hourlyDays, dailyDays int)
```
`Add` updates one hourly and one daily bucket. Cardinality guard inside the map helper:
if `len(m) >= MaxValuesPerDim && m[key] == nil` → key becomes `"__other__"`.

### Persistence (`usage/rollup_store.go`)
- `data/usage/rollups.json`, atomic `tmp` + `os.Rename` (same as `saveResponse`).
- Shape `{"v":1,"savedAt":<unix>,"hourly":[Bucket...],"daily":[Bucket...]}`.
- `Load()` on startup: read → prune stale → then `ReplaySince(savedAt)` scanning **only** the JSONL
  day files that can contain `ts > savedAt` (usually one file, tail-only).
- Corrupt/absent file → start empty + warn. Never fatal.

### Retention (`usage/retention.go`)
- Goroutine ticking every 1 h (plus once ~30 s after start, mirroring `backgroundRefresh`):
  `store.Prune(...)` + `jsonl.PurgeBefore(today - rawDays)`.
- Delete-by-file for raw → O(1), no rewrite.

### Query layer (`usage/query.go`)
```go
type Range struct{ From, To int64; Gran string } // "hour" | "day"
func (s *Store) Summary(rg Range) SummaryResult
func (s *Store) TimeSeries(rg Range) []Point     // dense: zero-filled gaps
func (s *Store) Breakdown(rg Range, dim string, limit int) []BreakdownRow
func (js *jsonlStore) Requests(f Filter) ([]Record, int)
```
- `TimeSeries` **zero-fills** missing buckets so the chart has no false gaps.
- `Gran` auto-selection at the API layer: window ≤ 7 d → `hour`, else `day`. Requests for `hour`
  beyond hourly retention are silently downgraded to `day` and flagged in the response.
- `Summary` returns previous-period totals too (same window shifted back) → the UI shows deltas.
- Percentiles derived from `Hist` by linear interpolation inside the containing bucket; the field
  is named `p95ApproxMs` so it is honest.

### Data flow
```
writer goroutine: Record ──► jsonl.Append
                        └─► rollup.Store.Add        (in-memory, no lock)
timer 5min ─► if dirty ─► rollups.json (tmp+rename)
timer 1h   ─► Prune(hourly,daily) + PurgeBefore(raw)
startup    ─► Load(rollups.json) ─► ReplaySince(savedAt) from JSONL
query      ─► RLock ─► read buckets in range ─► aggregate ─► release
```

## Related Code Files
### Create
- `usage/rollup.go` (~190) — `Cell`, `Bucket`, `Store`, `Add`, `Prune`, cardinality guard
- `usage/rollup_store.go` (~160) — save/load/replay
- `usage/retention.go` (~80) — purge ticker
- `usage/query.go` (~190) — `Summary`, `TimeSeries`, `Breakdown`, percentile helper
- `usage/requests_query.go` (~120) — filtered reverse scan over JSONL with `limit`/`offset`
### Modify
- `usage/recorder.go` (phase 01) — call `store.Add(rec)` in the writer loop; own the 5-min save
  ticker and the retention ticker; `Close` saves rollups
- `usage/jsonl.go` (phase 01) — add `PurgeBefore(day)`, `ScanRange`, `TailSince(ts)`
- `config/config.go` — retention getters already added in phase 01

## Implementation Steps
1. `usage/rollup.go` types + `Add` (hour + day) + cardinality guard + `Prune`.
2. `usage/rollup_store.go` save (compact, atomic) / load / `ReplaySince`.
3. Hook `Add` into the writer goroutine; add save + retention tickers.
4. `usage/query.go`: `Summary` (with previous-period), `TimeSeries` (zero-filled), `Breakdown`
   (sorted desc, `limit`, remainder folded into `__other__`), `p95ApproxMs`.
5. `usage/requests_query.go`: `bufio.Scanner` per day file, newest file first, apply `Filter`,
   keep a bounded slice of `offset+limit`, skip malformed lines, return `(rows, matchedTotal)`.
   Guard `bufio.Scanner` max token size (1 MB) — a truncated line must not abort the scan.
6. Tests (see Success Criteria).

## Todo List
- [x] `Cell`/`Bucket`/`Store` + `Add` (hour+day)
- [x] Cardinality cap with `__other__` folding
- [x] `Prune` for hourly/daily
- [x] `rollups.json` atomic save/load
- [x] `ReplaySince(savedAt)` startup reconciliation (implemented as `LoadStore` + `store.TailSince`)
- [x] 5-min dirty-only save ticker + save on `Close`
- [x] 1-h retention ticker (buckets + raw files)
- [x] `Summary` incl. previous-period deltas
- [x] `TimeSeries` zero-filled + granularity downgrade flag
- [x] `Breakdown` sorted + limited
- [x] `Requests` filtered reverse scan, bounded memory
- [x] Unit tests for all of the above (see report; `-race` not runnable in this sandbox — no C toolchain)

## Success Criteria
- Test: 1000 synthetic records across 3 hours produce correct hourly totals and correct daily
  aggregation; sum(byModel.Req) == Total.Req.
- Test: 250 distinct model names with cap 200 → exactly 200 keys + `__other__`, and totals still
  match.
- Test: save → mutate → load → `ReplaySince` reproduces the pre-crash aggregate exactly.
- Test: `Prune(now, 7, 90)` removes buckets older than the cutoff and keeps the boundary bucket.
- Test: `TimeSeries` over an idle window returns dense zero points, not an empty array.
- Test: `Requests` with a filter returns newest-first, respects `offset`/`limit`, and skips a
  deliberately corrupted line.
- Memory: full retention (168 hourly + 90 daily buckets, 200-key dims) stays under ~50 MB —
  assert bucket count, not bytes.

## Risk Assessment
| Risk | L×I | Mitigation |
|---|---|---|
| Double counting on replay (record already in rollups) | M×H | Replay strictly `ts > savedAt`; `savedAt` written **after** the buckets it covers. Test explicitly. |
| `rollups.json` grows unexpectedly large | M×M | Compact JSON, cardinality cap, retention; log file size at save; test asserts a byte ceiling for a synthetic full-retention store. |
| Query holds `RLock` while marshalling a big response | M×M | Copy the needed aggregate under the lock, marshal outside it. |
| Hourly retention < requested window silently misleads | L×M | Response carries `granularity` + `downgraded: true`; UI shows a note. |
| Clock jump / NTP step creates out-of-order buckets | L×L | Buckets are keyed by truncated timestamp; out-of-order is harmless. Records with `ts` in the future beyond 1 h are clamped to now. |
| Pruning while the writer is adding | L×H | Prune runs on the same writer goroutine (or takes the write lock); never concurrently mutating maps. |

## Security Considerations
- Rollups store only IDs and already-normalized labels; no new PII surface.
- `__other__` folding also caps memory from a malicious client spamming unique model names.
- `rollups.json` written 0600.
- The reverse scan is bounded by `offset+limit` and by file count, so a crafted filter cannot make
  the admin endpoint allocate unbounded memory.

## Next Steps
Freeze the `SummaryResult` / `Point` / `BreakdownRow` / `Record` JSON shapes at the end of this
phase — phase 04 (UI shell) can then start in parallel with phase 03.
