# Phase 06 — Tests, docs, rollout

## Context Links
- Overview: [plan.md](plan.md) · Depends on: phases 01-05
- Test conventions: `proxy/apikeys_test.go:22-37` (`mustInitConfig` with `t.TempDir()`),
  `proxy/handler_test.go`, `config/config_test.go`, `pool/account_test.go`
- Docs targets: `README.md` (Features 13-20, Env vars 109-115), `README_CN.md`

## Overview
- **Priority:** P1
- **Status:** done (see [reports/phase-06-implementation-report.md](reports/phase-06-implementation-report.md))
- **Effort:** ~3h
- Close the test matrix, document the feature and its data files, and define the rollout /
  rollback procedure.

## Key Insights
1. There is **no `docs/` directory in this repo** (the global convention mentions one; this project
   keeps everything in `README.md` / `README_CN.md` + `plans/`). Create `docs/usage-analytics.md`
   only as the single deep-dive page and link it from both READMEs — do not invent the rest of the
   docs tree.
2. Existing tests init config into `t.TempDir()`; the usage store must be equally test-friendly
   (`Options.Dir` is injected, never derived from a global inside tests).
3. `go.mod` has one dependency. **Adding any test dependency (testify etc.) is forbidden** — use
   stdlib `testing` like every existing test file.
4. `zh.json`/`en.json` parity is currently maintained by hand; a 20-line Go test in `web` has no
   package to live in — put the parity check in `proxy/admin_usage_test.go` (it can read the files
   from disk) or a tiny `web/locales_test.go` in a `web` package. Prefer the former: zero new
   package, and the panel is served by `proxy` anyway.

## Requirements
### Test matrix
| Layer | What | Where |
|---|---|---|
| Unit | `Record` JSON roundtrip, short keys stable | `usage/record_test.go` |
| Unit | recorder non-blocking + drop counting + `Close` drain | `usage/recorder_test.go` |
| Unit | JSONL append, UTC day roll, byte cap, corrupt-line tolerance, `PurgeBefore` | `usage/jsonl_test.go` |
| Unit | rollup `Add` hour+day correctness, cardinality cap + `__other__`, `Prune` boundaries | `usage/rollup_test.go` |
| Unit | save/load/`ReplaySince` (no double count), corrupt file → empty + warn | `usage/rollup_store_test.go` |
| Unit | `Summary` deltas, `TimeSeries` zero-fill + granularity downgrade, `Breakdown` sort/limit, `p95Approx` | `usage/query_test.go` |
| Unit | `Requests` filter/offset/limit, newest-first, bounded memory | `usage/requests_query_test.go` |
| Unit | client-label normalization (long/weird/empty UA), error classification | `proxy/usage_meta_test.go` |
| Integration | all 4 admin endpoints: happy path, 401 without password, 400 on bad params, clamping | `proxy/admin_usage_test.go` |
| Integration | **exactly one record per completed request** on all 6 completion sites | `proxy/usage_wiring_test.go` |
| Integration | no prompt/response text ever reaches the store (seed a unique string, grep the JSONL + all endpoint responses) | `proxy/usage_privacy_test.go` |
| Integration | `<img src=x onerror=…>` model name survives round-trip as data and is escaped in the API response | `proxy/admin_usage_test.go` |
| Regression | full existing suite unchanged | `go test ./...` |
| Static | `en.json` / `zh.json` key-set parity | `proxy/admin_usage_test.go` |
| Manual | dashboard offline (DevTools Offline), dark mode, 640 px, zh/en, empty state, API-500 state | checklist below |

### Docs
- `README.md`: add "Usage analytics dashboard" to Features; a short section covering the tab, the
  data location (`data/usage/`), retention settings, and the estimated-vs-real token caveat.
- `README_CN.md`: same, in Chinese.
- `docs/usage-analytics.md`: data model, file formats, retention math, disk-size estimate,
  privacy statement, how to disable, how to wipe.
- `.gitignore` already ignores `/data/` — verify no new path needs ignoring.

## Architecture (test seams)
- `usage.Options.Dir` injected → every test uses `t.TempDir()`.
- `Recorder.Close(ctx)` is synchronous → tests assert file contents deterministically without sleeps.
- Wiring test: construct a `Handler` with a stubbed upstream (reuse the existing `kiro_test.go` /
  `handler_test.go` transport stubbing approach), drive one request per endpoint × stream mode,
  `Close`, then read the JSONL and assert 6 records with the expected `endpoint`/`stream` values.
- A test-only accessor is acceptable if needed; follow the existing `auth/testhooks.go` precedent
  rather than exporting production API for tests.

## Related Code Files
### Create
- `usage/record_test.go`, `usage/recorder_test.go`, `usage/jsonl_test.go`, `usage/rollup_test.go`,
  `usage/rollup_store_test.go`, `usage/query_test.go`, `usage/requests_query_test.go`
- `proxy/usage_meta_test.go`, `proxy/admin_usage_test.go`, `proxy/usage_wiring_test.go`,
  `proxy/usage_privacy_test.go`
- `docs/usage-analytics.md`
### Modify
- `README.md`, `README_CN.md`
### Read for context (do not modify)
- `proxy/handler_test.go`, `proxy/apikeys_test.go`, `proxy/responses_handler_test.go`,
  `pool/account_test.go`, `config/config_test.go`

## Implementation Steps
1. Unit tests per the matrix, package by package (`usage` first — it has no external deps).
2. `proxy` integration tests; reuse `mustInitConfig(t)` from `apikeys_test.go`.
3. Privacy + escaping tests (these are the acceptance gates for the whole feature).
4. Locale parity test.
5. `go vet ./...` + `go test ./...`; fix, never skip.
6. Docs: README (en/zh) + `docs/usage-analytics.md`.
7. Manual checklist run; record results in the PR description.

## Todo List
- [x] `usage` package unit tests (7 files) — pre-existing from phases 01-02, plus new
  `usage/rollout_test.go` (fresh-install/disabled-dir rollout sanity)
- [x] `proxy` integration tests (4 files) — `admin_usage_test.go`/`usage_meta_test.go` pre-existing;
  new `usage_wiring_test.go` + `usage_privacy_test.go` added this phase
- [x] One-record-per-request test covering all 6 completion sites
  (`TestUsageWiringOneRecordPerCompletedRequestAcrossAllSixSites`)
- [x] Privacy test (no content anywhere) (`TestUsageNeverPersistsOrExposesPromptContent`)
- [x] XSS/escaping test (`TestUsageRequestsAndBreakdownEscapeHostileModelName`)
- [x] Locale key-parity test (`TestUsageDashboardLocalesHaveIdenticalKeySets`, 1-line to extend to `vi`)
- [x] `go vet ./...` clean
- [x] `go test ./...` green except the 6 documented pre-existing baseline failures (see report)
- [x] README.md + README_CN.md sections
- [x] `docs/usage-analytics.md`
- [x] Manual checklist executed (see report — partially superseded by phase 05's fake-DOM harness)

## Success Criteria
- `go test ./...` green on a clean checkout, including all pre-existing tests.
- Coverage of the `usage` package ≥ 80 % statements (`go test -cover ./usage/`).
- No new entry in `go.mod` / `go.sum`.
- Docker image builds with `CGO_ENABLED=0` unchanged (`docker build .`).
- A 24 h soak on a real instance: `data/usage/` size within 2× of the predicted estimate,
  `dropped == 0`, and dashboard numbers within 1 % of `/admin/api/stats` cumulative counters for
  the same window.

## Rollout & Rollback
**Rollout**
1. Ship with `usageAnalytics` defaulting to **true** (feature is read-only and additive) but
   document the off switch in the same release notes.
2. Deploy; watch the log for `[Usage]` warnings (byte cap hit, save failure, dropped records).
3. Verify the tab against a known-quiet and a known-busy hour.

**Rollback (per phase, no cascade)**
| Phase | Revert action | Residue |
|---|---|---|
| 06 | revert docs/tests | none |
| 05 | revert 2 JS files + css/html/locale hunks | tab shows tiles only |
| 04 | revert html/app.js/locale hunks | API still live, no UI |
| 03 | remove 4 `case` lines + 2 files | recorder still writes, no reads |
| 02 | remove rollup files; recorder keeps writing JSONL | aggregates unavailable |
| 01 | revert wiring; delete `usage/` | delete `data/usage/` manually |

Fast disable without deploy: set `"usageAnalytics": false` in `data/config.json` and restart —
recorder becomes a no-op and the tab hides itself. Data wipe: `rm -rf data/usage/`.

**Backwards compatibility**
- Existing counters, `/admin/api/status`, `/admin/api/stats`, `/v1/stats` and every per-account /
  per-key field are untouched — the dashboard is purely additive.
- `data/config.json` gains optional keys with `omitempty`. Old binaries ignore unknown fields on
  read, but **re-writing config with an old binary drops them** (settings revert to defaults, no
  data loss). Document this in the release notes.
- No API contract change for `/v1/messages`, `/v1/chat/completions`, `/v1/responses`.
- Fresh installs and upgrades behave identically: `data/usage/` is created lazily on first record;
  an absent directory is never an error.

## Risk Assessment
| Risk | L×I | Mitigation |
|---|---|---|
| Wiring test is brittle against upstream stubbing | M×M | Reuse the stubbing already proven in `proxy/handler_test.go`/`kiro_test.go`; do not invent a new harness. |
| Tests leave goroutines running and flake CI | M×M | `t.Cleanup(func(){ rec.Close(ctx) })` everywhere; run `go test -race ./...` once before merge. |
| Docs drift from the implementation | M×L | `docs/usage-analytics.md` documents file formats that are asserted by tests; a format change breaks a test first. |
| Soak reveals unacceptable disk growth | L×M | Retention values are config keys — tunable without a deploy. |

## Security Considerations
- The privacy test is the enforcement mechanism for "metadata only" — it must fail loudly if any
  future change adds content to a record.
- Docs must state plainly what is stored, where, for how long, and how to disable/wipe it — the
  operator may be subject to their own data-handling obligations.
- Release notes must call out that `data/usage/` contains per-request metadata (models, timings,
  account and key IDs) and should be treated with the same care as `data/config.json`.

## Next Steps
Feature complete. Deferred follow-ups (explicitly out of scope, do not scope-creep into this plan):
CSV export, per-key cost estimation, alerting/thresholds, a Settings-tab UI for retention,
Prometheus `/metrics` exposition, `vi` locale.
