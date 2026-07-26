package proxy

import (
	"encoding/json"

	"kiro-go/config"
)

// codexCallbackSink bridges Codex SSE events onto the neutral KiroStreamCallback.
// Text deltas map to OnText(false), reasoning deltas to OnText(true), function
// calls to OnToolUse, and full output items to OnOutputItem (Phase 05 replay
// capture). Usage and terminal handling are driven by CodexBackend.Call.
type codexCallbackSink struct {
	account  *config.Account
	req      *BackendRequest
	callback *KiroStreamCallback

	// collected holds signed reasoning + function_call output items in upstream
	// order, captured for multi-turn replay. Stored only on a successful terminal.
	collected  []json.RawMessage
	storeScope string
}

func newCodexCallbackSink(account *config.Account, req *BackendRequest, cb *KiroStreamCallback) *codexCallbackSink {
	_, storeScope := codexReplayScopes(account, req)
	return &codexCallbackSink{account: account, req: req, callback: cb, storeScope: storeScope}
}

func (s *codexCallbackSink) onTextDelta(text string) {
	if s.callback != nil && s.callback.OnText != nil && text != "" {
		s.callback.OnText(text, false)
	}
}

func (s *codexCallbackSink) onReasoningDelta(text string) {
	if s.callback != nil && s.callback.OnText != nil && text != "" {
		s.callback.OnText(text, true)
	}
}

func (s *codexCallbackSink) onFunctionCall(callID, name, arguments string) {
	if s.callback == nil || s.callback.OnToolUse == nil {
		return
	}
	input := map[string]interface{}{}
	if arguments != "" {
		_ = json.Unmarshal([]byte(arguments), &input)
	}
	s.callback.OnToolUse(KiroToolUse{
		ToolUseID: callID,
		Name:      name,
		Input:     input,
	})
}

// onOutputItem forwards the full structured item to the callback and captures
// signed reasoning / function_call items for multi-turn replay.
func (s *codexCallbackSink) onOutputItem(raw json.RawMessage) {
	if s.callback != nil && s.callback.OnOutputItem != nil {
		s.callback.OnOutputItem(raw)
	}
	if codexItemIsReplayable(raw) {
		// Copy so later stream buffers cannot mutate the captured bytes.
		b := make(json.RawMessage, len(raw))
		copy(b, raw)
		s.collected = append(s.collected, b)
	}
}

func (s *codexCallbackSink) onUsage(inputTokens, outputTokens int) {
	// Usage is surfaced via OnComplete after the terminal event; nothing to do here.
}

// onCompleted caches this turn's signed reasoning/tool items so the next turn in
// the same session can replay them. Only successful terminals are cached.
func (s *codexCallbackSink) onCompleted(term *codexTerminal) {
	codexReplay.put(s.storeScope, s.collected)
}

// onIncomplete handles a valid-but-not-success terminal. It must NOT cache
// anything for replay (the turn did not finish its reasoning chain).
func (s *codexCallbackSink) onIncomplete(term *codexTerminal) {}

// codexItemIsReplayable reports whether an output item should be captured for
// replay: a signed reasoning item (carries encrypted_content) or a function_call.
func codexItemIsReplayable(raw json.RawMessage) bool {
	var it struct {
		Type             string          `json:"type"`
		EncryptedContent json.RawMessage `json:"encrypted_content"`
	}
	if json.Unmarshal(raw, &it) != nil {
		return false
	}
	switch it.Type {
	case "reasoning":
		return len(it.EncryptedContent) > 0
	case "function_call":
		return true
	default:
		return false
	}
}

// codexReplayItems returns prior signed reasoning/tool items to prepend to the
// request input for multi-turn continuity, or nil when there is no stable session
// scope to replay from.
func codexReplayItems(account *config.Account, req *BackendRequest) []json.RawMessage {
	lookupScope, _ := codexReplayScopes(account, req)
	return codexReplay.get(lookupScope)
}
