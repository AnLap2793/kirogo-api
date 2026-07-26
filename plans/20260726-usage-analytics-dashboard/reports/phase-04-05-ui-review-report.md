# Phase 04+05 UI Review — Usage Dashboard (commits 4436c94, ce9185e)

Reviewer: code-reviewer · Date: 2026-07-26 · Scope: all `web/` changes in both commits (HEAD ce9185e)

## Scope
- Files: web/app.js, web/index.html, web/styles.css, web/locales/{en,zh}.json,
  web/usage-dashboard.js, web/usage-dashboard-render.js, web/usage-dashboard-api.js,
  web/usage-charts.js, web/usage-chart-panel.js, web/usage-breakdowns.js, web/usage-log.js,
  web/usage-panel-events.js
- Verified against frozen contract in reports/phase-03-implementation-report.md + phase-04/05 specs
- `node --check` clean on all 8 usage files + app.js
- 3 permitted deviations (status-in-dim-tabs, free-text filters, extra splits) NOT flagged

## Overall Assessment
Strong implementation. XSS surface — the top review priority — is fully covered: every
attacker-influenced string (model, modelRequested, accountEmail, apiKeyName, errClass, endpoint,
breakdown labels) is escaped in every render path I could trace, including attribute and SVG
text-node contexts; I could not construct a bypass (details below). Contract conformance is
exact. i18n parity is perfect (544/544, verified programmatically; every referenced `usage.*`
key exists, zero unused). Main real defects are concurrency/lifecycle: dropped refetches under
the per-section `loading` early-return guards (stale/mixed-range data), a timer that survives
tab-leave, and the 60s auto-refresh wiping in-progress filter input.

## Critical Issues
None.

## High Priority

### H1 — Range/refresh race: in-flight guard *drops* refetches → stale or mixed-range data
`web/usage-dashboard.js:94,113,129,145` — each `refreshX` early-returns when its own
`state.*Loading` flag is set. The range picker (`bindEvents`, line 195) and the refresh button
sit in `#usageCard`'s header, which is **not** covered by any `pointer-events:none` loading
guard (`#usageCard.is-loading` only dims `.stats-grid`, styles.css). So:

- Click `7d` → 4 fetches in flight → click `30d` 100ms later → all four `refreshX` return
  early → **nothing is fetched for 30d**. UI shows 7d numbers under an active `30d` button
  until the 60s timer fires. On a remote admin panel (200–500ms latency) two normal-speed
  clicks reproduce this.
- Worse, partial: if summary finished before the second click but chart/breakdown/log had not,
  summary refetches for 30d while the other three stay 7d → tiles and chart silently show
  **different ranges** with no indication.
- The fetch itself captures `state.range` at call time, so even the completing fetch is for the
  old range; there is no sequence token, no re-check after completion, no AbortController.

Impact: wrong analytics numbers displayed under the wrong range label in an admin tool, up to
60s. Fix suggestion: replace the boolean early-return with a monotonic request-epoch per
section — always start the fetch, capture `const epoch = ++state.summaryEpoch` (plus the params
used), and on completion apply only `if (epoch === state.summaryEpoch)`. That gives
last-request-wins semantics, fixes both the dropped-refetch and any future stale-overwrite,
~4 lines per section.

## Medium Priority

### M1 — Polling timer survives leaving the tab (destroy/startTimer ordering)
`web/usage-dashboard.js:224-231` — `onShow` does `await refreshAll(); startTimer();`. If the
operator switches away while the initial fetch is in flight, `destroy()` runs (`visible=false`,
`stopTimer()` — no timer yet), then the await resolves and `startTimer()` creates an interval
anyway. It ticks every 60s forever (until the tab is revisited); the callback's
`state.visible` guard makes it a no-op, but the phase-04 success criterion "switching away
stops the polling timer" is literally violated, and the pattern will bite if the callback ever
grows work outside the guard. Fix: `if (state.visible) startTimer();` after the await (or start
the timer before awaiting).

### M2 — 60s auto-refresh rebuilds the log filter row: wipes unapplied input + steals focus
`web/usage-log.js:158-161` — `render()` rebuilds the entire mount (`mount.innerHTML = ...`),
including `filterRow(K, st.filters)` built from *applied* state, and it runs twice per
`refreshLog()` (loading start + end). `startTimer`'s `refreshAll()` calls `refreshLog()` every
60s while the tab is visible. An operator halfway through typing a model filter loses the text
and the focus every minute; same on language toggle (`rerender → draw`). Fix options: skip the
filter-row rebuild when an element inside `#usageLogFilters` has focus / call
`readFilters()` into state before any rebuild, or exclude the log from the periodic
`refreshAll` (only summary/chart need liveness).

### M3 — Page/dim state mutates even when the refetch is dropped; correctness leans on CSS
`web/usage-dashboard.js:215,218-219` — `onLogNext` does `state.page++` then `refreshLog()`; if
`requestsLoading` is true the fetch is skipped but the increment sticks. Next completed draw
renders page-N rows with a page-N+1 label ("101–150 of X" over rows 51–100) and a wrongly
disabled/enabled Next button; the following auto-refresh then fetches the phantom page.
`onDim` has the same shape (old-dim rows under a new active tab). In practice mouse clicks are
blocked mid-load by `.usage-log-card.is-loading > :not(.card-header) { pointer-events:none }`
(styles.css) — but that guard does not block keyboard activation (focused button + Enter/Space)
and does not cover the click-vs-60s-auto-refresh overlap window. Data-correctness should not
depend on a CSS pointer-events rule. Fix: mutate `state.page`/`state.dim` only when the fetch
is actually issued (or adopt H1's epoch model, which makes the guard unnecessary).

## Low Priority

- **L1 — Mixed timezones, unlabeled.** Chart x-axis labels are UTC
  (`web/usage-chart-panel.js:19-26`, `getUTCHours`/`getUTCDate` — correct per bucket alignment:
  hour buckets are unix-hour, day buckets UTC-day, so UTC is the *right* choice), but the
  request log renders local time (`web/usage-log.js:82`, `toLocaleString`). Same screen, two
  timezones, neither labeled — for a UTC+7 operator the chart's "13:00" and the log's "20:00"
  are the same instant. Suggest a "(UTC)" suffix on the granularity label.
- **L2 — localStorage range validated by truthiness.** `web/usage-dashboard.js:44`
  `RANGE_SECONDS[storedRange]` — `'__proto__'`/`'constructor'` are truthy lookups, yielding
  `state.range='__proto__'` → `rangeParams` computes `NaN` → `from=NaN` → server 400 → error
  state. Requires devtools/localStorage write, so self-inflicted only; still, use
  `Object.prototype.hasOwnProperty.call(RANGE_SECONDS, storedRange)`.
- **L3 — Duplicated constants.** Page size 50 lives in both `usage-dashboard.js:31`
  (`LOG_PAGE_SIZE`, drives `offset`) and `usage-log.js:21` (`PAGE_SIZE`, drives the pagination
  math) — divergence silently breaks paging. `RANGE_SECONDS` duplicated in
  `usage-dashboard.js:28` and `usage-dashboard-api.js:13`. `ENDPOINT_KEYS`/`ERR_CLASS_KEYS`
  duplicated in `usage-breakdowns.js` and `usage-log.js` (the former even exports them —
  `usage-log.js` could import). DRY nit.
- **L4 — Empty state overlays live zero tiles.** `web/usage-dashboard-render.js:123-129`:
  when `empty`, `#usageEmptyState` is shown but the tiles grid stays visible rendering zeros —
  banner + zero tiles simultaneously. Cosmetic.
- **L5 — `tileHtml` tooltip is trusted-caller.** `web/usage-dashboard-render.js:30` inserts
  `opts.tooltip` into `title="…"` raw; the only caller pre-escapes (`escapeAttr` at :58), so
  currently safe, but the helper is an unescaped-by-default footgun. Escape inside `tileHtml`
  instead.
- **L6 — Commit message inaccuracy.** ce9185e says "breakdowns by model/account/apikey/
  endpoint/status/client" — there is no client dim (correctly: the contract explicitly forbids
  `by=client`). Message only; code is right.
- **L7 — `toast.js` still injected without `async=false`** (`web/index.html` loader) — its
  execution order vs `app.js` is unguaranteed. Pre-existing behavior (app.js previously used
  no-op `defer`), not a regression from these commits; noting since the loader was touched.
- **L8 — "Success" status filter is `status=200` exactly** (`web/usage-log.js:101-102`); any
  other 2xx (if the proxy ever records one) is unfilterable. Fine today, brittle later.
- **L9 — Deep-page clamp edge.** Server clamps `offset` to 100000; at >100k records in range,
  page 2001+ silently re-serves page 2000's rows under an advancing page label. Unreachable in
  practice with current retention; informational.
- **L10 — Hardcoded unit strings.** `' ms'` suffix in `usage-dashboard-render.js:19`,
  `usage-breakdowns.js:69`, `usage-log.js:90`; "ms" is conventionally untranslated in zh UI so
  acceptable, but it bypasses i18n. Informational.

## XSS Verification (priority 1 — no findings)

Traced every server-derived string from JSONL record → view struct → API JSON → each render
site. All sinks are `innerHTML` template strings or double-quoted attributes; escaping helpers:

- `escapeHtml` (app.js:40-44, textContent→innerHTML: encodes `& < >`, not quotes) — used only
  in text-node position throughout the new code. Verified no attribute sink uses it alone.
- `escapeAttr` (app.js:45-47, adds `"`→`&quot;`) — used for every attribute interpolation
  (`title=` in usage-log.js:53,84 and flagsCell, tile tooltip, all filter `value=`/
  `placeholder=`). No single-quoted attributes exist anywhere in the new files (grepped), so
  the unescaped `'` is not exploitable.
- `svgEscape` (usage-charts.js:25-29, full 5-char escape) — covers SVG `<text>`/`<title>` nodes
  and the bar-list label (text + `title` attr, usage-charts.js:143).

Payloads traced end-to-end and confirmed neutralized:
- model = `<img src=x onerror=alert(1)>` → requests row `model` → `modelCell`
  (usage-log.js:51-54) → `escapeHtml` → literal text. Breakdown `label` → `renderBarList` →
  `svgEscape` → literal text. (Matches the implementation report's live-seeded verification.)
- modelRequested = `" onmouseover="alert(1)` → `title="` attribute (usage-log.js:53) →
  `escapeAttr` → `&quot; onmouseover=&quot;alert(1)` — cannot close the attribute.
- errClass outside the known set → `statusBadge` (usage-log.js:41-42) falls back to raw
  `row.errClass` but wraps it in `escapeHtml` — safe.
- `dimLabel` fallthrough `row.label || row.key` (usage-breakdowns.js:47) returns raw but the
  sole consumer `renderBarList` escapes — safe (fragile-by-contract; the JSDoc documents it).
- Attacker-controlled `client` (user-agent-derived) is never rendered at all.
- `t()` arg substitution (`app.js:110`) receives only numbers/i18n strings in every new call
  site; outputs are re-escaped or assigned via `textContent` (`renderMeta`, error states).
- URL construction: `URLSearchParams` for all request filters
  (usage-dashboard-api.js:42-57), `encodeURIComponent(dim)` for breakdown; `from/to` numeric.
  No injection surface.
- `<select>` option `value=` interpolations (usage-log.js:97) are compile-time constants only.
- `applyBars` width goes through `parseFloat` + clamp — no style injection.

## Loader / Lifecycle (priority 2–3)

- **Ordering:** array-driven loop sets `el.async = false` on every injected script; injected
  async=false scripts join the in-order execution queue, so the 8-file dependency order +
  app.js-last is guaranteed. Correct.
- **404 resilience:** an errored async=false script does not block the rest of the queue; every
  consumer guards (`window.UsageChartPanel && …`, `bridge()`/`renderer()`/`api()` null-checks,
  `window.UsageDashboard && …` in app.js). Degrades to missing panel, no throw. Correct.
- **Double-load:** loader IIFE runs once per page load; tab revisits only call `onShow` —
  `bindEvents` is guarded by `state.eventsBound`, delegated listeners live on the never-rebuilt
  mount containers, so no listener stacking across onShow cycles. `startTimer` calls
  `stopTimer` first — no timer stacking. Correct (except M1's ordering hole).
- `document.hidden` check in the tick satisfies the background-tab requirement.

## Contract Conformance (priority 4) — exact

- Params: `from/to` unix seconds; `granularity=auto`; `by` ∈ whitelist, `limit=20`;
  requests: `limit=50` (∈[1,200]), `offset=page*50`, `model/accountId/apiKeyId/endpoint/
  status/errClass/minDurationMs` — all names match the frozen contract, `client` correctly
  never sent as `by`.
- Fields: breakdown `avgMs` (unrounded float, Math.round at display) ✓; summary
  `avgDurationMs`/`p95ApproxMs` ✓; `enabled:false` disabled shape handled via
  `enabled !== false` in all four consumers (works because normal timeseries/breakdown/requests
  responses omit `enabled` → `undefined !== false`) ✓; `dropped`, `estimatedShare`,
  `downgraded`, `__other__` key, `deleted` badge, `inputSource !== 'upstream'` est. marker,
  out-tokens always-est. badge — all per contract/spec.
- Pagination math: `from/to/hasNext` correct incl. total=exact-multiple edge; `total` exact
  under `minDurationMs` per the updated contract.
- `minDurationMs` sent as raw input string; `type=number` allows `1e3` which the server 400s —
  surfaces as the panel's error state, acceptable (Low, folded into no-action).

## i18n (priority 5) — clean

- `en.json`/`zh.json`: 544/544 keys, zero one-sided keys (verified programmatically).
- All 94 `usage.*` keys referenced by the JS (incl. dynamically built `usage.by.<dim>`,
  `usage.log.col*`, `usage.chart.gran*`, `usage.endpoint.*`, `usage.errClass.*`) exist in both
  locales; zero defined-but-unreferenced.
- Placeholder-bearing strings (`pageInfo {0}–{1}/{2}`, `estimatedHint {0}`, `dropped {0}`,
  `ago {0}`) present and well-formed in both. No hardcoded user-visible strings beyond the
  "ms" unit (L10).

## CSS (priority 6) — clean

- Horizontal overflow contained: `.usage-log-table-wrap` and `.usage-chart-wrap` are their own
  `overflow-x:auto` containers; table uses `white-space:nowrap` inside the wrap; filters
  flex-wrap; `.usage-log-col-optional` hidden ≤640px; breakdown labels ellipsized at 24rem.
  No page-level overflow path found.
- Every custom property referenced by the new rules (`--info --success --destructive --primary
  --border --muted --muted-foreground --accent --accent-foreground --foreground --background
  --card --font-sans --radius-md`) verified present in both `:root` and `.dark`
  (styles.css:6-93). SVG uses `stroke:`/`fill:` via classes only — dark mode resolves with
  zero JS, as specced.

## Positive Observations

- Escaping discipline is genuinely complete, comment-documented per file, and was verified by
  the implementer with a live seeded `<img onerror>` record — best-practice for this codebase.
- `usage-charts.js` escaping-by-default design (module escapes its own inputs) removes a whole
  class of caller mistakes.
- Refetch matrix implemented exactly as planned (verified: dim change → 1 request path, chart
  mode → 0).
- View structs / no-passthrough on the server side plus `client`-never-rendered keeps the PII
  surface minimal.
- Delegated events on stable mounts + `eventsBound` guard is the correct pattern for
  innerHTML-rebuilt panels.

## Recommended Actions (prioritized)

1. H1: replace per-section boolean loading guards with request-epoch (last-write-wins) so range
   flips/refreshes are never dropped; covers M3 for free.
2. M1: guard `startTimer()` with `if (state.visible)` after the `await` in `onShow`.
3. M2: preserve in-progress filter input across auto-refresh redraws (skip filter-row rebuild
   when focused, or drop `refreshLog` from the 60s tick).
4. Batch the Low items (L2 hasOwnProperty, L3 shared constants, L5 escape-in-tileHtml) into the
   phase-06 cleanup.

## Metrics
- Syntax: `node --check` pass ×9 files
- i18n parity: 544/544 (100%)
- XSS findings: 0 (bypass attempts: attribute-breakout, single-quote, SVG text, URL — all blocked)
- Issues: 0 critical / 1 high / 3 medium / 10 low-info

## Fix disposition

Fixed on `feat/usage-analytics-dashboard` (uncommitted working tree, files:
`web/usage-dashboard.js`, `web/usage-log.js`, `web/usage-dashboard-render.js`).

- **H1 (range/refresh race, dropped refetch / mixed-range data)** — FIXED.
  Replaced the four boolean `state.*Loading` early-return guards in
  `usage-dashboard.js` with a per-section monotonic request-epoch
  (`summaryEpoch`/`timeseriesEpoch`/`breakdownEpoch`/`requestsEpoch`),
  centralized in a new `runRefresh(epochField, loadingField, doFetch, drawFn,
  onSuccess, onError)` helper. Every refresh now always issues its fetch;
  `epoch` is captured synchronously before the `await` and only the response
  whose epoch is still current on settle applies data / clears loading /
  redraws. Range picker, refresh button, dim change, and log prev/next now
  always refetch (never dropped) and can never render a stale or mixed-range
  result. Verified with a vm-based harness loading the real file (see
  Verification below): rapid 24h→30d flip with the *old* request resolving
  *after* the new one never renders 24h data under a 30d label.
- **M1 (timer survives leaving tab)** — FIXED. `onShow()` now does
  `await refreshAll(); if (state.visible) startTimer();` — if `destroy()` ran
  during the initial await (tab switched away), the interval is never armed.
  Verified: destroy-mid-await path produces zero extra `setInterval` calls.
- **M2 (auto-refresh wipes typed filter text/focus)** — FIXED. `usage-log.js`
  `render()` now snapshots the live filter-input values + focused
  element/selection *before* rebuilding `mount.innerHTML`, and restores them
  onto the freshly-built inputs afterward (`snapshotFilterInputs`/
  `restoreFilterInputs`). Works uniformly for auto-refresh ticks, language
  re-renders, and page/dim redraws without needing to special-case the
  trigger. Verified: an unapplied "gpt-unsaved-typing" model-filter edit +
  cursor position/focus survive a simulated auto-refresh `render()` call.
- **M3 (state mutation on dropped refetch)** — FIXED as a consequence of H1.
  `onLogNext`/`onLogPrev`/`onDim` still mutate `state.page`/`state.dim`
  synchronously before calling refresh, but since refresh is now never
  dropped (no more early-return guard), the mutation and its fetch are always
  paired 1:1 — the old "phantom page" desync is structurally impossible now,
  not just CSS-guarded.
- **L2 (localStorage range validated by truthiness)** — FIXED.
  `RANGE_SECONDS[storedRange]` replaced with
  `Object.prototype.hasOwnProperty.call(RANGE_SECONDS, storedRange)` in
  `usage-dashboard.js`. Verified against `'__proto__'`, `'constructor'`,
  `'hasOwnProperty'`, and other tampered values — all fall back to `'24h'`.
- **L5 (`tileHtml` tooltip trusted-caller)** — FIXED. `tileHtml` now takes
  `K` as its first argument and escapes `opts.tooltip` internally via
  `K.escapeAttr`; the sole caller (`renderTiles`'s `inputTooltip`) now passes
  the raw i18n string instead of pre-escaping, avoiding double-escaping.
  Verified an XSS payload in the tooltip renders with its leading quote
  escaped (attribute cannot be broken out of).
- **Out of scope (explicitly, per task instructions):** L1 (mixed
  timezones/UTC axis label), L3 (duplicated constants), L4 (empty-state
  banner over zero tiles), L6 (commit message wording), L7 (toast.js
  `async=false`), L8 (status=200 exact-match filter), L9 (offset clamp edge),
  L10 (hardcoded " ms" unit) — left untouched, unchanged from the reviewed
  commits.

### Verification method
The phase-05 fake-DOM harness was ad-hoc and not committed (per
phase-05-implementation-report.md's Verification section and this report's
Unresolved Question #3), so no existing test file could be re-run. Built a
new ad-hoc (not committed) Node `vm` harness loading the actual, unmodified
`usage-dashboard.js`/`usage-log.js`/`usage-dashboard-render.js` files against
minimal hand-rolled `document`/`window` stubs (same approach phase-05 used) —
11 assertions covering H1 (mixed-range render + dropped-refetch), M1 (timer
arm/no-arm), M2 (filter text/focus survival), L2 (prototype-pollution-style
storage values), and L5 (tooltip escaping). All 11 passed. `node --check`
clean on all three modified files plus a re-check of every other `web/*.js`
file (unchanged) for regressions. Did not spin up `go run .` — no `.go`
files were touched by this fix pass and the harness exercises the exact
async/DOM logic the review flagged more precisely than manual browser
clicking would (controlled promise-resolution ordering to force the race).

## Unresolved Questions
1. Is the 60s auto-refresh intended to include the request log (M2 trade-off), or only
   summary/chart? Spec says "auto-refresh" without enumerating panels.
2. Should chart axis adopt local time with a label instead of unlabeled UTC (L1)? Both are
   defensible; needs a product call before phase 06 locks tests.
3. Phase-06 should decide whether the fake-DOM harness from the phase-05 report gets committed
   as a repeatable test (it currently exists only as a described one-off).
