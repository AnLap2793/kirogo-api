# Phase 06 Implementation Report — Tests, Docs, Rollout

## Executed Phase
- Phase: phase-06-tests-docs-and-rollout
- Plan: plans/20260726-usage-analytics-dashboard/
- Status: completed

## Files Created
- `proxy/usage_wiring_test.go` (~245) — `fakeKiroRoundTripper` (in-process upstream stub) +
  `setupWiringTestHandler`/`flushAndReadUsageRecords` harness + table-driven
  `TestUsageWiringOneRecordPerCompletedRequestAcrossAllSixSites` covering all 6 completion sites
  (Claude/OpenAI/Responses × stream/non-stream) via the real top-level HTTP entry points
  (`handleClaudeMessages`/`handleOpenAIChat`/`handleOpenAIResponses`).
- `proxy/usage_privacy_test.go` (~85) — `TestUsageNeverPersistsOrExposesPromptContent`: seeds a
  unique marker in both the outbound prompt and the fake upstream reply, asserts it never appears
  in the raw JSONL file or in any of the 4 admin usage API responses.
- `usage/rollout_test.go` (~90) — `TestNewOnFreshInstallDirDoesNotExistYet` (nested nonexistent
  `data/usage/` dir, `Enabled: true`, no error, lazy dir creation on first record) and
  `TestNewDisabledIsNoopEvenWhenDirIsAbsent`.
- `config/usage_defaults_test.go` (~75) — `TestGetUsageConfigDefaultsOnFreshInstall`,
  `TestGetUsageConfigDefaultsWhenUpgradingFromOldConfigFile` (config.json missing all
  usage keys entirely, simulating an old binary's file), `TestGetUsageConfigHonorsExplicitDisable`.
- `docs/usage-analytics.md` (new `docs/` directory, single file per phase's Key Insight #1) — data
  model, file formats, retention table, disk-size estimate, privacy statement, disable/wipe
  instructions, upgrade/rollback notes.

## Files Modified
- `proxy/admin_usage_test.go` — added `TestUsageDashboardLocalesHaveIdenticalKeySets` (locale
  key-parity; `usageLocaleFiles` slice makes adding `vi.json` in phase 07 a 1-line change) and
  `TestUsageRequestsAndBreakdownEscapeHostileModelName` (XSS acceptance gate: `<img
  src=x onerror=alert(1)>` model name survives as data and is HTML-escaped by
  `encoding/json`'s default `SetEscapeHTML(true)` in both `/usage/requests` and
  `/usage/breakdown`).
- `README.md` / `README_CN.md` — feature-list line + a short "Usage Analytics Dashboard" /
  "用量分析仪表盘" section (tab, data location, retention, token-honesty caveat, link to the deep
  dive doc).
- `plans/20260726-usage-analytics-dashboard/plan.md`, `phase-06-tests-docs-and-rollout.md` —
  status/todos updated.

Unit tests for `usage/` (record/recorder/jsonl/rollup/rollup_store/query/requests_query) and
`proxy/usage_meta_test.go`/`proxy/admin_usage_test.go`'s existing endpoint tests were already
present from phases 01-05 — no changes needed there beyond the two additions above.

## Design decisions
1. **Wiring test bypasses the broken `kiroEndpoints[].URL` swap technique.** Investigated why
   `TestClaudeNonStreamRetriesNextAccountAfterPreResponseFailure`/3 responses tests fail at
   baseline: commit `e13bd4e` ("route REST/data-plane calls to regional Amazon Q host") rewrote
   `CallKiroAPI` to build the request URL from `kiroServiceHost(name, account.EffectiveApiRegion())`
   and **never reads `kiroEndpoint.URL` for the host anymore** — so the existing tests' technique
   of swapping `kiroEndpoints[].URL` to an `httptest.Server` no longer intercepts anything; the
   request goes out over the real network to AWS, which (correctly) rejects the test's malformed
   payload with `400 Improperly formed request`. Writing a new wiring test with the same technique
   would have reproduced this failure (a NEW failing test, forbidden by this phase's constraints).
   Instead, `fakeKiroRoundTripper` is installed directly into `kiroHttpStore` as an
   `http.RoundTripper` that answers *any* request in-process — this is host-selection-agnostic by
   construction, requires zero changes to `handler.go`/`kiro.go`, and is a strictly better
   technique than the one the pre-existing (broken) tests use. Documented here rather than fixed,
   per explicit instruction (separate PR, out of scope).
2. **Wiring test drives the real top-level HTTP entry points** (`handleClaudeMessages`/
   `handleOpenAIChat`/`handleOpenAIResponses`), not the lower-level `handleClaudeStream(...)` etc.
   directly — matches `responses_handler_test.go`'s existing convention, exercises the full
   request-parse → `CallKiroAPI` → `usage.Record` chain (not just the `success()`/`failure()`
   builders already unit-tested in `usage_meta_test.go`), and needed no `ResponsesRequest`/
   `respID` boilerplate construction.
3. **Locale parity test lives in `proxy/admin_usage_test.go`** per the phase file's explicit
   preference (zero new package). `usageLocaleFiles = []string{"en.json", "zh.json"}` is the only
   line phase 07 needs to touch to add `vi.json`.
4. **Rollout sanity split across two packages**: `usage/rollout_test.go` proves the mechanism
   (`usage.New` never errors on an absent directory, creates it lazily); `config/usage_defaults_test.go`
   proves the policy (`GetUsageConfig()` defaults enabled=true/7/7/90 whether the config file is
   brand new or an old pre-feature file that never had the keys at all — the literal "upgrading an
   existing deployment" scenario from the phase file).
5. **XSS test asserts both directions**: no raw `<img`/`<script` in the response, AND the
   HTML-escaped form (`<img`) is present — so the test can't pass vacuously if a future change
   dropped the field instead of escaping it.

## Baseline test failures (pre-existing, confirmed unchanged, NOT fixed — separate PR, per instruction)
Ran `go test ./...` before touching any file and again after all changes; byte-identical set both
times, 6 failures, all in `kiro-go/proxy`:
1. `TestClaudeNonStreamRetriesNextAccountAfterPreResponseFailure`
2. `TestResponsesContinuationKeepsNewInstructions`
3. `TestResponsesNonStreamRoundTrip`
4. `TestResponsesStreamSSE`
   — (1)-(4) are the "network-dependent" set: root-caused above to `e13bd4e`'s `CallKiroAPI`
   rewrite bypassing `kiroEndpoints[].URL`; these tests' fake httptest servers are never actually
   reached, real network calls to AWS respond `400`.
5. `TestClaudeToolResultMixedTextAndImage`
6. `TestOpenAIToolResultImageCarriedWhenFollowedByUser`
   — translator tests, unrelated to usage analytics or network routing; not investigated further
   (explicitly out of scope).

## Tests Status
- `go build ./...`: pass
- `go vet ./...`: pass, no warnings
- `go test ./...`: same 6 pre-existing failures as baseline, **zero new failures**
- `go test -cover ./usage/...`: **85.4%** statements (success criterion: ≥80%)
- `go test -race ./...`: **could not run** — `CGO_ENABLED=0`-only environment here has no C
  toolchain (`-race requires cgo; enable cgo by setting CGO_ENABLED=1`). Not fixable in this
  session (no compiler available); flagged for whoever runs this in CI with cgo available.
- `CGO_ENABLED=0 go build ./...`: pass (matches the Dockerfile's build mode)
- `docker build .`: **not run** — Docker Desktop's Linux engine is not running in this sandbox
  (`docker info` fails to connect to the daemon pipe). The `CGO_ENABLED=0` local build above is the
  closest available proxy signal; recommend confirming an actual `docker build .` in CI/locally
  before release.
- 24h production soak (disk size, `dropped==0`, dashboard-vs-`/admin/api/stats` parity): out of
  reach of an implementation session by definition; documented as an operator responsibility in
  `docs/usage-analytics.md`'s disk-estimate section rather than faked.

## Manual checklist
No headless browser/DevTools exists in this sandbox (confirmed true again, per phases 04/05's
reports). Verified at the same fidelity as those phases — code-level inspection, not visual:
- **Dark mode**: all `usage-*` CSS uses `var(--primary/--success/--warning/--destructive/--info)`
  custom properties (phase 05 report), no hardcoded hex — inherits existing `.dark` overrides.
- **640px**: `.usage-log-col-optional` hidden under 640px, tables scroll horizontally
  (`web/styles.css`, phase 05).
- **zh/en**: `TestUsageDashboardLocalesHaveIdenticalKeySets` (this phase) + phase 05's
  programmatic 544/544 key diff.
- **Empty state**: exercised by `TestUsageEndpointsReturnDisabledShapeWhenRecorderNil` (existing)
  and phase 05's fake-DOM harness.
- **API-500 state**: `web/usage-dashboard.js` sets `state.error`/toasts on fetch rejection
  (`fetchJSON(..., onSuccess, onError)` pattern, verified by inspection at line ~131-132); not
  independently re-verified visually.

## Issues Encountered
A concurrent agent (per the task briefing, "a code-reviewer running concurrently but read-only")
was observed actively **editing** `web/usage-dashboard.js`, `web/usage-dashboard-render.js`, and
`web/usage-log.js` during this session (new file
`plans/.../reports/phase-04-05-ui-review-report.md` + live diffs, timestamped inside my working
window) — i.e. not read-only in practice. This is outside my file ownership (I touched no `web/`
file) and outside the scope of this report to evaluate, but is flagged here per the file-ownership
protocol since it contradicts the briefing. No conflict with any file I own.

## Docs impact
Major (net-new): `docs/usage-analytics.md` created; `README.md`/`README_CN.md` updated. No other
`docs/` files exist in this repo to reconcile against (confirmed empty before this phase).

## Unresolved questions
1. `docker build .` and `go test -race ./...` could not be executed in this sandbox (no running
   Docker daemon, no cgo toolchain respectively) — both should be run once in an environment that
   supports them before merge, per the phase's own Success Criteria.
2. The concurrent code-reviewer agent's live edits to `web/*.js` (see Issues Encountered) — worth
   confirming with that agent/its output whether those changes are final and whether they need a
   docs/changelog note of their own; out of scope for this report to resolve.

**Status:** DONE
**Summary:** All phase-06 test/doc/rollout deliverables implemented and passing: 4 new Go test
files (wiring, privacy, rollout×2) + 2 new tests appended to `admin_usage_test.go` (locale parity,
XSS escaping), plus `docs/usage-analytics.md` and README updates. `go build`/`go vet` clean,
`go test ./...` shows the same 6 pre-existing baseline failures and zero new ones, `usage` package
coverage 85.4%.
**Concerns/Blockers:** `-race` and `docker build .` unrunnable in this sandbox (documented, not a
code issue); a concurrent agent edited `web/*.js` files despite being briefed as read-only
(observed, not touched, flagged above).
