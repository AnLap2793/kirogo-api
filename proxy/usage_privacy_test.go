package proxy

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kiro-go/config"
)

// usagePrivacySecretMarker is a unique, unmistakable token seeded into every
// prompt/response text path exercised by TestUsageNeverPersistsOrExposesPromptContent.
// If this string ever surfaces in the raw JSONL log or in any admin usage API
// response, metadata-only storage has been silently broken by a future change.
const usagePrivacySecretMarker = "PRIVACY-CANARY-8f6c2e1a9d4b"

// TestUsageNeverPersistsOrExposesPromptContent is the enforcement mechanism
// for the plan's "metadata only, no prompt/response content, ever" guarantee.
// It fires a real request (through the same wiring harness as
// usage_wiring_test.go) whose user prompt AND upstream response both contain a
// unique marker string, then asserts the marker appears nowhere in: the raw
// JSONL file on disk, or any of the 4 admin usage API JSON responses
// (summary/timeseries/breakdown/requests). This must fail loudly the moment
// any future change adds content to usage.Record.
func TestUsageNeverPersistsOrExposesPromptContent(t *testing.T) {
	h, rec, usageDir := setupWiringTestHandler(t, usagePrivacySecretMarker+" upstream reply body")
	config.SetPassword("s3cret")

	body := `{"model":"claude-sonnet-4.5","max_tokens":1024,"messages":[{"role":"user","content":"` +
		usagePrivacySecretMarker + ` please respond"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.handleClaudeMessages(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	// Sanity: the marker really did flow through the client-facing response,
	// so a later "it's not in the store" assertion isn't vacuously true
	// because the request itself never carried the marker anywhere.
	if !strings.Contains(w.Body.String(), usagePrivacySecretMarker) {
		t.Fatalf("expected client response to contain the marker (sanity check), body=%s", w.Body.String())
	}

	records := flushAndReadUsageRecords(t, rec, usageDir)
	if len(records) != 1 {
		t.Fatalf("expected exactly 1 usage record, got %d", len(records))
	}

	// 1. Raw JSONL on disk must never contain the marker.
	rawBytes := readUsageDirRaw(t, usageDir)
	if strings.Contains(rawBytes, usagePrivacySecretMarker) {
		t.Fatalf("PRIVACY VIOLATION: raw JSONL log contains prompt/response content:\n%s", rawBytes)
	}

	// 2. None of the 4 admin usage endpoints may ever echo the marker back.
	for _, path := range []string{
		"/admin/api/usage/summary",
		"/admin/api/usage/timeseries",
		"/admin/api/usage/breakdown",
		"/admin/api/usage/requests",
	} {
		resp := doUsageRequest(h, path, "s3cret")
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d body=%s", path, resp.Code, resp.Body.String())
		}
		if strings.Contains(resp.Body.String(), usagePrivacySecretMarker) {
			t.Fatalf("PRIVACY VIOLATION: %s response contains prompt/response content:\n%s", path, resp.Body.String())
		}
	}
}

// readUsageDirRaw concatenates the raw bytes of every requests-*.jsonl file
// under dir into one string, for a single grep-style substring check across
// the whole on-disk log. Deliberately reads bytes rather than decoding into
// usage.Record, so a future change that adds an extra JSON field (which a
// struct-based decode would silently drop) can't hide content from this check.
func readUsageDirRaw(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read usage dir: %v", err)
	}
	var b strings.Builder
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "requests-") || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		b.Write(data)
	}
	return b.String()
}
