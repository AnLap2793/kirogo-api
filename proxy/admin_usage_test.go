package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"kiro-go/config"
	"kiro-go/usage"
)

// newUsageTestHandler wires a real (non-mock) usage.Recorder backed by a
// t.TempDir() into a fresh Handler, and sets the admin password so
// handleAdminAPI's gate can be exercised. mustInitConfig (apikeys_test.go)
// gives config.GetUsageConfig() its default Enabled=true.
func newUsageTestHandler(t *testing.T) (*Handler, *usage.Recorder) {
	t.Helper()
	mustInitConfig(t)
	config.SetPassword("s3cret")

	rec := usage.New(usage.Options{Dir: t.TempDir(), Enabled: true, FlushInterval: time.Hour})
	if rec == nil {
		t.Fatal("expected non-nil recorder")
	}
	return &Handler{usage: rec}, rec
}

// flushUsageRecorder synchronously drains+persists rec (Close blocks until
// the writer goroutine has processed every already-queued Record), so
// subsequent Rollup()/Requests() reads observe every seeded record
// deterministically instead of racing the async writer.
func flushUsageRecorder(t *testing.T, rec *usage.Recorder) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("close recorder: %v", err)
	}
}

func doUsageRequest(h *Handler, path, password string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if password != "" {
		req.Header.Set("X-Admin-Password", password)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeJSON(t *testing.T, body []byte) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("invalid JSON body: %v / %s", err, body)
	}
	return out
}

// --- Auth gate -------------------------------------------------------------

func TestUsageEndpointsRejectMissingAdminPassword(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	flushUsageRecorder(t, rec)

	for _, path := range []string{
		"/admin/api/usage/summary", "/admin/api/usage/timeseries",
		"/admin/api/usage/breakdown", "/admin/api/usage/requests",
	} {
		resp := doUsageRequest(h, path, "")
		if resp.Code != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d body=%s", path, resp.Code, resp.Body.String())
		}
		body := decodeJSON(t, resp.Body.Bytes())
		if body["error"] != "Unauthorized" {
			t.Fatalf("%s: expected Unauthorized error, got %v", path, body)
		}
	}
}

// --- Feature-flag-off short circuit -----------------------------------------

func TestUsageEndpointsReturnDisabledShapeWhenRecorderNil(t *testing.T) {
	mustInitConfig(t)
	config.SetPassword("s3cret")
	h := &Handler{} // h.usage is nil: analytics feature effectively off (L8 nil-safety)

	for _, path := range []string{
		"/admin/api/usage/summary", "/admin/api/usage/timeseries",
		"/admin/api/usage/breakdown", "/admin/api/usage/requests",
	} {
		resp := doUsageRequest(h, path, "s3cret")
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d body=%s", path, resp.Code, resp.Body.String())
		}
		body := decodeJSON(t, resp.Body.Bytes())
		if enabled, ok := body["enabled"].(bool); !ok || enabled {
			t.Fatalf("%s: expected {\"enabled\":false}, got %v", path, body)
		}
	}
}

// --- Summary -----------------------------------------------------------------

func TestUsageSummaryAggregatesSeededRecords(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	now := time.Now().Unix()

	rec.Record(usage.Record{TS: now, DurMs: 100, Endpoint: usage.EndpointMessages, ModelReq: "claude", Model: "claude", InTokens: 10, OutTokens: 5, InSource: usage.InSourceUpstream, Status: 200})
	rec.Record(usage.Record{TS: now, DurMs: 200, Endpoint: usage.EndpointChat, ModelReq: "gpt-4", Model: "gpt-4", InTokens: 20, OutTokens: 8, InSource: usage.InSourceEstimated, Status: 500, ErrClass: usage.ErrClassInternal})
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/summary", "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.Code, resp.Body.String())
	}
	body := decodeJSON(t, resp.Body.Bytes())
	if enabled, _ := body["enabled"].(bool); !enabled {
		t.Fatalf("expected enabled:true, got %v", body)
	}
	current, ok := body["current"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected current object, got %v", body)
	}
	if current["requests"].(float64) != 2 {
		t.Fatalf("expected 2 requests, got %v", current["requests"])
	}
	if current["errors"].(float64) != 1 {
		t.Fatalf("expected 1 error, got %v", current["errors"])
	}
	if body["activeModels"].(float64) != 2 {
		t.Fatalf("expected 2 active models, got %v", body["activeModels"])
	}
	if _, ok := body["retention"].(map[string]interface{}); !ok {
		t.Fatalf("expected retention object, got %v", body)
	}
}

func TestUsageRangeFromAfterToReturns400(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/summary?from=2000&to=1000", "s3cret")
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", resp.Code, resp.Body.String())
	}
}

func TestUsageSummaryClampsOversizedWindowAndEchoesEffectiveRange(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	flushUsageRecorder(t, rec)

	to := time.Now().Unix()
	from := to - 200*24*3600 // 200 days, well beyond the 92-day cap
	resp := doUsageRequest(h, "/admin/api/usage/summary?from="+itoa(from)+"&to="+itoa(to), "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.Code, resp.Body.String())
	}
	body := decodeJSON(t, resp.Body.Bytes())
	effectiveFrom := int64(body["from"].(float64))
	effectiveTo := int64(body["to"].(float64))
	if effectiveTo-effectiveFrom > 93*24*3600 { // 92 days + slack for day-alignment rounding
		t.Fatalf("expected clamped window <= ~93 days, got %d seconds", effectiveTo-effectiveFrom)
	}
}

// --- Timeseries ---------------------------------------------------------------

func TestUsageTimeSeriesRejectsInvalidGranularity(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/timeseries?granularity=bogus", "s3cret")
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", resp.Code, resp.Body.String())
	}
}

func TestUsageTimeSeriesDenseZeroFilledPoints(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	now := time.Now().Unix()
	rec.Record(usage.Record{TS: now, DurMs: 50, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/timeseries?from="+itoa(now-3600)+"&to="+itoa(now)+"&granularity=hour", "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.Code, resp.Body.String())
	}
	body := decodeJSON(t, resp.Body.Bytes())
	points, ok := body["points"].([]interface{})
	if !ok || len(points) == 0 {
		t.Fatalf("expected non-empty points array, got %v", body)
	}
	if body["granularity"] != "hour" {
		t.Fatalf("expected hour granularity, got %v", body["granularity"])
	}
}

// --- Breakdown ------------------------------------------------------------------

func TestUsageBreakdownRejectsInvalidDimension(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/breakdown?by=bogus", "s3cret")
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", resp.Code, resp.Body.String())
	}
}

func TestUsageBreakdownClampsLimitInsteadOfErroring(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	now := time.Now().Unix()
	rec.Record(usage.Record{TS: now, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/breakdown?by=model&limit=99999", "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200 (clamped, not an error), got %d body=%s", resp.Code, resp.Body.String())
	}
}

func TestUsageBreakdownResolvesAccountLabelAndFlagsDeleted(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	accountID := "acct-live-1"
	if err := config.AddAccount(config.Account{ID: accountID, Email: "ops@example.com", AuthMethod: "api_key", KiroApiKey: "k"}); err != nil {
		t.Fatalf("seed account: %v", err)
	}

	now := time.Now().Unix()
	rec.Record(usage.Record{TS: now, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", AccountID: accountID, InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	rec.Record(usage.Record{TS: now, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", AccountID: "deleted-acct-id", InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/breakdown?by=account", "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.Code, resp.Body.String())
	}
	body := decodeJSON(t, resp.Body.Bytes())
	rows, ok := body["rows"].([]interface{})
	if !ok || len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %v", body)
	}
	foundLive, foundDeleted := false, false
	for _, raw := range rows {
		row := raw.(map[string]interface{})
		switch row["key"] {
		case accountID:
			foundLive = true
			if row["label"] != "ops@example.com" || row["deleted"] != false {
				t.Fatalf("expected live account resolved with email and deleted=false, got %v", row)
			}
		case "deleted-acct-id":
			foundDeleted = true
			if row["label"] != "" || row["deleted"] != true {
				t.Fatalf("expected deleted account to have empty label and deleted=true, got %v", row)
			}
		}
	}
	if !foundLive || !foundDeleted {
		t.Fatalf("expected both live and deleted account rows present, got %v", rows)
	}
}

// --- Requests ------------------------------------------------------------------

func TestUsageRequestsNeverExposesMessageContentFields(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	now := time.Now().Unix()
	rec.Record(usage.Record{TS: now, DurMs: 10, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/requests", "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.Code, resp.Body.String())
	}
	// Regression guard: usage.Record (and hence usageRequestRow) must never
	// grow a prompt/response content field. Grep the raw JSON for the keys
	// such a field would plausibly use.
	lower := strings.ToLower(resp.Body.String())
	for _, forbiddenKey := range []string{"\"prompt\":", "\"content\":", "\"messages\":", "\"system\":", "\"text\":"} {
		if strings.Contains(lower, forbiddenKey) {
			t.Fatalf("response JSON must never contain a %s field: %s", forbiddenKey, resp.Body.String())
		}
	}
}

func TestUsageRequestsResolvesApiKeyLabelAndClampsLimit(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	created, err := config.AddApiKey(config.ApiKeyEntry{Name: "main", Key: "sk-main", Enabled: true})
	if err != nil {
		t.Fatalf("seed api key: %v", err)
	}

	now := time.Now().Unix()
	rec.Record(usage.Record{TS: now, DurMs: 42, Endpoint: usage.EndpointChat, ModelReq: "gpt-4", Model: "gpt-4", APIKeyID: created.ID, InTokens: 5, OutTokens: 3, InSource: usage.InSourceUpstream, Status: 200})
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/requests?limit=99999", "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200 (limit clamped, not an error), got %d body=%s", resp.Code, resp.Body.String())
	}
	body := decodeJSON(t, resp.Body.Bytes())
	rows, ok := body["rows"].([]interface{})
	if !ok || len(rows) != 1 {
		t.Fatalf("expected 1 row, got %v", body)
	}
	row := rows[0].(map[string]interface{})
	if row["apiKeyName"] != "main" || row["apiKeyDeleted"] == true {
		t.Fatalf("expected resolved apiKeyName=main, deleted=false, got %v", row)
	}
}

func TestUsageRequestsInvalidStatusParamReturns400(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/requests?status=not-a-number", "s3cret")
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", resp.Code, resp.Body.String())
	}
}

func TestUsageRequestsFiltersByMinDurationMs(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	now := time.Now().Unix()
	rec.Record(usage.Record{TS: now, DurMs: 50, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	rec.Record(usage.Record{TS: now, DurMs: 5000, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/requests?minDurationMs=1000", "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.Code, resp.Body.String())
	}
	body := decodeJSON(t, resp.Body.Bytes())
	rows, ok := body["rows"].([]interface{})
	if !ok || len(rows) != 1 {
		t.Fatalf("expected exactly 1 row with durationMs>=1000, got %v", body)
	}
	if rows[0].(map[string]interface{})["durationMs"].(float64) != 5000 {
		t.Fatalf("expected the slow request to survive the filter, got %v", rows[0])
	}
	// minDurationMs is now a real usage.Filter field applied during the
	// store's scan, so `total` reflects the filtered count exactly (1), not
	// the pre-filter base-match count (2) a post-process workaround would
	// have reported.
	if total, _ := body["total"].(float64); total != 1 {
		t.Fatalf("expected total=1 (exact under minDurationMs), got %v", body["total"])
	}
}

// --- Breakdown avgMs -------------------------------------------------------

func TestUsageBreakdownExposesAvgMs(t *testing.T) {
	h, rec := newUsageTestHandler(t)
	now := time.Now().Unix()
	rec.Record(usage.Record{TS: now, DurMs: 100, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	rec.Record(usage.Record{TS: now, DurMs: 300, Endpoint: usage.EndpointMessages, ModelReq: "m", Model: "m", InTokens: 1, OutTokens: 1, InSource: usage.InSourceUpstream, Status: 200})
	flushUsageRecorder(t, rec)

	resp := doUsageRequest(h, "/admin/api/usage/breakdown?by=model", "s3cret")
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.Code, resp.Body.String())
	}
	body := decodeJSON(t, resp.Body.Bytes())
	rows, ok := body["rows"].([]interface{})
	if !ok || len(rows) != 1 {
		t.Fatalf("expected 1 row, got %v", body)
	}
	row := rows[0].(map[string]interface{})
	if avgMs, _ := row["avgMs"].(float64); avgMs != 200 {
		t.Fatalf("expected avgMs=200 ((100+300)/2), got %v", row["avgMs"])
	}
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
