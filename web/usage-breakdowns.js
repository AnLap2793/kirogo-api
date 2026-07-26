/*
 * Usage tab: breakdown panel (#usageBreakdownMount) — dim tabs (model /
 * account / apikey / endpoint / status) + a bar-list row per key, with the
 * server-folded "__other__" row rendered distinctly (see usage.Breakdown's
 * own contract, mirrored by proxy/admin_usage_views.go's breakdownOtherKey).
 *
 * "status" is implemented as a 5th dim tab rather than a separate always-on
 * strip (deviation from the phase file's literal "+ status as a compact
 * strip" wording): the refetch matrix only fires 1 breakdown request per dim
 * change, and validBreakdownDims already whitelists "status" server-side, so
 * folding it into the same tab strip avoids a second concurrent fetch the
 * plan's own matrix doesn't otherwise account for (documented in the phase
 * report as a KISS deviation).
 *
 * Depends on window.KiroAdmin and window.UsageCharts. Every row label here
 * is attacker-influenced (model name, resolved account email / api-key name)
 * except the numeric stat columns — UsageCharts.renderBarList escapes
 * `label` itself; this file escapes everything else it builds by hand
 * (badges, stat label/value pairs).
 */
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const DIMS = ['model', 'account', 'apikey', 'endpoint', 'status'];

  const ENDPOINT_KEYS = { messages: 'usage.endpoint.messages', chat: 'usage.endpoint.chat', responses: 'usage.endpoint.responses' };
  const ERR_CLASS_KEYS = {
    auth: 'usage.errClass.auth', quota: 'usage.errClass.quota', suspended: 'usage.errClass.suspended',
    no_accounts: 'usage.errClass.noAccounts', bad_request: 'usage.errClass.badRequest',
    internal: 'usage.errClass.internal', upstream: 'usage.errClass.upstream',
  };

  // Applies the width `applyUsageBars` in app.js would — duplicated as a
  // 5-line local applier (per the phase file's explicit fallback option)
  // rather than reaching into app.js's closure, keeping this module's only
  // dependency the public KiroAdmin bridge.
  function applyBars(root) {
    root.querySelectorAll('.usage-fill[data-usage-pct]').forEach(el => {
      el.style.width = Math.max(0, Math.min(100, parseFloat(el.dataset.usagePct) || 0)) + '%';
    });
  }

  function dimLabel(K, row, by) {
    if (row.key === '__other__') return K.t('usage.by.other');
    if (by === 'endpoint' && ENDPOINT_KEYS[row.key]) return K.t(ENDPOINT_KEYS[row.key]);
    if (by === 'status' && ERR_CLASS_KEYS[row.key]) return K.t(ERR_CLASS_KEYS[row.key]);
    return row.label || row.key;
  }

  function statPair(K, labelKey, value) {
    return { label: K.escapeHtml(K.t(labelKey)), value: K.escapeHtml(value) };
  }

  function rowsFor(K, view) {
    const by = view.by;
    return (view.rows || []).map(row => {
      const errRate = row.req > 0 ? (row.err / row.req) * 100 : 0;
      const badge = row.deleted ? '<span class="badge badge-muted">' + K.escapeHtml(K.t('usage.by.deleted')) + '</span>' : '';
      return {
        label: dimLabel(K, row, by),
        shareRatio: row.share || 0,
        isOther: row.key === '__other__',
        badge,
        stats: [
          statPair(K, 'usage.by.statReq', K.formatNum(row.req || 0)),
          statPair(K, 'usage.by.statErrRate', errRate.toFixed(1) + '%'),
          statPair(K, 'usage.by.statTokens', K.formatNum(row.in || 0) + ' / ' + K.formatNum(row.out || 0)),
          statPair(K, 'usage.by.statCredits', (row.credits || 0).toFixed(2)),
          statPair(K, 'usage.by.statAvgMs', Math.round(row.avgMs || 0) + ' ms'),
        ],
      };
    });
  }

  function tabsHtml(K, activeDim) {
    return '<div class="range-picker usage-dim-tabs" role="tablist">' + DIMS.map(dim =>
      '<button type="button" class="range-btn' + (dim === activeDim ? ' active' : '') + '" data-dim="' + dim + '">' +
      K.escapeHtml(K.t('usage.by.' + dim)) + '</button>'
    ).join('') + '</div>';
  }

  // st: { breakdown, breakdownLoading, breakdownError, dim }
  function render(K, st) {
    const mount = $('usageBreakdownMount');
    if (!mount || !K) return;
    const view = st.breakdown;
    const hasData = view && view.enabled !== false;

    let body;
    if (st.breakdownError) {
      body = '<div class="empty-state">' + K.escapeHtml(K.t('usage.by.loadFailed')) + '</div>';
    } else if (!hasData || !(view.rows || []).length) {
      body = '<div class="empty-state">' + K.escapeHtml(K.t('usage.by.empty')) + '</div>';
    } else {
      body = '<div class="usage-breakdown-list">' + (window.UsageCharts ? window.UsageCharts.renderBarList(rowsFor(K, view)) : '') + '</div>';
    }

    mount.innerHTML =
      '<div class="card usage-breakdown-card' + (st.breakdownLoading ? ' is-loading' : '') + '">' +
      '<div class="card-header"><span class="card-title">' + K.escapeHtml(K.t('usage.by.title')) + '</span></div>' +
      tabsHtml(K, st.dim) + body + '</div>';
    applyBars(mount);
  }

  window.UsageBreakdowns = { render, ENDPOINT_KEYS, ERR_CLASS_KEYS };
})();
