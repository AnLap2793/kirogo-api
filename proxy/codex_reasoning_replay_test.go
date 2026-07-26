package proxy

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"kiro-go/config"
)

func newTestReplayCache() *codexReplayCache {
	return &codexReplayCache{entries: make(map[string]*replayEntry), now: time.Now}
}

func TestReplayCachePutGet(t *testing.T) {
	c := newTestReplayCache()
	items := []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"E"}`)}
	c.put("scope1", items)
	got := c.get("scope1")
	if len(got) != 1 || string(got[0]) != `{"type":"reasoning","encrypted_content":"E"}` {
		t.Fatalf("get returned %v", got)
	}
}

func TestReplayCacheDeepCopyIsolation(t *testing.T) {
	c := newTestReplayCache()
	orig := []json.RawMessage{json.RawMessage(`{"a":1}`)}
	c.put("s", orig)
	// Mutating the original must not affect the cache.
	orig[0][0] = 'X'
	got := c.get("s")
	if string(got[0]) != `{"a":1}` {
		t.Fatalf("cache mutated by caller: %s", got[0])
	}
	// Mutating the returned copy must not affect the cache either.
	got[0][0] = 'Y'
	again := c.get("s")
	if string(again[0]) != `{"a":1}` {
		t.Fatalf("cache mutated via returned slice: %s", again[0])
	}
}

func TestReplayCacheEmptyScopeNoOp(t *testing.T) {
	c := newTestReplayCache()
	c.put("", []json.RawMessage{json.RawMessage(`{}`)})
	if got := c.get(""); got != nil {
		t.Fatalf("empty scope should never store/return, got %v", got)
	}
}

func TestReplayCacheTTLExpiry(t *testing.T) {
	c := newTestReplayCache()
	base := time.Unix(1_700_000_000, 0)
	cur := base
	c.now = func() time.Time { return cur }
	c.put("s", []json.RawMessage{json.RawMessage(`{}`)})
	cur = base.Add(codexReplayTTL + time.Second)
	if got := c.get("s"); got != nil {
		t.Fatal("expired entry should not be returned")
	}
}

func TestReplayCacheEvict(t *testing.T) {
	c := newTestReplayCache()
	c.put("s", []json.RawMessage{json.RawMessage(`{}`)})
	c.evict("s")
	if got := c.get("s"); got != nil {
		t.Fatal("evicted entry should be gone")
	}
}

func TestReplayCacheBounded(t *testing.T) {
	c := newTestReplayCache()
	base := time.Unix(1_700_000_000, 0)
	for i := 0; i < codexReplayMaxEntries+20; i++ {
		cur := base.Add(time.Duration(i) * time.Millisecond)
		c.now = func() time.Time { return cur }
		c.put(string(rune('a'+i%26))+string(rune('0'+i/26)), []json.RawMessage{json.RawMessage(`{}`)})
	}
	c.mu.Lock()
	n := len(c.entries)
	c.mu.Unlock()
	if n > codexReplayMaxEntries {
		t.Fatalf("cache not bounded: %d > %d", n, codexReplayMaxEntries)
	}
}

func TestReplayScopesResponsesChain(t *testing.T) {
	acc := &config.Account{ID: "a1"}
	req := &BackendRequest{
		Source:      FormatResponses,
		ClientModel: "gpt-5.5",
		SessionKey:  "resp_new",
		Responses:   &ResponsesRequest{PreviousResponseID: "resp_prev"},
	}
	lookup, store := codexReplayScopes(acc, req)
	if lookup == "" || store == "" || lookup == store {
		t.Fatalf("expected distinct non-empty scopes, lookup=%q store=%q", lookup, store)
	}
}

func TestReplayScopesNoKeyDisables(t *testing.T) {
	acc := &config.Account{ID: "a1"}
	// Chat has no chain id → no replay scope.
	req := &BackendRequest{Source: FormatChatCompletions, ClientModel: "gpt-5.5"}
	lookup, store := codexReplayScopes(acc, req)
	if lookup != "" || store != "" {
		t.Fatalf("chat should have no replay scope, got lookup=%q store=%q", lookup, store)
	}
}

func TestReplayScopeIsolationAcrossAccountModelSession(t *testing.T) {
	// Same session key must not collide across accounts or models.
	s1 := codexScopeKey("acctA", "gpt-5.5", "sess")
	s2 := codexScopeKey("acctB", "gpt-5.5", "sess")
	s3 := codexScopeKey("acctA", "gpt-5.4", "sess")
	if s1 == s2 || s1 == s3 || s2 == s3 {
		t.Fatalf("scopes must be isolated: %q %q %q", s1, s2, s3)
	}
}

func TestCodexItemIsReplayable(t *testing.T) {
	if !codexItemIsReplayable(json.RawMessage(`{"type":"reasoning","encrypted_content":"E"}`)) {
		t.Error("signed reasoning should be replayable")
	}
	if codexItemIsReplayable(json.RawMessage(`{"type":"reasoning"}`)) {
		t.Error("reasoning without encrypted_content should NOT be captured")
	}
	if !codexItemIsReplayable(json.RawMessage(`{"type":"function_call","call_id":"c"}`)) {
		t.Error("function_call should be replayable")
	}
	if codexItemIsReplayable(json.RawMessage(`{"type":"message"}`)) {
		t.Error("plain message should not be captured")
	}
}

func TestIsCodexInvalidReasoningErr(t *testing.T) {
	if !isCodexInvalidReasoningErr(errors.New("invalid reasoning signature")) {
		t.Error("should detect invalid reasoning signature")
	}
	if !isCodexInvalidReasoningErr(errors.New("encrypted reasoning item rejected")) {
		t.Error("should detect encrypted reasoning rejection")
	}
	if isCodexInvalidReasoningErr(errors.New("rate limit exceeded")) {
		t.Error("unrelated error should not match")
	}
}

// TestReplayEndToEndAcrossTurns simulates two turns: turn 1 completes with a signed
// reasoning item (stored under its response id); turn 2 references that id as
// previous_response_id and must replay the item into its request input.
func TestReplayEndToEndAcrossTurns(t *testing.T) {
	// Use the package-global cache but clean the scopes we touch.
	acc := &config.Account{ID: "acct_e2e"}
	reasoningItem := json.RawMessage(`{"type":"reasoning","encrypted_content":"SIGNED"}`)

	// Turn 1: store under response id "resp_1".
	turn1 := &BackendRequest{Source: FormatResponses, ClientModel: "gpt-5.5", SessionKey: "resp_1", Responses: &ResponsesRequest{}}
	sink := newCodexCallbackSink(acc, turn1, &KiroStreamCallback{})
	sink.onOutputItem(reasoningItem)
	sink.onCompleted(&codexTerminal{Status: "completed"})
	defer func() {
		_, store := codexReplayScopes(acc, turn1)
		codexReplay.evict(store)
	}()

	// Turn 2: previous_response_id = resp_1 → replay should return the item.
	turn2 := &BackendRequest{Source: FormatResponses, ClientModel: "gpt-5.5", Responses: &ResponsesRequest{PreviousResponseID: "resp_1"}}
	replay := codexReplayItems(acc, turn2)
	if len(replay) != 1 || string(replay[0]) != string(reasoningItem) {
		t.Fatalf("turn 2 did not replay the signed reasoning item, got %v", replay)
	}
}

func TestReplayNotCachedOnIncomplete(t *testing.T) {
	acc := &config.Account{ID: "acct_inc"}
	turn := &BackendRequest{Source: FormatResponses, ClientModel: "gpt-5.5", SessionKey: "resp_inc", Responses: &ResponsesRequest{}}
	sink := newCodexCallbackSink(acc, turn, &KiroStreamCallback{})
	sink.onOutputItem(json.RawMessage(`{"type":"reasoning","encrypted_content":"X"}`))
	sink.onIncomplete(&codexTerminal{Status: "incomplete"})

	lookup := codexScopeKey(acc.ID, "gpt-5.5", "resp_inc")
	if got := codexReplay.get(lookup); got != nil {
		t.Fatal("incomplete turn must not populate the replay cache")
	}
}
