# Phase 07 Implementation Report — Vietnamese Locale

## Status: completed

## Files Modified/Created
- `web/locales/vi.json` (new, 545 keys) — full Vietnamese translation of every key in
  en.json, incl. all `usage.*` dashboard keys. Glossary followed: account=tài khoản,
  request=yêu cầu, usage=mức sử dụng/mức dùng; API key/token/model/Credits kept as-is
  (matches existing zh.json convention of not translating these technical terms).
  Concise renderings used for buttons/table headers/stat tiles per tight-UI constraint
  (e.g. "usage.tab": "Mức dùng", "usage.by.statAvgMs": "TB (ms)", "accounts.weightShort": "TS").
- `web/locales/en.json`, `web/locales/zh.json` — added `"lang.vi": "Tiếng Việt"` after `lang.en`.
- `web/app.js` — added `const LOCALES = ['zh','en','vi']` (line 14, next to `currentLang`),
  extended `dict` init with `vi: null`. Rewrote `toggleLang()` as index-cycle over `LOCALES`
  (handles unknown currentLang gracefully, falls back to index 0). Rewrote `updateLangButtons()`
  label lookup from zh/en ternary to `t('lang.' + currentLang)`. `.lang-btn` click wiring
  (line ~2673) is already data-driven via `dataset.lang` — no change needed, new vi button
  works automatically.
- `web/index.html` — added `<button class="lang-btn" data-lang="vi" ... data-i18n="lang.vi">`
  at both lang-switch locations (login screen line ~52, main header line ~119).
- `proxy/admin_usage_test.go` — extended `usageLocaleFiles` to `{"en.json","zh.json","vi.json"}`
  per the one-line-addition design already built into `TestUsageDashboardLocalesHaveIdenticalKeySets`.
- `README.md` — "i18n (CN / EN)" → "i18n (CN / EN / VI)".
- `README_CN.md` — "中英双语" → "多语言 (中/英/越)".

## Validation
- `node --check web/app.js` — pass.
- All 3 locale JSON files parse valid + identical 545 keys each (verified via node script).
- `go build ./...` — pass.
- `go test ./proxy/ -run TestUsageDashboardLocalesHaveIdenticalKeySets -v` — PASS.
- `go test ./proxy/...` full run: 6 pre-existing failures unrelated to this phase (routing/tool-result
  tests: TestClaudeNonStreamRetriesNextAccountAfterPreResponseFailure,
  TestResponsesContinuationKeepsNewInstructions, TestResponsesNonStreamRoundTrip,
  TestResponsesStreamSSE, TestClaudeToolResultMixedTextAndImage,
  TestOpenAIToolResultImageCarriedWhenFollowedByUser). Confirmed pre-existing by stashing my
  changes and re-running — same failures occur on clean HEAD c0b3098. Not caused by, and outside
  scope of, this phase (locale files / app.js / index.html / admin_usage_test.go only).

## Deviations from Plan
- Todo item "Visual pass all tabs in vi" not performed — no browser tooling available in this
  session. Recommend a manual click-through pass (per phase Risk Assessment: long Vietnamese
  strings may overflow tight UI on stat tiles/table headers/buttons) before merge. I kept
  translations concise where UI space is tight (tabs, tiles, table headers, buttons) to minimize
  this risk, but did not visually verify.
- `detail.creditMultiplier` translated as `"{0}x credit"` (English "credit" kept, not
  "điểm"/"tín dụng") for consistency with the rest of the file where "Credits"/"credit" is
  never translated (stats.credits, accounts.credits, usage.tile.credits, apiKeys.credits all
  keep "Credits" verbatim in both en.json and zh.json).
- `local.providerEnterprise` uses full-width parentheses `（SSO doanh nghiệp）` to mirror
  zh.json's existing full-width-paren style for that same key.

## Unresolved Questions
- None blocking. Visual QA pass in vi locale (tab overflow check) still pending — see Deviations.
