/*
 * Usage analytics dashboard tab: time-range picker + summary stat tiles.
 *
 * Depends on:
 *  - window.KiroAdmin (published by app.js, see the bridge object at the end
 *    of its IIFE) for api()/t()/toast()/escapeHtml()/escapeAttr()/
 *    formatNum()/lang.
 *  - window.UsageDashboardRender (usage-dashboard-render.js) for all DOM
 *    building; this file owns only state, fetching, and lifecycle.
 *
 * Load order (see index.html): usage-dashboard-render.js, then this file,
 * then app.js — app.js's switchTab/setLang hooks call into
 * window.UsageDashboard synchronously so both must be defined first.
 *
 * Charts, breakdowns, and the request log are added in phase 05.
 */
(() => {
  'use strict';

  const RANGE_SECONDS = { '24h': 24 * 3600, '7d': 7 * 24 * 3600, '30d': 30 * 24 * 3600 };
  const REFRESH_MS = 60000;
  const STORAGE_KEY = 'kiro_usage_range';

  const $ = (id) => document.getElementById(id);
  const bridge = () => window.KiroAdmin;
  const renderer = () => window.UsageDashboardRender;

  const storedRange = (() => {
    try { return localStorage.getItem(STORAGE_KEY); } catch (e) { return null; }
  })();

  const state = {
    range: RANGE_SECONDS[storedRange] ? storedRange : '24h',
    data: null,
    loading: false,
    error: null,
    enabled: null, // null = unknown yet; true/false once a summary response has been seen
    timer: null,
    visible: false,
    eventsBound: false,
  };

  function rangeParams(range) {
    const now = Math.floor(Date.now() / 1000);
    const span = RANGE_SECONDS[range] || RANGE_SECONDS['24h'];
    return { from: now - span, to: now };
  }

  async function fetchSummary(range) {
    const K = bridge();
    if (!K) throw new Error('KiroAdmin bridge not ready');
    const { from, to } = rangeParams(range);
    const res = await K.api('/usage/summary?from=' + from + '&to=' + to);
    if (!res.ok) throw new Error('usage/summary http ' + res.status);
    return res.json();
  }

  function draw() {
    const R = renderer();
    if (R) R.renderView(bridge(), state);
  }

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

  async function refresh() {
    if (state.loading) return;
    state.loading = true;
    draw();
    try {
      const data = await fetchSummary(state.range);
      state.data = data;
      state.error = null;
      applyEnabled(data ? data.enabled !== false : false);
    } catch (e) {
      state.error = e;
      const K = bridge();
      if (K) K.toast(K.t('usage.loadFailed'), 'error');
    } finally {
      state.loading = false;
      draw();
    }
  }

  function startTimer() {
    stopTimer();
    state.timer = setInterval(() => {
      if (state.visible && !document.hidden) refresh();
    }, REFRESH_MS);
  }
  function stopTimer() {
    if (state.timer) { clearInterval(state.timer); state.timer = null; }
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
        try { localStorage.setItem(STORAGE_KEY, state.range); } catch (e2) { /* storage unavailable, non-fatal */ }
        const R = renderer();
        if (R) R.updateRangeButtons(state.range);
        refresh();
      });
    }
    const refreshBtn = $('usageRefreshBtn');
    if (refreshBtn) refreshBtn.addEventListener('click', () => refresh());
  }

  async function onShow() {
    state.visible = true;
    bindEvents();
    const R = renderer();
    if (R) R.updateRangeButtons(state.range);
    await refresh();
    startTimer();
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
    if (!bridge()) return;
    try {
      const data = await fetchSummary(state.range);
      applyEnabled(!!(data && data.enabled !== false));
      if (!state.data) state.data = data;
    } catch (e) {
      // Transient network/auth failure: leave the tab visible (default) and
      // let onShow()'s own fetch retry & surface the error via toast.
    }
  }

  window.UsageDashboard = { onShow, destroy, rerender, checkEnabled };
})();
