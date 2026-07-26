package proxy

import (
	"context"
	"fmt"

	"kiro-go/config"
)

// RequestFormat identifies which public API shape a request arrived in. The
// original representation is preserved so each backend can read the form it
// understands without a lossy round-trip through a normalized format.
type RequestFormat string

const (
	FormatClaude          RequestFormat = "claude"           // POST /v1/messages
	FormatChatCompletions RequestFormat = "chat_completions" // POST /v1/chat/completions
	FormatResponses       RequestFormat = "responses"        // POST /v1/responses
)

// BackendRequest is the envelope passed from the handler to a backend. It keeps
// the source request intact plus any already-computed derivations, so a backend
// picks the representation it needs:
//   - Kiro reads Kiro (the translated KiroPayload).
//   - Codex reads the typed source request / Raw and builds its own payload.
//
// It is intentionally not a normalized provider-agnostic format; KiroPayload is
// Kiro's payload, not a shared IR.
type BackendRequest struct {
	Source RequestFormat // which public endpoint produced this request
	Raw    []byte        // original request bytes, never mutated

	// Exactly one typed request is populated, matching Source.
	Claude    *ClaudeRequest
	Chat      *OpenAIRequest
	Responses *ResponsesRequest

	// ExpandedChat holds the locally-expanded conversation history for
	// /v1/responses (server-side chained turns), when applicable.
	ExpandedChat *OpenAIRequest

	// Kiro is the translated Kiro payload. Populated for the Kiro backend.
	Kiro *KiroPayload

	ClientModel string // canonical model for the owning backend (alias/prefix resolved)
	Thinking    bool   // whether thinking/reasoning is enabled for this request
	SessionKey  string // stable session scope for reasoning replay (Phase 05); empty = none
	Backend     string // resolved owning backend (config.BackendKiro / BackendCodex)
}

// TokenResult carries the outcome of a credential refresh. Named fields (not a
// tuple) so adding a field never silently shifts positional callers. ProfileArn
// is retained to preserve Kiro's refresh behavior, which rotates the profile ARN.
type TokenResult struct {
	AccessToken  string
	RefreshToken string
	AccountID    string
	Email        string
	ProfileArn   string
	ExpiresAt    int64
}

// BackendModel describes a single model advertised by a backend's catalog. It is
// backend-neutral; the Kiro-specific wire shape lives in ModelInfo (kiro_api.go).
type BackendModel struct {
	ID      string // canonical model id as the backend expects it (no client prefix)
	Object  string // "model"
	OwnedBy string // owning backend/label
}

// BackendKind identifies a concrete backend implementation.
type BackendKind string

const (
	KindKiro  BackendKind = config.BackendKiro
	KindCodex BackendKind = config.BackendCodex
)

// Backend is the upstream abstraction shared by Kiro and Codex. Each method takes
// a context so calls, catalog listing, and refresh are cancelable and honor
// request deadlines.
type Backend interface {
	Kind() BackendKind
	Call(ctx context.Context, account *config.Account, req *BackendRequest, callback *KiroStreamCallback) error
	ListModels(ctx context.Context, account *config.Account) ([]BackendModel, error)
	Refresh(ctx context.Context, account *config.Account) (TokenResult, error)
}

// isKiroAccount reports whether an account is served by the Kiro (AWS) backend and
// is therefore eligible for AWS-only operations: OIDC token refresh, usage/overage
// sync, profile-ARN resolution, and Kiro-format export. Codex accounts must be
// skipped by every one of those paths — they refresh on demand and expose no AWS
// usage. An empty backend normalizes to Kiro, so legacy accounts are unaffected.
func isKiroAccount(a *config.Account) bool {
	return a != nil && a.EffectiveBackend() == config.BackendKiro
}

// ResolveBackend returns the Backend implementation for an account. Backend
// resolution is authoritative: the account's Backend field decides the upstream.
// Unknown values are rejected rather than silently falling back, so a
// misconfigured account fails loudly instead of routing to the wrong upstream.
//
// Codex is registered in Phase 04; until then it resolves to an explicit error.
func ResolveBackend(account *config.Account) (Backend, error) {
	if account == nil {
		return nil, fmt.Errorf("resolve backend: nil account")
	}
	switch account.EffectiveBackend() {
	case config.BackendKiro:
		return kiroBackendSingleton, nil
	case config.BackendCodex:
		return codexBackendSingleton, nil
	default:
		// EffectiveBackend never returns an unknown value for a validated
		// account, but guard anyway so cold-start config drift fails closed.
		return nil, fmt.Errorf("unknown backend %q for account %s", account.Backend, account.ID)
	}
}
