/*
 * Pure chart/bar-list string builders for the Usage tab (phase 05).
 *
 * Deliberately dependency-free: no fetch, no shared state, no reference to
 * window.KiroAdmin. Every value that ends up in the output is either a
 * caller-supplied number (already trusted) or a caller-supplied string that
 * THIS file escapes itself via svgEscape (see the phase-05 plan's Architecture
 * section, which names svgEscape as one of this module's own internals) — so
 * callers never have to remember to escape before calling in.
 *
 * Hand-rolled instead of a vendored library per the plan's Key Insight #2:
 * one multi-series line/area chart + one bar list is ~150 lines of string
 * building; vendoring Chart.js/uPlot would mean committing a third-party
 * bundle into a repo that currently vendors only design-system assets.
 *
 * Colors are never hardcoded here: every stroke/fill comes from a CSS class
 * name (see styles.css's `.usage-chart-series-*`/`.usage-chart-area-*`
 * rules, which reference the panel's existing `--primary/--success/
 * --warning/--destructive/--info` custom properties) so dark mode works with
 * zero JS and the same tokens the rest of the panel already uses.
 */
(() => {
  'use strict';

  function svgEscape(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  }

  // niceTicks: pick `count` human-friendly tick values covering [min,max],
  // snapped to 1/2/5 * 10^n steps. Always includes 0 as the implicit floor
  // for quantity axes (callers pass min=0), per the "y-axis starts at 0"
  // chart-quality guideline.
  function niceTicks(min, max, count) {
    if (max <= min) max = min + 1;
    const rawStep = (max - min) / Math.max(1, count);
    const mag = Math.pow(10, Math.floor(Math.log10(rawStep || 1)));
    const norm = rawStep / mag;
    const step = norm <= 1 ? mag : norm <= 2 ? 2 * mag : norm <= 5 ? 5 * mag : 10 * mag;
    const ticks = [];
    let v = Math.floor(min / step) * step;
    while (v <= max + step * 0.001) { ticks.push(v); v += step; }
    return ticks;
  }

  // pathFromPoints: pts = [{x,y}] (already scaled to SVG user units) -> an
  // "M x y L x y L x y..." path `d` attribute value.
  function pathFromPoints(pts) {
    if (!pts.length) return '';
    return pts.map((p, i) => (i === 0 ? 'M' : 'L') + p.x.toFixed(1) + ' ' + p.y.toFixed(1)).join(' ');
  }

  // renderLineChart: fixed 800x240 viewBox, scales via CSS (width:100%) so it
  // stays responsive without recomputing the path on resize.
  // opts = { width=800, height=240, series:[{className,label,area,points:[{t,v}]}],
  //          xFormat(t), yFormat(v) }
  // Returns '' when every series is empty (caller renders its own empty state).
  function renderLineChart(opts) {
    const width = opts.width || 800;
    const height = opts.height || 240;
    const series = (opts.series || []).filter(s => s.points && s.points.length);
    if (!series.length) return '';
    const n = series[0].points.length;
    const pad = { l: 44, r: 12, t: 12, b: 26 };
    const innerW = width - pad.l - pad.r;
    const innerH = height - pad.t - pad.b;

    let maxVal = 0;
    series.forEach(s => s.points.forEach(p => { if (p.v > maxVal) maxVal = p.v; }));
    const ticks = niceTicks(0, maxVal, 4);
    const yMax = ticks.length && ticks[ticks.length - 1] > 0 ? ticks[ticks.length - 1] : 1;

    const xAt = (i) => n <= 1 ? pad.l + innerW / 2 : pad.l + (i / (n - 1)) * innerW;
    const yAt = (v) => pad.t + innerH - (Math.max(0, v) / yMax) * innerH;
    const yFmt = opts.yFormat || (v => String(Math.round(v)));
    const xFmt = opts.xFormat || (t => String(t));

    const grid = ticks.map(tk => {
      const y = yAt(tk);
      return '<line class="usage-chart-grid" x1="' + pad.l + '" x2="' + (width - pad.r) + '" y1="' + y.toFixed(1) + '" y2="' + y.toFixed(1) + '"/>' +
        '<text class="usage-chart-axis-text" x="' + (pad.l - 6) + '" y="' + (y + 3).toFixed(1) + '" text-anchor="end">' + svgEscape(yFmt(tk)) + '</text>';
    }).join('');

    const xTickCount = Math.min(6, n);
    let xLabels = '';
    for (let k = 0; k < xTickCount; k++) {
      const idx = xTickCount <= 1 ? 0 : Math.round((k / (xTickCount - 1)) * (n - 1));
      const x = xAt(idx);
      xLabels += '<text class="usage-chart-axis-text" x="' + x.toFixed(1) + '" y="' + (height - 6) + '" text-anchor="middle">' + svgEscape(xFmt(series[0].points[idx].t)) + '</text>';
    }

    // Per-point hover hit-targets (native <title> tooltip, no JS listeners)
    // only up to 400 points — beyond that the line is still drawn at full
    // resolution, tooltips are just skipped, per the "keep it cheap, degrade
    // gracefully" chart guideline.
    const showHits = n <= 400;
    const seriesSvg = series.map(s => {
      const linePts = s.points.map((p, i) => ({ x: xAt(i), y: yAt(p.v) }));
      const linePath = pathFromPoints(linePts);
      let area = '';
      if (s.area && linePath) {
        const base = (pad.t + innerH).toFixed(1);
        area = '<path class="usage-chart-area usage-chart-area-' + s.className + '" d="' +
          linePath + ' L' + xAt(n - 1).toFixed(1) + ' ' + base + ' L' + xAt(0).toFixed(1) + ' ' + base + ' Z"/>';
      }
      const line = '<path class="usage-chart-series usage-chart-series-' + s.className + '" d="' + linePath + '" fill="none"/>';
      let hits = '';
      if (showHits) {
        hits = s.points.map((p, i) => {
          const pt = linePts[i];
          return '<circle class="usage-chart-hit" cx="' + pt.x.toFixed(1) + '" cy="' + pt.y.toFixed(1) + '" r="7"><title>' +
            svgEscape(s.label) + ' ' + svgEscape(xFmt(p.t)) + ': ' + svgEscape(yFmt(p.v)) + '</title></circle>';
        }).join('');
      }
      return area + line + hits;
    }).join('');

    return '<svg class="usage-chart-svg" viewBox="0 0 ' + width + ' ' + height + '" preserveAspectRatio="xMidYMid meet" role="img">' +
      grid + xLabels + seriesSvg + '</svg>';
  }

  // renderBarList: rows = [{ label, shareRatio(0-1), stats:[{label,value}],
  // isOther, badge(pre-built safe HTML, e.g. a "deleted" badge) }].
  // `label` is the only field this function escapes on the caller's behalf —
  // `stats[].label/.value` and `badge` are expected to already be
  // trusted/escaped by the caller (formatted numbers / static i18n strings /
  // badge markup built with the same escaping helpers used everywhere else).
  // Reuses the existing `.usage-bar`/`.usage-fill` + `data-usage-pct` CSP-
  // friendly width pattern (see `applyUsageBars` in app.js) instead of a new
  // one — the caller is responsible for applying the width after insertion.
  function renderBarList(rows) {
    if (!rows || !rows.length) return '';
    return rows.map(row => {
      const pct = Math.max(0, Math.min(100, (row.shareRatio || 0) * 100));
      const statsHtml = (row.stats || []).map(s =>
        '<span class="usage-breakdown-stat"><span class="usage-breakdown-stat-label">' + s.label +
        '</span><span class="usage-breakdown-stat-value">' + s.value + '</span></span>'
      ).join('');
      return (
        '<div class="usage-breakdown-row' + (row.isOther ? ' is-other' : '') + '">' +
        '<div class="usage-breakdown-row-top">' +
        '<span class="usage-breakdown-row-label" title="' + svgEscape(row.label) + '">' + svgEscape(row.label) + '</span>' +
        (row.badge || '') +
        '</div>' +
        '<div class="usage-bar"><div class="usage-fill" data-usage-pct="' + pct.toFixed(1) + '"></div></div>' +
        '<div class="usage-breakdown-row-stats">' + statsHtml + '</div>' +
        '</div>'
      );
    }).join('');
  }

  window.UsageCharts = { renderLineChart, renderBarList, niceTicks, pathFromPoints, svgEscape };
})();
