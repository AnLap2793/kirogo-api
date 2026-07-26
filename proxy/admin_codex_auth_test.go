package proxy

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"kiro-go/auth/codex"
	"kiro-go/config"

	accountpool "kiro-go/pool"
)

func newCodexAdminHandler(t *testing.T) *Handler {
	t.Helper()
	if err := config.Init(filepath.Join(t.TempDir(), "config.json")); err != nil {
		t.Fatalf("config.Init: %v", err)
	}
	p := accountpool.GetPool()
	p.Reload()
	return &Handler{pool: p, codexSessions: codex.NewSessionStore(), promptCache: newPromptCacheTracker(defaultPromptCacheTTL)}
}

func TestCodexExtractCodeState(t *testing.T) {
	// Full callback URL.
	code, state, err := codexExtractCodeState("http://localhost:1455/auth/callback?code=abc&state=xyz", "", "")
	if err != nil || code != "abc" || state != "xyz" {
		t.Fatalf("callback parse: code=%q state=%q err=%v", code, state, err)
	}
	// Explicit fields.
	code, state, err = codexExtractCodeState("", "c2", "s2")
	if err != nil || code != "c2" || state != "s2" {
		t.Fatalf("explicit: code=%q state=%q err=%v", code, state, err)
	}
	// Bare code without state is rejected.
	if _, _, err := codexExtractCodeState("", "onlycode", ""); err == nil {
		t.Error("bare code without state must be rejected")
	}
	// Error param in callback.
	if _, _, err := codexExtractCodeState("http://x/cb?error=access_denied", "", ""); err == nil {
		t.Error("callback error param should surface an error")
	}
}

func TestApiStartCodexAuth(t *testing.T) {
	h := newCodexAdminHandler(t)
	rec := httptest.NewRecorder()
	h.apiStartCodexAuth(rec, httptest.NewRequest(http.MethodPost, "/admin/api/auth/codex/start", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct{ SessionID, AuthUrl string }
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.SessionID == "" {
		t.Error("missing sessionId")
	}
	if !strings.Contains(resp.AuthUrl, "auth.openai.com") || !strings.Contains(resp.AuthUrl, "code_challenge") {
		t.Errorf("bad auth url: %s", resp.AuthUrl)
	}
}

func TestApiCompleteCodexAuthRejectsUnknownSession(t *testing.T) {
	h := newCodexAdminHandler(t)
	body := `{"sessionId":"nope","code":"c","state":"s"}`
	rec := httptest.NewRecorder()
	h.apiCompleteCodexAuth(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown session, got %d", rec.Code)
	}
}

func TestApiCompleteCodexAuthRejectsBareCode(t *testing.T) {
	h := newCodexAdminHandler(t)
	// Create a real session first.
	sid, _, _, _ := h.codexSessions.Create()
	body := `{"sessionId":"` + sid + `","code":"onlycode"}` // no state
	rec := httptest.NewRecorder()
	h.apiCompleteCodexAuth(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bare code, got %d body=%s", rec.Code, rec.Body.String())
	}
}

// TestApiCompleteCodexAuthCreatesAccount drives the full happy path against a fake
// token endpoint and asserts a Codex account is created with its model list seeded.
func TestApiCompleteCodexAuthCreatesAccount(t *testing.T) {
	h := newCodexAdminHandler(t)

	idToken := makeAdminIDToken(t, "acct_admin", "admin@example.com")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at_admin", "refresh_token": "rt_admin", "id_token": idToken, "expires_in": 3600,
		})
	}))
	defer srv.Close()

	// Point the admin auth client at the fake token endpoint.
	orig := newCodexAuthClient
	newCodexAuthClient = func() *codex.CodexAuth {
		a := codex.New(srv.Client())
		a.TokenURL = srv.URL
		return a
	}
	defer func() { newCodexAuthClient = orig }()

	// Create a session and consume via a full callback URL carrying the right state.
	sid, state, _, _ := h.codexSessions.Create()
	body, _ := json.Marshal(map[string]string{
		"sessionId":   sid,
		"callbackUrl": "http://localhost:1455/auth/callback?code=authcode&state=" + state,
		"nickname":    "my-codex",
	})
	rec := httptest.NewRecorder()
	h.apiCompleteCodexAuth(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	accounts := config.GetAccounts()
	if len(accounts) != 1 {
		t.Fatalf("expected 1 account created, got %d", len(accounts))
	}
	acc := accounts[0]
	if acc.Backend != config.BackendCodex || acc.AuthMethod != config.AuthMethodCodexOAuth {
		t.Errorf("account not codex: backend=%q authMethod=%q", acc.Backend, acc.AuthMethod)
	}
	if acc.CodexAccountID != "acct_admin" || acc.AccessToken != "at_admin" {
		t.Errorf("account credentials wrong: %+v", acc)
	}
	// Model list seeded so the pool can route to it.
	models := h.pool.GetModelList(acc.ID)
	seeded := false
	for _, m := range models {
		if m == "gpt-5.5" {
			seeded = true
		}
	}
	if !seeded {
		t.Errorf("codex account model list not seeded with catalog: %v", models)
	}
}

func makeAdminIDToken(t *testing.T, accountID, email string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	claims := map[string]any{
		"iss": "https://auth.openai.com",
		"aud": codex.ClientID,
		"exp": 9999999999,
		"email": email,
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": accountID, "chatgpt_plan_type": "plus"},
	}
	b, _ := json.Marshal(claims)
	return header + "." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
}
