package proxy

import (
	"kiro-go/config"
	"kiro-go/usage"
)

// breakdownOtherKey mirrors usage/rollup.go's unexported otherKey constant.
// Breakdown() folds any dimension value beyond the cardinality cap into this
// literal key; the admin API must recognize it to render a friendly "Other"
// label instead of resolving it as an opaque account/apikey id.
const breakdownOtherKey = "__other__"

// usageTotalsView is the wire shape for one window's aggregated totals
// (used for both "current" and "previous" in usageSummaryView).
type usageTotalsView struct {
	Requests         int64   `json:"requests"`
	Errors           int64   `json:"errors"`
	ErrorRate        float64 `json:"errorRate"`
	InTokens         int64   `json:"inTokens"`
	OutTokens        int64   `json:"outTokens"`
	CacheTokens      int64   `json:"cacheTokens"`
	Credits          float64 `json:"credits"`
	AvgDurationMs    float64 `json:"avgDurationMs"`
	P95ApproxMs      float64 `json:"p95ApproxMs"`
	StreamRequests   int64   `json:"streamRequests"`
	ThinkingRequests int64   `json:"thinkingRequests"`
	ToolCallRequests int64   `json:"toolCallRequests"`
	SourceUpstream   int64   `json:"sourceUpstream"`
	SourceContextPct int64   `json:"sourceContextPct"`
	SourceEstimated  int64   `json:"sourceEstimated"`
}

func toTotalsView(t usage.SummaryTotals) usageTotalsView {
	return usageTotalsView{
		Requests: t.Requests, Errors: t.Errors, ErrorRate: safeRate(t.Errors, t.Requests),
		InTokens: t.InTokens, OutTokens: t.OutTokens, CacheTokens: t.CacheTokens,
		Credits: t.Credits, AvgDurationMs: t.AvgDurMs, P95ApproxMs: t.P95ApproxMs,
		StreamRequests: t.StreamRequests, ThinkingRequests: t.ThinkingRequests, ToolCallRequests: t.ToolCallRequests,
		SourceUpstream: t.SourceUpstream, SourceContextPct: t.SourceContextPct, SourceEstimated: t.SourceEstimated,
	}
}

// safeRate returns num/den, or 0 when den is 0 (avoids NaN/Inf in the JSON body).
func safeRate(num, den int64) float64 {
	if den == 0 {
		return 0
	}
	return float64(num) / float64(den)
}

// estimatedShare is the fraction of the window's InTokens source that came
// from local estimation rather than an upstream-reported or derived value —
// surfaced so the dashboard can render the "est." badge described in the
// plan's Token Honesty section.
func estimatedShare(t usage.SummaryTotals) float64 {
	total := t.SourceUpstream + t.SourceContextPct + t.SourceEstimated
	return safeRate(t.SourceEstimated, total)
}

type usageRetentionView struct {
	RawDays    int `json:"rawDays"`
	HourlyDays int `json:"hourlyDays"`
	DailyDays  int `json:"dailyDays"`
}

// usageSummaryView is the full /usage/summary response. Enabled=false is the
// only field populated on the feature-flag-off short-circuit path.
type usageSummaryView struct {
	Enabled        bool               `json:"enabled"`
	From           int64              `json:"from"`
	To             int64              `json:"to"`
	Current        usageTotalsView    `json:"current"`
	Previous       usageTotalsView    `json:"previous"`
	ActiveModels   int                `json:"activeModels"`
	ActiveAccounts int                `json:"activeAccounts"`
	ActiveApiKeys  int                `json:"activeApiKeys"`
	EstimatedShare float64            `json:"estimatedShare"`
	Dropped        int64              `json:"dropped"`
	Retention      usageRetentionView `json:"retention"`
}

// usagePoint is one /usage/timeseries tick. Field names are deliberately
// short (t/req/err/in/out/cache/credits/avgMs), mirroring usage.Record's own
// short-key convention.
type usagePoint struct {
	T           int64   `json:"t"`
	Requests    int64   `json:"req"`
	Errors      int64   `json:"err"`
	InTokens    int64   `json:"in"`
	OutTokens   int64   `json:"out"`
	CacheTokens int64   `json:"cache"`
	Credits     float64 `json:"credits"`
	AvgMs       float64 `json:"avgMs"`
}

type usageTimeSeriesView struct {
	Granularity string       `json:"granularity"`
	Downgraded  bool         `json:"downgraded"`
	From        int64        `json:"from"`
	To          int64        `json:"to"`
	Points      []usagePoint `json:"points"`
}

// usageBreakdownRow is one dimension value's totals within the requested
// window. AvgMs mirrors usage.BreakdownRow.AvgMs (sum(DurMs)/Requests for
// this key, 0 when Requests==0) — same shape/precision as usagePoint.AvgMs
// and usageTotalsView.AvgDurationMs.
type usageBreakdownRow struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Deleted     bool    `json:"deleted"`
	Requests    int64   `json:"req"`
	Errors      int64   `json:"err"`
	InTokens    int64   `json:"in"`
	OutTokens   int64   `json:"out"`
	CacheTokens int64   `json:"cache"`
	Credits     float64 `json:"credits"`
	AvgMs       float64 `json:"avgMs"`
	Share       float64 `json:"share"`
}

type usageBreakdownView struct {
	From int64               `json:"from"`
	To   int64               `json:"to"`
	By   string              `json:"by"`
	Rows []usageBreakdownRow `json:"rows"`
}

// toBreakdownRowView converts one usage.BreakdownRow into its wire shape,
// resolving key->label via lr for the "account"/"apikey" dimensions (every
// other dimension's key is already a human-readable label). total is the sum
// of every returned row's Requests, used to compute Share.
func toBreakdownRowView(row usage.BreakdownRow, by string, lr labelResolver, total int64) usageBreakdownRow {
	label, deleted := resolveBreakdownLabel(row.Key, by, lr)
	return usageBreakdownRow{
		Key: row.Key, Label: label, Deleted: deleted,
		Requests: row.Requests, Errors: row.Errors,
		InTokens: row.InTokens, OutTokens: row.OutTokens, CacheTokens: row.CacheTokens,
		Credits: row.Credits, AvgMs: row.AvgMs, Share: safeRate(row.Requests, total),
	}
}

func resolveBreakdownLabel(key, by string, lr labelResolver) (label string, deleted bool) {
	if key == breakdownOtherKey {
		return "Other", false
	}
	switch by {
	case "account":
		return lr.account(key)
	case "apikey":
		return lr.apiKey(key)
	default:
		return key, false
	}
}

// usageRequestRow is one row of /usage/requests: a usage.Record enriched
// with resolved account/api-key labels. SECURITY: mirrors usage.Record
// field-for-field — never add a prompt/response content field here.
type usageRequestRow struct {
	TS               int64   `json:"ts"`
	DurationMs       int32   `json:"durationMs"`
	Endpoint         string  `json:"endpoint"`
	Stream           bool    `json:"stream,omitempty"`
	Thinking         bool    `json:"thinking,omitempty"`
	ModelRequested   string  `json:"modelRequested"`
	Model            string  `json:"model"`
	AccountID        string  `json:"accountId,omitempty"`
	AccountEmail     string  `json:"accountEmail,omitempty"`
	AccountDeleted   bool    `json:"accountDeleted,omitempty"`
	APIKeyID         string  `json:"apiKeyId,omitempty"`
	APIKeyName       string  `json:"apiKeyName,omitempty"`
	APIKeyDeleted    bool    `json:"apiKeyDeleted,omitempty"`
	Client           string  `json:"client,omitempty"`
	InTokens         int32   `json:"inTokens"`
	OutTokens        int32   `json:"outTokens"`
	CacheReadTokens  int32   `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int32   `json:"cacheWriteTokens,omitempty"`
	Credits          float64 `json:"credits,omitempty"`
	InputSource      string  `json:"inputSource,omitempty"`
	ToolCalls        int16   `json:"toolCalls,omitempty"`
	Status           int16   `json:"status"`
	ErrClass         string  `json:"errClass,omitempty"`
	Attempts         int8    `json:"attempts,omitempty"`
}

type usageRequestsView struct {
	From  int64             `json:"from"`
	To    int64             `json:"to"`
	Total int               `json:"total"`
	Rows  []usageRequestRow `json:"rows"`
}

func toRequestRowView(rec usage.Record, lr labelResolver) usageRequestRow {
	accountEmail, accountDeleted := lr.account(rec.AccountID)
	apiKeyName, apiKeyDeleted := lr.apiKey(rec.APIKeyID)
	return usageRequestRow{
		TS: rec.TS, DurationMs: rec.DurMs, Endpoint: rec.Endpoint,
		Stream: rec.Stream, Thinking: rec.Thinking,
		ModelRequested: rec.ModelReq, Model: rec.Model,
		AccountID: rec.AccountID, AccountEmail: accountEmail, AccountDeleted: accountDeleted,
		APIKeyID: rec.APIKeyID, APIKeyName: apiKeyName, APIKeyDeleted: apiKeyDeleted,
		Client:           rec.Client,
		InTokens:         rec.InTokens,
		OutTokens:        rec.OutTokens,
		CacheReadTokens:  rec.CacheRead,
		CacheWriteTokens: rec.CacheWrite,
		Credits:          rec.Credits,
		InputSource:      rec.InSource,
		ToolCalls:        rec.ToolCalls,
		Status:           rec.Status,
		ErrClass:         rec.ErrClass,
		Attempts:         rec.Attempts,
	}
}

// labelResolver resolves opaque account/api-key ids to display labels in one
// O(n) pass over config.GetAccounts()/config.ListApiKeys(), so no per-row
// lookup takes the config package's lock. An id with no matching entry
// (deleted since the record was written) resolves to an empty label with
// deleted=true; an empty id (no account reached / auth disabled) resolves to
// an empty label with deleted=false.
type labelResolver struct {
	accounts map[string]string // accountID -> email
	apiKeys  map[string]string // apiKeyID -> name (falls back to id when name is blank)
}

func newLabelResolver() labelResolver {
	accounts := config.GetAccounts()
	am := make(map[string]string, len(accounts))
	for _, a := range accounts {
		am[a.ID] = a.Email
	}
	keys := config.ListApiKeys()
	km := make(map[string]string, len(keys))
	for _, k := range keys {
		name := k.Name
		if name == "" {
			name = k.ID
		}
		km[k.ID] = name
	}
	return labelResolver{accounts: am, apiKeys: km}
}

func (lr labelResolver) account(id string) (label string, deleted bool) {
	if id == "" {
		return "", false
	}
	if email, ok := lr.accounts[id]; ok {
		return email, false
	}
	return "", true
}

func (lr labelResolver) apiKey(id string) (label string, deleted bool) {
	if id == "" {
		return "", false
	}
	if name, ok := lr.apiKeys[id]; ok {
		return name, false
	}
	return "", true
}
