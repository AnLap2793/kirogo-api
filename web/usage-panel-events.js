/*
 * Usage tab: delegated event wiring for the chart/breakdown/log panels.
 *
 * One listener per mount container (never per-element — see the phase-05
 * plan's non-functional requirement), forwarding to caller-supplied handler
 * callbacks. Pure DOM wiring, no state of its own: usage-dashboard.js is the
 * only caller, passed in as a handlers object so this file never needs to
 * know about `state` directly. Split out purely to keep usage-dashboard.js
 * under the repo's ~200-250 line guideline.
 */
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);

  // handlers: { onChartMode(mode), onDim(dim), onLogApply(), onLogReset(),
  //             onLogPrev(), onLogNext() } — see usage-dashboard.js's
  // bindEvents() for what each does to state + which panel it refetches.
  function bind(handlers) {
    const chartMount = $('usageChartMount');
    if (chartMount) {
      chartMount.addEventListener('click', (e) => {
        const btn = e.target.closest('[data-chart-mode]');
        if (btn) handlers.onChartMode(btn.dataset.chartMode);
      });
    }

    const breakdownMount = $('usageBreakdownMount');
    if (breakdownMount) {
      breakdownMount.addEventListener('click', (e) => {
        const btn = e.target.closest('[data-dim]');
        if (btn) handlers.onDim(btn.dataset.dim);
      });
    }

    const logMount = $('usageLogMount');
    if (logMount) {
      logMount.addEventListener('click', (e) => {
        if (e.target.closest('[data-log-apply]')) return handlers.onLogApply();
        if (e.target.closest('[data-log-reset]')) return handlers.onLogReset();
        if (e.target.closest('[data-log-prev]')) return handlers.onLogPrev();
        if (e.target.closest('[data-log-next]')) return handlers.onLogNext();
      });
      logMount.addEventListener('change', (e) => {
        if (e.target.classList.contains('usage-log-filter-immediate')) handlers.onLogApply();
      });
      logMount.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && e.target.matches('[data-log-filter]')) { e.preventDefault(); handlers.onLogApply(); }
      });
    }
  }

  window.UsagePanelEvents = { bind };
})();
