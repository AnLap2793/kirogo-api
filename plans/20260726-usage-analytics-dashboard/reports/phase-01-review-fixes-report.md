# Phase 01 Review Fixes — commit cdf950b baseline, branch feat/usage-analytics-dashboard

Applied all M1/O1/O2/m2/m5/m6/m7 fixes from `phase-01-review-report.md` (m3/m4 explicitly out of scope, accepted as-is). See report's new "## Fix disposition" section for per-finding detail.

## Files changed
- `main.go` (+~20 lines): separate `handlerCloseTimeout` (5s) context for `handler.Close`, created after `srv.Shutdown` returns (M1). Second-SIGINT force-exit goroutine (m7).
- `proxy/usage_meta.go` (+~25 lines): `successFields.Attempts` field; `success()`/`failure()` now truncate `ModelReq`/`Model` via new `truncateModelField` (m2) and clamp `Attempts` via new `clampAttempts` before the int8 cast.
- `proxy/handler.go` (6 lines changed): all 4 success-record call sites in this file now pass `Attempts: attempt + 1`.
- `proxy/responses_handler.go` (2 lines changed): both success-record call sites now pass `Attempts: attempt + 1`.
- `usage/jsonl.go` (+~6 lines): `rollLocked` logs at warn on pre-roll flush/close error instead of discarding it (m5).
- `usage/recorder_test.go` (2 lines changed): overflow-drop timing bound relaxed 10ms → 100ms (m6).
- `proxy/usage_meta_test.go` (new, ~85 lines): unit tests for m2 (truncation, incl. exact-boundary), O2 (Attempts passthrough), and the new `clampAttempts` int8-safety helper.

## Not changed (per task scope)
- **O1 (400-class failures unrecorded):** verified — every 400-rejection site in the 3 inference endpoints occurs before `buildReqMeta` runs. No site qualified for a failure Record without restructuring entry-handler ordering, which was explicitly out of scope. Left as-is; documented in the review report.
- **m3 (byte-cap overshoot-by-one-record):** explicitly out of scope per task.
- **m4 (`Close` doesn't wait for stats-saver save):** explicitly out of scope per task.

## Verification
```
go build ./...        # clean
go vet ./...           # clean
go test ./usage/... ./config/...   # all pass
go test ./...           # same 6 pre-existing baseline failures (2 translator, 4 network-dependent
                         # proxy tests), zero new failures
```

New tests (`proxy/usage_meta_test.go`): `TestSuccessTruncatesModelFields`, `TestFailureTruncatesModelFields`, `TestTruncateModelFieldBoundary`, `TestSuccessPopulatesAttempts`, `TestClampAttemptsCapsAtInt8Max` — all pass.

No new dependencies. No files outside the fix scope touched. Working tree not committed (per instructions).

## Unresolved questions
None — O1's disposition (why no code change) is the only nuance and is documented above and in the review report's fix-disposition table.
