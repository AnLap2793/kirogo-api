/*
 * Usage tab: time-series chart panel (#usageChartMount).
 *
 * Depends on window.KiroAdmin (bridge) and window.UsageCharts (SVG/bar-list
 * primitives, usage-charts.js). Owns only rendering — usage-dashboard.js
 * owns state/fetch/lifecycle and calls render() on every redraw.
 *
 * The requests/tokens mode toggle is client-side only (see the phase-05
 * plan's refetch matrix: "chart mode -> none"): usage-dashboard.js keeps the
 * already-fetched timeseries payload and just calls render() again with a
 * different state.chartMode.
 */
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);

  function fmtInt(K, n) { return K.formatNum(Math.round(n) || 0); }

  function xFormatFor(gran) {
    return (t) => {
      const d = new Date(t * 1000);
      const pad = (n) => String(n).padStart(2, '0');
      if (gran === 'day') return pad(d.getUTCMonth() + 1) + '/' + pad(d.getUTCDate());
      return pad(d.getUTCHours()) + ':00';
    };
  }

  // Builds the {className,label,area,points} series list for the current
  // chartMode from one dense /usage/timeseries payload — no refetch needed
  // to switch modes.
  function seriesFor(K, ts, mode) {
    const points = ts.points || [];
    if (mode === 'tokens') {
      return [
        { className: 'in', label: K.t('usage.chart.legendIn'), area: true, points: points.map(p => ({ t: p.t, v: p.in })) },
        { className: 'out', label: K.t('usage.chart.legendOut'), area: true, points: points.map(p => ({ t: p.t, v: p.out })) },
      ];
    }
    return [
      { className: 'requests', label: K.t('usage.chart.legendRequests'), area: true, points: points.map(p => ({ t: p.t, v: p.req })) },
      { className: 'errors', label: K.t('usage.chart.legendErrors'), area: false, points: points.map(p => ({ t: p.t, v: p.err })) },
    ];
  }

  function legendFor(K, mode) {
    const items = mode === 'tokens'
      ? [['in', 'usage.chart.legendIn'], ['out', 'usage.chart.legendOut']]
      : [['requests', 'usage.chart.legendRequests'], ['errors', 'usage.chart.legendErrors']];
    return items.map(([cls, key]) =>
      '<span class="usage-chart-legend-item"><span class="usage-chart-legend-swatch usage-chart-legend-' + cls + '"></span>' +
      K.escapeHtml(K.t(key)) + '</span>'
    ).join('');
  }

  function modeBtn(K, mode, active, labelKey) {
    return '<button type="button" class="range-btn' + (active ? ' active' : '') + '" data-chart-mode="' + mode + '">' +
      K.escapeHtml(K.t(labelKey)) + '</button>';
  }

  // st: { timeseries, timeseriesLoading, timeseriesError, chartMode }
  function render(K, st) {
    const mount = $('usageChartMount');
    if (!mount || !K) return;
    const hasData = st.timeseries && st.timeseries.enabled !== false;

    let body;
    if (st.timeseriesError) {
      body = '<div class="empty-state">' + K.escapeHtml(K.t('usage.chart.loadFailed')) + '</div>';
    } else if (!hasData || !(st.timeseries.points || []).some(p => p.req || p.in || p.out)) {
      body = '<div class="empty-state">' + K.escapeHtml(K.t('usage.chart.empty')) + '</div>';
    } else {
      const gran = st.timeseries.granularity || 'hour';
      const series = seriesFor(K, st.timeseries, st.chartMode);
      const svg = window.UsageCharts ? window.UsageCharts.renderLineChart({
        series, xFormat: xFormatFor(gran), yFormat: (v) => fmtInt(K, v),
      }) : '';
      const granLabel = K.t('usage.chart.granularity', K.t(gran === 'day' ? 'usage.chart.granDay' : 'usage.chart.granHour'));
      const downgradedBadge = st.timeseries.downgraded
        ? '<span class="badge badge-warning">' + K.escapeHtml(K.t('usage.chart.downgraded')) + '</span>' : '';
      body =
        '<div class="usage-chart-meta"><span class="usage-chart-granularity">' + K.escapeHtml(granLabel) + '</span>' + downgradedBadge + '</div>' +
        '<div class="usage-chart-wrap">' + svg + '</div>' +
        '<div class="usage-chart-legend">' + legendFor(K, st.chartMode) + '</div>';
    }

    mount.innerHTML =
      '<div class="card usage-chart-card' + (st.timeseriesLoading ? ' is-loading' : '') + '">' +
      '<div class="card-header"><span class="card-title">' + K.escapeHtml(K.t('usage.chart.title')) + '</span>' +
      '<div class="card-actions"><div class="range-picker" role="group">' +
      modeBtn(K, 'requests', st.chartMode !== 'tokens', 'usage.chart.modeRequests') +
      modeBtn(K, 'tokens', st.chartMode === 'tokens', 'usage.chart.modeTokens') +
      '</div></div></div>' + body + '</div>';
  }

  window.UsageChartPanel = { render };
})();
