# Phase 03 — Admin REST endpoints

## Context Links
- Overview: [plan.md](plan.md) · Depends on: [phase 02](phase-02-rollups-retention-and-query.md)
- Router: `proxy/handler.go:2048-2168` (`handleAdminAPI`)
- Handler-file precedent: `proxy/admin_apikeys.go` (separate file, `package proxy`, view structs)

## Overview
- **Priority:** P1
- **Status:** completed
- **Effort:** ~2.5h (actual: also absorbed phase-02 review follow-ups M2/M4/L1/L8)
- Expose the phase-02 query layer over `/admin/api/usage/*`, reusing the existing admin auth and
  JSON conventions exactly.

## Key Insights
1. Admin auth = `X-Admin-Password` header **or** `admin_password` cookie compared to
   `config.GetPassword()` (`handler.go:2050-2062`). Nothing else to do — every `/admin/api/*` path
   is already gated before the switch.
2. `Content-Type: application/json; charset=utf-8` is set **once** at `handler.go:2065`. New
   handlers must **not** set it again.
3. There is no `writeJSON` helper anywhere in the repo; the idiom is inline
   `json.NewEncoder(w).Encode(...)`. Introduce **one** local helper in `admin_usage.go` rather than
   repeating the 3-line error idiom 8 times (DRY, scoped to the new file).
4. Route matching is a `switch` on the `/admin/api`-trimmed path; more specific prefixes must come
   first (see the comment at `handler.go:2074`).
5. IDs in records are opaque. The API must resolve display labels server-side
   (`config.GetApiKeyEntry(id).Name`, account email from `config.GetAccounts()`), otherwise the UI
   needs N extra calls. Deleted entities → `label = ""` and `deleted: true`.

## Requirements
### Functional
| Method | Path | Query params | Returns |
|---|---|---|---|
| GET | `/admin/api/usage/summary` | `from`,`to` (unix sec; default last 24 h) | totals, previous-period deltas, error rate, avg + p95Approx ms, active models/accounts/keys, `estimatedShare`, `dropped`, `retention`, `enabled` |
| GET | `/admin/api/usage/timeseries` | `from`,`to`,`granularity=auto\|hour\|day` | `{granularity, downgraded, points:[{t,req,err,in,out,credits,avgMs}]}` dense |
| GET | `/admin/api/usage/breakdown` | `from`,`to`,`by=model\|account\|apikey\|endpoint\|status`,`limit` (≤100, default 20) | `{rows:[{key,label,deleted,req,err,in,out,cache,credits,avgMs,share}]}` |
| GET | `/admin/api/usage/requests` | `from`,`to`,`limit`(≤200,default 50),`offset`,`model`,`accountId`,`apiKeyId`,`endpoint`,`status`,`errClass`,`minDurationMs` | `{total, rows:[Record + resolved labels]}` |

- All params validated and clamped; invalid → `400 {"error": "..."}`.
- Default window when `from`/`to` missing: `to = now`, `from = now - 24h`.
- `to - from` clamped to ≤ 92 days.
- When the feature flag is off: `200` with `{"enabled": false}` — the UI hides the tab rather than
  showing an error.

### Non-functional
- Every endpoint answers from memory except `/requests` (bounded file scan).
- No endpoint holds the rollup lock while writing to the socket.

## Architecture
```
GET /admin/api/usage/*  ─► handleAdminAPI (password check, handler.go:2058)
                        ─► h.apiUsageSummary / Timeseries / Breakdown / Requests
                        ─► parseRange(r) ── validation/clamping
                        ─► h.usage.Store.Query...   (phase 02)
                        ─► resolveLabels(accounts, apikeys)   (config, RLock, one pass)
                        ─► json.NewEncoder(w).Encode(view)
```
Label resolution is done once per response by building two `map[string]string` from
`config.GetAccounts()` and `config.ListApiKeys()` — O(n) with n ≤ a few hundred, no per-row lookup.

View structs live in `proxy/admin_usage_views.go` so `admin_usage.go` stays under 200 lines and
the JSON contract is greppable in one place (phase 04 reads it).

## Related Code Files
### Create
- `proxy/admin_usage.go` (~180) — 4 handlers, `parseRange`, `parseIntParam`, `usageError` helper
- `proxy/admin_usage_views.go` (~120) — response structs + `resolveLabels`
- `proxy/admin_usage_test.go` (phase 06 extends it)
### Modify
- `proxy/handler.go` — add 4 `case` entries to the `handleAdminAPI` switch (place them next to the
  `/stats` cases at 2125-2128, before any generic prefix case)

## Implementation Steps
1. `proxy/admin_usage_views.go`: `usageSummaryView`, `usageTimeSeriesView`, `usagePoint`,
   `usageBreakdownView`, `usageBreakdownRow`, `usageRequestRow`, `resolveLabels()`.
2. `proxy/admin_usage.go`: `parseRange(r) (usage.Range, error)` — parses/clamps `from`,`to`,
   `granularity`; `auto` → `hour` if window ≤ 7 d else `day`.
3. Four handlers; each: parse → guard `h.usage == nil` → query → resolve labels → encode.
4. Register routes:
   ```go
   case path == "/usage/summary" && r.Method == "GET":     h.apiUsageSummary(w, r)
   case path == "/usage/timeseries" && r.Method == "GET":  h.apiUsageTimeSeries(w, r)
   case path == "/usage/breakdown" && r.Method == "GET":   h.apiUsageBreakdown(w, r)
   case path == "/usage/requests" && r.Method == "GET":    h.apiUsageRequests(w, r)
   ```
5. Smoke test each with `httptest` + a seeded store.

## Todo List
- [x] View structs + `resolveLabels`
- [x] `parseRange` with clamping and `auto` granularity
- [x] `apiUsageSummary`
- [x] `apiUsageTimeSeries`
- [x] `apiUsageBreakdown`
- [x] `apiUsageRequests`
- [x] 4 routes registered in `handleAdminAPI`
- [x] `enabled:false` short-circuit path
- [x] httptest coverage incl. 401 without password and 400 on bad params
- [x] (added mid-phase, phase-02 review follow-up M2) wire `config.GetUsageConfig()`
      retention values into `usage.New(...)` in `NewHandler` — was a dead config knob
- [x] (added mid-phase, phase-02 review follow-up M4) clamp `/usage/timeseries` point
      count defensively (`maxTimeSeriesPoints`) before calling `usage.TimeSeries`
- [x] (added mid-phase, phase-02 review follow-up L1) day-align `/usage/summary`'s
      range so `Summary`'s previous-period math is always exact
- [x] (added mid-phase, phase-02 review follow-up L8) nil-check `Rollup()` in every
      handler that calls it (already present in the original implementation)

## Success Criteria
- `curl -H 'X-Admin-Password: …' /admin/api/usage/summary` returns a populated object after
  driving one real request through `/v1/chat/completions`.
- Without the header → `401 {"error":"Unauthorized"}` (inherited, asserted by test).
- `?by=bogus` → 400; `?limit=99999` → clamped to 100, not an error.
- `from > to` → 400. Window > 92 d → clamped, response echoes the effective range.
- Response of `/usage/requests` contains **no** message content field (asserted by a test that
  greps the marshalled JSON for the seeded prompt string).

## Risk Assessment
| Risk | L×I | Mitigation |
|---|---|---|
| New route shadowed by an existing prefix case | L×H | `/usage/...` shares no prefix with any existing route; add cases adjacent to `/stats` and cover with a routing test. |
| Large `/requests` response blows admin memory | M×M | `limit ≤ 200`, bounded scan, streaming encoder. |
| Label resolution leaks a full account object | L×H | Views are explicit structs; only `email` (already exposed by `/admin/api/accounts`) and key `name` (already exposed by `apiKeyView`) are included. Never `key`, `accessToken`, `refreshToken`. |
| Endpoint used as an unauthenticated data leak | L×H | Path is under `/admin/api/`, gated before the switch. Test asserts 401. |
| Dashboard polling hammers the endpoints | M×L | UI polls at ≥ 30 s (phase 04); queries are in-memory. |

## Security Considerations
- Same trust level as the existing admin panel; no new auth surface, no new secret.
- Reuse the existing plaintext-password check as-is — hardening it is a separate concern and would
  break the current UI (`app.js:578-583` sends `X-Admin-Password`).
- Response must never include: API key values, account tokens, prompt/response content. Enforced by
  explicit view structs (no `map[string]interface{}` passthrough of raw records).
- Rate limiting: none today anywhere in the panel; not introduced here (YAGNI, same-origin admin).

## Next Steps
Freeze this JSON contract; phases 04 and 05 consume it. 04 may start in parallel once the view
structs are merged (disjoint files: 03 = Go, 04 = `web/`).
