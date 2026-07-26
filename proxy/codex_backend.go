package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"kiro-go/auth/codex"
	"kiro-go/config"
	"kiro-go/logger"
)

// Codex upstream constants, pinned from CLIProxyAPI @ f3e36f19 and verified by the
// Phase 00 probe.
const (
	codexDefaultBaseURL = "https://chatgpt.com/backend-api/codex"
	codexUserAgent      = "codex-tui/0.135.0 (Mac OS 26.5.0; arm64) iTerm.app/3.6.10 (codex-tui; 0.135.0)"
	codexOriginator     = "codex-tui"

	codexMaxErrorBodyBytes    = 8 * 1024
	codexTokenRefreshSkewSecs = 300 // refresh on demand when <5 min to expiry
)

// CodexBackend calls the internal ChatGPT Codex Responses API and adapts its SSE
// stream to the neutral KiroStreamCallback. It is stateless aside from the base
// URL (overridable for tests).
type CodexBackend struct {
	baseURL string
}

var codexBackendSingleton = &CodexBackend{baseURL: codexDefaultBaseURL}

// Kind identifies this backend as Codex.
func (b *CodexBackend) Kind() BackendKind { return KindCodex }

// authClientFor builds a CodexAuth bound to the account's effective proxy.
func (b *CodexBackend) authClientFor(account *config.Account) *codex.CodexAuth {
	return codex.New(GetClientForProxy(ResolveAccountProxyURL(account)))
}

// Refresh renews the account's Codex credentials via OAuth and adapts the result
// to the neutral TokenResult.
func (b *CodexBackend) Refresh(ctx context.Context, account *config.Account) (TokenResult, error) {
	td, err := b.authClientFor(account).Refresh(ctx, account.RefreshToken, time.Now())
	if err != nil {
		return TokenResult{}, err
	}
	res := TokenResult{
		AccessToken:  td.AccessToken,
		RefreshToken: td.RefreshToken,
		AccountID:    td.AccountID,
		Email:        td.Email,
		ExpiresAt:    td.ExpiresAt,
	}
	return res, nil
}

// ensureValidCodexToken refreshes the account's access token on demand when it is
// missing or close to expiry, persisting the rotated credentials. Codex accounts
// are not part of the Kiro background refresh batch, so refresh happens here.
func (b *CodexBackend) ensureValidCodexToken(ctx context.Context, account *config.Account) error {
	if account.AccessToken != "" && account.ExpiresAt > 0 &&
		time.Now().Unix() < account.ExpiresAt-codexTokenRefreshSkewSecs {
		return nil
	}
	res, err := b.Refresh(ctx, account)
	if err != nil {
		return fmt.Errorf("codex token refresh: %w", err)
	}
	account.AccessToken = res.AccessToken
	if res.RefreshToken != "" {
		account.RefreshToken = res.RefreshToken
	}
	account.ExpiresAt = res.ExpiresAt
	// Persist rotated credentials atomically, then sync the pool copy.
	if err := config.UpdateAccountToken(account.ID, account.AccessToken, account.RefreshToken, account.ExpiresAt); err != nil {
		logger.Warnf("[Codex] persist refreshed token failed for %s: %v", account.ID, err)
	}
	return nil
}

// ListModels returns the static Codex catalog. Codex does not expose a per-account
// list endpoint we use; the catalog is registered at startup.
func (b *CodexBackend) ListModels(ctx context.Context, account *config.Account) ([]BackendModel, error) {
	ids := codexCatalogIDs()
	models := make([]BackendModel, 0, len(ids))
	for _, id := range ids {
		models = append(models, BackendModel{ID: id, Object: "model", OwnedBy: config.BackendCodex})
	}
	return models, nil
}

// Call builds the Codex Responses request, sends it, and drives the SSE stream
// into the callback.
func (b *CodexBackend) Call(ctx context.Context, account *config.Account, req *BackendRequest, callback *KiroStreamCallback) error {
	if err := b.ensureValidCodexToken(ctx, account); err != nil {
		return err
	}

	msgs, tools, err := backendRequestToOpenAI(req)
	if err != nil {
		return err
	}
	body, err := buildCodexPayload(msgs, codexPayloadOptions{
		Model:           req.ClientModel,
		Thinking:        req.Thinking,
		ReasoningEffort: codexReasoningEffort(req.Thinking),
		Tools:           tools,
		PriorInputItems: codexReplayItems(account, req),
	})
	if err != nil {
		return fmt.Errorf("codex payload: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(b.baseURL, "/")+"/responses", bytes.NewReader(body))
	if err != nil {
		return err
	}
	applyCodexRequestHeaders(httpReq, account.AccessToken, account.CodexAccountID)

	resp, err := GetClientForProxy(ResolveAccountProxyURL(account)).Do(httpReq)
	if err != nil {
		return fmt.Errorf("codex request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return codexHTTPError(resp)
	}

	sink := newCodexCallbackSink(account, req, callback)
	term, err := parseCodexSSE(resp.Body, sink)
	if err != nil {
		// An invalid/expired signed reasoning item means the replayed scope is
		// stale: drop it so the next turn starts fresh instead of resending it.
		if isCodexInvalidReasoningErr(err) {
			if lookupScope, _ := codexReplayScopes(account, req); lookupScope != "" {
				codexReplay.evict(lookupScope)
			}
		}
		if callback != nil && callback.OnError != nil {
			callback.OnError(err)
		}
		return err
	}
	// Incomplete is a valid terminal but not a success: surface details without
	// calling the completion-success path, and never cache it for replay.
	if term.Status == "completed" {
		sink.onCompleted(term)
	} else {
		sink.onIncomplete(term)
	}
	if callback != nil && callback.OnComplete != nil {
		callback.OnComplete(term.InputTokens, term.OutputTokens)
	}
	return nil
}

// applyCodexRequestHeaders sets the pinned Codex request headers.
func applyCodexRequestHeaders(r *http.Request, accessToken, accountID string) {
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+accessToken)
	r.Header.Set("Accept", "text/event-stream")
	r.Header.Set("Connection", "Keep-Alive")
	r.Header.Set("User-Agent", codexUserAgent)
	r.Header.Set("Originator", codexOriginator)
	if accountID != "" {
		r.Header.Set("Chatgpt-Account-Id", accountID)
	}
}

// codexHTTPError maps a non-200 response to a typed error, distinguishing auth
// failures and rate/quota limits, without logging the token or full body.
func codexHTTPError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, codexMaxErrorBodyBytes))
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > 300 {
		snippet = snippet[:300]
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("codex auth failed (HTTP %d)", resp.StatusCode)
	case http.StatusTooManyRequests:
		return fmt.Errorf("codex rate/quota limit (HTTP 429): %s", snippet)
	default:
		return fmt.Errorf("codex upstream HTTP %d: %s", resp.StatusCode, snippet)
	}
}

// codexReasoningEffort maps the thinking flag to a Codex reasoning effort. When
// thinking is off, no reasoning params are emitted (default effort applies).
func codexReasoningEffort(thinking bool) string {
	if thinking {
		return "high"
	}
	return ""
}

// backendRequestToOpenAI normalizes the source request into OpenAI messages plus
// tool definitions for payload construction.
func backendRequestToOpenAI(req *BackendRequest) ([]OpenAIMessage, []OpenAITool, error) {
	switch req.Source {
	case FormatChatCompletions:
		if req.Chat == nil {
			return nil, nil, fmt.Errorf("codex: chat request missing")
		}
		return req.Chat.Messages, req.Chat.Tools, nil
	case FormatResponses:
		if req.ExpandedChat != nil {
			return req.ExpandedChat.Messages, req.ExpandedChat.Tools, nil
		}
		if req.Responses == nil {
			return nil, nil, fmt.Errorf("codex: responses request missing")
		}
		msgs, err := parseResponsesInput(req.Responses.Input)
		if err != nil {
			return nil, nil, err
		}
		return msgs, req.Responses.Tools, nil
	case FormatClaude:
		if req.Claude == nil {
			return nil, nil, fmt.Errorf("codex: claude request missing")
		}
		return claudeToOpenAIMessages(req.Claude)
	default:
		return nil, nil, fmt.Errorf("codex: unsupported source format %q", req.Source)
	}
}

// RegisterCodexBackend wires the Codex backend into resolution and loads its model
// catalog for ownership routing. Call once at startup.
func RegisterCodexBackend() {
	registerCodexModels(codexCatalogIDs())
}
