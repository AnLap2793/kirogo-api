# Phase 05 — Charts, breakdowns, request log, filters

## Context Links
- Overview: [plan.md](plan.md) · Depends on: [phase 03](phase-03-admin-usage-api-endpoints.md), [phase 04](phase-04-dashboard-tab-shell-and-tiles.md)
- Existing bar primitives to imitate: `usageBar` `web/app.js:1590-1600`, `usageLine` 1602-1609,
  `applyUsageBars` 808-813 (`data-usage-pct` → width, CSP-friendly)
- List render pattern: `renderAccounts` `web/app.js:815-892`; denser card list `renderApiKeys` 1611-1657
- Tokens: `--primary --success --warning --destructive --muted --border` `web/styles.css:6-93`

## Overview
- **Priority:** P1
- **Status:** completed
- **Effort:** ~4h (actual: see reports/phase-05-implementation-report.md)
- Time-series chart, four breakdown views, and a filterable recent-request log — all hand-rolled,
  no chart library.

## Key Insights
1. **The repo has zero charting code**: no `<canvas>`, no chart lib in `web/vendor/` (only
   tailwind-browser + fontawesome). Whatever is chosen is a first.
2. **Charting decision: hand-rolled SVG.** Needed: one multi-series line/area chart and horizontal
   bar lists. That is ~180 lines of pure string-building SVG. Vendoring Chart.js (~200 KB UMD) or
   uPlot (~45 KB) means committing a third-party bundle, a license header, and an upgrade path into
   a repo that vendors only design-system assets. YAGNI + KISS → hand-rolled. Revisit only if
   zoom/pan/brush is ever requested.
3. SVG charts need **no** event wiring for tooltips in v1: `<title>` children give native hover
   tooltips for free. Crosshair/hover-card is explicitly deferred.
4. Numbers must use the existing helpers (`formatNum` `app.js:803`, `formatNumber` 1584) exposed via
   the `KiroAdmin` bridge — do not reimplement.
5. `.usage-bar/.usage-fill` classes already exist with `high`/`critical` variants and a
   `data-usage-pct` applier — breakdown bars should reuse them instead of new CSS.
6. Timestamps in the API are UTC unix seconds; render with `new Date(ts*1000).toLocaleString()`
   like the rest of the panel (`app.js:1111`).

## Requirements
### Functional
- **Time-series chart**: x = bucket time, dual series toggle — requests (+errors overlay) and
  tokens (in/out stacked). Granularity label + a note when the API reports `downgraded: true`.
- **Breakdowns**: 4 switchable views — model / account / API key / endpoint (+ status as a compact
  strip). Each row: label, request count, share bar, tokens in/out, credits, avg latency.
  Top-20, with an `__other__` row when folded.
- **Recent request log**: table with time, endpoint, model (requested → mapped when different),
  account, API key, in/out tokens, duration, status, error class, stream/thinking/tools markers.
- **Filters** on the log: model, account, API key, endpoint, status/errors-only, min duration.
  Filters map 1:1 to `/usage/requests` query params; server-side, not client-side.
- Pagination: prev/next by `offset`, page size 50.
- Empty and error states for every panel.
- All new labels in en + zh.

### Non-functional
- Chart render < 16 ms for 720 points (30 d hourly worst case) — build one SVG string, one
  `innerHTML` assignment.
- No per-element event listeners; delegate on the container like the rest of app.js.

## Architecture
```
web/usage-charts.js   (pure, no state, no fetch)
  renderLineChart(opts) -> svg string
     opts: {width,height,series:[{name,color,points:[{t,v}]}],yFormat,xFormat,area:bool}
  renderBarList(rows, opts) -> html string   (label + .usage-bar + value columns)
  niceTicks(min,max,count), pathFrom(points), svgEscape(s)

web/usage-dashboard-render.js
  renderChart(mount, timeseries, mode)
  renderBreakdown(mount, rows, dim)
  renderLog(mount, rows, total, page)
  renderFilters(mount, state)

web/usage-dashboard.js  (phase 04, extended)
  state.range | state.chartMode | state.dim | state.filters | state.page
  event delegation on #tabUsage → setState → refetch(only what changed) → render
```
Splitting render out keeps each file well under 200 lines.

SVG chart internals: fixed viewBox `0 0 800 240`, `preserveAspectRatio="none"` off, responsive via
CSS `width:100%`. Axis colors from CSS variables via `stroke="currentColor"` on a wrapper with the
muted class, so dark mode works with no JS.

Refetch matrix (avoid refetching everything on every interaction):
| Change | Refetch |
|---|---|
| range | summary + timeseries + breakdown + requests |
| chart mode | none (client-side series swap) |
| breakdown dim | breakdown only |
| log filter / page | requests only |

## Related Code Files
### Create
- `web/usage-charts.js` (~180)
- `web/usage-dashboard-render.js` (~200)
### Modify
- `web/usage-dashboard.js` — state extension, event delegation, refetch matrix (~+80)
- `web/index.html` — fill the three mount points with their toolbars (chart mode toggle, dim
  tabs, filter row); register `usage-dashboard-render.js` in the loader IIFE
- `web/styles.css` — `.usage-chart`, `.usage-chart-legend`, `.usage-log`, `.usage-log th/td`,
  `.usage-dim-tabs` (~90 lines; reuse `.card`, `.toolbar`, `.badge`, `.usage-bar`)
- `web/locales/en.json`, `web/locales/zh.json` — `usage.chart.*`, `usage.by.*`, `usage.log.*`,
  `usage.filter.*` (~35 keys each)

## Implementation Steps
1. `usage-charts.js`: `niceTicks`, `pathFrom`, `renderLineChart` (grid, axes, 1-2 series, area
   fill via a second path, `<title>` per point), `renderBarList`.
2. Wire the chart into `#usageChartMount` with the requests/tokens toggle.
3. Breakdown: dim tabs → `/usage/breakdown?by=`; reuse `.usage-bar` + `applyUsageBars`-style
   `data-usage-pct` (expose the applier through `KiroAdmin`, or re-add a 5-line local applier —
   prefer exposing, DRY).
4. Log table + filters + pagination against `/usage/requests`.
5. Status/error styling with the existing `.badge` variants.
6. Locale keys in both files.
7. Manual pass: 24h/7d/30d, dark mode, 640 px, empty data, API 500.

## Todo List
- [x] `usage-charts.js` line chart + bar list
- [x] Chart mount + requests/tokens toggle + granularity note
- [x] Breakdown dim tabs (model/account/apikey/endpoint/status — status folded into the tab strip
      rather than a separate always-on strip, see implementation report Deviations)
- [x] `__other__` row rendering
- [x] Request log table + markers (stream/thinking/tools/est.)
- [x] Server-side filters wired to query params
- [x] Pagination (offset/limit, prev/next, total)
- [x] Refetch matrix implemented (no full refetch on dim/page change)
- [x] CSS additions + dark mode check
- [x] `usage.chart|by|log|filter.*` keys in en + zh
- [x] Escaping on every cell

## Success Criteria
- 30 d / hourly (720 points) renders without visible jank; chart is a single `innerHTML` write.
- Numbers in the chart, breakdowns and log reconcile with `/usage/summary` for the same range
  (sum of breakdown requests == summary requests, modulo `__other__`).
- Changing the breakdown dimension issues exactly 1 request; changing the log page issues exactly 1.
- A record whose model name is `<img src=x onerror=alert(1)>` renders as literal text (asserted
  manually + by the phase-06 escaping test).
- Works with DevTools offline; no console errors; no request to any non-same-origin host.
- zh and en both complete; no raw `usage.` keys visible in the DOM.

## Risk Assessment
| Risk | L×I | Mitigation |
|---|---|---|
| Hand-rolled chart looks poor / costs more than expected | M×M | Scope is fixed (line + bars, `<title>` tooltips). If it exceeds ~250 lines, stop and reconsider vendoring uPlot — decision checkpoint written into the phase, not deferred silently. |
| `usage-dashboard.js` grows past 200 lines | H×L | Render split is planned up front (`usage-dashboard-render.js`). |
| Dark-mode colors hardcoded like `usageBar` does (`app.js:1590`) | M×L | Use CSS variables/`currentColor` in the SVG; do not copy the hardcoded hexes from `usageBar`. |
| Wide tables overflow on mobile | M×L | Horizontal scroll container; hide low-value columns under 640 px. |
| Filter combinations cause slow file scans | L×M | Server clamps `limit` and the scan is bounded; deep `offset` (> 5000) returns a "narrow your range" hint instead of scanning further. |

## Security Considerations
- Same escaping rule as phase 04, now on many more fields — every cell in the log is
  attacker-influenced except the numeric ones.
- Never put a raw record value into an attribute without `escapeAttr` (filter buttons carry
  `data-model="…"`).
- Filter values are sent as query params; the server treats them as opaque equality matches (no
  regex, no glob) — prevents ReDoS on the scan path.

## Next Steps
Phase 06: tests, docs, rollout.
