// Package usage implements the per-request metrics pipeline for the admin
// analytics dashboard: a non-blocking Recorder feeds an append-only JSONL
// event log, which an in-memory rollup layer (phase 02) consumes to answer
// aggregate queries without scanning the log.
//
// Dependency rule: usage/ imports only the standard library and
// kiro-go/logger. It must never import kiro-go/pool or kiro-go/proxy, so
// pool-specific error classification is injected via SetClassifiers instead
// (see errclass.go).
package usage

// Record is the metadata captured for a single completed request (success or
// failure) on one of the three billable inference endpoints
// (/v1/messages, /v1/chat/completions, /v1/responses).
//
// Field names use short JSON keys deliberately: ~200 bytes/record instead of
// ~380 bytes with descriptive keys, which is a 45% disk saving at the same
// retention window.
//
// SECURITY: this struct must never carry prompt or response content. It is
// metadata only. Reviewers must reject any field here that could hold
// Content/Text/System/Messages data, even truncated.
type Record struct {
	TS         int64   `json:"ts"`            // unix seconds (UTC) request completion time
	DurMs      int32   `json:"d"`             // wall duration in milliseconds
	Endpoint   string  `json:"ep"`            // one of the Endpoint* constants
	Stream     bool    `json:"st,omitempty"`  // true if the client requested SSE streaming
	Thinking   bool    `json:"th,omitempty"`  // true if extended thinking/reasoning was requested
	ModelReq   string  `json:"mq"`            // model exactly as the client requested it
	Model      string  `json:"m"`             // model after alias/thinking-suffix resolution
	AccountID  string  `json:"aid,omitempty"` // upstream account that served the request (empty if none reached)
	APIKeyID   string  `json:"kid,omitempty"` // matched API key id; "" when auth is disabled or legacy single key
	Client     string  `json:"cl,omitempty"`  // normalized User-Agent label, max 32 chars (see normalizeClient)
	InTokens   int32   `json:"in"`            // input/prompt tokens
	OutTokens  int32   `json:"out"`           // output/completion tokens (always locally estimated upstream)
	CacheRead  int32   `json:"cr,omitempty"`  // simulated prompt-cache read tokens (Claude only)
	CacheWrite int32   `json:"cw,omitempty"`  // simulated prompt-cache write tokens (Claude only)
	Credits    float64 `json:"cd,omitempty"`  // real credits consumed, from upstream; 0 when upstream sent none
	InSource   string  `json:"is"`            // one of the InSource* constants; "" on failure (unknown)
	ToolCalls  int16   `json:"tc,omitempty"`  // number of tool/function calls emitted
	Status     int16   `json:"s"`             // HTTP-ish outcome status: 200, 500, 503, 429, 401
	ErrClass   string  `json:"ec,omitempty"`  // one of the ErrClass* constants; "" on success
	Attempts   int8    `json:"at,omitempty"`  // number of distinct accounts tried before completion/giving up
}

// Endpoint identifies which billable inference route produced the Record.
const (
	EndpointMessages  = "messages"  // /v1/messages (Claude)
	EndpointChat      = "chat"      // /v1/chat/completions (OpenAI)
	EndpointResponses = "responses" // /v1/responses (OpenAI Responses API)
)

// InSource identifies how InTokens was determined, in priority order used by
// the handlers: context_pct (derived from upstream context-window percentage)
// > upstream (real value from the upstream usage event) > estimated (local
// tokenizer approximation). Output tokens are always estimated locally and
// have no corresponding source field.
const (
	InSourceUpstream   = "upstream"
	InSourceContextPct = "context_pct"
	InSourceEstimated  = "estimated"
)

// ErrClass buckets a failed request for the dashboard's error breakdown.
const (
	ErrClassUpstream   = "upstream"    // upstream call failed for a reason not classified below
	ErrClassAuth       = "auth"        // account credentials revoked/invalid (401/403-class)
	ErrClassQuota      = "quota"       // account quota/rate limit exhausted (429-class)
	ErrClassSuspended  = "suspended"   // account temporarily suspended upstream
	ErrClassNoAccounts = "no_accounts" // no eligible account was available to try (503)
	ErrClassBadRequest = "bad_request" // malformed/invalid client request (400-class)
	ErrClassInternal   = "internal"    // unexpected local error
)
