/*
 * Rendering helpers for the Usage tab: stat tiles, the meta row (updated-at /
 * dropped-records), and the loading/empty/error/disabled view states.
 *
 * Pure DOM builders — no fetch, no timers, no shared mutable module state.
 * usage-dashboard.js (state/fetch/lifecycle) passes in everything needed
 * (the KiroAdmin bridge and its own state object) explicitly on every call,
 * since these are two separate IIFEs and share nothing implicitly.
 *
 * Must load before usage-dashboard.js (see index.html's loader ordering
 * note) — this is the split-off half of what was originally one file, per
 * the phase-04 plan's ~200-250 line guideline.
 */
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);

  function fmtPct(n) { return (Number(n) * 100).toFixed(1) + '%'; }
  function fmtMs(n) { return Math.round(Number(n) || 0) + ' ms'; }

  function deltaHtml(curr, prev) {
    if (typeof curr !== 'number' || typeof prev !== 'number' || prev === 0) return '';
    const pct = ((curr - prev) / Math.abs(prev)) * 100;
    const dir = pct >= 0 ? 'up' : 'down';
    const sign = pct >= 0 ? '+' : '';
    return '<span class="stat-delta stat-delta-' + dir + '">' + sign + pct.toFixed(1) + '%</span>';
  }

  // opts.tooltip is escaped here (not left to the caller, review L5) so the
  // helper is safe-by-default even if a future caller forgets to pre-escape;
  // the KiroAdmin bridge is required for renderTiles() calls anyway, so a
  // missing K here would already be a broken caller — guard defensively.
  function tileHtml(K, opts) {
    const tooltipAttr = opts.tooltip ? ' title="' + (K ? K.escapeAttr(opts.tooltip) : opts.tooltip) + '"' : '';
    return (
      '<div class="stat-card"' + tooltipAttr + '>' +
      '<div class="stat-card-title">' + opts.title + '</div>' +
      '<div class="stat-body">' +
      '<div class="stat-main">' +
      '<div class="stat-value">' + opts.value + (opts.badge || '') + '</div>' +
      '<div class="stat-sub">' + (opts.sub || '') + '</div>' +
      '</div>' +
      '<i class="fa-solid ' + opts.icon + ' stat-icon" aria-hidden="true"></i>' +
      '</div>' +
      '</div>'
    );
  }

  // All string values rendered here originate from numeric/boolean fields on
  // the `usageSummaryView` DTO (see admin_usage_views.go) — there is no
  // client-controlled string (model name, user-agent, etc.) in this
  // response shape, so escaping is defense-in-depth on the i18n label text,
  // not a functional requirement here (unlike phase 05's breakdown/log rows).
  function renderTiles(K, data) {
    const grid = $('usageTilesGrid');
    if (!grid || !K) return;
    if (!data || data.enabled === false) { grid.innerHTML = ''; return; }
    const cur = data.current || {};
    const prev = data.previous || {};
    const estBadge = '<span class="badge badge-muted stat-badge-est">' + K.escapeHtml(K.t('usage.badge.estimated')) + '</span>';
    const estPct = Math.round((data.estimatedShare || 0) * 100);
    // Raw (unescaped) — tileHtml() escapes tooltip itself now (review L5).
    const inputTooltip = K.t('usage.badge.estimatedHint', estPct);

    grid.innerHTML = [
      tileHtml(K, {
        icon: 'fa-route', title: K.escapeHtml(K.t('usage.tile.requests')),
        value: String(cur.requests || 0), sub: deltaHtml(cur.requests, prev.requests)
      }),
      tileHtml(K, {
        icon: 'fa-triangle-exclamation', title: K.escapeHtml(K.t('usage.tile.errorRate')),
        value: fmtPct(cur.errorRate || 0), sub: deltaHtml(cur.errorRate, prev.errorRate)
      }),
      tileHtml(K, {
        icon: 'fa-arrow-down', title: K.escapeHtml(K.t('usage.tile.inputTokens')),
        value: K.formatNum(cur.inTokens || 0), sub: deltaHtml(cur.inTokens, prev.inTokens), tooltip: inputTooltip
      }),
      tileHtml(K, {
        icon: 'fa-arrow-up', title: K.escapeHtml(K.t('usage.tile.outputTokens')),
        value: K.formatNum(cur.outTokens || 0), badge: estBadge, sub: deltaHtml(cur.outTokens, prev.outTokens)
      }),
      tileHtml(K, {
        icon: 'fa-coins', title: K.escapeHtml(K.t('usage.tile.credits')),
        value: (cur.credits || 0).toFixed(2), sub: deltaHtml(cur.credits, prev.credits)
      }),
      tileHtml(K, {
        icon: 'fa-gauge-high', title: K.escapeHtml(K.t('usage.tile.avgLatency')),
        value: fmtMs(cur.avgDurationMs || 0),
        sub: '<span class="stat-label">' + K.escapeHtml(K.t('usage.tile.p95')) + '</span> ' +
          '<span class="stat-value-sm">' + fmtMs(cur.p95ApproxMs || 0) + '</span>'
      }),
      tileHtml(K, { icon: 'fa-layer-group', title: K.escapeHtml(K.t('usage.tile.activeModels')), value: String(data.activeModels || 0) }),
      tileHtml(K, { icon: 'fa-users', title: K.escapeHtml(K.t('usage.tile.activeAccounts')), value: String(data.activeAccounts || 0) }),
      tileHtml(K, { icon: 'fa-key', title: K.escapeHtml(K.t('usage.tile.activeKeys')), value: String(data.activeApiKeys || 0) }),
    ].join('');
  }

  function renderMeta(K, data) {
    if (!K) return;
    const updated = $('usageUpdatedAt');
    if (updated) {
      updated.textContent = data
        ? K.t('usage.updatedAt', new Date().toLocaleTimeString(K.lang === 'en' ? 'en-US' : 'zh-CN'))
        : '';
    }
    const dropped = $('usageDroppedBadge');
    if (!dropped) return;
    const n = data && data.dropped;
    if (n) {
      dropped.textContent = K.t('usage.dropped', n);
      dropped.classList.remove('hidden');
    } else {
      dropped.classList.add('hidden');
      dropped.textContent = '';
    }
  }

  function toggleClass(id, cls, on) {
    const el = $(id);
    if (el) el.classList.toggle(cls, on);
  }

  // state: { data, error, loading } from usage-dashboard.js's module state.
  function renderView(K, state) {
    const d = state.data;
    const hasError = !!state.error;
    const disabled = !hasError && !!(d && d.enabled === false);
    const empty = !hasError && !disabled && !!d &&
      (d.current || {}).requests === 0 && (d.previous || {}).requests === 0;

    toggleClass('usageErrorState', 'hidden', !hasError);
    toggleClass('usageDisabledState', 'hidden', !disabled);
    toggleClass('usageEmptyState', 'hidden', !empty);
    toggleClass('usageTilesGrid', 'hidden', hasError || disabled);
    // Chart/breakdown/log panels (phase 05): hidden alongside the tile grid
    // on the overall disabled/error path; each panel otherwise renders its
    // own empty/loading/error state independently (see usage-chart-panel.js
    // / usage-breakdowns.js / usage-log.js), so "empty" isn't included here.
    toggleClass('usageChartMount', 'hidden', hasError || disabled);
    toggleClass('usageBreakdownMount', 'hidden', hasError || disabled);
    toggleClass('usageLogMount', 'hidden', hasError || disabled);

    if (hasError && K) {
      const el = $('usageErrorState');
      if (el) el.textContent = K.t('usage.loadFailed');
    }
    if (!hasError && !disabled) { renderTiles(K, d); renderMeta(K, d); }
    toggleClass('usageCard', 'is-loading', state.loading);
  }

  function updateRangeButtons(range) {
    const wrap = $('usageRangePicker');
    if (!wrap) return;
    Array.from(wrap.querySelectorAll('.range-btn')).forEach(btn => {
      btn.classList.toggle('active', btn.dataset.range === range);
    });
  }

  window.UsageDashboardRender = { renderView, updateRangeButtons };
})();
