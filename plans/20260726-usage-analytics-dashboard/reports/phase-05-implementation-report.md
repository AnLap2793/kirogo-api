# Phase 05 Implementation Report — Charts, Breakdowns, Request Log, Filters

## Status
Completed. No `.go` file touched in the shipped tree (a throwaway `cmd/seedusage/main.go`
seeding helper was created for manual verification and deleted before finishing — never
committed). `go build ./...` and `go vet ./...` clean. `node --check` passes on all 8 new/modified
JS files. `en.json`/`zh.json` key parity verified programmatically (544 keys each, 0 diff either
direction).

## Files created
- `web/usage-charts.js` (154) — pure, dependency-free SVG/bar-list primitives: `niceTicks`,
  `pathFromPoints`, `renderLineChart`, `renderBarList`, `svgEscape`. No fetch, no shared state, no
  reference to `window.KiroAdmin` — colors come from CSS classes only (`.usage-chart-series-*`
  etc. in styles.css), never hardcoded hex, so dark mode needs zero JS.
- `web/usage-dashboard-api.js` (66) — pure fetch wrappers (`fetchSummary/fetchTimeSeries/
  fetchBreakdown/fetchRequests`) against the 4 phase-03 endpoints; split out of
  `usage-dashboard.js` to keep that file near the repo's line guideline.
- `web/usage-chart-panel.js` (96) — mounts `#usageChartMount`: requests/tokens mode toggle,
  granularity label, downgraded badge, legend; calls into `UsageCharts.renderLineChart`.
- `web/usage-breakdowns.js` (106) — mounts `#usageBreakdownMount`: 5 dim tabs (model/account/
  apikey/endpoint/status), `__other__` row styled distinctly, deleted-account/key badges; local
  5-line `applyBars` (per the phase file's explicit fallback option) instead of reaching into
  app.js's closure for `applyUsageBars`.
- `web/usage-log.js` (182) — mounts `#usageLogMount`: filter row (endpoint/status-class selects +
  model/account/apiKey/minDuration inputs), paginated table, relative timestamps, stream/thinking/
  tool-call markers, est. badges, `readFilters()` (DOM→state, colocated with the ids it reads).
- `web/usage-panel-events.js` (53) — one delegated listener per mount (chart/breakdown/log), never
  per-row/per-cell; forwards to caller-supplied handlers so it carries no state of its own.

## Files modified
- `web/usage-dashboard.js` (162→261) — state extended (chartMode/timeseries, dim/breakdown,
  filters/page/requests, each with its own loading/error field); `refreshSummary/refreshChart/
  refreshBreakdown/refreshLog` + `refreshAll()`; event delegation wired via `UsagePanelEvents.bind`;
  `onShow`/`startTimer` now call `refreshAll()` instead of just the summary fetch.
- `web/usage-dashboard-render.js` (148→155) — `renderView` now also toggles the 3 new mount
  containers hidden alongside the tile grid on the disabled/error path (each panel still renders
  its own empty state independently).
- `web/index.html` — loader IIFE's 3 hardcoded `<script>` blocks replaced with an array-driven loop
  covering the 8 phase-05 files in dependency order, `async=false`, before `app.js`. No other
  markup change — `#usageChartMount`/`#usageBreakdownMount`/`#usageLogMount` (added by phase 04)
  are filled entirely by the new render modules at runtime, not by static HTML.
- `web/styles.css` (+~250 lines) — chart (`.usage-chart-*`, all colors via `var(--primary/
  --success/--warning/--destructive/--info)`, never hex), breakdown (`.usage-breakdown-*`, dim
  tabs reuse `.range-picker`/`.range-btn` — no new tab CSS needed), log (`.usage-log-*`, horizontal-
  scroll table wrap, `.usage-log-col-optional` hidden under 640px).
- `web/locales/en.json`, `web/locales/zh.json` — 70 `usage.chart|by|log|filter|endpoint|errClass.*`
  keys each, identical key sets (verified via a `node -e` diff, see Tests below).

## Design decisions
- **Status as a 5th dim tab, not a separate strip** (deviation from the phase file's literal
  "+ status as a compact strip" wording): `validBreakdownDims` already whitelists `status`
  server-side and the refetch matrix only fires 1 request per dim change; a separate always-on
  status strip would need its own concurrent fetch the plan's own matrix doesn't account for.
  Folding it into the tab strip keeps 1 fetch per interaction (KISS), at the cost of it not being
  visible simultaneously with another dim — judged acceptable, flagged here per the plan's
  instruction to document deviations explicitly.
- **Filters are plain text inputs for model/accountId/apiKeyId**, not a typeahead/datalist backed
  by the breakdown's key+label rows. Simpler, matches the security section's framing of these as
  "opaque equality matches" the server treats literally, and avoids adding a cross-panel dependency
  (log panel reading breakdown panel's cached rows). A typeahead is a reasonable future enhancement,
  not required by the phase's functional requirements.
- **Status-class filter is one `<select>`** combining `status=200` (success) and every `errClass`
  value into option values prefixed `status:`/`err:`, decoded client-side in `readFilters()` — lets
  one control cover both server query params without a second dropdown.
- **Every render function takes `(K, state)` explicitly** (chart/breakdown/log panels), matching
  the phase-04 precedent (`UsageDashboardRender.renderView(K, state)`) — no implicit shared module
  state between the 8 phase-05 files beyond the DOM itself.
- **Refetch matrix implemented exactly as specified**: range change → `refreshAll()` (4 parallel
  fetches, each with independent loading/error, so one panel's failure never blocks the others);
  chart mode toggle → 0 fetches (client-side series swap over the already-fetched timeseries
  payload); dim tab → `refreshBreakdown()` only; filter apply/reset/pagination → `refreshLog()`
  only. Auto-refresh (60s) and the manual refresh button both call `refreshAll()`, matching phase
  04's existing auto-refresh behavior extended to the new panels.
- **File-size discipline**: the phase file's own checkpoint asked to stop and reconsider vendoring
  a chart library if `usage-charts.js` exceeded ~250 lines — it's 154. The stateful coordinator
  (`usage-dashboard.js`) grew to 261 lines despite two extractions (`usage-dashboard-api.js` for
  the pure fetch layer, `usage-panel-events.js` for delegated DOM wiring) — judged an acceptable,
  documented overshoot of the ~200-250 guideline rather than fragmenting further into files that
  would need to share mutable `state` across module boundaries (a worse trade-off than one file a
  bit over the guideline with clearly commented sections).

## Verification
1. **Fake-DOM harness** (Node `vm`, no jsdom/build tooling exists in this repo): loaded the actual
   `usage-charts.js`/`usage-chart-panel.js`/`usage-breakdowns.js`/`usage-log.js`/
   `usage-panel-events.js` files as real scripts against a minimal `document` stub and ran 27
   assertions — empty/error/populated states for all 3 panels, `__other__` row styling, deleted-
   account/key badges, pagination info, chart requests/tokens mode series classes, downgraded
   badge, and — the phase's named security acceptance criterion — that a record whose
   `modelRequested`/`accountEmail`/`apiKeyName` is `<script>alert(1)</script>` /
   `<b>evil@x.com</b>` / `"onmouseover=alert(1)` renders as literal escaped text in both the
   breakdown and log panels. All 27 passed.
2. **Live server** (`go run .`, `CONFIG_PATH` pointed at a scratch dir, `usageAnalytics: true`):
   seeded a real usage data directory (300 records, 15h spread, mixed models/accounts/endpoints/
   statuses/errClasses, one model literally `<img src=x onerror=alert(1)>`) via the real
   `usage.Recorder.Record`/`Close` (no fakes) using a throwaway `cmd/seedusage` program, deleted
   after use. Verified over real HTTP:
   - All 8 new static JS files serve 200 at `/admin/<name>.js`.
   - `/admin/api/usage/summary|timeseries|breakdown(by=model/account/apikey/endpoint/status)|
     requests` all return the frozen phase-03 contract shape with the seeded data reflected
     correctly (e.g. `breakdown?by=model`'s 3 rows sum to the summary's 300 requests).
   - `requests?minDurationMs=1500` and `requests?errClass=quota` both narrow `total` correctly
     (exact filtering, matches phase-03's contract).
   - Auth gate (401 without password), invalid `by=client` (400, matches `validBreakdownDims`),
     and `/admin/locales/en.json`/`zh.json` (200) all still work — no regression.
3. **Static checks**: `node --check` on all 8 files; `go build ./...` / `go vet ./...` clean;
   `en.json`/`zh.json` key-set diff via `node -e` — 544/544, 0 diff.
4. Dark mode / narrow-viewport verified by code review (all chart/badge colors are CSS custom
   properties with existing `.dark` overrides; `.usage-log-col-optional` hidden under 640px;
   `.usage-log-table-wrap`/`.usage-chart-wrap` scroll horizontally, not the page) — no headless
   browser exists in this environment (confirmed by phase 04's report; still true here).

## Security
- Every string cell in the breakdown/log panels is escaped: `UsageCharts.renderBarList` escapes
  `label` itself (`svgEscape`); `usage-log.js` escapes every field (`model`, `modelRequested`,
  `accountEmail`, `apiKeyName`, `client` is not rendered, `errClass`) via `K.escapeHtml`/
  `escapeAttr` before it ever touches `innerHTML` or an attribute — verified by the harness's XSS
  assertions above, not just asserted in a comment.
- Filter values are sent as-is to query params (`URLSearchParams`) with no client-side
  interpretation — the server treats them as opaque equality matches per phase-03's contract, so
  no ReDoS/injection surface is added client-side.
- No new fetch destination: every request still goes through `K.api()` (same-origin `/admin/api`
  prefix + `X-Admin-Password` header), same as phase 04.

## Deviations from the phase file (all documented above too)
1. Status folded into the breakdown dim-tab strip instead of a separate always-on strip.
2. Filters are plain text inputs, not a typeahead against cached breakdown rows.
3. `usage-dashboard-render.js` was not extended with `renderChart`/`renderBreakdown`/`renderLog`/
   `renderFilters` as its own Architecture section originally sketched — that would have pushed it
   well past the line guideline; those responsibilities live in 3 dedicated files instead
   (`usage-chart-panel.js`/`usage-breakdowns.js`/`usage-log.js`), which the phase file's own
   Constraints section explicitly permits ("split into web/usage-log.js /
   web/usage-breakdowns.js etc. as needed").
4. Two files beyond the phase file's literal "Create" list were added
   (`usage-dashboard-api.js`, `usage-panel-events.js`) — both pure, single-purpose splits made to
   keep `usage-dashboard.js` from growing unbounded; also covered by the same Constraints-section
   allowance.

## Unresolved questions
None blocking. Two ideas noted above as future enhancements, not required by this phase's
functional requirements: (1) typeahead/datalist for the model/account/apiKey filter inputs backed
by cached breakdown rows; (2) a persistent crosshair/hover-card for the chart (the plan explicitly
deferred this to a later iteration — current `<title>` per-point tooltips satisfy the v1 scope).
