---
title: "Usage Analytics Dashboard"
description: "Per-request usage metrics store + admin dashboard tab for analyzing how clients use the proxy."
status: in-progress
priority: P2
effort: 24h
branch: main
tags: [analytics, metrics, admin-ui, observability]
created: 2026-07-26
---

# Usage Analytics Dashboard

## Goal
Operator can answer "HOW is this proxy being used?" — which models, which clients, which API
keys, which accounts, when, how fast, how often failing. Today only cumulative counters exist
(`Handler.totalRequests`, `Account.RequestCount`, `ApiKeyEntry.RequestsCount`). No per-request
record, no time dimension, no breakdowns.

## Locked decisions
- **New Go package `usage/`** (deps: stdlib + `kiro-go/logger` only). `proxy` imports it. Keeps
  `proxy/handler.go` (already 3704 lines) from growing further.
- **Storage = JSONL raw + in-memory rollups persisted to JSON.** SQLite rejected: `Dockerfile`
  builds with `CGO_ENABLED=0` (kills `mattn/go-sqlite3`), and `go.mod` has exactly **one** dep
  (`google/uuid`) — `modernc.org/sqlite` adds ~30 transitive modules for a single-operator panel.
  See phase 01 for the full 3-way justification.
- **Data lives in `data/usage/`**, never in `data/config.json`. Reuses the existing sibling-dir
  pattern (`config.GetConfigDir()` + `data/responses/`, see `proxy/responses_store.go:21`).
- **Hot path never blocks**: buffered channel (cap 1024) + single writer goroutine; on full
  channel the record is dropped and a counter incremented (surfaced in the UI).
- **Metadata only.** No prompt/response content, ever. Not even truncated.
- **Charts hand-rolled SVG** in `web/usage-charts.js`. No build step, no CDN, no vendored lib.
- **Additive**: existing counters, `/admin/api/stats`, `/admin/api/status` untouched. Feature
  flag `usageAnalytics: false` in config.json → recorder no-ops, tab hidden.

## Token honesty (verified in code — the dashboard MUST label this)
| Metric | Reality |
|---|---|
| output tokens | **ALWAYS estimated locally.** Upstream value from `OnComplete` is overwritten by `estimateClaudeOutputTokens`/`estimateOpenAIOutputTokens` at `handler.go:1236,1416,1858,1965` and `responses_handler.go:186,531`. |
| input tokens | 3 sources, priority: `contextUsagePercentage × context window` (derived, approximate) → upstream `usage.inputTokens` (real) → local estimate. `handler.go:1223-1227`. |
| cache tokens | **Local simulation only** (`proxy/cache_tracker.go` hash tracker). Never from upstream. Claude path only. |
| credits | Real, from upstream `usage` float in the credits event (`proxy/kiro.go:492`). 0 when upstream sends none. |

→ every `Record` carries `inputSource` (`upstream|context_pct|estimated`); UI shows an "est." badge.

## Phases
| # | Phase | Status | Depends on |
|---|---|---|---|
| 01 | [Metrics core: record, recorder, JSONL store](phase-01-metrics-core-record-and-recorder.md) | ✅ done (30bd9d3, review-fixed c9b6edb) | — |
| 02 | [Rollups, retention, query layer](phase-02-rollups-retention-and-query.md) | ✅ done (cdf950b, review-fixed 951503d) | 01 |
| 03 | [Admin REST endpoints](phase-03-admin-usage-api-endpoints.md) | ✅ done (f75d80e) | 02 |
| 04 | [Dashboard tab shell + stat tiles + i18n](phase-04-dashboard-tab-shell-and-tiles.md) | ✅ done (4436c94) | 03 contract frozen (can run parallel to 03) |
| 05 | [Charts, breakdowns, request log, filters](phase-05-charts-breakdowns-request-log.md) | ✅ done (ce9185e, UI review fixes pending) | 03, 04 |
| 06 | [Tests, docs, rollout](phase-06-tests-docs-and-rollout.md) | ✅ done | 05 |
| 07 | [Vietnamese locale (whole panel)](phase-07-vietnamese-locale.md) | pending | 05 (needs final dashboard key list) |

File ownership is disjoint between 03 (Go only) and 04 (web only); all other pairs are sequential.

## Success criteria
- Every completed request on all 6 completion sites produces exactly one record (verified by test).
- Dashboard renders 24h/7d/30d time series, 4 breakdowns, and a filterable recent-request log.
- `go test ./...` green; no new module in `go.mod`; no network fetch from `web/`.
- Disk under `data/usage/` provably bounded (retention + per-file byte cap, tested).
- Recording adds < 1 ms p99 to the request path (channel send only).

## Resolved decisions (operator confirmed 2026-07-26)
1. **Add `vi.json`** — whole-panel Vietnamese translation, now phase 07 of this plan. Requires
   converting the hardcoded 2-way zh/en language toggle (`web/app.js:140-141`) to a 3-locale
   cycle. Dashboard keys (phases 04/05) still land in en/zh first; vi covers everything at once.
2. **Retention defaults confirmed**: raw 7d / hourly 7d / daily 90d. Ship as config.json keys
   only; Settings-tab UI deferred.
3. **Record only the 3 billable inference endpoints** (`/v1/messages`, `/v1/chat/completions`,
   Responses). `/v1/models`, `/health`, admin calls are NOT recorded. Confirmed.
4. **Pre-existing bugs → separate PR, approved** (do before or alongside phase 01, own branch):
   "No available accounts" 503 paths never call `recordFailure()` (`handler.go:1263`, `1456`,
   `1978`, `responses_handler.go:207`, `557`); mid-stream OpenAI error at `handler.go:1836`
   returns without writing anything to the client; `config.RecordApiKeyUsage` does a
   **synchronous full config.json write on every request** (`config/apikeys.go:177`).

## Unresolved questions
None.
