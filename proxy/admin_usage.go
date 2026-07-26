package proxy

import (
	"encoding/json"
	"net/http"
	"strconv"

	"kiro-go/config"
	"kiro-go/usage"
)

// apiUsageSummary handles GET /admin/api/usage/summary?from=&to=.
func (h *Handler) apiUsageSummary(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetUsageConfig()
	if !cfg.Enabled || h.usage == nil || h.usage.Rollup() == nil {
		usageDisabled(w)
		return
	}
	rg, err := parseRange(r)
	if err != nil {
		usageError(w, http.StatusBadRequest, err.Error())
		return
	}

	// L1: usage.Summary's Previous-window math (prevRg = [From-span-1,
	// From-1]) is exact only when rg follows the "To = From + N*step - 1"
	// convention (an integer number of day-buckets, ending one second
	// before the next would begin). Day-align rg here so Current/Previous
	// are always equal-length, adjacent, whole-day windows; the aligned
	// range (which may differ slightly from the raw from/to query params)
	// is what gets echoed back in the response, per the "effective range"
	// contract also used for the >92d clamp.
	rg.From, rg.To = alignToWholeDaysUTC(rg.From, rg.To)

	rollup := h.usage.Rollup()
	result := rollup.Summary(rg)
	// Active-dimension counts: limit<=0 means "no cardinality fold", so this
	// is the exact distinct-key count for the window, not an approximation.
	activeModels := rollup.Breakdown(rg, "model", 0)
	activeAccounts := rollup.Breakdown(rg, "account", 0)
	activeKeys := rollup.Breakdown(rg, "apikey", 0)

	json.NewEncoder(w).Encode(usageSummaryView{
		Enabled:        true,
		From:           rg.From,
		To:             rg.To,
		Current:        toTotalsView(result.Current),
		Previous:       toTotalsView(result.Previous),
		ActiveModels:   len(activeModels),
		ActiveAccounts: len(activeAccounts),
		ActiveApiKeys:  len(activeKeys),
		EstimatedShare: estimatedShare(result.Current),
		Dropped:        h.usage.Dropped(),
		Retention: usageRetentionView{
			RawDays:    cfg.RetentionRawDays,
			HourlyDays: cfg.RetentionHourlyDays,
			DailyDays:  cfg.RetentionDailyDays,
		},
	})
}

// apiUsageTimeSeries handles GET /admin/api/usage/timeseries?from=&to=&granularity=.
func (h *Handler) apiUsageTimeSeries(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetUsageConfig()
	if !cfg.Enabled || h.usage == nil || h.usage.Rollup() == nil {
		usageDisabled(w)
		return
	}
	rg, err := parseRange(r)
	if err != nil {
		usageError(w, http.StatusBadRequest, err.Error())
		return
	}
	gran, err := parseGranularity(r, rg)
	if err != nil {
		usageError(w, http.StatusBadRequest, err.Error())
		return
	}
	rg.Gran = gran

	// M4 defense-in-depth: force "day" before calling into the query layer
	// if "hour" would produce more than maxTimeSeriesPoints points, rather
	// than relying solely on the caller-supplied window already being
	// bounded (see maxTimeSeriesPoints' doc comment in admin_usage_params.go).
	forcedByPointCap := false
	if rg.Gran == "hour" {
		if points := (rg.To-rg.From)/3600 + 1; points > maxTimeSeriesPoints {
			rg.Gran = "day"
			forcedByPointCap = true
		}
	}

	result := h.usage.Rollup().TimeSeries(rg, cfg.RetentionHourlyDays)
	points := make([]usagePoint, len(result.Points))
	for i, p := range result.Points {
		points[i] = usagePoint{
			T: p.TS, Requests: p.Requests, Errors: p.Errors,
			InTokens: p.InTokens, OutTokens: p.OutTokens, CacheTokens: p.CacheTokens,
			Credits: p.Credits, AvgMs: p.AvgDurMs,
		}
	}
	json.NewEncoder(w).Encode(usageTimeSeriesView{
		Granularity: result.Granularity, Downgraded: result.Downgraded || forcedByPointCap,
		From: rg.From, To: rg.To, Points: points,
	})
}

// apiUsageBreakdown handles GET /admin/api/usage/breakdown?from=&to=&by=&limit=.
func (h *Handler) apiUsageBreakdown(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetUsageConfig()
	if !cfg.Enabled || h.usage == nil || h.usage.Rollup() == nil {
		usageDisabled(w)
		return
	}
	rg, err := parseRange(r)
	if err != nil {
		usageError(w, http.StatusBadRequest, err.Error())
		return
	}
	by := r.URL.Query().Get("by")
	if by == "" {
		by = "model"
	}
	if !validBreakdownDims[by] {
		usageError(w, http.StatusBadRequest, "invalid by dimension")
		return
	}
	limit, err := parseIntParam(r.URL.Query(), "limit", defaultBreakdownLimit, 1, maxBreakdownLimit)
	if err != nil {
		usageError(w, http.StatusBadRequest, err.Error())
		return
	}

	rows := h.usage.Rollup().Breakdown(rg, by, limit)
	var total int64
	for _, row := range rows {
		total += row.Requests
	}
	lr := newLabelResolver()
	out := make([]usageBreakdownRow, len(rows))
	for i, row := range rows {
		out[i] = toBreakdownRowView(row, by, lr, total)
	}
	json.NewEncoder(w).Encode(usageBreakdownView{From: rg.From, To: rg.To, By: by, Rows: out})
}

// apiUsageRequests handles GET /admin/api/usage/requests — the paginated
// recent-request log, enriched with resolved account/api-key labels.
//
// minDurationMs is not part of usage.Filter (the phase-02 query layer is
// intentionally out of this phase's file ownership — see the report's
// Deviations section), so it is applied here as a secondary in-process
// filter over the page fetched from the store. This means: `total` always
// reflects the base filter's match count (computed by the store in one
// bounded scan); when minDurationMs trims rows, a deep page may return fewer
// than `limit` rows even though older matching-but-fast requests exist
// further back. Documented, accepted limitation for this admin-only,
// non-billing view.
func (h *Handler) apiUsageRequests(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetUsageConfig()
	if !cfg.Enabled || h.usage == nil {
		usageDisabled(w)
		return
	}
	rg, err := parseRange(r)
	if err != nil {
		usageError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	limit, err := parseIntParam(q, "limit", defaultRequestsLimit, 1, maxRequestsLimit)
	if err != nil {
		usageError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := parseIntParam(q, "offset", 0, 0, maxRequestsOffset)
	if err != nil {
		usageError(w, http.StatusBadRequest, err.Error())
		return
	}

	var status int16
	if v := q.Get("status"); v != "" {
		n, convErr := strconv.Atoi(v)
		if convErr != nil {
			usageError(w, http.StatusBadRequest, "invalid status")
			return
		}
		status = int16(n)
	}
	var minDurationMs int32
	if v := q.Get("minDurationMs"); v != "" {
		n, convErr := strconv.Atoi(v)
		if convErr != nil {
			usageError(w, http.StatusBadRequest, "invalid minDurationMs")
			return
		}
		minDurationMs = int32(n)
	}

	filter := usage.Filter{
		From: rg.From, To: rg.To,
		Endpoint:  q.Get("endpoint"),
		Model:     q.Get("model"),
		AccountID: q.Get("accountId"),
		APIKeyID:  q.Get("apiKeyId"),
		ErrClass:  q.Get("errClass"),
		Status:    status,
	}

	fetchLimit, fetchOffset := limit, offset
	if minDurationMs > 0 {
		// Re-derive the page from the start so the post-filter slice below
		// lands on the correct [offset:offset+limit) window.
		fetchLimit, fetchOffset = offset+limit, 0
	}
	records, total, err := h.usage.Requests(filter, fetchLimit, fetchOffset)
	if err != nil {
		usageError(w, http.StatusInternalServerError, "failed to query requests")
		return
	}
	if minDurationMs > 0 {
		records = filterByMinDuration(records, minDurationMs)
		records = pageSlice(records, offset, limit)
	}

	lr := newLabelResolver()
	rows := make([]usageRequestRow, len(records))
	for i, rec := range records {
		rows[i] = toRequestRowView(rec, lr)
	}
	json.NewEncoder(w).Encode(usageRequestsView{From: rg.From, To: rg.To, Total: total, Rows: rows})
}
