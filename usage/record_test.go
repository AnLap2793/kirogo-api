package usage

import (
	"encoding/json"
	"testing"
)

// TestRecordJSONKeysAreShort locks the on-disk contract: renaming a tag here
// silently breaks every already-written JSONL file and the phase 02/03
// readers, so a test failure here should mean "update the contract
// deliberately", not "oops".
func TestRecordJSONKeysAreShort(t *testing.T) {
	rec := Record{
		TS:        1700000000,
		DurMs:     123,
		Endpoint:  EndpointMessages,
		ModelReq:  "claude-sonnet-4.5",
		Model:     "claude-sonnet-4.5",
		InTokens:  10,
		OutTokens: 20,
		InSource:  InSourceUpstream,
		Status:    200,
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	wantKeys := []string{"ts", "d", "ep", "mq", "m", "in", "out", "is", "s"}
	for _, k := range wantKeys {
		if _, ok := raw[k]; !ok {
			t.Errorf("expected key %q in marshaled record, got keys %v", k, raw)
		}
	}

	// Omitempty fields left at zero value must not appear on the wire, so a
	// success record and a failure record differ minimally in size.
	omitKeys := []string{"st", "th", "aid", "kid", "cl", "cr", "cw", "cd", "tc", "ec", "at"}
	for _, k := range omitKeys {
		if _, ok := raw[k]; ok {
			t.Errorf("expected key %q to be omitted at zero value, got present", k)
		}
	}
}

func TestRecordUnmarshalRoundTrip(t *testing.T) {
	original := Record{
		TS: 1700000000, DurMs: 42, Endpoint: EndpointChat, Stream: true, Thinking: true,
		ModelReq: "gpt-4-thinking", Model: "gpt-4", AccountID: "acc-1", APIKeyID: "key-1",
		Client: "curl", InTokens: 100, OutTokens: 200, CacheRead: 5, CacheWrite: 6,
		Credits: 1.5, InSource: InSourceEstimated, ToolCalls: 2, Status: 200,
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got Record
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got != original {
		t.Fatalf("round trip mismatch:\n got  %+v\n want %+v", got, original)
	}
}
