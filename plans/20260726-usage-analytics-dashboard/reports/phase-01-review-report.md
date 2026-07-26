# Phase 01 Review — commit 30bd9d3 (usage metrics core)

Reviewer: code-reviewer | Date: 2026-07-26 | Scope: `git show 30bd9d3` only (isolated worktree; working-tree phase-02+ files excluded).

## Verification performed
- `go build ./...` + `go vet ./usage/ ./proxy/ ./config/` at 30bd9d3: clean.
- `go test -count=3 ./usage/`: pass all 3 runs. `./config/`: pass.
- `./proxy/`: 6 failures = known baseline (2 translator + 4 upstream-400 tests). No new failures.
- `go test -race ./usage/` **could not run**: no cgo toolchain (gcc absent) on this Windows host. Static race analysis done instead (below).
- Privacy grep of diff (`content|Text|System|Messages|Email` in usage/ + usage_meta.go): clean. Record carries counts/ids/labels only; AccountID not email.
- All 6 sub-handler call sites verified (handler.go:858,860,1583,1585; responses_handler.go:121,126; handler_test.go:101). No caller passes nil meta; auth-disabled path yields `APIKeyID:""` via `apiKeyIDFromContext` exactly as the old code did.
- All 8 failure record sites verified: `excluded[account.ID]=true` precedes the record, so `Attempts` consistently includes the failing account; every path emits exactly 0 or 1 record per request (mid-stream failure `return`s, retryable failure `continue`s without recording).
- Existing counter calls (`recordSuccessForApiKey`/`RecordSuccess`/`UpdateStats`/`promptCache.Update`) byte-identical apart from `apiKeyID` → `meta.APIKeyID` (same value, same point in flow). config.go region-comment and apiImportCredentials hunks are gofmt whitespace only. Zero wire-behavior change confirmed.

## Critical
None.

## Major

### M1. Shared 10s shutdown context can starve `handler.Close`, losing the very records graceful shutdown exists to save
`main.go:106-115`: `srv.Shutdown(shutdownCtx)` and `handler.Close(shutdownCtx)` share one 10s budget. LLM SSE streams routinely run >10s; with one in flight, `Shutdown` blocks the full 10s, returns error, then `Close` receives an already-expired ctx → `recorder.Close` (usage/recorder.go:169-180) hits `ctx.Done()` immediately, returns without waiting for drain, and `store.Close()` is never called. `main` returns, process exits, up to 32 KB of bufio-buffered records + the full queue are lost. This defeats the commit's own stated purpose ("mid-request SIGTERM would drop... records") in the most common slow-shutdown scenario.
Related: after a timed-out `Shutdown`, in-flight handlers are still running and call `h.usage.Record` concurrently with/after `Close` — violating `Close`'s documented precondition; those sends land in a reader-less buffered channel and vanish without incrementing `Dropped` (contradicts "never silently lost", spec line 47).
**Fix:** give `handler.Close` its own fresh short timeout (e.g. `context.WithTimeout(context.Background(), 3*time.Second)`) after `Shutdown` returns; optionally log `Dropped()` at exit.

## Minor

### m2. `ModelReq` is unbounded attacker-controlled text stored verbatim
`proxy/usage_meta.go:36` (`ModelReq: modelReq` in buildReqMeta): unlike `Client` (normalized+truncated 32B), the requested model is stored raw. A client can send a multi-MB `model` string → multi-MB JSONL line per request. Spec (phase file line 219) accepts cardinality risk but not length. Suggest truncating (e.g. 128 bytes) at capture. `Model` (mapped) is resolver output, lower risk.

### m3. Byte cap checked before write → single append can overshoot `MaxRawFileBytes`
`usage/jsonl.go:66-73`: `written >= maxBytes` is tested before marshaling; the record that crosses the cap is written in full. Normally ~200 B slop, but combined with m2 the overshoot is unbounded. Check `written + len(data) > maxBytes` (or fix m2 and accept the slop).

### m4. `Handler.Close` doesn't wait for `backgroundStatsSaver`'s final save
`proxy/handler.go:260-267` closes `stopStatsSaver`, which triggers `saveStats()` in the goroutine (handler.go:1342-1344), but nothing waits for it; process exit races the final stats write. Strictly an improvement over the old never-closed baseline, but the exit-save is best-effort-only. A done-channel ack would make it deterministic.

### m5. Day-roll flush/close errors swallowed
`usage/jsonl.go:99-104` (`rollLocked`): `_ = s.writer.Flush()` / `_ = s.file.Close()` — a disk error at UTC-midnight roll silently loses the previous day's buffered tail. Log at warn (matches the byte-cap precedent).

### m6. Overflow-drop test timing assertion may flake under `-race`/loaded CI
`usage/recorder_test.go:76-81`: asserts 5000 sends complete in <10 ms wall time. Passes comfortably here, but race-instrumented or heavily loaded runners could exceed it. Consider 100 ms — the property being proven (non-blocking) survives.

### m7. Second SIGINT during shutdown is ignored
`main.go:97-98`: `stop` is read once; a second Ctrl+C during the 10s drain does nothing (no force-exit). Cosmetic UX; common pattern is `signal.Stop`/re-notify or exiting on second signal.

## Observations (non-blocking, spec-relevant)

- **O1.** `ErrClassBadRequest` / `ErrClassInternal` (usage/record.go:69-71) are defined but never emitted: 400 parse/validation failures occur before `meta` is built, so they produce no Record. Spec says "one Record per completed request (success or failure)" (line 37) — the implemented failure sites match the spec's enumerated line list, so this reads as deliberate deferral; dashboard will undercount client-error traffic until wired.
- **O2.** `successFields` has no `Attempts`, so success-after-failover records `at=0`; retry info survives only on failure records. Deviation from Record spec (line 73 "account retries used"); acceptable if phase 02 doesn't chart it.
- **O3.** `usageAnalytics` toggle requires restart (recorder built once in `NewHandler`, handler.go:228-233). Fine for phase 01; note for phase 06 admin UI copy.
- **O4.** `usage.SetClassifiers` writes unsynchronized package globals (usage/errclass.go:8-24). Safe today: written in `NewHandler` before the server goroutine starts (happens-before via goroutine creation); no `t.Parallel` in tests. Would become a race only if handlers were rebuilt mid-serve.
- **O5.** Static race review of `usage/`: `dropped` atomic-only; all `store` state mutex-guarded; channel/`closeOnce`/`done` lifecycle correct; `drainAndExit` terminates (bounded queue, no concurrent producers per documented precondition). No race found by inspection — but see M1's precondition violation, and `-race` remains unexecuted on this host.
- **O6.** `Attempts int8` safe: `len(excluded)` ≤ `maxAccountRetryAttempts` = 3 (account_failover.go:10). Int casts (tokens int32, DurMs int32, ToolCalls int16) all comfortably in range.

## Positive
- Nil-receiver Recorder pattern keeps every call site branch-free; `&Handler{}` in proxy tests works with nil recorder, no goroutine leak (no test calls `NewHandler`).
- `meta` built before `req.Model = actualModel` at both overwrite sites (handler.go:846, 1576) — requested-vs-mapped capture is correct; responses path correctly documents why no pre-capture is needed.
- `inSource` capture mirrors the token reassignment exactly at all 6 sites (context_pct > upstream > estimated); `inputTokens` starts at 0 so the priority test is sound.
- Byte-cap restart recovery (`f.Stat()` re-seeding `written`, `capLogged` derived) is a nice touch; day-file reopen after `Close` via `s.writer == nil` guard keeps Close idempotent.
- Store perms 0700/0600 match spec; classifier injection cleanly preserves the usage→stdlib-only dependency rule.
- `record_test.go` locking the JSON key contract is exactly the right regression guard for an on-disk format.

## Recommended actions (priority order)
1. M1 — fresh timeout for `handler.Close` in main.go; log `Dropped()` on exit.
2. m2+m3 — truncate `ModelReq` at capture; make cap check account for record size.
3. m5 — log roll-time flush errors. m4/m6/m7 as time permits.

## Unresolved questions
1. `-race` unverified on this host (no gcc/cgo). Run `CGO_ENABLED=1 go test -race ./usage/ ./proxy/` on CI/Linux before merge — static analysis found nothing, but M1's Record-after-Close scenario is exactly the kind of thing `-race` would surface under a shutdown test.
2. Is O1 (no records for 400-class failures) intended for a later phase, or permanently out of scope? Affects phase 02 rollup accuracy claims.
3. Should success records carry `Attempts` (O2)? Decide before phase 02 freezes the rollup schema.

## Fix disposition

| Finding | Disposition |
|---|---|
| M1 (shared shutdown context starves `handler.Close`) | **Fixed.** `main.go`: `handler.Close` now gets its own fresh `handlerCloseTimeout` (5s) context created *after* `srv.Shutdown` returns, so a long SSE drain consuming the full `shutdownTimeout` (10s) can no longer hand `Close` an already-expired ctx. |
| O1 (no Record for 400-class failures) | **Accepted as-is (deferred), not a code fix.** Verified all `sendClaudeError(w, 400, ...)` / `sendOpenAIError(w, 400, ...)` sites in the 3 inference endpoints (`handleClaudeMessagesInternal`, `handleOpenAIChat`, `handleOpenAIResponses`): every one occurs *before* `buildReqMeta` is called (meta is built only after JSON parse + shape validation succeed). Per task scope, sites before `meta` exists are left unrecorded rather than restructuring entry-handler ordering. `ErrClassBadRequest`/`statusForErrClass` remain wired for future use (e.g. if a later phase adds a pre-meta lightweight record or moves `meta` earlier) but currently unreachable — this is expected, not a bug. |
| O2 (success records missing `Attempts`) | **Fixed.** `successFields.Attempts` added; all 6 success call sites (`handler.go` x4, `responses_handler.go` x2) now pass `attempt + 1` (the 0-indexed retry-loop counter, converted to a 1-indexed count of distinct accounts tried) — consistent with the existing failure-site `Attempts: len(excluded)` convention. |
| m2 (unbounded `ModelReq`) | **Fixed.** New `truncateModelField` (64 bytes) applied to both `ModelReq` and `Model` in `reqMeta.success`/`reqMeta.failure` at record-build time. |
| m3 (byte cap overshoot-by-one-record) | **Accepted as-is** — explicitly out of scope per task instructions. |
| m4 (`Close` doesn't wait for stats-saver's final save) | **Accepted as-is** — explicitly out of scope per task instructions. |
| m5 (day-roll flush/close errors swallowed) | **Fixed.** `usage/jsonl.go` `rollLocked` now logs at warn level (matching the byte-cap precedent) when the pre-roll `Flush`/`Close` fails, instead of discarding the error. |
| m6 (flaky <10ms timing assertion) | **Fixed.** `usage/recorder_test.go` bound relaxed to 100ms; the non-blocking property under test is unchanged. |
| m7 (second SIGINT ignored during shutdown) | **Fixed.** `main.go` now spawns a goroutine on entering the shutdown branch that force-exits (`os.Exit(1)`, after a warn log) on a second signal from the same `stop` channel. |

### Tests added
`proxy/usage_meta_test.go` (new): `TestSuccessTruncatesModelFields`, `TestFailureTruncatesModelFields`, `TestTruncateModelFieldBoundary` (m2), `TestSuccessPopulatesAttempts` (O2), `TestClampAttemptsCapsAtInt8Max` (int8-safety defense-in-depth requested alongside the Attempts fix).

### Verification
- `go build ./...`, `go vet ./...`: clean.
- `go test ./usage/... ./config/...`: all pass.
- `go test ./...`: same 6 pre-existing failures as the reviewed baseline (2 translator: `TestClaudeToolResultMixedTextAndImage`, `TestOpenAIToolResultImageCarriedWhenFollowedByUser`; 4 network-dependent proxy: `TestClaudeNonStreamRetriesNextAccountAfterPreResponseFailure`, `TestResponsesContinuationKeepsNewInstructions`, `TestResponsesNonStreamRoundTrip`, `TestResponsesStreamSSE`) — zero new failures.
