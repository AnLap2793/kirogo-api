# Phase 01 Implementation Report — Metrics core: Record, Recorder, JSONL store

## Executed Phase
- Phase: phase-01-metrics-core-record-and-recorder
- Plan: plans/20260726-usage-analytics-dashboard/
- Status: completed

## Files Created
- `usage/record.go` (~75 lines) — `Record` struct, `Endpoint*`/`InSource*`/`ErrClass*` consts
- `usage/jsonl.go` (~165 lines) — per-UTC-day append store, day roll, byte cap, idempotent Close
- `usage/recorder.go` (~185 lines) — `Options`, `New`, non-blocking `Record`, writer goroutine, `Close(ctx)` drain
- `usage/errclass.go` (~45 lines) — `Classify(err, quota) string` + `SetClassifiers` injection hook
- `usage/record_test.go`, `usage/errclass_test.go`, `usage/jsonl_test.go`, `usage/recorder_test.go` — 19 tests total
- `proxy/usage_meta.go` (~165 lines) — `reqMeta`, `buildReqMeta`, `normalizeClient`, `success()`/`failure()` builders, `statusForErrClass`

## Files Modified
- `config/config.go` — `UsageAnalytics *bool` + 3 retention int fields on `Config`; `UsageConfig` struct + `GetUsageConfig()` accessor (defaults enabled=true, 7/7/90), follows existing `cfgLock` read-lock pattern
- `proxy/handler.go` — `usage *usage.Recorder` + `closeOnce` fields on `Handler`; wired in `NewHandler` (`usage.SetClassifiers(pool.IsAuthFailure, pool.IsSuspensionError)` + `usage.New(...)` from `config.GetUsageConfig()`); `Close(ctx)` closes `stopRefresh`/`stopStatsSaver` (idempotent via sync.Once) + `h.usage.Close(ctx)`; `reqMeta` built in `handleClaudeMessagesInternal`/`handleOpenAIChat` before the model-overwrite line; `apiKeyID string` → `meta *reqMeta` in the 4 sub-handlers; `h.usage.Record(...)` added at all 4 success sites (Claude stream/non-stream, OpenAI stream/non-stream) and all listed failure sites (mid-stream abort, no-accounts 503, generic 500)
- `proxy/responses_handler.go` — same treatment for `handleOpenAIResponses`/`handleResponsesNonStream`/`handleResponsesStream` (req.Model is not overwritten here, so meta captures it directly, no ordering concern)
- `proxy/handler_test.go` — one mechanical call-site update: `handleClaudeNonStream(..., "")` → `handleClaudeNonStream(..., &reqMeta{...})` (unavoidable given the signature swap the phase mandates; no assertions/logic changed)
- `main.go` — `http.Server` + goroutine + `signal.Notify(SIGINT, SIGTERM)` + `select` on server-error/signal; on signal: `srv.Shutdown(10s ctx)` then `handler.Close(ctx)`

## Design decisions worth flagging
1. **`Classify` signature vs. dependency injection**: phase Architecture shows `Classify(err error, quota bool) string` but also says "classifier funcs passed in from proxy". Resolved via a package-level `SetClassifiers(isAuthFailure, isSuspended func(error) bool)` called once in `NewHandler`, keeping `Classify`'s exact stated signature while avoiding `usage → pool` import.
2. **Recorder shutdown**: uses an internal `stop chan struct{}` + drain loop instead of `close(ch)`, so `Record()` never risks a "send on closed channel" panic even if called concurrently with `Close` in tests; `Close` is idempotent (`sync.Once`) and nil-receiver safe.
3. **`InSource` capture**: added one extra line before each pre-existing `if realInputTokens > 0 {...} else if inputTokens <= 0 {...}` reassignment block (4 call sites) to read the *pre-assignment* values and classify context_pct/upstream/estimated — read-only addition, no reassignment logic touched.
4. **Status field on failure records**: independent of the wire response status (which is unchanged — always 500/503 as before). `statusForErrClass` maps ErrClass→{429,401,503,500} purely for dashboard bucketing per the Record doc comment's listed values.
5. **ScanRange/PurgeBefore**: intentionally *not* implemented in `usage/jsonl.go` this phase (not in the Todo List or Success Criteria; their filter/pagination shape is phase 02's to define). Left a comment marking this as deliberate, not an omission.
6. **"No accounts" 503 pre-existing counter bug** (plan.md "Resolved decisions" #4): left `h.recordFailure()` untouched at those sites (zero behavioral change to existing counters) — only added `h.usage.Record(...)` alongside.

## Tests Status
- Type/build check: **pass** (`go build ./...`, `go vet ./...` clean)
- `usage` package: **19/19 pass** — covers 1-completion→1-JSONL-line, channel-overflow-drop <10ms burst of 5000 against a stalled writer, Close flushes non-dropped records, byte cap silently stops appends, nil-receiver safety, disabled→nil, Classify precedence/fallback, Record JSON-tag/round-trip contract
- `proxy` + full repo: **6 failing tests**, identical set with and without my changes (verified via `git stash`/`git stash pop` A-B comparison on this exact HEAD):
  `TestClaudeNonStreamRetriesNextAccountAfterPreResponseFailure`, `TestResponsesContinuationKeepsNewInstructions`, `TestResponsesNonStreamRoundTrip`, `TestResponsesStreamSSE`, `TestClaudeToolResultMixedTextAndImage`, `TestOpenAIToolResultImageCarriedWhenFollowedByUser`. Only the last 2 were the documented baseline; the other 4 are environment-flaky in *this* sandbox — their fake `httptest` server never returns `"Improperly formed request."` (that's a genuine upstream Kiro/AWS API error string), so the request is reaching a real network endpoint in this environment rather than the local test server, unrelated to any usage-analytics code. Confirmed byte-for-byte identical failure set on the unmodified tree.
- Acceptance bar ("no NEW failures beyond baseline") met: **zero delta**.

## Security check
`grep -inE "content|text|system|messages"` over `usage/*.go` (excluding tests) shows only comments/doc-strings and the `EndpointMessages` constant name — no prompt/response payload ever touches a `Record`.

## Unresolved questions
1. The 4 extra failing tests beyond the documented 2-test baseline appear to be pre-existing network-dependent flakiness in this sandbox (not caused by this phase) — worth the operator re-verifying baseline count in CI/a network-isolated environment before phase 02 lands.
2. `usage/jsonl.go` currently has no `ScanRange`/`PurgeBefore` — confirm phase 02 is expected to add these to this same file (per the plan's "Related Code Files" note) rather than a new file.

**Status:** DONE_WITH_CONCERNS
**Summary:** Phase 01 fully implemented (Record/Recorder/JSONL store, config flag+retention defaults, reqMeta wiring across all 6 completion + all listed failure sites, graceful shutdown in main.go). Build/vet clean; usage package 19/19 new tests pass; full-repo test failure set is byte-identical before/after my changes (6 failures, only 2 of which match the documented baseline — the other 4 reproduce on the unmodified tree too, confirmed via git stash A/B).
**Concerns/Blockers:** The 4 additional pre-existing test failures (network-dependent, hitting a real Kiro/AWS endpoint instead of each test's local httptest server) are outside this phase's scope and were not introduced by me — flagging per the "list unresolved questions" requirement rather than silently proceeding.
