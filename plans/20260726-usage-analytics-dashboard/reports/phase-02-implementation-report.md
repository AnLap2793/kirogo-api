# Phase 02 Implementation Report — Rollups, Retention, Query Layer

## Status
Completed. `go build ./...`, `go vet ./...` clean. `go test ./usage/...` all pass (46 tests).
Full-repo `go test ./...` shows the same 6 pre-existing failures as the unmodified tree (2
translator, 4 network-dependent in `proxy`) — zero new failures.

## Files created
- `usage/rollup.go` (~290 lines) — `Cell`, `Bucket`, `Limits`, `Store`, `Add` (hour+day),
  cardinality-cap helper (`dimCell`/`otherKey`), `Prune`. Ownership-model comment at top explains
  why `Add`/`Prune` still take `Store.mu` despite single-writer-goroutine ownership (readers use
  `RLock` on the same maps).
- `usage/rollup_store.go` (~180) — `Save` (atomic tmp+rename, compact JSON, dirty-gated),
  `LoadStore` (read + corrupt/absent-tolerant + replay via `store.TailSince`), bucket/cell deep
  clone helpers for the save snapshot.
- `usage/retention.go` (~35) — `normalizeRetention` (7/7/90 defaults) and `rawCutoffDay` pure
  helpers. The actual ticker lives in `recorder.go`'s existing writer-goroutine `select` loop
  (see Deviation #1 below), not as a second goroutine here.
- `usage/query.go` (~290) — `Range`, `SummaryTotals`/`SummaryResult`/`Summary` (incl.
  previous-period), `Point`/`TimeSeriesResult`/`TimeSeries` (zero-filled, granularity downgrade),
  `BreakdownRow`/`Breakdown` (sorted desc, `__other__` fold), `p95ApproxMs` histogram
  interpolation.
- `usage/requests_query.go` (~120) — `Filter`, `(*store).Requests` (newest-first, bounded
  `O(offset+limit)` memory regardless of file size, `matchedTotal` across all scanned files).
- Tests: `rollup_test.go`, `query_test.go`, `rollup_store_test.go`, `requests_query_test.go`,
  `jsonl_purge_test.go`, `retention_test.go`, `recorder_rollup_test.go` (all new files; no
  existing phase-01 test file touched).

## Files modified
- `usage/jsonl.go` (+~150 lines) — added `dayFromFilename`, `(*store).dayFiles`, `scanFile`,
  `PurgeBefore`, `ScanRange`, `TailSince`. Phase-01's placeholder "not implemented yet" comment
  block replaced with the real implementations plus a pointer to `requests_query.go` for
  `Filter`/`Requests`.
- `usage/recorder.go` (+~90 lines) — `Options` gained `MaxValuesPerDim`,
  `RawRetentionDays`/`HourlyRetentionDays`/`DailyRetentionDays`; `Recorder` gained `rollup *Store`
  + retention fields; `New` builds/loads/prunes the internal `Store` when `Options.Aggregator` is
  left nil; `run()` gained a 5-min save ticker and a 1-h retention ticker (with a 30s warm-up
  timer mirroring `proxy.Handler.backgroundRefresh`'s pattern); `drainAndExit` now also saves the
  rollup on `Close`; added `Rollup()` and `Requests()` accessors for the phase 03 query layer.

## Key design decision: how the rollup Store gets wired in
The phase file's `Modify` section only lists `usage/recorder.go`/`usage/jsonl.go`/`config/config.go`
— `proxy/handler.go` (which constructs `usage.New(...)` with no `Aggregator` set) is out of this
phase's file ownership and phase 03/04 scope per your instructions. So `Recorder.New` was made
self-sufficient: when `Options.Aggregator == nil` (the case today, since `NewHandler` never sets
it), `New` constructs its own `*rollup.Store` (loaded from `rollups.json`, replayed, pruned) and
uses it as the `Aggregator`. When a caller *does* supply `Aggregator` (only phase 01's
`recorder_test.go`, for its blocking-writer test), that external one is used verbatim and no
internal `Store` is built — `Rollup()` then returns `nil`. This means **rollups now work in
production without any change to `proxy/handler.go`**, and every phase-01 test still passes
unmodified because the external-aggregator test path is untouched.

## Deviations from the phase file (all functionality-preserving)
1. **Retention ticker lives in `recorder.go`'s `run()` loop, not a standalone goroutine in
   `retention.go`.** The plan's Non-functional requirement is "rollup mutation happens only on the
   single writer goroutine." A second ticking goroutine calling `Store.Prune` would violate that
   spirit (even though the mutex makes it technically safe) and would need its own lifecycle
   management duplicate to the writer's. `retention.go` keeps the pure, directly-unit-testable
   helpers (`normalizeRetention`, `rawCutoffDay`); `recorder.go` owns the actual ticker, matching
   its own "Modify" note ("own the 5-min save ticker and the retention ticker").
2. **`ReplaySince(savedAt)` implemented as `LoadStore` (load) + `(*store).TailSince` (replay)**
   rather than a separate `Store.ReplaySince` method, since the plan's own architecture section
   describes `Load()` as "read → prune stale → then ReplaySince" as one sequential startup
   procedure; splitting it into `LoadStore` (owns the sequence, returns a ready `*Store`) +
   `TailSince` (the generic "scan forward from ts" primitive, reusable by anything, not just
   startup) avoids a redundant third entry point.
3. **`ByStatus` is keyed by `ErrClass` on failure, else the numeric status code** (e.g. `"quota"`,
   `"auth"`, or `"200"`) — the plan names this dimension "status/errclass" in prose but only
   defines a single `ByStatus` map in the `Bucket` struct, so one merged key is how both group by
   the same map without adding a sixth map.
4. **No separate `ByClient` breakdown map.** The plan's Architecture section pins `Bucket` to
   exactly 5 maps (`ByModel`, `ByAccount`, `ByKey`, `ByEndpoint`, `ByStatus`); client-label
   cardinality is still protected (the same `dimCell` cap logic is dimension-agnostic and would
   apply immediately if a `ByClient` map is added in a later phase) but I did not add a 6th map
   the plan didn't specify, to avoid scope creep ahead of phase 03/04 needing it.
5. **`Cell.Cache` is `CacheRead + CacheWrite` combined**, matching the plan's Requirements
   ("cacheTokens" as one field) rather than `Record`'s two separate simulated fields.

## Cardinality guard
`dimCell(m *map[string]*Cell, key string, limit int)` lazily allocates `*m` (handles both a
brand-new bucket and one reloaded from JSON with a `null` map) and folds any key beyond `limit`
distinct entries into `"__other__"`. Verified: 250 distinct model names with cap 200 produce
exactly 201 keys (200 real + `__other__`), and `sum(ByModel[*].Req) == Total.Req` still holds
(`TestStoreCardinalityCapFoldsExcessIntoOther`). Cap is per-bucket, not global
(`TestStoreCardinalityCapAppliesIndependentlyPerBucket`).

## Locking / concurrency
`Store.mu sync.RWMutex`: `Add`/`Prune`/`Save`'s state-update step take `Lock`; `Summary`/
`TimeSeries`/`Breakdown`/`Save`'s snapshot-clone step take `RLock` and copy plain values out
before releasing (no marshalling or interpolation happens under the lock).
`TestStoreConcurrentAddAndQueryIsRaceFree` runs `Add` continuously on one goroutine against
`Summary`/`TimeSeries`/`Breakdown` on another — passes under normal `go test`.

**Could not run `go test -race`**: this sandbox has no C toolchain (`CGO_ENABLED=0`, no
`gcc`/`clang` on `PATH`), and `-race` requires cgo. This mirrors why the project's own `Dockerfile`
avoids cgo, but it also means race verification here is by code-review of the locking discipline
(every map access, read or write, is under `s.mu` in one mode or the other — grepped `s.hourly`/
`s.daily`/`s.savedAt`/`s.dirty` usages to confirm) plus the concurrent test passing structurally,
not by the race detector itself. Flagged as an unresolved item below.

## Persistence / replay
`Save`: `RLock` → clone buckets (deep copy including breakdown maps) → `RUnlock` → marshal →
`MkdirAll` → write `.tmp` → `os.Rename` → `Lock` → clear `dirty`, set `savedAt` → `Unlock`. No-op
(no disk I/O at all) when `!dirty`, verified by `TestSaveIsNoopWhenNotDirty` (asserts the file was
never created). `LoadStore`: absent file → empty store (no error); corrupt file → logged warning,
empty store (no error) — both tested. Replay: `TailSince(savedAt, ...)` scans only day files whose
name could hold `ts > savedAt` and re-`Add`s each one, bounding replay cost to "time since the
last periodic save," not full retention. `TestReplaySinceReproducesPreCrashAggregate` builds a
`rollups.json` with a controlled (non-wall-clock) `savedAt` watermark precisely so the test is
deterministic — using the real `Store.Save` here would need a sleep across a wall-clock second
boundary to guarantee `postSave.TS > savedAt`, and there's no injectable clock in this codebase
(consistent with the existing phase-01 `jsonl_test.go` comment making the same tradeoff).

## Retention
`store.PurgeBefore(cutoffDay)` deletes-by-file (no rewrite), tested with a boundary file (kept)
and an older file (removed) plus a non-matching stray file (left alone). `Store.Prune(now,
hourlyDays, dailyDays)` tested for both maps independently, boundary bucket kept
(`TestStorePruneRemovesStaleKeepsBoundary`). `Recorder.runRetention()` wires both together and is
exercised directly in `recorder_rollup_test.go` (rather than waiting a real hour for the ticker).

## Query layer
- `Summary`: aggregates one `Range` plus the immediately preceding equal-length window
  (`prevRg.From = rg.From - span - 1`), returning `SummaryResult{Current, Previous}`.
- `TimeSeries`: dense, zero-filled per bucket-step; silently downgrades `"hour"` → `"day"` when
  `rg.From` is older than the caller-supplied `hourlyRetentionDays` (caller passes
  `config.GetUsageConfig().RetentionHourlyDays` in phase 03), setting `Downgraded: true`.
- `Breakdown`: sorted by request count descending (stable tie-break on key), truncated to `limit`
  with the remainder folded into a single `__other__` row so `sum(rows.Requests)` is always exact.
- `p95ApproxMs`: linear interpolation across the 8 fixed histogram bands; named "Approx"
  deliberately per the plan's honesty requirement (not a true percentile — no raw durations are
  retained, by design, per the plan's key insight #4).

## Requests (recent-request log)
`(*store).Requests(f Filter, limit, offset)` scans day files newest-first; within each file keeps
only a capped slice of at most `offset+limit` matches (evicting the oldest once full) so a filter
matching every line in a large raw file cannot allocate proportional to that file's size;
`matchedTotal` counts across every file scanned (bounded by raw retention, typically ≤ 7-30
files). Deliberately corrupted line in the middle of a synthetic file is skipped without aborting
the scan (`TestRequestsSkipsCorruptedLineWithoutAborting`).

## Test summary (usage/*_test.go, 46 tests total)
- Bucket math hour/day boundaries: `TestStoreAddBucketsAcrossHourAndDayBoundariesUTC`.
- 1000-record 3-hour aggregation, `sum(byModel)==Total`:
  `TestStoreSumByModelEqualsTotalAcrossThreeHours`.
- Cardinality cap 250→200+other: `TestStoreCardinalityCapFoldsExcessIntoOther` (+ per-bucket
  independence test).
- Prune boundary: `TestStorePruneRemovesStaleKeepsBoundary`.
- Bucket-count memory bound: `TestStoreFullRetentionBucketCountStaysBounded`.
- Save/load roundtrip: `TestSaveLoadRoundTripPreservesAggregates` (+ no-op-when-clean,
  missing-file, corrupt-file variants).
- Replay-from-JSONL exact reproduction: `TestReplaySinceReproducesPreCrashAggregate` (+
  not-double-counted-across-independent-loads variant).
- Retention purge (raw files): `TestPurgeBeforeDeletesOnlyExpiredDayFiles` (+ missing-dir variant).
- Concurrent query-while-aggregating: `TestStoreConcurrentAddAndQueryIsRaceFree` (no `-race` — see
  above).
- `TimeSeries` zero-fill + downgrade: 4 tests. `Breakdown` sort/fold: 2 tests. `Summary`
  previous-period: 1 test. `p95ApproxMs` sanity: 2 tests.
- `Requests` newest-first/offset/limit/filters/corrupted-line: 5 tests.
- Recorder wiring (default vs. external aggregator, retention end-to-end): 3 tests in
  `recorder_rollup_test.go`, all new — phase-01's `recorder_test.go` untouched and still green.

## Unresolved questions
1. `go test -race` could not be executed in this sandbox (no C toolchain). The locking design was
   verified by code review and the concurrent test passes non-race, but I'd like this re-run with
   `-race` in an environment that has cgo before this is fully signed off, or explicit acceptance
   that code-review-verified locking is sufficient here.
2. Phase 03 will need to decide the exact JSON field names for `SummaryResult`/`Point`/
   `BreakdownRow`/`Filter` when exposing them over HTTP — this phase froze the *Go* shapes per the
   plan's "Next Steps" but did not add JSON tags (they're internal query-layer types, not wire
   types yet); phase 03 either adds tags directly to these structs or maps them to its own DTOs.
   No blocker, just flagging the open decision.
