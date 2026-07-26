package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OAuth endpoints and client identity, pinned from CLIProxyAPI @ f3e36f19 and
// verified live by the Phase 00 feasibility probe.
const (
	DefaultAuthURL = "https://auth.openai.com/oauth/authorize"
	DefaultTokenURL = "https://auth.openai.com/oauth/token"
	ClientID       = "app_EMoamEEZ73f0CkXaXp7hrann"
	RedirectURI    = "http://localhost:1455/auth/callback"

	scopeAuthorize = "openid email profile offline_access"
	scopeRefresh   = "openid profile email"

	maxTokenResponseBytes = 1 << 20 // cap token endpoint response reads
)

// TokenData is the local result of an exchange/refresh. It intentionally omits the
// ID token: the ID token is parsed for metadata during exchange and then dropped,
// so it can never be persisted.
type TokenData struct {
	AccessToken  string
	RefreshToken string
	AccountID    string
	Email        string
	PlanType     string
	ExpiresAt    int64 // unix seconds
}

// CodexAuth performs the Codex OAuth flow over a caller-supplied HTTP client
// (so proxy/transport settings are controlled externally). AuthURL/TokenURL are
// overridable for tests; they default to the real endpoints.
type CodexAuth struct {
	client   *http.Client
	AuthURL  string
	TokenURL string

	// refreshMu coalesces concurrent refreshes of the same refresh token using a
	// stdlib mutex-map (no external singleflight dependency). The first caller for
	// a token performs the network refresh; concurrent callers for the same token
	// wait and receive the same result.
	refreshMu    sync.Mutex
	refreshCalls map[string]*refreshCall
}

type refreshCall struct {
	done chan struct{}
	data *TokenData
	err  error
}

// New creates a CodexAuth using the given HTTP client. The client should already
// have any outbound proxy applied. A nil client falls back to http.DefaultClient.
func New(client *http.Client) *CodexAuth {
	if client == nil {
		client = http.DefaultClient
	}
	return &CodexAuth{
		client:       client,
		AuthURL:      DefaultAuthURL,
		TokenURL:     DefaultTokenURL,
		refreshCalls: make(map[string]*refreshCall),
	}
}

// GenerateAuthURL builds the authorization URL with PKCE and the pinned Codex
// simplified-flow parameters.
func (a *CodexAuth) GenerateAuthURL(state string, pkce *PKCECodes) (string, error) {
	if pkce == nil {
		return "", fmt.Errorf("codex oauth: PKCE codes required")
	}
	params := url.Values{
		"client_id":                  {ClientID},
		"response_type":              {"code"},
		"redirect_uri":               {RedirectURI},
		"scope":                      {scopeAuthorize},
		"state":                      {state},
		"code_challenge":             {pkce.Challenge},
		"code_challenge_method":      {"S256"},
		"prompt":                     {"login"},
		"id_token_add_organizations": {"true"},
		"codex_cli_simplified_flow":  {"true"},
	}
	return a.AuthURL + "?" + params.Encode(), nil
}

// tokenResponse is the raw token endpoint payload.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

// ExchangeCode exchanges an authorization code for tokens. It requires a non-empty
// access token, refresh token, and (via the ID token) a Codex account ID.
func (a *CodexAuth) ExchangeCode(ctx context.Context, code string, pkce *PKCECodes, now time.Time) (*TokenData, error) {
	if pkce == nil {
		return nil, fmt.Errorf("codex oauth: PKCE codes required for exchange")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {ClientID},
		"code":          {code},
		"redirect_uri":  {RedirectURI},
		"code_verifier": {pkce.Verifier},
	}
	tr, err := a.postToken(ctx, form)
	if err != nil {
		return nil, err
	}
	meta, err := parseAndValidateIDToken(tr.IDToken, ClientID, now)
	if err != nil {
		return nil, err
	}
	if tr.AccessToken == "" || tr.RefreshToken == "" {
		return nil, fmt.Errorf("codex oauth: exchange missing access or refresh token")
	}
	return &TokenData{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		AccountID:    meta.AccountID,
		Email:        meta.Email,
		PlanType:     meta.PlanType,
		ExpiresAt:    now.Add(time.Duration(tr.ExpiresIn) * time.Second).Unix(),
	}, nil
}

// Refresh renews tokens using a refresh token. Concurrent refreshes of the same
// token are coalesced into a single upstream request; all waiters receive the
// same rotated result before any of them returns, so no waiter reuses the old
// token after rotation.
func (a *CodexAuth) Refresh(ctx context.Context, refreshToken string, now time.Time) (*TokenData, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, fmt.Errorf("codex oauth: refresh token required")
	}

	a.refreshMu.Lock()
	if call, ok := a.refreshCalls[refreshToken]; ok {
		a.refreshMu.Unlock()
		<-call.done
		return call.data, call.err
	}
	call := &refreshCall{done: make(chan struct{})}
	a.refreshCalls[refreshToken] = call
	a.refreshMu.Unlock()

	call.data, call.err = a.doRefresh(ctx, refreshToken, now)
	close(call.done)

	a.refreshMu.Lock()
	delete(a.refreshCalls, refreshToken)
	a.refreshMu.Unlock()

	return call.data, call.err
}

func (a *CodexAuth) doRefresh(ctx context.Context, refreshToken string, now time.Time) (*TokenData, error) {
	form := url.Values{
		"client_id":     {ClientID},
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"scope":         {scopeRefresh},
	}
	tr, err := a.postToken(ctx, form)
	if err != nil {
		return nil, err
	}
	if tr.AccessToken == "" {
		return nil, fmt.Errorf("codex oauth: refresh returned no access token")
	}
	// A rotated refresh token may be returned; fall back to the old one if not.
	newRefresh := tr.RefreshToken
	if newRefresh == "" {
		newRefresh = refreshToken
	}
	td := &TokenData{
		AccessToken:  tr.AccessToken,
		RefreshToken: newRefresh,
		ExpiresAt:    now.Add(time.Duration(tr.ExpiresIn) * time.Second).Unix(),
	}
	// The refresh response usually includes a fresh ID token; extract metadata if so.
	if tr.IDToken != "" {
		if meta, err := parseAndValidateIDToken(tr.IDToken, ClientID, now); err == nil {
			td.AccountID = meta.AccountID
			td.Email = meta.Email
			td.PlanType = meta.PlanType
		}
	}
	return td, nil
}

// postToken performs the form POST and parses the token response, capping the
// read size and redacting the body from error messages.
func (a *CodexAuth) postToken(ctx context.Context, form url.Values) (*tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("codex oauth: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("codex oauth: token request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("codex oauth: read token response: %w", err)
	}

	var tr tokenResponse
	_ = json.Unmarshal(body, &tr)

	if resp.StatusCode != http.StatusOK {
		// Surface only the error code, never the raw body (may carry tokens).
		if tr.Error != "" {
			return nil, fmt.Errorf("codex oauth: token endpoint status %d: %s", resp.StatusCode, tr.Error)
		}
		return nil, fmt.Errorf("codex oauth: token endpoint status %d", resp.StatusCode)
	}
	return &tr, nil
}

// IsRefreshTokenReused reports whether an error indicates the refresh token was
// already rotated/consumed upstream (non-retryable).
func IsRefreshTokenReused(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "refresh_token_reused")
}
