package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// makeIDToken builds an unsigned JWT with the given claims for test use.
func makeIDToken(t *testing.T, iss, aud, accountID, email string, exp int64) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	claims := map[string]any{
		"iss":   iss,
		"aud":   aud,
		"exp":   exp,
		"email": email,
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": accountID,
			"chatgpt_plan_type":  "free",
		},
	}
	b, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(b)
	return header + "." + payload + ".sig"
}

func TestGeneratePKCE(t *testing.T) {
	p, err := GeneratePKCE()
	if err != nil {
		t.Fatal(err)
	}
	if p.Verifier == "" || p.Challenge == "" {
		t.Fatal("empty pkce codes")
	}
	if p.Verifier == p.Challenge {
		t.Fatal("challenge should differ from verifier")
	}
	// Two generations differ.
	p2, _ := GeneratePKCE()
	if p.Verifier == p2.Verifier {
		t.Fatal("verifier should be random per call")
	}
}

func TestGenerateAuthURL(t *testing.T) {
	a := New(nil)
	p, _ := GeneratePKCE()
	u, err := a.GenerateAuthURL("state123", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"client_id=" + ClientID,
		"code_challenge_method=S256",
		"codex_cli_simplified_flow=true",
		"state=state123",
		"response_type=code",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("auth URL missing %q: %s", want, u)
		}
	}
}

func TestExchangeCodeSuccess(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	idToken := makeIDToken(t, issuer, ClientID, "acct_123", "u@example.com", now.Add(time.Hour).Unix())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.FormValue("grant_type") != "authorization_code" {
			t.Errorf("unexpected grant_type %q", r.FormValue("grant_type"))
		}
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at_1", "refresh_token": "rt_1", "id_token": idToken, "expires_in": 3600,
		})
	}))
	defer srv.Close()

	a := New(srv.Client())
	a.TokenURL = srv.URL
	td, err := a.ExchangeCode(context.Background(), "code_1", &PKCECodes{Verifier: "v", Challenge: "c"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if td.AccessToken != "at_1" || td.RefreshToken != "rt_1" || td.AccountID != "acct_123" {
		t.Errorf("unexpected token data: %+v", td)
	}
	if td.ExpiresAt != now.Add(time.Hour).Unix() {
		t.Errorf("unexpected expiry %d", td.ExpiresAt)
	}
}

func TestExchangeCodeRejectsBadIssuer(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	idToken := makeIDToken(t, "https://evil.example", ClientID, "acct_1", "u@x.com", now.Add(time.Hour).Unix())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "refresh_token": "rt", "id_token": idToken, "expires_in": 3600})
	}))
	defer srv.Close()

	a := New(srv.Client())
	a.TokenURL = srv.URL
	if _, err := a.ExchangeCode(context.Background(), "c", &PKCECodes{Verifier: "v"}, now); err == nil {
		t.Fatal("expected issuer validation to reject token")
	}
}

func TestExchangeCodeRejectsWrongAudience(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	idToken := makeIDToken(t, issuer, "some_other_client", "acct_1", "u@x.com", now.Add(time.Hour).Unix())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "refresh_token": "rt", "id_token": idToken, "expires_in": 3600})
	}))
	defer srv.Close()

	a := New(srv.Client())
	a.TokenURL = srv.URL
	if _, err := a.ExchangeCode(context.Background(), "c", &PKCECodes{Verifier: "v"}, now); err == nil {
		t.Fatal("expected audience validation to reject token")
	}
}

func TestExchangeCodeErrorStatusRedactsBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant", "error_description": "secret-code-leak"})
	}))
	defer srv.Close()

	a := New(srv.Client())
	a.TokenURL = srv.URL
	_, err := a.ExchangeCode(context.Background(), "c", &PKCECodes{Verifier: "v"}, time.Now())
	if err == nil {
		t.Fatal("expected error on non-200")
	}
	if strings.Contains(err.Error(), "secret-code-leak") {
		t.Errorf("error should not leak response body: %v", err)
	}
}

func TestRefreshRotatesToken(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.FormValue("grant_type") != "refresh_token" {
			t.Errorf("unexpected grant_type %q", r.FormValue("grant_type"))
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at_new", "refresh_token": "rt_new", "expires_in": 3600})
	}))
	defer srv.Close()

	a := New(srv.Client())
	a.TokenURL = srv.URL
	td, err := a.Refresh(context.Background(), "rt_old", now)
	if err != nil {
		t.Fatal(err)
	}
	if td.AccessToken != "at_new" || td.RefreshToken != "rt_new" {
		t.Errorf("unexpected refresh result: %+v", td)
	}
}

func TestRefreshFallsBackToOldRefreshToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at_new", "expires_in": 3600}) // no new refresh
	}))
	defer srv.Close()
	a := New(srv.Client())
	a.TokenURL = srv.URL
	td, err := a.Refresh(context.Background(), "rt_keep", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if td.RefreshToken != "rt_keep" {
		t.Errorf("expected old refresh token retained, got %q", td.RefreshToken)
	}
}

func TestRefreshCoalescesConcurrent(t *testing.T) {
	var hits int32
	var mu sync.Mutex
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		<-release // hold the single in-flight request open until all callers are waiting
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "refresh_token": "rt2", "expires_in": 3600})
	}))
	defer srv.Close()

	a := New(srv.Client())
	a.TokenURL = srv.URL

	const n = 8
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			_, _ = a.Refresh(context.Background(), "same_rt", time.Now())
		}()
	}
	// Give goroutines time to coalesce onto the single call, then release.
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if hits != 1 {
		t.Fatalf("expected exactly 1 upstream refresh (coalesced), got %d", hits)
	}
}
