package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kiro-go/config"
)

// ensureCodexTestConfig initializes an isolated config so ResolveAccountProxyURL /
// UpdateAccountToken do not dereference a nil global config during backend tests.
func ensureCodexTestConfig(t *testing.T) {
	t.Helper()
	if err := config.Init(filepath.Join(t.TempDir(), "config.json")); err != nil {
		t.Fatalf("config.Init: %v", err)
	}
}

// fakeCodexServer returns an httptest server that serves the given SSE body for
// /responses and asserts the pinned headers were sent.
func fakeCodexServer(t *testing.T, sseBody string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-access" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("Chatgpt-Account-Id"); got != "acct_1" {
			t.Errorf("Chatgpt-Account-Id = %q", got)
		}
		if got := r.Header.Get("Originator"); got != codexOriginator {
			t.Errorf("Originator = %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sseBody))
	}))
}

func codexTestAccount() *config.Account {
	return &config.Account{
		ID:             "c1",
		Backend:        config.BackendCodex,
		AccessToken:    "test-access",
		RefreshToken:   "test-refresh",
		CodexAccountID: "acct_1",
		ExpiresAt:      time.Now().Add(time.Hour).Unix(), // fresh: no refresh
	}
}

func TestCodexBackendCallStreamsText(t *testing.T) {
	ensureCodexTestConfig(t)
	body := sse(
		`{"type":"response.output_text.delta","delta":"Hello"}`,
		`{"type":"response.output_text.delta","delta":" Codex"}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":4,"output_tokens":2}}}`,
	)
	srv := fakeCodexServer(t, body)
	defer srv.Close()

	b := &CodexBackend{baseURL: srv.URL}
	var got strings.Builder
	var inTok, outTok int
	cb := &KiroStreamCallback{
		OnText:     func(text string, thinking bool) { if !thinking { got.WriteString(text) } },
		OnComplete: func(in, out int) { inTok, outTok = in, out },
	}
	req := &BackendRequest{
		Source:      FormatChatCompletions,
		ClientModel: "gpt-5.5",
		Chat:        &OpenAIRequest{Model: "gpt-5.5", Messages: []OpenAIMessage{{Role: "user", Content: "hi"}}},
	}
	if err := b.Call(context.Background(), codexTestAccount(), req, cb); err != nil {
		t.Fatal(err)
	}
	if got.String() != "Hello Codex" {
		t.Errorf("text = %q", got.String())
	}
	if inTok != 4 || outTok != 2 {
		t.Errorf("usage = %d/%d, want 4/2", inTok, outTok)
	}
}

func TestCodexBackendCallToolUse(t *testing.T) {
	ensureCodexTestConfig(t)
	body := sse(
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"call_9","name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":8,"output_tokens":1}}}`,
	)
	srv := fakeCodexServer(t, body)
	defer srv.Close()

	b := &CodexBackend{baseURL: srv.URL}
	var toolName, toolID string
	var toolInput map[string]interface{}
	cb := &KiroStreamCallback{
		OnToolUse: func(tu KiroToolUse) { toolName, toolID, toolInput = tu.Name, tu.ToolUseID, tu.Input },
	}
	req := &BackendRequest{
		Source:      FormatChatCompletions,
		ClientModel: "gpt-5.5",
		Chat: &OpenAIRequest{Model: "gpt-5.5", Messages: []OpenAIMessage{{Role: "user", Content: "weather?"}},
			Tools: []OpenAITool{{Type: "function"}}},
	}
	if err := b.Call(context.Background(), codexTestAccount(), req, cb); err != nil {
		t.Fatal(err)
	}
	if toolName != "get_weather" || toolID != "call_9" {
		t.Errorf("tool = %s/%s", toolName, toolID)
	}
	if toolInput["city"] != "Paris" {
		t.Errorf("tool input = %v", toolInput)
	}
}

func TestCodexBackendCallAuthErrorMapped(t *testing.T) {
	ensureCodexTestConfig(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad token"}}`))
	}))
	defer srv.Close()

	b := &CodexBackend{baseURL: srv.URL}
	req := &BackendRequest{Source: FormatChatCompletions, ClientModel: "gpt-5.5",
		Chat: &OpenAIRequest{Messages: []OpenAIMessage{{Role: "user", Content: "hi"}}}}
	err := b.Call(context.Background(), codexTestAccount(), req, &KiroStreamCallback{})
	if err == nil || !strings.Contains(err.Error(), "auth failed") {
		t.Fatalf("expected auth error, got %v", err)
	}
	if strings.Contains(err.Error(), "bad token") {
		t.Errorf("auth error should not echo body: %v", err)
	}
}

func TestCodexBackendIncompleteNotSuccess(t *testing.T) {
	ensureCodexTestConfig(t)
	body := sse(
		`{"type":"response.output_text.delta","delta":"partial"}`,
		`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":3,"output_tokens":5}}}`,
	)
	srv := fakeCodexServer(t, body)
	defer srv.Close()

	b := &CodexBackend{baseURL: srv.URL}
	completeCalled := false
	var inTok, outTok int
	cb := &KiroStreamCallback{
		OnComplete: func(in, out int) { completeCalled = true; inTok, outTok = in, out },
	}
	req := &BackendRequest{Source: FormatChatCompletions, ClientModel: "gpt-5.5",
		Chat: &OpenAIRequest{Messages: []OpenAIMessage{{Role: "user", Content: "hi"}}}}
	// Incomplete is a valid terminal (no error) — usage is still reported.
	if err := b.Call(context.Background(), codexTestAccount(), req, cb); err != nil {
		t.Fatalf("incomplete should not error: %v", err)
	}
	if !completeCalled || inTok != 3 || outTok != 5 {
		t.Errorf("usage on incomplete = %d/%d called=%v", inTok, outTok, completeCalled)
	}
}

func TestCodexBackendListModels(t *testing.T) {
	b := &CodexBackend{baseURL: codexDefaultBaseURL}
	models, err := b.ListModels(context.Background(), codexTestAccount())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) == 0 {
		t.Fatal("expected non-empty codex catalog")
	}
	found := false
	for _, m := range models {
		if m.ID == "gpt-5.5" && m.OwnedBy == config.BackendCodex {
			found = true
		}
	}
	if !found {
		t.Error("gpt-5.5 not in codex catalog")
	}
}
