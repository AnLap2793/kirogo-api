# Phase 03 Implementation Report — Admin REST Endpoints

## Status
Completed. `go build ./...` and `go vet ./...` clean. `go test ./proxy/... -run TestUsage` all 14
new tests pass. Full-repo `go test ./...` shows the same 6 pre-existing failures as the
unmodified tree (2 translator, 4 network-dependent proxy tests unrelated to usage) — zero new
failures.

## Files created
- `proxy/admin_usage.go` (233) — the 4 handlers: `apiUsageSummary`, `apiUsageTimeSeries`,
  `apiUsageBreakdown`, `apiUsageRequests`.
- `proxy/admin_usage_params.go` (183) — split out of `admin_usage.go` to stay near the repo's
  200-line-per-file guideline: consts, `usageError`/`usageDisabled`, `parseRange`,
  `parseGranularity`, `parseIntParam`, `alignToWholeDaysUTC`/`utcDayStartUnix`,
  `filterByMinDuration`/`pageSlice`, `validBreakdownDims`.
- `proxy/admin_usage_views.go` (264) — response DTOs (`usageSummaryView`, `usageTotalsView`,
  `usageTimeSeriesView`/`usagePoint`, `usageBreakdownView`/`usageBreakdownRow`,
  `usageRequestsView`/`usageRequestRow`) + `labelResolver`/`newLabelResolver` (account
  email / api-key name resolution) + the `to*View` converters.
- `proxy/admin_usage_test.go` (352) — 14 tests, httptest against the real `Handler.ServeHTTP`
  with a real `usage.Recorder` backed by `t.TempDir()` (no mocks of our own code).

## Files modified
- `proxy/handler.go` — registered the 4 new routes in `handleAdminAPI`'s switch (next to
  `/stats/reset`); wired `config.GetUsageConfig()`'s retention fields into `usage.New(...)` in
  `NewHandler` (previously only `Dir`/`Enabled` were passed — see "Phase-02 review follow-ups"
  below).

Nothing in `usage/*.go` was touched — the query layer's exported shapes (`SummaryResult`,
`Point`, `BreakdownRow`, `Filter`) were used as-is, per the explicit constraint. Two contract
gaps that would have needed a `usage/` change are documented as deliberate omissions below.

## Phase-02 review follow-ups (assigned mid-phase, all addressed)
1. **M2 — dead retention config.** `proxy/handler.go`'s `NewHandler` now passes
   `RawRetentionDays`/`HourlyRetentionDays`/`DailyRetentionDays` from `config.GetUsageConfig()`
   into `usage.Options`, so a lowered retention setting actually takes effect instead of the
   recorder silently keeping the hardcoded 7/7/90 defaults.
2. **M4 — unbounded `TimeSeries` allocation.** `parseRange`'s 92-day cap already bounds hourly
   windows to ≤2209 points in practice, but `apiUsageTimeSeries` adds a second, independent check:
   `maxTimeSeriesPoints = 2500` — if the computed hour-granularity point count would exceed it,
   the handler forces `Gran = "day"` itself *before* calling `usage.TimeSeries`, and folds this
   into the response's `downgraded` flag (`forcedByPointCap`).
3. **L1 — `Summary` previous-window exactness.** `usage.Summary`'s `prevRg = [From-span-1,
   From-1]` math is only exact when the caller's range follows `To = From + N*step - 1`.
   `apiUsageSummary` now calls `alignToWholeDaysUTC(rg.From, rg.To)` before invoking `Summary`,
   expanding the (already-clamped) window to the smallest whole number of UTC-day buckets that
   contains it. The *aligned* range is what's echoed back in the response's `from`/`to` — this is
   the "effective range" the success criteria already asks for on the >92-day clamp, so no new
   inconsistency is introduced. Only `apiUsageSummary` does this (Breakdown/Requests don't have a
   previous-period computation, so their `from`/`to` stay exactly what the caller asked for,
   clamped only for the 92-day cap).
4. **L8 — nil `Rollup()`.** Every handler that calls `.Rollup()` (summary/timeseries/breakdown)
   guards with `h.usage == nil || h.usage.Rollup() == nil` before touching it, falling through to
   the same `{"enabled": false}` response as the feature-flag-off path. `apiUsageRequests` doesn't
   call `Rollup()` at all (it only uses `h.usage.Requests(...)`, which is nil-receiver-safe on
   `*Recorder` itself), so it only needs the `h.usage == nil` check.

## Frozen JSON contract (phase 04 codes against this)

All four endpoints require the existing admin gate (`X-Admin-Password` header or
`admin_password` cookie == `config.GetPassword()`); missing/wrong → `401 {"error":"Unauthorized"}`
(inherited from `handleAdminAPI`, asserted by test). All four return `200 {"enabled": false}`
(not an error) when `config.GetUsageConfig().Enabled == false` or the recorder is otherwise
unavailable (`h.usage == nil`, or `Rollup() == nil` for the three rollup-backed endpoints).

Common query params: `from`/`to` (unix seconds). Missing → last 24h. `from > to` → `400`.
Window > 92 days → silently clamped (from pulled forward to `to - 92d`); the response's `from`/
`to` always echo the *effective* (post-clamp, and for `/summary` post-day-alignment) range, never
the raw request params.

### GET /admin/api/usage/summary?from=&to=
```json
{
  "enabled": true,
  "from": 1753500000, "to": 1753586399,
  "current":  { "requests": 120, "errors": 3, "errorRate": 0.025,
                "inTokens": 45000, "outTokens": 12000, "cacheTokens": 500, "credits": 1.23,
                "avgDurationMs": 842.5, "p95ApproxMs": 2100,
                "streamRequests": 40, "thinkingRequests": 5, "toolCallRequests": 10,
                "sourceUpstream": 30, "sourceContextPct": 60, "sourceEstimated": 30 },
  "previous": { "...": "same shape as current" },
  "activeModels": 4, "activeAccounts": 2, "activeApiKeys": 3,
  "estimatedShare": 0.25,
  "dropped": 0,
  "retention": { "rawDays": 7, "hourlyDays": 7, "dailyDays": 90 }
}
```
`from`/`to` are day-aligned (see L1 above) — may differ from the request's raw `from`/`to`.
`estimatedShare` = `sourceEstimated / (sourceUpstream+sourceContextPct+sourceEstimated)` of the
*current* window (0 when denominator is 0) — the dashboard's "est." badge input.
`activeModels`/`activeAccounts`/`activeApiKeys` are exact distinct-key counts (via
`Breakdown(rg, dim, 0)`, i.e. no cardinality fold), not approximations.

### GET /admin/api/usage/timeseries?from=&to=&granularity=auto|hour|day
```json
{
  "granularity": "hour", "downgraded": false,
  "from": 1753500000, "to": 1753586400,
  "points": [
    { "t": 1753500000, "req": 10, "err": 0, "in": 4000, "out": 1200, "cache": 50, "credits": 0.1, "avgMs": 800 }
  ]
}
```
`granularity` omitted/`"auto"` → `"hour"` if `to-from <= 7d` else `"day"`. `downgraded: true` when
either the query layer's own retention-based downgrade fired, or this endpoint's own
`maxTimeSeriesPoints` defense forced day granularity (both folded into one boolean — the UI only
needs to know "you asked for finer granularity than you got", not why). `points` is dense
(zero-filled), one entry per bucket-step across `[from, to]` inclusive. Note: `points[].cache` is
an addition beyond the phase file's literal `{t,req,err,in,out,credits,avgMs}` list (parity with
`summary`/`breakdown`, which both carry `cacheTokens`); harmless extra field for phase 04 to
ignore if unused.

### GET /admin/api/usage/breakdown?from=&to=&by=model|account|apikey|endpoint|status&limit=
```json
{
  "from": 1753500000, "to": 1753586400, "by": "model",
  "rows": [
    { "key": "claude-sonnet-4.5", "label": "claude-sonnet-4.5", "deleted": false,
      "req": 80, "err": 2, "in": 30000, "out": 9000, "cache": 300, "credits": 0.9, "share": 0.66 }
  ]
}
```
`by` defaults to `"model"`; invalid value → `400`. `"client"` is **not** a valid `by` value —
phase 02 deliberately did not add a `ByClient` rollup map (see its report's Deviations #4), so
there is nothing to break down by client. `limit` defaults to 20, clamped (not rejected) to
[1,100]. Rows beyond `limit` fold into one `key: "__other__", label: "Other"` row (per
`usage.Breakdown`'s own contract) so `sum(rows.req)` always equals the dimension's true total;
`share = row.req / sum(all returned rows.req)`. For `by=account`/`by=apikey`, `label` resolves via
`config.GetAccounts()`/`config.ListApiKeys()`; an id with no matching entry → `label: "", deleted:
true`. **Deviation from the phase file**: rows do **not** include an `avgMs` field.
`usage.BreakdownRow` (query.go) does not carry a duration sum — only `Bucket`/`Cell` (unexported
store internals) do — and adding one would mean modifying `usage/query.go`'s `BreakdownRow`
struct and its construction loop, which the task's explicit constraint ("do not modify usage/
query semantics... tag-only") rules out. Flagged as an unresolved question below; `Summary`'s
top-level `avgDurationMs`/`p95ApproxMs` still cover overall latency.

### GET /admin/api/usage/requests?from=&to=&limit=&offset=&model=&accountId=&apiKeyId=&endpoint=&status=&errClass=&minDurationMs=
```json
{
  "from": 1753500000, "to": 1753586400, "total": 133,
  "rows": [
    { "ts": 1753586000, "durationMs": 842, "endpoint": "messages",
      "stream": true, "modelRequested": "claude-3-5-sonnet", "model": "claude-sonnet-4.5",
      "accountId": "acc-123", "accountEmail": "foo@bar.com", "accountDeleted": false,
      "apiKeyId": "key-1", "apiKeyName": "main", "apiKeyDeleted": false,
      "client": "curl", "inTokens": 320, "outTokens": 150,
      "credits": 0.02, "inputSource": "upstream", "status": 200 }
  ]
}
```
`limit` defaults to 50, clamped to [1,200]; `offset` defaults 0, clamped to [0,100000] (an
explicit bound this phase adds — not in `usage.Filter`/`Requests`' own contract — so a
pathological page request can't force a huge scan buffer). `status`/`minDurationMs` non-numeric →
`400`. Verified by test: the response JSON never contains a `"prompt":`/`"content":`/
`"messages":`/`"system":`/`"text":` key (regression guard — `usage.Record` has no such field by
design and must never grow one). **Deviation**: `minDurationMs` is not part of `usage.Filter`
(same file-ownership constraint as above); it is applied as a secondary in-process filter over
the page already fetched from the store (`filterByMinDuration` + `pageSlice` in
`admin_usage_params.go`). Consequence: `total` always reflects the *base* filter's match count
(computed by the store in one bounded scan, ignoring `minDurationMs`); a deep page combined with
a high `minDurationMs` threshold can return fewer than `limit` rows even though older
matching-but-fast requests exist further back in the store. Documented, accepted limitation for
this admin-only, non-billing view — flagged below.

## Security
- Every response built from an explicit view struct (`usageSummaryView` etc.) — no
  `map[string]interface{}` passthrough of a raw `usage.Record`/`Cell`/`Bucket`, so a field can't
  leak by accident later without a compile error at the struct literal call site.
- `labelResolver` only ever exposes `email` (account) and `name` (api key) — never `key`,
  `accessToken`, or `refreshToken` — mirroring `apiKeyView`'s existing masking discipline in
  `admin_apikeys.go`.
- Same admin auth gate as every other `/admin/api/*` route; no new secret, no new auth surface.

## Test summary (proxy/admin_usage_test.go, 14 tests)
- Auth gate: 401 without password across all 4 endpoints (`TestUsageEndpointsRejectMissingAdminPassword`).
- Feature-flag-off shape (`h.usage == nil`) across all 4 endpoints, asserting `{"enabled":false}`,
  200 not an error (`TestUsageEndpointsReturnDisabledShapeWhenRecorderNil` — covers L8).
- Summary: aggregates seeded records (requests/errors/activeModels), `from>to` → 400, oversized
  window clamped with effective range echoed back.
- Timeseries: invalid granularity → 400; dense points returned for a populated window.
- Breakdown: invalid `by` → 400; `limit=99999` clamped not rejected; account label resolution +
  deleted-account flagging (both a live and a since-deleted account id in one request).
- Requests: no prompt/content/messages/system/text key ever appears in the JSON; api-key label
  resolution; invalid `status` → 400; `minDurationMs` filter keeps only the slower seeded record.
- All tests use a real `usage.Recorder` (`usage.New(usage.Options{Dir: t.TempDir(), ...})`),
  seed via `Record(...)`, then `Close(ctx)` (which drains the writer goroutine synchronously)
  before asserting — no fakes/mocks of `usage` or `config`.

## Unresolved questions
1. `usage.BreakdownRow` has no duration-sum field, so `/usage/breakdown` rows have no `avgMs`
   despite the phase file listing it. Fixing this cleanly means adding a field to
   `usage/query.go`'s `BreakdownRow` (and its two construction sites, including the `__other__`
   fold) — a small, backward-compatible addition (existing tests assert individual fields, not
   full struct literals, so nothing breaks), but it touches a file this phase was told not to
   modify. Needs an explicit decision: accept the gap, or authorize a tag-and-field-only touch to
   `usage/query.go`.
2. `minDurationMs` on `/usage/requests` is a best-effort secondary filter (see contract section
   above) rather than a proper `usage.Filter` field, for the same file-ownership reason. If exact
   pagination under this filter matters to phase 05, `usage.Filter` needs a `MinDurationMs int32`
   field (trivial, pattern-consistent with `Status int16`'s "0 = any" convention) — again out of
   this phase's authorized scope to add unilaterally.
3. Phase-02's own unresolved item (`go test -race` never run — no cgo on this host) still stands;
   not something phase 03 can resolve either.
