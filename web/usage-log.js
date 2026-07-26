/*
 * Usage tab: recent-request log panel (#usageLogMount) — filter row +
 * paginated table against GET /admin/api/usage/requests.
 *
 * Depends on window.KiroAdmin only (no UsageCharts — this is a plain table,
 * not a chart/bar-list). usage-dashboard.js owns state/fetch/pagination and
 * delegates click/change/keydown on #usageLogMount back into its own
 * apply/reset/prev/next handlers (see its bindEvents()); this file only
 * renders markup carrying the data-log-* hooks those listeners look for.
 *
 * SECURITY: every cell here except the numeric ones is attacker-influenced
 * (model, resolved account email, resolved api-key name, client label,
 * errClass) — every one of them goes through K.escapeHtml/escapeAttr before
 * touching innerHTML/an attribute. This file is the security-reviewed
 * surface named in the phase-05 task (a record whose model is
 * `<img src=x onerror=alert(1)>` must render as literal text).
 */
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const PAGE_SIZE = 50;

  const ENDPOINT_KEYS = { messages: 'usage.endpoint.messages', chat: 'usage.endpoint.chat', responses: 'usage.endpoint.responses' };
  const ERR_CLASS_KEYS = {
    auth: 'usage.errClass.auth', quota: 'usage.errClass.quota', suspended: 'usage.errClass.suspended',
    no_accounts: 'usage.errClass.noAccounts', bad_request: 'usage.errClass.badRequest',
    internal: 'usage.errClass.internal', upstream: 'usage.errClass.upstream',
  };

  function relTime(K, ts) {
    const diff = Math.floor(Date.now() / 1000) - ts;
    if (diff < 5) return K.t('usage.log.justNow');
    if (diff < 3600) return K.t('usage.log.ago', Math.floor(diff / 60) + K.t('time.minutes'));
    if (diff < 86400) return K.t('usage.log.ago', Math.floor(diff / 3600) + K.t('time.hours'));
    return K.t('usage.log.ago', Math.floor(diff / 86400) + K.t('time.days'));
  }

  function statusBadge(K, row) {
    if (row.errClass) {
      const key = ERR_CLASS_KEYS[row.errClass];
      const label = key ? K.t(key) : row.errClass;
      return '<span class="badge badge-error">' + K.escapeHtml(String(row.status || '')) + ' ' + K.escapeHtml(label) + '</span>';
    }
    const cls = row.status >= 500 ? 'badge-error' : row.status >= 400 ? 'badge-warning' : 'badge-success';
    return '<span class="badge ' + cls + '">' + K.escapeHtml(String(row.status)) + '</span>';
  }

  function modelCell(K, row) {
    const mapped = row.modelRequested && row.modelRequested !== row.model;
    const reqEsc = K.escapeHtml(row.modelRequested || '');
    const modelEsc = K.escapeHtml(row.model || '');
    return mapped
      ? '<span title="' + K.escapeAttr(row.modelRequested) + '">' + reqEsc + '</span> <i class="fa-solid fa-arrow-right usage-log-arrow" aria-hidden="true"></i> ' + modelEsc
      : modelEsc;
  }

  function tokensCell(K, row) {
    const estIn = row.inputSource && row.inputSource !== 'upstream';
    const est = '<span class="badge badge-muted usage-log-est">' + K.escapeHtml(K.t('usage.badge.estimated')) + '</span>';
    return K.formatNum(row.inTokens || 0) + (estIn ? est : '') + ' / ' + K.formatNum(row.outTokens || 0) + est;
  }

  function flagsCell(K, row) {
    const flags = [];
    if (row.stream) flags.push('<i class="fa-solid fa-tower-broadcast" title="' + K.escapeAttr(K.t('usage.log.stream')) + '" aria-hidden="true"></i>');
    if (row.thinking) flags.push('<i class="fa-solid fa-brain" title="' + K.escapeAttr(K.t('usage.log.thinking')) + '" aria-hidden="true"></i>');
    if (row.toolCalls) flags.push('<i class="fa-solid fa-wrench" title="' + K.escapeAttr(K.t('usage.log.tools', row.toolCalls)) + '" aria-hidden="true"></i>');
    return flags.join(' ');
  }

  function accountCell(K, row) {
    if (row.accountDeleted) return '<span class="usage-log-deleted">' + K.escapeHtml(K.t('usage.log.deletedAccount')) + '</span>';
    return row.accountEmail ? K.escapeHtml(row.accountEmail) : '<span class="muted-text">' + K.escapeHtml(K.t('usage.log.noAccount')) + '</span>';
  }

  function apiKeyCell(K, row) {
    if (row.apiKeyDeleted) return '<span class="usage-log-deleted">' + K.escapeHtml(K.t('usage.log.deletedKey')) + '</span>';
    return row.apiKeyName ? K.escapeHtml(row.apiKeyName) : '<span class="muted-text">' + K.escapeHtml(K.t('usage.log.noKey')) + '</span>';
  }

  function rowHtml(K, row) {
    const abs = new Date(row.ts * 1000).toLocaleString(K.lang === 'en' ? 'en-US' : 'zh-CN');
    return '<tr>' +
      '<td title="' + K.escapeAttr(abs) + '">' + K.escapeHtml(relTime(K, row.ts)) + '</td>' +
      '<td>' + K.escapeHtml(ENDPOINT_KEYS[row.endpoint] ? K.t(ENDPOINT_KEYS[row.endpoint]) : row.endpoint) + '</td>' +
      '<td>' + modelCell(K, row) + '</td>' +
      '<td class="usage-log-col-optional">' + accountCell(K, row) + '</td>' +
      '<td class="usage-log-col-optional">' + apiKeyCell(K, row) + '</td>' +
      '<td>' + tokensCell(K, row) + '</td>' +
      '<td>' + K.escapeHtml(String(row.durationMs || 0)) + ' ms</td>' +
      '<td>' + statusBadge(K, row) + '</td>' +
      '<td class="usage-log-col-optional">' + flagsCell(K, row) + '</td>' +
      '</tr>';
  }

  function selectOption(K, value, selected, labelKey) {
    return '<option value="' + value + '"' + (selected ? ' selected' : '') + '>' + K.escapeHtml(K.t(labelKey)) + '</option>';
  }

  function filterRow(K, filters) {
    const statusVal = filters.status ? 'status:' + filters.status : filters.errClass ? 'err:' + filters.errClass : '';
    const statusOptions = [selectOption(K, '', statusVal === '', 'usage.filter.statusAll'), selectOption(K, 'status:200', statusVal === 'status:200', 'usage.filter.statusSuccess')]
      .concat(Object.keys(ERR_CLASS_KEYS).map(ec => selectOption(K, 'err:' + ec, statusVal === 'err:' + ec, ERR_CLASS_KEYS[ec])))
      .join('');
    const endpointOptions = [selectOption(K, '', !filters.endpoint, 'usage.filter.endpointAll')]
      .concat(Object.keys(ENDPOINT_KEYS).map(ep => selectOption(K, ep, filters.endpoint === ep, ENDPOINT_KEYS[ep])))
      .join('');
    return (
      '<div class="usage-log-filters" id="usageLogFilters">' +
      '<select id="usageFilterEndpoint" class="usage-log-filter-immediate" data-log-filter>' + endpointOptions + '</select>' +
      '<select id="usageFilterStatusClass" class="usage-log-filter-immediate" data-log-filter>' + statusOptions + '</select>' +
      '<input id="usageFilterModel" type="text" data-log-filter value="' + K.escapeAttr(filters.model || '') + '" placeholder="' + K.escapeAttr(K.t('usage.filter.modelPlaceholder')) + '"/>' +
      '<input id="usageFilterAccountId" type="text" data-log-filter value="' + K.escapeAttr(filters.accountId || '') + '" placeholder="' + K.escapeAttr(K.t('usage.filter.accountPlaceholder')) + '"/>' +
      '<input id="usageFilterApiKeyId" type="text" data-log-filter value="' + K.escapeAttr(filters.apiKeyId || '') + '" placeholder="' + K.escapeAttr(K.t('usage.filter.apiKeyPlaceholder')) + '"/>' +
      '<input id="usageFilterMinDuration" type="number" min="0" step="1" data-log-filter value="' + K.escapeAttr(filters.minDurationMs || '') + '" placeholder="' + K.escapeAttr(K.t('usage.filter.minDurationPlaceholder')) + '"/>' +
      '<button type="button" class="btn btn-primary btn-sm" data-log-apply>' + K.escapeHtml(K.t('usage.filter.apply')) + '</button>' +
      '<button type="button" class="btn btn-outline btn-sm" data-log-reset>' + K.escapeHtml(K.t('usage.filter.reset')) + '</button>' +
      '</div>'
    );
  }

  function pagination(K, view, page) {
    const total = view ? view.total || 0 : 0;
    const from = total === 0 ? 0 : page * PAGE_SIZE + 1;
    const to = Math.min(total, page * PAGE_SIZE + ((view && view.rows) || []).length);
    const hasNext = page * PAGE_SIZE + PAGE_SIZE < total;
    return (
      '<div class="usage-log-pagination">' +
      '<span class="usage-log-page-info">' + K.escapeHtml(K.t('usage.log.pageInfo', from, to, total)) + '</span>' +
      '<button type="button" class="btn btn-outline btn-sm" data-log-prev' + (page === 0 ? ' disabled' : '') + '>' + K.escapeHtml(K.t('usage.log.prev')) + '</button>' +
      '<button type="button" class="btn btn-outline btn-sm" data-log-next' + (hasNext ? '' : ' disabled') + '>' + K.escapeHtml(K.t('usage.log.next')) + '</button>' +
      '</div>'
    );
  }

  // Filter row input ids — kept in one place so the snapshot/restore below
  // (review M2) and filterRow()'s markup never drift apart.
  const FILTER_INPUT_IDS = [
    'usageFilterEndpoint', 'usageFilterStatusClass', 'usageFilterModel',
    'usageFilterAccountId', 'usageFilterApiKeyId', 'usageFilterMinDuration',
  ];

  // render() rebuilds the whole mount (including the filter row) on every
  // call — auto-refresh (60s timer), language toggle, and page/dim actions
  // all funnel through here. Without this, an operator mid-way through
  // typing an unapplied filter value loses the text and focus every time an
  // auto-refresh tick lands (review M2). Snapshot the live DOM values +
  // focused element/selection before rebuilding, then restore them onto the
  // freshly-built inputs — cheap, and correct regardless of *why* render()
  // was called (no need to distinguish "data refresh" from "lang change").
  function snapshotFilterInputs(mount) {
    if (!mount) return null;
    const focused = document.activeElement;
    const focusedInMount = focused && mount.contains(focused) && focused.id;
    const values = {};
    FILTER_INPUT_IDS.forEach((id) => {
      const el = $(id);
      if (el) values[id] = el.value;
    });
    return {
      values,
      focusedId: focusedInMount ? focused.id : null,
      selectionStart: focusedInMount && typeof focused.selectionStart === 'number' ? focused.selectionStart : null,
      selectionEnd: focusedInMount && typeof focused.selectionEnd === 'number' ? focused.selectionEnd : null,
    };
  }

  function restoreFilterInputs(snapshot) {
    if (!snapshot) return;
    Object.keys(snapshot.values).forEach((id) => {
      const el = $(id);
      if (el && el.value !== snapshot.values[id]) el.value = snapshot.values[id];
    });
    if (!snapshot.focusedId) return;
    const el = $(snapshot.focusedId);
    if (!el) return;
    el.focus();
    if (snapshot.selectionStart === null || typeof el.setSelectionRange !== 'function') return;
    // Some input types (e.g. type=number) throw on setSelectionRange —
    // non-fatal, focus alone is still restored.
    try { el.setSelectionRange(snapshot.selectionStart, snapshot.selectionEnd); } catch (e) { /* unsupported for this input type */ }
  }

  // st: { requests, requestsLoading, requestsError, filters, page }
  function render(K, st) {
    const mount = $('usageLogMount');
    if (!mount || !K) return;
    const snapshot = snapshotFilterInputs(mount);
    const view = st.requests;
    const hasData = view && view.enabled !== false;
    const rows = hasData ? (view.rows || []) : [];

    let body;
    if (st.requestsError) {
      body = '<div class="empty-state">' + K.escapeHtml(K.t('usage.log.loadFailed')) + '</div>';
    } else if (!hasData || !rows.length) {
      body = '<div class="empty-state">' + K.escapeHtml(K.t('usage.log.empty')) + '</div>';
    } else {
      body =
        '<div class="usage-log-table-wrap"><table class="usage-log-table"><thead><tr>' +
        ['colTime', 'colEndpoint', 'colModel', 'colAccount', 'colApiKey', 'colTokens', 'colDuration', 'colStatus', 'colFlags']
          .map(k => '<th>' + K.escapeHtml(K.t('usage.log.' + k)) + '</th>').join('') +
        '</tr></thead><tbody>' + rows.map(r => rowHtml(K, r)).join('') + '</tbody></table></div>' +
        pagination(K, view, st.page);
    }

    mount.innerHTML =
      '<div class="card usage-log-card' + (st.requestsLoading ? ' is-loading' : '') + '">' +
      '<div class="card-header"><span class="card-title">' + K.escapeHtml(K.t('usage.log.title')) + '</span></div>' +
      filterRow(K, st.filters) + body + '</div>';
    restoreFilterInputs(snapshot);
  }

  // readFilters: pulls the current filter-row values back out of the DOM.
  // Lives here (not usage-dashboard.js) so the input ids only need to be
  // known in one place — the file that creates them.
  function readFilters() {
    const val = (id) => { const el = $(id); return el ? el.value : ''; };
    const statusVal = val('usageFilterStatusClass');
    return {
      endpoint: val('usageFilterEndpoint'),
      status: statusVal.indexOf('status:') === 0 ? statusVal.slice(7) : '',
      errClass: statusVal.indexOf('err:') === 0 ? statusVal.slice(4) : '',
      model: val('usageFilterModel').trim(),
      accountId: val('usageFilterAccountId').trim(),
      apiKeyId: val('usageFilterApiKeyId').trim(),
      minDurationMs: val('usageFilterMinDuration').trim(),
    };
  }

  window.UsageLog = { render, readFilters, PAGE_SIZE };
})();
