# Phase 04 — Dashboard tab shell, stat tiles, i18n

## Context Links
- Overview: [plan.md](plan.md) · Depends on: phase 03 contract (view structs)
- Tab bar: `web/index.html:102-111` · Tab pages: `#tabAccounts` 186, `#tabSettings` 235, `#tabApi` 418
- `switchTab`: `web/app.js:2622-2626` · `api()`: `web/app.js:578-583` · `t()`: `web/app.js:106-112`
- Script loader IIFE: `web/index.html:641-652`
- Design tokens: `web/styles.css:6-93`; stat card classes `styles.css:1146-1243`

## Overview
- **Priority:** P1
- **Status:** pending
- **Effort:** ~3h
- Add a 4th admin tab "Usage", the module bridge that lets a new JS file reuse `api()`/`t()`, the
  time-range picker, and the stat tiles. Charts and tables come in phase 05.

## Key Insights
1. **`web/app.js` is one IIFE (`app.js:4`→`2850`) and exports nothing to `window`.** A new file
   cannot call `api()` or `t()`. Minimal fix: app.js publishes a tiny bridge object at the end of
   the IIFE — `window.KiroAdmin = { api, t, toast, escapeHtml, escapeAttr, formatNum, currentLang }`.
   ~8 added lines, zero duplication. Duplicating `api()`/`t()` in the new module is rejected (DRY).
   `currentLang` must be exposed as a getter (`get lang(){return currentLang}`), not a snapshot.
2. **Dynamically injected scripts execute out of order unless `script.async = false`.** The loader
   at `index.html:641-652` sets `defer`, which does nothing for injected scripts. Adding two more
   files requires `s.async = false` on each, plus defensive `window.X && ...` guards.
3. **`switchTab` has no per-tab loader** — it only toggles CSS classes; all data is fetched up front
   by `loadData()` (`app.js:661-669`). The usage tab must fetch lazily on first show, or the panel
   pays 4 extra requests on every login.
4. **`applyTranslations()` cannot fix `innerHTML` built with `t()`.** `setLang` (`app.js:124-132`)
   explicitly re-calls `renderAccounts()`/`renderPromptRules()`. The usage view must be added there.
5. Locale files are **flat, dot-namespaced keys** (not nested). 453 keys today. `en.json` and
   `zh.json` must stay 1:1.
6. Existing unused keys `stats.traffic`, `stats.capacity`, `stats.reliability` exist but are not
   worth reusing — use a clean `usage.*` namespace.
7. Everything is rendered by string-concatenated `innerHTML` with `escapeHtml`/`escapeAttr`
   (`app.js:40-47`). Usage rows contain client-controlled strings (model, user-agent) → escaping is
   **mandatory**, not stylistic.

## Requirements
### Functional
- New tab `data-tab="usage"` → page `#tabUsage` (naming rule: `'tab' + Capitalize(data-tab)`).
- Time-range picker: 24h / 7d / 30d segmented control; selection persisted in `localStorage`.
- Stat tiles: requests, error rate, input tokens, output tokens, credits, avg latency (+ p95),
  active models / accounts / keys. Each shows a delta vs the previous period.
- Honesty badges: output tokens tile always shows an "est." marker; input tokens tile shows
  `estimatedShare` as a tooltip.
- Health line: `dropped` records count shown only when > 0 (warning style).
- Manual refresh button + auto-refresh every 60 s **only while the tab is visible**.
- Empty state when there are no records yet; hidden tab entirely when `enabled:false`.
- Full en + zh strings for every label added.

### Non-functional
- No build step, no CDN, no new vendored library.
- New JS lives in its own files; `app.js` gains ≤ 20 lines total.

## Architecture
```
index.html      #tabBar  + <div id="tabUsage" class="tab-content hidden">…</div>
                loader IIFE: toast.js → usage-charts.js → usage-dashboard.js → app.js (async=false)
app.js          window.KiroAdmin = {...}           (bridge, end of IIFE)
                switchTab(): if (tab==='usage') window.UsageDashboard?.onShow()
                setLang():   window.UsageDashboard?.rerender()
usage-dashboard.js  window.UsageDashboard = { onShow, rerender, destroy }
                     state = { range:'24h', data:{summary,timeseries,breakdowns,requests}, timer }
                     fetch via KiroAdmin.api('/usage/summary?from=..&to=..')
```
State is module-local; no framework, no reactive layer. Render = rebuild `innerHTML` of the
owned sub-containers only.

Tile markup reuses the existing `.stats-grid` / `.stat-card` / `.stat-value` / `.stat-label` /
`.stat-icon` classes (`styles.css:1146-1243`) so the tab matches the panel with zero new CSS for
tiles. Only chart/table CSS is new (phase 05).

### i18n keys (phase 04 set)
`usage.tab`, `usage.title`, `usage.range.24h|7d|30d`, `usage.refresh`, `usage.empty`,
`usage.disabled`, `usage.tile.requests|errorRate|inputTokens|outputTokens|credits|avgLatency|p95|activeModels|activeAccounts|activeKeys`,
`usage.badge.estimated`, `usage.badge.estimatedHint`, `usage.dropped`, `usage.updatedAt`,
`usage.loadFailed`. (Phase 05 adds `usage.chart.*`, `usage.by.*`, `usage.log.*`, `usage.filter.*`.)

## Related Code Files
### Create
- `web/usage-dashboard.js` (~200 in this phase; split before it exceeds ~250 in phase 05 —
  `web/usage-dashboard-render.js` is the planned split point)
### Modify
- `web/index.html` — tab button in `#tabBar` (after line 110); `#tabUsage` section after
  `#tabApi` (ends ~line 526); loader IIFE at 641-652 gains 2 scripts + `async=false`
- `web/app.js` — `window.KiroAdmin` bridge at the end of the IIFE (~2843); `switchTab` (2622) lazy
  hook; `setLang` (124) re-render hook; hide the tab when `/usage/summary` returns `enabled:false`
- `web/locales/en.json`, `web/locales/zh.json` — ~25 keys each, identical key sets
- `web/styles.css` — only if a `.stat-badge` / `.range-picker` class is needed (~30 lines)

## Implementation Steps
1. `app.js`: add the `KiroAdmin` bridge object (getter for `lang`). Verify nothing else in app.js
   changes behavior.
2. `index.html`: tab button + empty `#tabUsage` shell with a `.stats-grid`, a range picker, a
   refresh button, and empty mount points `#usageChartMount`, `#usageBreakdownMount`,
   `#usageLogMount` (filled in phase 05).
3. `index.html` loader: inject `usage-charts.js` and `usage-dashboard.js` before `app.js`, each with
   `s.async = false`.
4. `usage-dashboard.js`: state, `rangeToParams()`, `fetchAll()`, `renderTiles()`, `onShow()`
   (fetch once, then start the 60 s timer), `destroy()` (clear timer when leaving the tab).
5. `app.js`: `switchTab` calls `UsageDashboard.onShow()` / `destroy()`; `setLang` calls `rerender()`.
6. Locale keys in both files, same order, same set.
7. Manual verification with DevTools offline mode.

## Todo List
- [ ] `window.KiroAdmin` bridge in app.js
- [ ] Tab button + `#tabUsage` shell in index.html
- [ ] Script loader ordering fix (`async=false`) + 2 new scripts
- [ ] `usage-dashboard.js`: state, fetch, tiles, range picker, refresh, timers
- [ ] `switchTab` lazy load + `destroy` on leave
- [ ] `setLang` re-render hook
- [ ] `enabled:false` → hide tab
- [ ] Empty state + load-failure toast
- [ ] `usage.*` keys in en.json and zh.json (identical key sets)
- [ ] Escaping verified on every interpolated value

## Success Criteria
- Tab appears, switching to it triggers exactly 1 burst of API calls (verified in the Network tab);
  switching away stops the polling timer.
- Tiles show correct numbers matching a hand-computed `curl` of `/admin/api/usage/summary`.
- Language toggle re-renders the tab in zh and back with no missing-key fallthrough (a missing key
  renders as the raw key string — grep the rendered DOM for `usage.` to assert none remain).
- Page loads with DevTools "Offline" after first load: no external request, no console error.
- `en.json` and `zh.json` have identical key sets (asserted by a small script in phase 06).
- Dark mode and 640 px viewport both render the tiles without overflow.

## Risk Assessment
| Risk | L×I | Mitigation |
|---|---|---|
| Script load order race (`KiroAdmin` undefined) | H×M | `async=false` on all injected scripts **plus** `UsageDashboard.onShow()` guards on `window.KiroAdmin`; `app.js` guards on `window.UsageDashboard`. Both directions optional. |
| XSS via model name / user-agent rendered into `innerHTML` | M×H | Every interpolation goes through `KiroAdmin.escapeHtml`/`escapeAttr`. Code review checklist item; phase 06 adds a test record containing `<img onerror>` and asserts it renders as text. |
| Editing app.js breaks the existing panel | M×H | Changes limited to 3 well-understood spots, each additive and guarded. Manual regression pass over accounts/settings/api tabs. |
| Locale drift between en and zh | M×L | Key-parity check script in phase 06 (CI-able, no deps). |
| Polling every 60 s on an idle browser tab burns CPU | L×L | Timer only runs while the usage tab is the visible one; also pause on `document.hidden`. |

## Security Considerations
- All record-derived strings are attacker-influenced (model, client label) → escape at render.
- `localStorage` stores only the selected range string; never any usage data (the admin password is
  already stored by the existing panel — unchanged, out of scope).
- No `innerHTML` assignment of a raw API response object; only of strings built from escaped parts.

## Next Steps
Phase 05 fills `#usageChartMount`, `#usageBreakdownMount`, `#usageLogMount`.
