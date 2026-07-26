package proxy

import (
	"net/http"
	"strings"
	"time"

	"kiro-go/usage"
)

// reqMeta captures the request-scoped fields needed to build a usage.Record
// at completion time. It is built once at the entry handler (before the
// request's model field gets overwritten by alias/thinking resolution) and
// threaded down through the sub-handlers in place of the old bare
// `apiKeyID string` parameter.
type reqMeta struct {
	Start    time.Time
	Endpoint string
	Stream   bool
	Thinking bool
	ModelReq string // model exactly as the client asked for it
	APIKeyID string
	Client   string
}

// buildReqMeta constructs a reqMeta from the incoming request. Call this at
// the point in the entry handler where modelReq/thinking are first known —
// for /v1/messages and /v1/chat/completions that is immediately before the
// line that overwrites req.Model with the resolved model, since that's the
// only place the client-requested model is still available.
func buildReqMeta(r *http.Request, endpoint string, stream, thinking bool, modelReq string) *reqMeta {
	return &reqMeta{
		Start:    time.Now(),
		Endpoint: endpoint,
		Stream:   stream,
		Thinking: thinking,
		ModelReq: modelReq,
		APIKeyID: apiKeyIDFromContext(r.Context()),
		Client:   normalizeClient(r.Header.Get("User-Agent")),
	}
}

// normalizeClient derives a bounded-cardinality client label from a
// (client-controlled, hence untrusted) User-Agent header: lowercase, keep
// only the token before the first '/' or whitespace, strip everything
// outside [a-z0-9._-], truncate to 32 bytes, and fall back to "unknown" when
// nothing usable remains.
func normalizeClient(ua string) string {
	ua = strings.ToLower(strings.TrimSpace(ua))
	if ua == "" {
		return "unknown"
	}

	end := len(ua)
	for i := 0; i < len(ua); i++ {
		if ua[i] == '/' || ua[i] == ' ' || ua[i] == '\t' {
			end = i
			break
		}
	}
	token := ua[:end]

	var b strings.Builder
	for i := 0; i < len(token); i++ {
		c := token[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			b.WriteByte(c)
		}
	}
	out := b.String()
	if out == "" {
		return "unknown"
	}
	if len(out) > 32 {
		out = out[:32]
	}
	return out
}

// successFields carries the values known only at request-completion time;
// combined with the reqMeta receiver, success() fully populates a
// usage.Record for a completed (2xx) request.
type successFields struct {
	Model      string // resolved/mapped model actually served
	AccountID  string
	InTokens   int
	OutTokens  int
	InSource   string // one of usage.InSource*
	CacheRead  int
	CacheWrite int
	Credits    float64
	ToolCalls  int
	Attempts   int // number of distinct accounts tried before this success (>=1)
}

// success builds the usage.Record for a completed request. Named so every
// call site reads as a one-liner: h.usage.Record(meta.success(successFields{...})).
func (m *reqMeta) success(f successFields) usage.Record {
	return usage.Record{
		TS:         time.Now().Unix(),
		DurMs:      int32(time.Since(m.Start).Milliseconds()),
		Endpoint:   m.Endpoint,
		Stream:     m.Stream,
		Thinking:   m.Thinking,
		ModelReq:   truncateModelField(m.ModelReq),
		Model:      truncateModelField(f.Model),
		AccountID:  f.AccountID,
		APIKeyID:   m.APIKeyID,
		Client:     m.Client,
		InTokens:   int32(f.InTokens),
		OutTokens:  int32(f.OutTokens),
		CacheRead:  int32(f.CacheRead),
		CacheWrite: int32(f.CacheWrite),
		Credits:    f.Credits,
		InSource:   f.InSource,
		ToolCalls:  int16(f.ToolCalls),
		Attempts:   clampAttempts(f.Attempts),
		Status:     200,
	}
}

// failureFields carries the values known only at the point a request gives
// up (either exhausting all account attempts, or having none to try).
type failureFields struct {
	Model     string
	AccountID string // last account attempted, if any reached CallKiroAPI
	Status    int16
	ErrClass  string // one of usage.ErrClass*
	Attempts  int    // number of distinct accounts tried
}

// failure builds the usage.Record for a failed request. See success() for
// the call-site convention.
func (m *reqMeta) failure(f failureFields) usage.Record {
	return usage.Record{
		TS:        time.Now().Unix(),
		DurMs:     int32(time.Since(m.Start).Milliseconds()),
		Endpoint:  m.Endpoint,
		Stream:    m.Stream,
		Thinking:  m.Thinking,
		ModelReq:  truncateModelField(m.ModelReq),
		Model:     truncateModelField(f.Model),
		AccountID: f.AccountID,
		APIKeyID:  m.APIKeyID,
		Client:    m.Client,
		Status:    f.Status,
		ErrClass:  f.ErrClass,
		Attempts:  clampAttempts(f.Attempts),
	}
}

// maxModelFieldBytes bounds ModelReq/Model at record-build time. ModelReq is
// direct client input with no length limit upstream (unlike Client, which is
// already normalized+truncated in normalizeClient); a multi-MB `model` string
// would otherwise produce a multi-MB JSONL line per request. Model (resolver
// output) is truncated too as defense-in-depth. 64 bytes comfortably fits any
// real model identifier while bounding worst-case record size.
const maxModelFieldBytes = 64

func truncateModelField(s string) string {
	if len(s) <= maxModelFieldBytes {
		return s
	}
	return s[:maxModelFieldBytes]
}

// maxAttemptsRecorded caps Attempts before the int8 cast so a future increase
// to maxAccountRetryAttempts (or an unexpected caller) can never overflow the
// on-disk field. Negative input (should never happen) clamps to 0.
const maxAttemptsRecorded = 127

func clampAttempts(n int) int8 {
	if n > maxAttemptsRecorded {
		n = maxAttemptsRecorded
	} else if n < 0 {
		n = 0
	}
	return int8(n)
}

// statusForErrClass maps a usage.ErrClass value to the "HTTP-ish" status
// recorded on a failure Record. This is independent of the actual status
// written to the client (which stays exactly as before this phase — see the
// "zero behavioral change to existing counters/endpoints" constraint): it
// exists purely so the dashboard can bucket failures meaningfully even
// though the wire response is always a generic 500/503 today.
func statusForErrClass(class string) int16 {
	switch class {
	case usage.ErrClassQuota:
		return 429
	case usage.ErrClassAuth, usage.ErrClassSuspended:
		return 401
	case usage.ErrClassNoAccounts:
		return 503
	case usage.ErrClassBadRequest:
		return 400
	default:
		return 500
	}
}
