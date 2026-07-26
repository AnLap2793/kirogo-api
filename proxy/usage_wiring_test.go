package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kiro-go/config"
	accountpool "kiro-go/pool"
	"kiro-go/usage"
)

// fakeKiroRoundTripper implements http.RoundTripper and answers every request
// with a single, well-formed AWS Event Stream frame (one assistantResponseEvent
// chunk), regardless of the request's URL/host. It is installed directly into
// kiroHttpStore (bypassing http.Transport's dialer entirely), which makes this
// wiring test's success path independent of CallKiroAPI's region-based host
// selection (kiroServiceHost, introduced in e13bd4e). The older technique used
// by handler_test.go/responses_handler_test.go — swapping kiroEndpoints[].URL
// to point at an httptest.Server — no longer works because CallKiroAPI builds
// the request URL from kiroServiceHost(name, account.EffectiveApiRegion())
// and never reads ep.URL for the host; that pre-existing regression is
// documented as a known baseline failure in this phase's report and is out of
// scope to fix here. Driving the request through a RoundTripper (rather than a
// real listener) sidesteps the bug without touching handler.go/kiro.go.
type fakeKiroRoundTripper struct {
	t       *testing.T
	content string
}

func (f *fakeKiroRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	frame := awsEventStreamFrame(f.t, "assistantResponseEvent", map[string]interface{}{
		"content": f.content,
	})
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Body:       io.NopCloser(bytes.NewReader(frame)),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

// setupWiringTestHandler wires a real (non-mock) Handler end to end: one
// enabled account, preferred endpoint "kiro" with fallback disabled (so
// exactly one CallKiroAPI attempt happens per request), a real usage.Recorder
// backed by t.TempDir(), and kiroHttpStore replaced by fakeKiroRoundTripper so
// every upstream call succeeds in-process without any real network I/O. The
// returned usageDir is where JSONL records land; callers must rec.Close(ctx)
// before reading it (Close synchronously drains the writer goroutine).
func setupWiringTestHandler(t *testing.T, responseContent string) (h *Handler, rec *usage.Recorder, usageDir string) {
	t.Helper()
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	if err := config.Init(cfgFile); err != nil {
		t.Fatalf("config.Init: %v", err)
	}
	if err := config.AddAccount(config.Account{
		ID:          "wiring-account",
		Enabled:     true,
		AccessToken: "token-wiring",
		ProfileArn:  "arn:aws:codewhisperer:profile/wiring",
	}); err != nil {
		t.Fatalf("add account: %v", err)
	}
	if err := config.UpdatePreferredEndpoint("kiro"); err != nil {
		t.Fatalf("set preferred endpoint: %v", err)
	}
	if err := config.UpdateEndpointFallback(false); err != nil {
		t.Fatalf("disable endpoint fallback: %v", err)
	}

	oldClient := kiroHttpStore.Load()
	kiroHttpStore.Store(&http.Client{Transport: &fakeKiroRoundTripper{t: t, content: responseContent}})
	t.Cleanup(func() { kiroHttpStore.Store(oldClient) })

	p := accountpool.GetPool()
	p.Reload()

	usageDir = t.TempDir()
	rec = usage.New(usage.Options{Dir: usageDir, Enabled: true, FlushInterval: time.Hour})
	if rec == nil {
		t.Fatal("expected non-nil usage.Recorder")
	}

	h = &Handler{
		pool:        p,
		promptCache: newPromptCacheTracker(defaultPromptCacheTTL),
		usage:       rec,
	}
	return h, rec, usageDir
}

// flushAndReadUsageRecords closes rec (synchronously draining the writer
// goroutine, per Recorder.Close's contract) and then reads every JSONL record
// written under dir's requests-*.jsonl files, in file order.
func flushAndReadUsageRecords(t *testing.T, rec *usage.Recorder, dir string) []usage.Record {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("close recorder: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read usage dir: %v", err)
	}
	var out []usage.Record
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "requests-") || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		for _, line := range bytes.Split(data, []byte("\n")) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			var lineRec usage.Record
			if err := json.Unmarshal(line, &lineRec); err != nil {
				t.Fatalf("unmarshal record line %q: %v", line, err)
			}
			out = append(out, lineRec)
		}
	}
	return out
}

// TestUsageWiringOneRecordPerCompletedRequestAcrossAllSixSites drives one
// request through each of the 3 billable inference endpoints in both stream
// and non-stream mode (the "6 completion sites" referenced by the plan:
// handleClaudeStream/handleClaudeNonStream, handleOpenAIStream/
// handleOpenAINonStream, handleResponsesStream/handleResponsesNonStream) and
// asserts each produces exactly one usage.Record with the expected endpoint/
// stream/status fields. Requests are driven through the real top-level HTTP
// entry points (handleClaudeMessages/handleOpenAIChat/handleOpenAIResponses),
// matching the convention already used by responses_handler_test.go, so the
// full request-parsing -> CallKiroAPI -> usage.Record wiring is exercised, not
// just the low-level success()/failure() builders (already unit-tested in
// usage_meta_test.go).
func TestUsageWiringOneRecordPerCompletedRequestAcrossAllSixSites(t *testing.T) {
	tests := []struct {
		name         string
		path         string
		body         string
		call         func(h *Handler, w http.ResponseWriter, r *http.Request)
		wantEndpoint string
		wantStream   bool
	}{
		{
			name:         "claude non-stream",
			path:         "/v1/messages",
			body:         `{"model":"claude-sonnet-4.5","max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`,
			call:         (*Handler).handleClaudeMessages,
			wantEndpoint: usage.EndpointMessages,
			wantStream:   false,
		},
		{
			name:         "claude stream",
			path:         "/v1/messages",
			body:         `{"model":"claude-sonnet-4.5","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hello"}]}`,
			call:         (*Handler).handleClaudeMessages,
			wantEndpoint: usage.EndpointMessages,
			wantStream:   true,
		},
		{
			name:         "openai non-stream",
			path:         "/v1/chat/completions",
			body:         `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}]}`,
			call:         (*Handler).handleOpenAIChat,
			wantEndpoint: usage.EndpointChat,
			wantStream:   false,
		},
		{
			name:         "openai stream",
			path:         "/v1/chat/completions",
			body:         `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hello"}]}`,
			call:         (*Handler).handleOpenAIChat,
			wantEndpoint: usage.EndpointChat,
			wantStream:   true,
		},
		{
			name:         "responses non-stream",
			path:         "/v1/responses",
			body:         `{"model":"claude-sonnet-4.5","input":"hello","store":false}`,
			call:         (*Handler).handleOpenAIResponses,
			wantEndpoint: usage.EndpointResponses,
			wantStream:   false,
		},
		{
			name:         "responses stream",
			path:         "/v1/responses",
			body:         `{"model":"claude-sonnet-4.5","input":"hello","stream":true,"store":false}`,
			call:         (*Handler).handleOpenAIResponses,
			wantEndpoint: usage.EndpointResponses,
			wantStream:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, rec, usageDir := setupWiringTestHandler(t, "wiring test response for "+tc.name)

			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			tc.call(h, w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("%s: expected 200, got %d body=%s", tc.name, w.Code, w.Body.String())
			}

			records := flushAndReadUsageRecords(t, rec, usageDir)
			if len(records) != 1 {
				t.Fatalf("%s: expected exactly 1 usage record, got %d: %+v", tc.name, len(records), records)
			}
			got := records[0]
			if got.Endpoint != tc.wantEndpoint {
				t.Fatalf("%s: expected endpoint %q, got %q", tc.name, tc.wantEndpoint, got.Endpoint)
			}
			if got.Stream != tc.wantStream {
				t.Fatalf("%s: expected stream=%v, got %v", tc.name, tc.wantStream, got.Stream)
			}
			if got.Status != 200 {
				t.Fatalf("%s: expected status 200, got %d", tc.name, got.Status)
			}
			if got.AccountID != "wiring-account" {
				t.Fatalf("%s: expected AccountID=wiring-account, got %q", tc.name, got.AccountID)
			}
		})
	}
}
