/*
 * Usage tab: pure fetch wrappers against GET /admin/api/usage/*.
 *
 * No shared module state — every function takes the KiroAdmin bridge and
 * whatever query inputs it needs as explicit arguments, and returns a
 * promise of the parsed JSON body. Split out of usage-dashboard.js (which
 * owns state/lifecycle/event-wiring) purely to keep that file under the
 * repo's ~200-250 line guideline; this file is the thin HTTP layer both it
 * and any future caller can reuse without touching lifecycle code.
 */
(() => {
  'use strict';
  const RANGE_SECONDS = { '24h': 24 * 3600, '7d': 7 * 24 * 3600, '30d': 30 * 24 * 3600 };

  function rangeParams(range) {
    const now = Math.floor(Date.now() / 1000);
    const span = RANGE_SECONDS[range] || RANGE_SECONDS['24h'];
    return { from: now - span, to: now };
  }

  async function fetchSummary(K, range) {
    const { from, to } = rangeParams(range);
    const res = await K.api('/usage/summary?from=' + from + '&to=' + to);
    if (!res.ok) throw new Error('usage/summary http ' + res.status);
    return res.json();
  }

  async function fetchTimeSeries(K, range) {
    const { from, to } = rangeParams(range);
    const res = await K.api('/usage/timeseries?from=' + from + '&to=' + to + '&granularity=auto');
    if (!res.ok) throw new Error('usage/timeseries http ' + res.status);
    return res.json();
  }

  async function fetchBreakdown(K, range, dim) {
    const { from, to } = rangeParams(range);
    const res = await K.api('/usage/breakdown?from=' + from + '&to=' + to + '&by=' + encodeURIComponent(dim) + '&limit=20');
    if (!res.ok) throw new Error('usage/breakdown http ' + res.status);
    return res.json();
  }

  function requestsQuery(range, filters, page, pageSize) {
    const { from, to } = rangeParams(range);
    const params = new URLSearchParams();
    params.set('from', String(from));
    params.set('to', String(to));
    params.set('limit', String(pageSize));
    params.set('offset', String(page * pageSize));
    if (filters.endpoint) params.set('endpoint', filters.endpoint);
    if (filters.status) params.set('status', filters.status);
    if (filters.errClass) params.set('errClass', filters.errClass);
    if (filters.model) params.set('model', filters.model);
    if (filters.accountId) params.set('accountId', filters.accountId);
    if (filters.apiKeyId) params.set('apiKeyId', filters.apiKeyId);
    if (filters.minDurationMs) params.set('minDurationMs', filters.minDurationMs);
    return params.toString();
  }

  async function fetchRequests(K, range, filters, page, pageSize) {
    const res = await K.api('/usage/requests?' + requestsQuery(range, filters, page, pageSize));
    if (!res.ok) throw new Error('usage/requests http ' + res.status);
    return res.json();
  }

  window.UsageDashboardAPI = { rangeParams, fetchSummary, fetchTimeSeries, fetchBreakdown, fetchRequests };
})();
