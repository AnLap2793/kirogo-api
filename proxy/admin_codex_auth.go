package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"kiro-go/auth"
	"kiro-go/auth/codex"
	"kiro-go/config"
	"kiro-go/logger"
)

// codexAuthMaxBody bounds admin Codex auth request bodies.
const codexAuthMaxBody = 64 * 1024

// newCodexAuthClient builds the Codex OAuth client for the admin auth handlers.
// It is a package var so tests can point the token endpoint at an httptest server.
var newCodexAuthClient = func() *codex.CodexAuth {
	return codex.New(GetClientForProxy(config.GetProxyURL()))
}

// apiStartCodexAuth begins a headless-safe Codex OAuth login. It returns the
// authorization URL to open in a browser plus an opaque session id that the
// client echoes back to /complete. The PKCE verifier and CSRF state stay
// server-side in the bounded one-time session store.
//
// POST /admin/api/auth/codex/start
func (h *Handler) apiStartCodexAuth(w http.ResponseWriter, r *http.Request) {
	sessionID, state, pkce, err := h.codexSessions.Create()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "failed to create login session"})
		return
	}
	authURL, err := newCodexAuthClient().GenerateAuthURL(state, pkce)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "failed to build auth url"})
		return
	}
	json.NewEncoder(w).Encode(map[string]string{
		"sessionId": sessionID,
		"authUrl":   authURL,
	})
}

// apiCompleteCodexAuth finishes a Codex login. It accepts either a full callback
// URL or an explicit {code,state}; a bare code is rejected. The state is verified
// and consumed exactly once, the code is exchanged for tokens, and a Codex account
// is created atomically with its model list seeded so the pool can route to it.
//
// POST /admin/api/auth/codex/complete
func (h *Handler) apiCompleteCodexAuth(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, codexAuthMaxBody))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "failed to read body"})
		return
	}
	var req struct {
		SessionID   string `json:"sessionId"`
		CallbackURL string `json:"callbackUrl"`
		Code        string `json:"code"`
		State       string `json:"state"`
		Nickname    string `json:"nickname"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "invalid JSON"})
		return
	}
	if strings.TrimSpace(req.SessionID) == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "sessionId is required"})
		return
	}

	code, state, err := codexExtractCodeState(req.CallbackURL, req.Code, req.State)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	// Verify + consume the session's state exactly once, recovering the PKCE verifier.
	pkce, err := h.codexSessions.Consume(req.SessionID, state)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	td, err := newCodexAuthClient().ExchangeCode(ctx, code, pkce, time.Now())
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "token exchange failed"})
		return
	}

	account := config.Account{
		ID:             auth.GenerateAccountID(),
		Email:          td.Email,
		Nickname:       strings.TrimSpace(req.Nickname),
		Backend:        config.BackendCodex,
		AuthMethod:     config.AuthMethodCodexOAuth,
		Provider:       "ChatGPT",
		AccessToken:    td.AccessToken,
		RefreshToken:   td.RefreshToken,
		CodexAccountID: td.AccountID,
		ExpiresAt:      td.ExpiresAt,
		Enabled:        true,
	}
	if account.SubscriptionType == "" && td.PlanType != "" {
		account.SubscriptionType = strings.ToUpper(td.PlanType)
	}
	if err := config.AddAccount(account); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	// Seed the Codex model list so pool routing can select this account (Codex
	// accounts do not fetch models via the AWS ListAvailableModels path).
	h.pool.Reload()
	h.pool.SetModelList(account.ID, codexCatalogIDs())

	logger.Infof("[Codex] added account %s (email redacted)", account.ID)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"id":      account.ID,
		"backend": config.BackendCodex,
	})
}

// codexExtractCodeState resolves the authorization code and state from either a
// full callback URL or explicit fields. A code without a state is rejected: the
// state is required to bind the callback to the pending session (CSRF).
func codexExtractCodeState(callbackURL, code, state string) (string, string, error) {
	callbackURL = strings.TrimSpace(callbackURL)
	if callbackURL != "" {
		u, err := url.Parse(callbackURL)
		if err != nil {
			return "", "", fmt.Errorf("invalid callback URL")
		}
		q := u.Query()
		if e := q.Get("error"); e != "" {
			return "", "", fmt.Errorf("authorization error: %s", e)
		}
		code, state = q.Get("code"), q.Get("state")
	}
	code = strings.TrimSpace(code)
	state = strings.TrimSpace(state)
	if code == "" {
		return "", "", fmt.Errorf("missing authorization code")
	}
	if state == "" {
		return "", "", fmt.Errorf("missing state (a bare code is not accepted)")
	}
	return code, state, nil
}
