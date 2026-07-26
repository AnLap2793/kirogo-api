/*
 * Usage analytics dashboard tab: time-range picker + summary stat tiles +
 * chart/breakdown/log panels (phase 05).
 *
 * Depends on:
 *  - window.KiroAdmin (published by app.js, see the bridge object at the end
 *    of its IIFE) for api()/t()/toast()/escapeHtml()/escapeAttr()/
 *    formatNum()/lang.
 *  - window.UsageDashboardAPI (usage-dashboard-api.js) for the actual fetch
 *    calls — this file only decides *when* to call them and stores results.
 *  - window.UsageDashboardRender (tiles/meta/view-state), UsageChartPanel,
 *    UsageBreakdowns, UsageLog (phase-05 panel renderers) for all DOM
 *    building; this file owns only state, fetch orchestration, lifecycle,
 *    and the delegated event wiring that turns UI interaction into state
 *    changes + the minimal refetch (see the phase-05 plan's "refetch
 *    matrix": range -> everything, dim -> breakdown only, chart mode ->
 *    nothing, log filter/page -> requests only).
 *
 * Load order (see index.html): usage-charts.js, usage-dashboard-api.js,
 * usage-dashboard-render.js, usage-chart-panel.js, usage-breakdowns.js,
 * usage-log.js, then this file, then app.js — app.js's switchTab/setLang
 * hooks call into window.UsageDashboard synchronously so all of the above
 * must be defined first.
 */
(() => {
  'use strict';

  const RANGE_SECONDS = { '24h': 24 * 3600, '7d': 7 * 24 * 3600, '30d': 30 * 24 * 3600 };
  const REFRESH_MS = 60000;
  const STORAGE_KEY = 'kiro_usage_range';
  const LOG_PAGE_SIZE = 50;
  const EMPTY_FILTERS = { endpoint: '', status: '', errClass: '', model: '', accountId: '', apiKeyId: '', minDurationMs: '' };

  const $ = (id) => document.getElementById(id);
  const bridge = () => window.KiroAdmin;
  const renderer = () => window.UsageDashboardRender;
  const api = () => window.UsageDashboardAPI;

  const storedRange = (() => {
    try { return localStorage.getItem(STORAGE_KEY); } catch (e) { return null; }
  })();
  // hasOwnProperty, not truthiness — a tampered value like '__proto__' must
  // not resolve through the prototype chain (review L2).
  const validStoredRange = !!storedRange && Object.prototype.hasOwnProperty.call(RANGE_SECONDS, storedRange);

  const state = {
    range: validStoredRange ? storedRange : '24h',
    data: null,
    loading: false,
    error: null,
    enabled: null, // null = unknown yet; true/false once a summary response has been seen
    timer: null,
    visible: false,
    eventsBound: false,
    // Request-epoch counters (last-write-wins, see refresh* below / review
    // H1): each refresh bumps its section's epoch before awaiting; a
    // response only applies if its epoch is still current on completion.
    summaryEpoch: 0,
    timeseriesEpoch: 0,
    breakdownEpoch: 0,
    requestsEpoch: 0,
    // Chart panel
    chartMode: 'requests', // 'requests' | 'tokens' — client-side toggle, no refetch
    timeseries: null, timeseriesLoading: false, timeseriesError: null,
    // Breakdown panel
    dim: 'model', // 'model' | 'account' | 'apikey' | 'endpoint' | 'status'
    breakdown: null, breakdownLoading: false, breakdownError: null,
    // Request log panel
    filters: Object.assign({}, EMPTY_FILTERS),
    page: 0,
    requests: null, requestsLoading: false, requestsError: null,
  };

  function draw() {
    const K = bridge();
    const R = renderer();
    if (R) R.renderView(K, state);
    if (window.UsageChartPanel) window.UsageChartPanel.render(K, state);
    if (window.UsageBreakdowns) window.UsageBreakdowns.render(K, state);
    if (window.UsageLog) window.UsageLog.render(K, state);
  }

  function drawChart() { if (window.UsageChartPanel) window.UsageChartPanel.render(bridge(), state); }
  function drawBreakdown() { if (window.UsageBreakdowns) window.UsageBreakdowns.render(bridge(), state); }
  function drawLog() { if (window.UsageLog) window.UsageLog.render(bridge(), state); }

  function applyEnabled(isEnabled) {
    if (state.enabled === isEnabled) return;
    state.enabled = isEnabled;
    const tabBtn = $('usageTabBtn');
    const tabPanel = $('tabUsage');
    if (tabBtn) tabBtn.classList.toggle('hidden', !isEnabled);
    // Feature flag flipped off mid-session while the operator was looking at
    // the tab: back out to accounts instead of leaving a disabled tab open
    // with a now-hidden nav button.
    if (!isEnabled && tabPanel && !tabPanel.classList.contains('hidden')) {
      const accountsBtn = document.querySelector('.tab[data-tab="accounts"]');
      if (accountsBtn) accountsBtn.click();
    }
  }

  // Shared refresh skeleton (last-write-wins epoch, review H1): always
  // issues the fetch — no in-flight early return, so a range flip / refresh
  // click / dim change / log page action is never dropped. `epoch` is
  // captured before the await; if a newer refresh for the same section
  // bumped `state[epochField]` by the time this one settles, its result is
  // discarded — never applied, never clears loading, never redraws. Only the
  // most recently issued fetch per section can win, so the screen always
  // reflects one consistent request (fixes H1; M3 falls out for free).
  async function runRefresh(epochField, loadingField, doFetch, drawFn, onSuccess, onError) {
    const K = bridge();
    if (!K || !api()) return;
    const epoch = ++state[epochField];
    state[loadingField] = true;
    drawFn();
    try {
      const result = await doFetch(K);
      if (epoch === state[epochField]) onSuccess(result);
    } catch (e) {
      if (epoch === state[epochField]) onError(e, K);
    } finally {
      if (epoch === state[epochField]) {
        state[loadingField] = false;
        drawFn();
      }
    }
  }

  function refreshSummary() {
    return runRefresh('summaryEpoch', 'loading', (K) => api().fetchSummary(K, state.range), draw,
      (data) => { state.data = data; state.error = null; applyEnabled(data ? data.enabled !== false : false); },
      (e, K) => { state.error = e; K.toast(K.t('usage.loadFailed'), 'error'); });
  }

  function refreshChart() {
    return runRefresh('timeseriesEpoch', 'timeseriesLoading', (K) => api().fetchTimeSeries(K, state.range), drawChart,
      (ts) => { state.timeseries = ts; state.timeseriesError = null; },
      (e) => { state.timeseriesError = e; });
  }

  function refreshBreakdown() {
    return runRefresh('breakdownEpoch', 'breakdownLoading', (K) => api().fetchBreakdown(K, state.range, state.dim), drawBreakdown,
      (bd) => { state.breakdown = bd; state.breakdownError = null; },
      (e) => { state.breakdownError = e; });
  }

  function refreshLog() {
    return runRefresh('requestsEpoch', 'requestsLoading',
      (K) => api().fetchRequests(K, state.range, state.filters, state.page, LOG_PAGE_SIZE), drawLog,
      (reqs) => { state.requests = reqs; state.requestsError = null; },
      (e) => { state.requestsError = e; });
  }

  // Range change / periodic auto-refresh / manual refresh button: refetch
  // every section in parallel (each manages its own loading/error/draw, so
  // one section's failure never blocks the others — see the phase-05 plan's
  // refetch matrix, "range -> summary + timeseries + breakdown + requests").
  function refreshAll() {
    return Promise.all([refreshSummary(), refreshChart(), refreshBreakdown(), refreshLog()]);
  }

  function startTimer() {
    stopTimer();
    state.timer = setInterval(() => {
      if (state.visible && !document.hidden) refreshAll();
    }, REFRESH_MS);
  }
  function stopTimer() {
    if (state.timer) { clearInterval(state.timer); state.timer = null; }
  }

  function applyLogFilters() {
    if (!window.UsageLog) return;
    state.filters = window.UsageLog.readFilters();
    state.page = 0;
    refreshLog();
  }

  function resetLogFilters() {
    state.filters = Object.assign({}, EMPTY_FILTERS);
    state.page = 0;
    refreshLog();
  }

  function bindEvents() {
    if (state.eventsBound) return;
    state.eventsBound = true;
    const wrap = $('usageRangePicker');
    if (wrap) {
      wrap.addEventListener('click', (e) => {
        const btn = e.target.closest('.range-btn');
        if (!btn || btn.dataset.range === state.range) return;
        state.range = btn.dataset.range;
        state.page = 0;
        try { localStorage.setItem(STORAGE_KEY, state.range); } catch (e2) { /* storage unavailable, non-fatal */ }
        const R = renderer();
        if (R) R.updateRangeButtons(state.range);
        refreshAll();
      });
    }
    const refreshBtn = $('usageRefreshBtn');
    if (refreshBtn) refreshBtn.addEventListener('click', () => refreshAll());

    // Chart/breakdown/log panels: one delegated listener per mount (see
    // usage-panel-events.js), not per-element. Chart mode is client-side
    // only (data already fetched); dim/log changes refetch just that panel.
    if (window.UsagePanelEvents) {
      window.UsagePanelEvents.bind({
        onChartMode: (mode) => { if (mode !== state.chartMode) { state.chartMode = mode; drawChart(); } },
        onDim: (dim) => { if (dim !== state.dim) { state.dim = dim; refreshBreakdown(); } },
        onLogApply: applyLogFilters,
        onLogReset: resetLogFilters,
        onLogPrev: () => { if (state.page > 0) { state.page--; refreshLog(); } },
        onLogNext: () => { state.page++; refreshLog(); },
      });
    }
  }

  async function onShow() {
    state.visible = true;
    bindEvents();
    const R = renderer();
    if (R) R.updateRangeButtons(state.range);
    await refreshAll();
    // Guard against destroy() having run mid-await (tab switched away before
    // the initial fetch settled) — otherwise startTimer() would still arm an
    // interval that outlives the tab (review M1).
    if (state.visible) startTimer();
  }

  function destroy() {
    state.visible = false;
    stopTimer();
  }

  function rerender() {
    const R = renderer();
    if (R) R.updateRangeButtons(state.range);
    draw();
  }

  // Called once at login (app.js's loadData()) so the nav tab can be hidden
  // before the operator ever clicks it, without paying for the full
  // fetch-on-every-tab burst on every login (only 1 request, not 4).
  async function checkEnabled() {
    const K = bridge();
    if (!K || !api()) return;
    try {
      const data = await api().fetchSummary(K, state.range);
      applyEnabled(!!(data && data.enabled !== false));
      if (!state.data) state.data = data;
    } catch (e) {
      // Transient network/auth failure: leave the tab visible (default) and
      // let onShow()'s own fetch retry & surface the error via toast.
    }
  }

  window.UsageDashboard = { onShow, destroy, rerender, checkEnabled };
})();
