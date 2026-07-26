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
}

func newCodexCallbackSink(account *config.Account, req *BackendRequest, cb *KiroStreamCallback) *codexCallbackSink {
	return &codexCallbackSink{account: account, req: req, callback: cb}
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

// onOutputItem forwards the full structured item for Phase 05 reasoning replay
// capture. Kiro leaves this callback nil; Codex sets it when replay is enabled.
func (s *codexCallbackSink) onOutputItem(raw json.RawMessage) {
	if s.callback != nil && s.callback.OnOutputItem != nil {
		s.callback.OnOutputItem(raw)
	}
}

func (s *codexCallbackSink) onUsage(inputTokens, outputTokens int) {
	// Usage is surfaced via OnComplete after the terminal event; nothing to do here.
}

// onCompleted handles a successful terminal. Phase 05 caches the completed turn's
// signed reasoning here; for Phase 04 it is a no-op beyond usage (handled by Call).
func (s *codexCallbackSink) onCompleted(term *codexTerminal) {}

// onIncomplete handles a valid-but-not-success terminal. It must NOT run the
// completion-success path and must not cache anything for replay.
func (s *codexCallbackSink) onIncomplete(term *codexTerminal) {}

// codexReplayItems returns prior signed reasoning/tool items to prepend to the
// request input for multi-turn continuity. Phase 05 implements the cache; until
// then there is nothing to replay.
func codexReplayItems(account *config.Account, req *BackendRequest) []json.RawMessage {
	return nil
}
