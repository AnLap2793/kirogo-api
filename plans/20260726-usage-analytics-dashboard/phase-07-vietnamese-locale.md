# Phase 07 — Vietnamese Locale (whole panel)

## Context Links
- Parent plan: [plan.md](plan.md) — resolved decision #1
- Depends on: phase 04 + 05 merged (final dashboard i18n key list must exist in `en.json`/`zh.json`)
- Locale loader: `web/app.js:96-141` (loadLocale / setLang / updateLangButtons / toggleLang)
- Fallback chain: `web/app.js:2830-2831` (loads current lang, then `zh` as fallback dict)

## Overview
- Priority: P3 (after dashboard ships)
- Status: completed
- Add full Vietnamese translation `web/locales/vi.json` for the ENTIRE admin panel (not just the
  new dashboard) and extend the language switcher from hardcoded 2-way zh/en to 3 locales.

## Key Insights
- `en.json`/`zh.json` are flat key→string maps, 453 lines each today; phases 04/05 add ~60-80
  `usage.*` keys. vi.json must mirror the final key set 1:1.
- Language switching is hardcoded 2-way in TWO places:
  - `toggleLang()` at `web/app.js:140-141`: `setLang(currentLang === 'zh' ? 'en' : 'zh')` → must
    become a cycle over `['zh','en','vi']`.
  - `updateLangButtons()` label ternary at `web/app.js:133-138` assumes zh/en only.
- Static `lang-btn` buttons are duplicated in `web/index.html` (lines ~50-51 login screen,
  ~114-115 main header) — each spot needs a third `data-lang="vi"` button + `lang.vi` key.
- Fallback: missing vi key falls back to `zh` dict (`app.js:2830-2831` preloads zh). Acceptable,
  but goal is zero missing keys — enforced by test below.
- `localStorage kiro_lang` may hold `vi` after this ships; loader already handles any string.

## Requirements
- `web/locales/vi.json` with every key present in `en.json` (post-phase-05 set), natural
  Vietnamese, consistent glossary (account=tài khoản, API key=API key, token=token, request=yêu
  cầu, usage=mức sử dụng, model=model).
- 3-way language switch: buttons on login + header, cycle toggle, correct active state,
  `document.documentElement.lang` set to `vi`.
- No hardcoded UI strings introduced; everything through `t()`.

## Architecture
No structural change. One new static JSON asset + small JS switcher generalization: replace the
zh/en ternaries with a `LOCALES = ['zh','en','vi']` array driving cycle + labels.

## Related Code Files
- Create: `web/locales/vi.json`
- Modify: `web/app.js` (switcher generalization, ~15 lines), `web/index.html` (2× add vi button),
  `web/locales/en.json` + `web/locales/zh.json` (add `lang.vi` key only)
- Docs: `README.md` + `README_CN.md` feature line "i18n (CN / EN)" → "(CN / EN / VI)"

## Implementation Steps
1. Extract final key list from `en.json` (post phase 05). Script-diff en vs zh first to confirm
   parity baseline.
2. Write `vi.json` — translate all keys incl. `usage.*` dashboard keys. Keep placeholders
   (`{n}`-style if any) and HTML entities identical to en.
3. Add `lang.vi: "Tiếng Việt"` to all three locale files (`lang.zh`/`lang.en` pattern).
4. `web/app.js`: introduce `const LOCALES = ['zh','en','vi']`; rewrite `toggleLang()` as
   next-index cycle; rewrite `updateLangButtons()` label lookup as `t('lang.' + currentLang)`.
5. `web/index.html`: add `<button class="lang-btn" data-lang="vi" ...>` at both locations.
6. Manual pass: click through every tab in vi, check overflow/truncation (vi strings run long —
   spot-check buttons, table headers, stat tiles).

## Todo List
- [x] Key-parity diff script (en vs zh vs vi) — extended phase-06 test harness (`usageLocaleFiles`)
- [x] `vi.json` full translation (545 keys, matches en/zh exactly)
- [x] `lang.vi` key in en/zh/vi
- [x] 3-way switcher in app.js (`LOCALES` const + cycle + label lookup)
- [x] vi buttons in index.html (login + header)
- [x] README / README_CN i18n mention
- [ ] Visual pass all tabs in vi (incl. new Usage tab) — not performed (no browser/visual
      tooling in this session); recommend manual spot-check before merge, see Risk Assessment

## Success Criteria
- Parity test: key sets of en/zh/vi are identical (fails CI on drift).
- Switching to vi persists across reload (`localStorage kiro_lang=vi`), `<html lang="vi">` set.
- No layout breakage on the Usage dashboard tab in vi.

## Risk Assessment
- Long Vietnamese strings overflow tight UI (stat tiles, table headers) → mitigation: visual
  pass step 6; shorten translations rather than touch CSS.
- Key drift after future features → mitigation: parity test in phase 06 harness covers vi too.

## Security Considerations
- Locale files are static JSON rendered through existing i18n path; translations must not
  introduce raw HTML (loader uses textContent via `data-i18n` — keep it that way).

## Next Steps
- After merge, consider `Accept-Language`-based default instead of hardcoded `'zh'` initial
  (`app.js:14`) — separate, optional.
