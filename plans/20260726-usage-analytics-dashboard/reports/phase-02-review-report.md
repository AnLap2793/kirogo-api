# Phase 02 Review — rollups, retention, query layer (commit cdf950b)

Reviewer scope: `git show cdf950b` only. HEAD c9b6edb changes (jsonl.go log lines) not in scope.
Verified: `go test ./usage/...` green. Static race review in lieu of `-race` (no cgo on host).

## Verdict
Solid phase. Bucket math correct, cardinality cap is real pre-insert DoS protection, locking
discipline is clean. No critical issue. 4 medium findings — 3 are crash/edge windows, 1 is a
dead config knob that phase 03 must wire.

## Medium

### M1. Crash-replay undercount: queued records with TS ≤ savedAt are lost from rollups
`rollup_store.go:56` stamps `savedAt = time.Now()` after the clone. `Save` runs from the writer
goroutine's `saveTicker` case (`recorder.go:220`), so records still sitting in `r.ch` at save
time (queue up to 1024; select picks the ticker case even with a non-empty channel) have
`TS ≤ savedAt` (TS = completion time, `proxy/usage_meta.go:100`) but are appended to JSONL and
Add-ed only *after* the save. Hard crash before the next save → those records exist in JSONL,
are absent from the snapshot, and replay (`ts > savedAt`, `jsonl.go:318-324`) skips them
forever. Silent permanent aggregate undercount; raw log stays correct.
Fix (cheap): in `saveRollup`, drain `r.ch` (same non-blocking loop as `drainAndExit`) before
`rollup.Save` — writer goroutine owns both, shrinking the window to microseconds.
Related: the `rollup_store.go:76-83` comment claims a concurrently-added record "would be
replayed on a crash" — untrue when its ts ≤ savedAt; same root cause (moot today since Save is
single-goroutine, but the comment codifies wrong reasoning).

### M2. Configured retention is dead config until wired
`proxy/handler.go:229-232` passes only `Dir`+`Enabled`; `usageRetentionRawDays/HourlyDays/
DailyDays` (`config/config.go:229-231`, surfaced via `GetUsageConfig`) never reach
`usage.Options` — recorder silently uses hardcoded 7/7/90 (`retention.go:11-13`). A user who
*lowers* retention (privacy) keeps data longer than configured. Implementation report defers
this to phase 03 (handler.go out of phase-02 file ownership) — acceptable as a deviation, but
it MUST land in phase 03; flagging so it doesn't fall through.

### M3. rollups.json is a single point of failure for >7-day daily history, with no fsync
`Save` (`rollup_store.go:68-74`) does WriteFile(tmp)+Rename without fsync. On Windows,
`os.Rename` = MoveFileEx(REPLACE_EXISTING); without FlushFileBuffers a power loss can persist
the rename but not the data → truncated/corrupt file. `LoadStore` then silently starts empty
(`rollup_store.go:139-141`) and replay can only rebuild from raw JSONL = last 7 days. Daily
buckets are kept 90 days → up to ~83 days of daily aggregates unrecoverable from one bad write.
Suggest: fsync tmp before rename; keep previous file as `.bak` and fall back to it on corrupt
load; move the corrupt file aside (forensics) instead of overwriting at next save.

### M4. TimeSeries zero-fill is unbounded by input range
`query.go:202-236`: point count = `(To-From)/step+1` with no cap. `From=0, Gran:"day"` →
~20k Points; `Gran:"hour"` with `hourlyRetentionDays<=0` (downgrade guard skipped,
`query.go:194`) → ~500k Points ≈ 40 MB allocated *while holding RLock*, which blocks the writer
goroutine's `Add` (Lock) → queue fills → records dropped. Admin-authenticated input, but phase
03 must clamp `From/To` (e.g. From ≥ now − dailyRetention, and/or cap points ~2k) before
exposing this over HTTP.

## Low

- **L1** `Summary` previous window off-by-one under the aligned-To convention: `query.go:66-67`
  `prevRg = [From-span-1, From-1]`. Exact only when callers use `To = From + N*step − 1`
  (the convention the test at `query_test.go:158` uses). If phase 03 passes `To = From + N*step`
  or `To = now`, Previous covers one bucket less than Current → biased deltas. Document the
  contract on `Range` or derive prev as `[From-span-step, From-step]`.
- **L2** `Prune` sets `dirty = true` unconditionally (`rollup.go:290`) even when nothing was
  deleted → hourly retention tick forces a full rollups.json rewrite every 5-min save on an
  idle instance. Set dirty only when a delete happened.
- **L3** `dayFromFilename` (`jsonl.go:189`) uses lenient `time.Parse` — accepts non-zero-padded
  `requests-2026-7-2.jsonl`, whose day string then misorders under the lexical compares in
  `PurgeBefore`/`ScanRange` (kept forever / wrongly skipped). Writer never creates such names;
  add `len(day)==10` for robustness against stray files.
- **L4** `Requests` (`requests_query.go:83-111`) scans *every* day file fully even after
  `offset+limit` candidates are collected, to compute `matchedTotal` — worst case
  rawDays × 64 MiB JSON-decoded per admin page view. Memory is bounded (good) but CPU/IO is
  not; spec accepted "bounded by file count", so observational — consider a cheaper total
  (estimate, or stop counting past a ceiling).
- **L5** `fileMatches = fileMatches[1:]` eviction (`requests_query.go:94`) makes the next
  append reallocate ~`need` elements — O(matches × need) copy churn on permissive filters.
  Ring buffer or copy-down would fix; GC churn only.
- **L6** Clock stepped backwards between a record's TS stamp and `Save` makes
  `savedAt < record.TS` for an already-snapshotted record → replayed again on crash-restart =
  double count. Rare; note only (future-clamp handles the forward direction, `rollup.go:146`).
- **L7** `aggregateRange` accumulates into `Cell` (int32 `Req/Err`) across up to 90 daily
  buckets — overflow at 2.1B requests/window. Theoretical; widen to int64 accumulators if ever
  relevant.
- **L8** `Recorder.Rollup()` returns nil when an external Aggregator is set
  (`recorder.go:156-161`); every query method on a nil `*Store` panics (mutex nil deref).
  Phase 03 must nil-check (only test paths set Aggregator today).

## Focus-area verification (per review brief)

1. **Bucket math** — `hourStart`/`dayStart` (`rollup.go:131-140`) are pure UTC truncation;
   correct at boundaries (verified by `TestStoreAddBucketsAcrossHourAndDayBoundariesUTC`).
   Prune keeps the boundary bucket (`start < cutoff` delete). TimeSeries downgrade cutoff
   (`query.go:195`) uses the same `hourStart(now − retention)` as Prune — consistent, no gap
   band. Downgrade correct; only reachable when caller passes retention > 0 (see M4).
2. **Cardinality cap** — enforced *before* insert (`rollup.go:256`: `!exists && len >= limit`
   → key becomes `__other__`), so each map is hard-bounded at limit+1 keys. Fold is
   deterministic given record order (JSONL replay preserves append order → same fold).
   Per-bucket maps × bucket count is bounded because TS is server-stamped (completion time) and
   future-clamped; a client cannot mint arbitrary buckets. Worst case ≈ 260 buckets ×
   5 dims × 201 keys ≈ ~45 MB — inside the plan's ~50 MB bound (tight but only under sustained
   full-cardinality adversarial traffic; realistic is far lower). Corollary: adversarial
   rollups.json ≈ 20-25 MB vs the plan's <5 MB target — cap is what bounds it; fine.
3. **Persistence** — tmp+rename correct on Windows for process-crash atomicity; power-loss gap
   = M3 (no fsync). Replay watermark: no double-count on clean restart or normal crash
   (snapshot records always have TS < savedAt); the loss direction is M1; clock-back edge is
   L6. `TailSince(since)`→`ScanRange(since+1, now+24h)` gives strict `ts > savedAt` and the
   day-file preselection is safe (a record's file day ≥ its TS day, so no in-range record can
   hide in a skipped older file). savedAt==0 first run → bounded full rebuild (raw retention).
4. **Retention purge** — `PurgeBefore` keeps `day >= cutoffDay`; cutoff = today−rawDays so
   today's (open) file is never touched; stray files ignored via `dayFromFilename` (modulo L3);
   delete-by-file, no rewrite. Bucket eviction correct both maps, independent day counts.
5. **Locking** — statically clean: every access to `hourly/daily/dirty/savedAt` is under `mu`
   (Add/Prune/Save-commit take Lock; aggregateRange/TimeSeries/Breakdown/Save-clone take RLock
   and deep-copy out; `restoreInto` runs pre-publication). Recorder fields are set once in
   `New` before the goroutine starts; `dropped` is atomic. `Requests` shares no memory with
   the writer (file reads only; torn tail line skipped by unmarshal-failure). I found nothing
   `-race` would flag. Residual: `-race` still unrun anywhere (no cgo on this host either).
6. **Memory bounds** — see item 2; TimeSeries allocation is the one unbounded path (M4).

## Deviations in implementation report — all verified sound
1. Retention ticker in `run()` select loop: correct, strengthens single-writer ownership.
2. `LoadStore` + `TailSince` instead of `Store.ReplaySince`: equivalent, fewer entry points.
3. `ByStatus` = ErrClass-or-status merged key: matches the single-map struct in the plan; keys
   can't collide (ErrClass values are non-numeric).
4. No `ByClient` map: per plan's 5-map pin; `Filter.Client` still works on raw scan.
5. `Cache = CacheRead + CacheWrite`: matches plan's single `cacheTokens`.

## Positive
- Pre-insert cardinality guard is genuine DoS protection, not cosmetic.
- Save is truly no-op when clean (no disk touch), clone-then-marshal-outside-lock done right.
- Corrupt/absent rollups.json and corrupt JSONL lines never abort startup or scans.
- Requests memory bound O(offset+limit) holds regardless of filter permissiveness.
- Ownership-model comment at `rollup.go:9-21` is exactly the doc a future maintainer needs.

## Unresolved questions
1. `-race` remains unexecuted (no C toolchain on this host either) — static review found no
   race; recommend one `-race` run on a cgo-capable machine before phase 07 sign-off.
2. M1 fix (drain-before-save) vs. accepting the crash-undercount window — needs a decision;
   one-line-ish change if accepted.
3. Phase 03 owners: wire retention config (M2), clamp Range (M4), nil-check `Rollup()` (L8),
   adopt the `To = From + N*step − 1` window convention (L1). Phase 03 is in flight in this
   tree now — these should go on its checklist.

## Internal fixes (M1/M3/avgMs/minDurationMs)

Applied post-phase-03, on `feat/usage-analytics-dashboard`. `go build`/`go vet` clean;
`go test ./...` shows the same 6 pre-existing failures (2 translator, 4 network-dependent) as
before these changes — zero new failures.

### M1 — crash-replay undercount: FIXED
`Recorder.saveRollup` (`recorder.go`) now calls a new `drainQueued()` helper first — the same
non-blocking "drain until empty" loop `drainAndExit` already used, extracted so both call sites
share it. Every record already sitting in `r.ch` when the save ticker fires is appended (raw
JSONL + rollup `Add`) *before* `Store.Save` clones state and stamps `SavedAt`, so no record can
have `TS <= SavedAt` without also already being reflected in the snapshot that watermark
describes. `drainAndExit` now delegates to `drainQueued()` too (dedup, same behavior).
Regression test: `TestSaveRollupDrainsQueuedRecordsBeforeStampingSavedAt`
(`recorder_rollup_test.go`) — builds a `Recorder` by hand, places a record directly in `r.ch`,
calls `saveRollup()`, "crashes" (nothing else touches disk), then asserts a fresh `LoadStore`
still reports the record. Fails without the fix (record's `TS <= SavedAt` from the un-drained
`Save`, and it's not yet in the snapshot either).

### M3 — rollups.json durability: FIXED
`Store.Save` (`rollup_store.go`) now writes the tmp file via a new `writeFileFsync` helper
(`OpenFile` + `Write` + `Sync` + `Close`) instead of `os.WriteFile`, so the rename that follows
is only ever pointed at data that has actually reached disk. Before that rename, the
previously-committed `rollups.json` (if any) is rotated to `rollups.json.bak` via
`os.Rename(path, bak)` — itself an atomic replace, same as the main commit rename — so a
one-generation-old good snapshot always survives the next save. `LoadStore` gained a
`readRollupDoc(path) (doc, ok, err)` helper used for both the primary path and, when the primary
is missing/corrupt, the `.bak` path: primary failure now falls through to `.bak` before giving up
and starting empty. Regression tests: `TestSaveFsyncsBeforeRenameAndRotatesBackup` (no `.bak`
after the first save, `.bak` present after the second) and
`TestLoadStoreFallsBackToBackupWhenPrimaryCorrupt` (corrupt the primary post-second-save, assert
`LoadStore` recovers the first save's aggregate from `.bak`) in `rollup_store_test.go`.

### avgMs in breakdowns: FIXED
`Cell` (`rollup.go`) already carried `DurSum` per dimension key (it was needed for
`SummaryTotals.AvgDurMs`/`Point.AvgDurMs` and folds correctly via `Cell.merge` — no rollup.go
change was actually required here, despite the original ask; the gap was entirely in
`query.go`'s flatter `BreakdownRow` shape discarding it). `BreakdownRow` (`query.go`) gained an
`AvgMs float64` field. `Store.Breakdown` was restructured to keep working with `*Cell` (which has
`DurSum`) through sorting *and* the `__other__` fold, converting to `BreakdownRow` only at the
very end — so the folded remainder row's `AvgMs` is a true sum/count over everything it absorbed,
not an approximation reconstructed from already-rounded per-key averages. Wired through
`proxy/admin_usage_views.go`: `usageBreakdownRow` gained `avgMs` (JSON), populated in
`toBreakdownRowView` from `row.AvgMs`. Value is left unrounded (same precision as
`usageTotalsView.AvgDurationMs`/`usagePoint.AvgMs`, both also raw `sum/count` floats) rather than
rounded to an integer, for consistency across the three sibling fields — noted here since the
task phrasing said "rounded"; happy to round if phase 04 wants integer ms display. Tests:
`TestBreakdownExposesAvgMsIncludingOtherFold` (`usage/query_test.go`, exact + folded-row math) and
`TestUsageBreakdownExposesAvgMs` (`proxy/admin_usage_test.go`, wire-level).

### minDurationMs as a real filter: FIXED
`usage.Filter` (`requests_query.go`) gained `MinDurationMs int32` (`0` = any, same convention as
`Status`), checked in `Filter.match` alongside every other field — so it's applied during the
store's single bounded scan, not after. `proxy/admin_usage.go`'s `apiUsageRequests` now passes
`minDurationMs` straight into the `usage.Filter{}` literal and calls `h.usage.Requests(filter,
limit, offset)` directly; the `filterByMinDuration`/`pageSlice` post-fetch workaround functions
were deleted from `admin_usage_params.go` (no longer used anywhere). Consequence: `total` in the
`/usage/requests` response is now exact under `minDurationMs` (previously reflected the
*pre-filter* base match count), and a deep page can no longer under-fill below `limit` while
matching-but-fast older records exist further back — the limitation flagged in the phase-03
report's Deviations section no longer applies. Tests: `TestRequestsFiltersByMinDurationMs`
(`usage/requests_query_test.go`, store-level exact total) and the strengthened
`TestUsageRequestsFiltersByMinDurationMs` (`proxy/admin_usage_test.go`, now also asserts
`total == 1`, not just the row content).
