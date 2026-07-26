# Phase 01 — Metrics core: record model, recorder, JSONL store

## Context Links
- Overview: [plan.md](plan.md)
- Completion sites: `proxy/handler.go:1238`, `1418`, `1864`, `1967`; `proxy/responses_handler.go:188`, `533`
- Sibling-store precedent: `proxy/responses_store.go` (atomic tmp+rename, TTL purge, `config.GetConfigDir()`)
- API key identity: `proxy/auth.go:96-113`

## Overview
- **Priority:** P1 (blocks everything)
- **Status:** completed (see reports/phase-01-implementation-report.md)
- **Effort:** ~4h
- Define the per-request `Record`, a non-blocking `Recorder`, and an append-only JSONL store.
  Wire it into all 6 completion sites + the failure sites. Add graceful shutdown so buffered
  records are flushed.

## Key Insights
1. **No per-request start time exists anywhere.** `Handler.startTime` is process uptime. Must be
   captured at the entry handler and threaded down.
2. **The requested model is destroyed** before the sub-handlers run: `req.Model = actualModel` at
   `handler.go:812` (Claude) and `handler.go:1503` (OpenAI chat). Capture it *before* that line.
   `/v1/responses` keeps it (`req.Model` on `ResponsesRequest`).
3. Sub-handlers do not receive `*http.Request` — they get scalars. So user-agent / start time must
   be captured at entry and passed in a struct.
4. `apiKeyIDFromContext` returns the **ID only** (`auth.go:105`); the key *name* must be resolved
   at query time via `config.GetApiKeyEntry(id)`.
5. The 3-call success idiom is identical at all 6 sites:
   `recordSuccessForApiKey(...)` + `pool.RecordSuccess(id)` + `pool.UpdateStats(...)`.
6. **There is no graceful shutdown.** `main.go:78` calls `ListenAndServe` and never returns;
   `Handler.stopStatsSaver` is created but never closed. Buffered records would be lost on
   SIGTERM (Docker `restart: unless-stopped` → routine restarts).
7. `model` is **client-supplied free text** → unbounded cardinality is an attack surface. Record
   both requested and mapped model, but the rollup layer (phase 02) caps distinct values.

## Requirements
### Functional
- One `usage.Record` per completed request (success or failure) on `/v1/messages`,
  `/v1/chat/completions`, `/v1/responses` (and their alias paths).
- Fields: see Architecture below. Metadata only — **no prompt or response text**.
- Records survive process restart (appended to disk before exit).
- Recording is a no-op when the feature flag is off.

### Non-functional
- Hot path cost = one channel send (`select` with `default`). No mutex, no disk IO, no allocation
  beyond the record itself.
- Dropped records are counted, never silently lost.
- Raw file growth bounded by a per-file byte cap.

## Architecture

### Record (`usage/record.go`)
```go
type Record struct {
    TS          int64  `json:"ts"`            // unix seconds, UTC, request completion
    DurMs       int32  `json:"d"`             // wall duration
    Endpoint    string `json:"ep"`            // "messages" | "chat" | "responses"
    Stream      bool   `json:"st,omitempty"`
    Thinking    bool   `json:"th,omitempty"`
    ModelReq    string `json:"mq"`            // model the client asked for
    Model       string `json:"m"`             // model after alias/thinking mapping
    AccountID   string `json:"aid,omitempty"`
    APIKeyID    string `json:"kid,omitempty"` // "" = auth disabled / legacy key
    Client      string `json:"cl,omitempty"`  // normalized user-agent label, max 32 chars
    InTokens    int32  `json:"in"`
    OutTokens   int32  `json:"out"`
    CacheRead   int32  `json:"cr,omitempty"`  // simulated, Claude only
    CacheWrite  int32  `json:"cw,omitempty"`  // simulated, Claude only
    Credits     float64`json:"cd,omitempty"`  // real, from upstream
    InSource    string `json:"is"`            // "upstream" | "context_pct" | "estimated"
    ToolCalls   int16  `json:"tc,omitempty"`
    Status      int16  `json:"s"`             // HTTP-ish: 200, 500, 503, 429, 401
    ErrClass    string `json:"ec,omitempty"`  // "" on success
    Attempts    int8   `json:"at,omitempty"`  // account retries used
}
```
Short JSON keys: ~200 B/record vs ~380 B with long keys → 45% less disk for the same retention.

`ErrClass` ∈ `upstream | auth | quota | suspended | no_accounts | bad_request | internal`.
Derive with the existing helpers `pool.IsAuthFailure`, `pool.IsSuspensionError`
(`pool/account.go:297,348`) and the quota flag already computed in
`proxy/account_failover.go:91-115`.

### Request meta (`proxy/usage_meta.go`)
```go
type reqMeta struct {
    Start        time.Time
    Endpoint     string
    Stream       bool
    Thinking     bool
    ModelReq     string
    APIKeyID     string
    Client       string
}
```
Built once at each entry handler. **Replaces the existing `apiKeyID string` parameter** in the 6
sub-handler signatures (`meta.APIKeyID`) — net-zero parameter growth, one mechanical rename.

`Client` normalization: `User-Agent` → lowercase → first token before `/` or space → keep
`[a-z0-9._-]` → truncate 32 → `"unknown"` if empty. Bounded cardinality by construction.

### Recorder (`usage/recorder.go`)
```go
type Options struct {
    Dir            string        // data/usage
    Enabled        bool
    MaxRawFileBytes int64        // default 64<<20
    QueueSize      int           // default 1024
    FlushInterval  time.Duration // default 1s
}
func New(o Options) *Recorder
func (r *Recorder) Record(rec Record)   // non-blocking, safe on nil receiver
func (r *Recorder) Dropped() int64
func (r *Recorder) Close(ctx context.Context) error // drain + flush + fsync-less close
```
- `Record` = `select { case r.ch <- rec: default: atomic.AddInt64(&r.dropped,1) }`.
- One writer goroutine: reads channel → `store.Append(rec)` → also feeds the rollup aggregator
  (phase 02, injected as an `Aggregator` interface so phase 01 is testable standalone).
- `bufio.Writer` flushed on `FlushInterval` tick, on 32 KB, and on `Close`.
- Nil-receiver safe so `Enabled=false` needs no branching at call sites.

### JSONL store (`usage/jsonl.go`)
- File per UTC day: `data/usage/requests-2026-07-26.jsonl`, mode 0600, dir 0700.
- Append with `os.OpenFile(..., O_APPEND|O_CREATE|O_WRONLY)`; keep the handle, roll at UTC midnight.
- Byte cap: track written bytes; over `MaxRawFileBytes` → stop appending for that day, log **once**
  at warn level, keep counting (rollups still accurate). Guarantees a hard disk bound.
- `ScanRange(from,to, filter, limit, offset)` and `PurgeBefore(day)` live here; both used by
  phases 02/03.

### Data flow
```
HTTP entry  → buildReqMeta(r, endpoint, stream, modelReq)
   ↓ (meta threaded into sub-handler)
completion  → usage.Record{...} → Recorder.Record()  [non-blocking]
   ↓ channel
writer goroutine → bufio → requests-YYYY-MM-DD.jsonl
                 → aggregator.Add(rec)   [phase 02]
```

### Storage decision (justification required by the plan)
| Option | Verdict |
|---|---|
| (a) Append-only JSONL + periodic aggregation | **CHOSEN (with c).** Zero deps, trivially correct append, human-greppable, natural per-day retention by file deletion, crash-safe (partial last line is skipped by the scanner). |
| (b) SQLite | **Rejected.** `Dockerfile` uses `CGO_ENABLED=0`, so `mattn/go-sqlite3` cannot build; `modernc.org/sqlite` is pure Go but drags ~30 modules and several MB into a repo whose `go.mod` has exactly one dependency. For a single-operator admin panel with ≤5 fixed query shapes, a query planner is unused weight. YAGNI. |
| (c) In-memory ring + persisted aggregates | **CHOSEN for aggregates only** (phase 02). Alone it fails the requirement for a recent-request log that survives restart, and a ring large enough to hold history is just a worse file. |

Hybrid: raw JSONL is the durable event log; in-memory rollups (phase 02) answer every aggregate
query in O(buckets) with no file scan.

## Related Code Files
### Create
- `usage/record.go` (~90 lines)
- `usage/recorder.go` (~150)
- `usage/jsonl.go` (~180)
- `usage/errclass.go` (~50) — error → `ErrClass`, uses `pool` helpers via a passed-in classifier
  func to avoid a `usage → pool` import
- `proxy/usage_meta.go` (~90) — `reqMeta`, `buildReqMeta`, client-label normalization, the
  `usage.Record` builder helper `meta.record(...)`
### Modify
- `proxy/handler.go` — build `reqMeta` at `handleClaudeMessagesInternal` (~786-828, capture
  `req.Model` **before** line 812) and `handleOpenAIChat` (~1478-1514, before line 1503); swap
  `apiKeyID string` → `meta *reqMeta` in `handleClaudeStream` (831), `handleClaudeNonStream`
  (1346), `handleOpenAIStream` (1517), `handleOpenAINonStream` (1906); add `h.usage.Record(...)`
  after the existing 3-call block at 1238-1240, 1418-1420, 1864-1866, 1967-1969, and at the
  failure sites 1209, 1263, 1268, 1456, 1461, 1836, 1896, 1901, 1978, 1983; add
  `usage *usage.Recorder` field to `Handler` (23-41) and construct it in `NewHandler` (212-236);
  add `func (h *Handler) Close(ctx)` closing `stopRefresh`, `stopStatsSaver`, `h.usage`.
- `proxy/responses_handler.go` — same treatment at `handleOpenAIResponses` (15-124),
  `handleResponsesNonStream` (126), `handleResponsesStream` (272); record at 188-190, 533-535,
  and failures 207, 211, 489, 557, 571.
- `main.go` — `signal.Notify(SIGINT, SIGTERM)`, `srv.Shutdown(10s ctx)`, then `handler.Close(ctx)`.
- `config/config.go` — add `UsageAnalytics *bool`, `UsageRetentionRawDays/HourlyDays/DailyDays int`
  (all `omitempty`) + `GetUsageConfig()` accessor. Defaults applied in the getter, not on disk.

## Implementation Steps
1. `usage/record.go` — struct + `Endpoint`/`InSource`/`ErrClass` constants.
2. `usage/jsonl.go` — `store` type: `Append`, day roll, byte cap, `Close`. Unit test roundtrip.
3. `usage/recorder.go` — channel, writer goroutine, drop counter, `Close(ctx)` drain with deadline.
4. `usage/errclass.go` — classifier signature `func Classify(err error, quota bool) string`.
5. `config/config.go` — `UsageConfig` struct + getter with defaults (enabled=true, 7/7/90).
6. `proxy/usage_meta.go` — `reqMeta`, `buildReqMeta(r *http.Request, endpoint string, stream bool)`,
   `normalizeClient(ua string)`, `(m *reqMeta) success(...)` / `(m *reqMeta) failure(...)` builders
   so each call site is a **one-liner**.
7. Wire `Handler.usage` in `NewHandler`; nil when disabled.
8. Thread `reqMeta` through the 6 sub-handlers (mechanical signature change; compile-driven).
9. Add the record call at each of the 6 success sites and each failure site.
10. `main.go` graceful shutdown + `Handler.Close`.
11. `go build ./...` then `go test ./...` — existing tests must be untouched.

## Todo List
- [x] `usage/record.go`
- [x] `usage/jsonl.go` + day roll + byte cap
- [x] `usage/recorder.go` non-blocking + drain-on-close
- [x] `usage/errclass.go`
- [x] `config` usage settings + defaults
- [x] `proxy/usage_meta.go` incl. client-label normalization
- [x] `Handler.usage` field + `NewHandler` construction + `Handler.Close`
- [x] Thread `reqMeta` through 6 sub-handler signatures
- [x] Record at 6 success sites
- [x] Record at all failure sites (incl. the 503 "no accounts" paths)
- [x] `main.go` SIGINT/SIGTERM → `srv.Shutdown` → `handler.Close`
- [x] `go build ./...` + `go test ./...` green (see report: failure set identical to unmodified tree)

## Success Criteria
- Test: a fake completion produces exactly 1 JSONL line with the expected field values.
- Test: filling the channel drops records and increments `Dropped()` without blocking (send a
  burst of 5000 with a stalled writer; the call returns in < 10 ms total).
- Test: `Close` flushes buffered records; reopening the file shows all non-dropped records.
- Test: byte cap stops appends and does not error the request path.
- Manual: `kill -TERM` on a running server leaves a well-formed JSONL file (no truncated line).
- `git diff` shows zero behavioral change to the existing counters.

## Risk Assessment
| Risk | L×I | Mitigation |
|---|---|---|
| Threading `reqMeta` through 6 signatures introduces a regression in the streaming paths | M×H | Signature change is compile-enforced; run the full existing `proxy` test suite (`handler_test.go`, `responses_handler_test.go`, `kiro_test.go`) unchanged. No logic moves. |
| Writer goroutine leak on repeated `NewHandler` in tests | M×M | `Close(ctx)` idempotent; tests use `t.Cleanup(h.Close)`. Recorder is nil-safe when disabled. |
| Disk fills on a busy instance | L×H | Per-file byte cap (phase 01) + retention purge (phase 02); both tested. |
| Record loss on SIGKILL / power loss | M×L | Accepted. Buffered ≤ 1 s of records. Aggregates are re-derivable from JSONL (phase 02 replay). Documented. |
| Free-text model names blow up cardinality | M×M | Raw JSONL is unaffected (it is a log); the cap lives in phase 02's rollup layer. |
| `os.Rename` semantics on Windows | L×M | Only used for rollups (phase 02); already proven by `proxy/responses_store.go:77`. |

## Security Considerations
- **No prompt/response content is ever placed in a `Record`.** Reviewer must grep the diff for
  `content`, `Text`, `System`, `Messages` inside `usage/` and reject any hit.
- `data/usage/` created 0700, files 0600 (matches `config.Save` 0600).
- The client label is derived from an attacker-controlled header → normalize + truncate at write
  time, and escape at render time (phase 04/05).
- Account email is **not** stored in the record (only `AccountID`), so a leaked JSONL file does not
  expose credentials or identities; the admin API resolves emails at query time.

## Next Steps
Unblocks phase 02 (rollups consume the same `Record` via the `Aggregator` interface).
