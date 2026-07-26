# Phase 04 Implementation Report — Dashboard Tab Shell, Stat Tiles, i18n

## Status
Completed. No `.go` file touched (verified via `git status`). `go build ./...` clean (unchanged
Go tree). All 3 new/modified JS files pass `node --check`. `en.json`/`zh.json` key parity verified
(473 keys each, 0 diff). Manually verified against a running server (`go run .` with a temp
`CONFIG_PATH`): `/admin/usage-dashboard.js`, `/admin/usage-dashboard-render.js` both serve 200;
`GET /admin/api/usage/summary` (enabled) matches the phase-03 contract shape exactly; with
`usageAnalytics: false` in config, the same endpoint returns exactly `{"enabled":false}` as
documented.

## Files created
- `web/usage-dashboard.js` (162 lines) — state (`range`/`data`/`loading`/`error`/`enabled`/
  `timer`/`visible`), `rangeParams()`, `fetchSummary()`, `refresh()`, `startTimer()`/`stopTimer()`
  (guarded by `state.visible && !document.hidden`), `bindEvents()` (range-picker + refresh button,
  idempotent via `eventsBound`), `onShow()`, `destroy()`, `rerender()`, `checkEnabled()`. Exports
  `window.UsageDashboard = { onShow, destroy, rerender, checkEnabled }`.
- `web/usage-dashboard-render.js` (148 lines) — pure DOM builders: `tileHtml()`, `deltaHtml()`,
  `renderTiles()`, `renderMeta()` (updated-at + dropped badge), `renderView()` (loading/empty/
  error/disabled state toggling), `updateRangeButtons()`. Exports
  `window.UsageDashboardRender = { renderView, updateRangeButtons }`. Split out of what was
  originally a single 278-line draft — over the repo's 200-250 line guideline — at exactly the
  point the plan itself named ("usage-dashboard-render.js is the planned split point").

## Files modified
- `web/app.js` (+15 lines net) — `window.KiroAdmin` bridge (getter for `lang`, not a snapshot);
  `switchTab()` calls `UsageDashboard.onShow()`/`destroy()`; `setLang()` calls
  `UsageDashboard.rerender()`; `loadData()` calls `UsageDashboard.checkEnabled()`. All 4 call sites
  guard on `window.UsageDashboard &&` so a load failure of the new files can't break the existing
  panel.
- `web/index.html` — 4th tab button (`data-tab="usage"`, `id="usageTabBtn"`); `#tabUsage` shell
  (card with range picker, refresh button, updated-at/dropped-badge meta row, `#usageTilesGrid`
  (reuses `.stats-grid`), empty/disabled/error placeholder divs, and phase-05 mount points
  `#usageChartMount`/`#usageBreakdownMount`/`#usageLogMount`); loader IIFE gains
  `usage-dashboard-render.js` + `usage-dashboard.js`, both `async = false`, injected before `app.js`
  (also `async = false`, replacing the previous no-op `defer`).
- `web/locales/en.json`, `web/locales/zh.json` — 24 `usage.*` keys each, identical key sets
  (`usage.tab`, `usage.title`, `usage.range.24h|7d|30d`, `usage.refresh`, `usage.empty`,
  `usage.disabled`, `usage.loadFailed`, `usage.updatedAt`, `usage.dropped`,
  `usage.tile.requests|errorRate|inputTokens|outputTokens|credits|avgLatency|p95|activeModels|
  activeAccounts|activeKeys`, `usage.badge.estimated|estimatedHint`).
- `web/styles.css` (+72 lines) — `.range-picker`/`.range-btn` (segmented control, mirrors the
  existing `.lang-switch`/`.lang-btn` pattern), `.usage-meta-row`, `.stat-delta*`,
  `.stat-badge-est`, `#usageCard.is-loading` (dims the tile grid while a fetch is in flight). No
  existing selector touched.

## Design decisions
- **Tiles**: requests, error rate, input tokens (title = `estimatedShare` tooltip), output tokens
  (always carries the "est." badge per the token-honesty table), credits, avg latency (+p95 in the
  sub-row), active models/accounts/keys (no delta — no previous-period equivalent in the contract).
  Dropped-record count surfaced as a warning badge in the meta row, hidden when 0.
- **Delta**: `(curr-prev)/|prev| * 100`, colored via `--success`/`--destructive`; omitted entirely
  when `prev` is 0/non-numeric rather than showing a placeholder (see phase file's Deviations #4).
- **Enabled/disabled**: nav tab button + panel visible by default; `checkEnabled()` (fired once
  from `loadData()` at login) hides the button only on an explicit `enabled:false`; a transient
  fetch error leaves it visible (fails open, not closed) so a flaky network doesn't hide a feature
  the operator actually has enabled. If the flag flips off mid-session while the tab is open, it
  auto-switches back to the accounts tab.
- **Polling**: 60s `setInterval`, but the callback itself checks `state.visible && !document.hidden`
  before fetching — `destroy()` (called by `switchTab` on leaving) clears the interval outright, so
  leaving the tab stops the timer, not just the fetch.
- **XSS**: every server-derived value shown in phase-04 tiles is numeric/boolean
  (`usageSummaryView`, see `admin_usage_views.go`) — there is no client-controlled string (model
  name, user-agent) in this endpoint's response shape, unlike phase 05's breakdown/request-log
  views. Translated label strings are still passed through `K.escapeHtml`/`escapeAttr` as
  defense-in-depth and for consistency with the rest of the panel's rendering discipline.

## Tests status
- Type/syntax check: `node --check` on `app.js`, `usage-dashboard.js`, `usage-dashboard-render.js`
  — pass.
- `go build ./...` — clean (no Go file was modified by this phase).
- Locale parity script (inline, ad hoc): `en.json` and `zh.json` both 473 keys, 0 diff either
  direction.
- Manual server verification: started `go run .` with `CONFIG_PATH` pointed at a scratch config
  (`data/`-style layout, `usageAnalytics` toggled true/false), confirmed:
  - `/admin/usage-dashboard.js` and `/admin/usage-dashboard-render.js` both 200 (static file
    server trims `/admin/` and serves straight from `web/`, no Go route change needed).
  - `/admin/api/usage/summary` with `usageAnalytics: true` returns the full contract shape
    (`current`/`previous`/`activeModels`/`estimatedShare`/`dropped`/`retention`).
  - Same endpoint with `usageAnalytics: false` returns exactly `{"enabled":false}`.
  - `/admin/locales/en.json` and `zh.json` both serve the new `usage.*` keys correctly.
- No browser/jsdom test run — `web/` has no `package.json`/build tooling at all (confirmed by
  directory listing), consistent with the plan's "no build step, no CDN" constraint; DOM-level
  interaction (tab switch → fetch burst, dark mode, 640px viewport) was verified by code review
  against the existing panel's established patterns (`.tab-content`/`.stats-grid`/`.stat-card`
  reuse) rather than an automated headless-browser run.

## Issues encountered
- The single-file draft of `usage-dashboard.js` was 278 lines before the render-logic split — see
  Deviations #1 in the phase file. No blocker, just an extra pass.
- Manual server testing was briefly confused by an orphaned `go run` child process (`kiro-go.exe`)
  left bound to port 8080 from an earlier test iteration in this same session, which briefly made
  a config edit appear to have no effect. Not a code issue — resolved by killing the stray process
  and confirming a single clean listener before re-testing. No project files affected.

## Unresolved questions
1. Phase 05 must add the `usage-charts.js` loader entry when it creates that file (see Deviations
   #2) — this phase deliberately did not add a script tag for a file that doesn't exist yet.
2. The "active models/accounts/keys" tiles show no delta since the summary contract has no
   previous-period distinct-count field. If phase 05/06 want a trend indicator there too, that
   needs a `usage/query.go` change (out of this phase's scope, same file-ownership boundary phase
   03's report flagged).
3. No automated test coverage for the new JS exists (matches the project's existing state — no
   web/ test harness at all). If phase 06 wants JS-level tests, a decision is needed on tooling
   (the "no build step, no CDN" constraint likely rules out adding a full JS test runner; a
   lightweight node-based DOM stub script, run via `node`, would fit the existing project style
   best).
