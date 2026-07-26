package proxy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// codexSSEBufMax bounds a single SSE event size. Codex reasoning/tool events can
// be large, so allow up to 50 MiB rather than bufio.Scanner's 64 KiB default.
const codexSSEBufMax = 50 * 1024 * 1024

// codexSSESink receives decoded Codex Responses stream events. Implementations map
// them onto the neutral stream callback. All methods are optional-safe: the parser
// never assumes a return value.
type codexSSESink interface {
	onTextDelta(text string)
	onReasoningDelta(text string)
	onFunctionCall(callID, name, arguments string)
	onOutputItem(raw json.RawMessage)
	onUsage(inputTokens, outputTokens int)
}

// codexTerminal describes how a Codex stream ended.
type codexTerminal struct {
	Status            string          // "completed" | "incomplete" | "failed"
	IncompleteDetails json.RawMessage // present when Status=="incomplete"
	OutputItems       []json.RawMessage
	InputTokens       int
	OutputTokens      int
	Text              string // reconstructed full text (for non-stream)
}

// parseCodexSSE drives the Codex Responses SSE state machine. It streams deltas to
// sink and returns the terminal outcome. A stream that reaches EOF before any
// terminal event is an error. A top-level `error` event or `response.failed` is a
// terminal failure returned as an error. `response.incomplete` is a *valid*
// terminal that is NOT a success: it is returned via codexTerminal.Status without
// an error, so the caller can preserve incomplete details and avoid the
// completion-success path.
func parseCodexSSE(r io.Reader, sink codexSSESink) (*codexTerminal, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), codexSSEBufMax)

	term := &codexTerminal{}
	var textBuilder strings.Builder
	sawTerminal := false

	var dataLines []string
	flush := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		data := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		if data == "[DONE]" {
			return nil
		}
		return handleCodexEvent([]byte(data), sink, term, &textBuilder, &sawTerminal)
	}

	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if err := flush(); err != nil {
				return nil, err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue // comment/heartbeat
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(line[len("data:"):]))
		}
		// non-data fields (event:, id:) are not needed; type is in the JSON payload
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("codex sse: read: %w", err)
	}
	if !sawTerminal {
		return nil, fmt.Errorf("codex sse: stream ended before a terminal event")
	}

	term.Text = textBuilder.String()
	// Reconstruct terminal text from output items if the deltas were empty.
	if term.Status == "completed" && term.Text == "" {
		term.Text = reconstructTextFromItems(term.OutputItems)
	}
	return term, nil
}

// codexEvent is the envelope for every Codex Responses SSE data payload.
type codexEvent struct {
	Type     string          `json:"type"`
	Delta    string          `json:"delta"`
	Item     json.RawMessage `json:"item"`
	Response json.RawMessage `json:"response"`
	Error    json.RawMessage `json:"error"`
}

func handleCodexEvent(data []byte, sink codexSSESink, term *codexTerminal, textBuilder *strings.Builder, sawTerminal *bool) error {
	var ev codexEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		// Ignore unparseable keepalive/noise rather than aborting the stream.
		return nil
	}

	switch ev.Type {
	case "response.output_text.delta":
		textBuilder.WriteString(ev.Delta)
		sink.onTextDelta(ev.Delta)

	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		sink.onReasoningDelta(ev.Delta)

	case "response.function_call_arguments.delta":
		// Argument fragments are surfaced via the terminal output_item.done, which
		// carries the complete call; deltas alone are not dispatched.

	case "response.output_item.done":
		term.OutputItems = append(term.OutputItems, ev.Item)
		sink.onOutputItem(ev.Item)
		dispatchCodexOutputItem(ev.Item, sink)

	case "response.completed":
		*sawTerminal = true
		term.Status = "completed"
		extractCodexUsage(ev.Response, term, sink)

	case "response.incomplete":
		// Valid terminal, but NOT success: preserve details, do not error.
		*sawTerminal = true
		term.Status = "incomplete"
		term.IncompleteDetails = extractIncompleteDetails(ev.Response)
		extractCodexUsage(ev.Response, term, sink)

	case "response.failed":
		*sawTerminal = true
		term.Status = "failed"
		return fmt.Errorf("codex sse: response failed: %s", codexErrorMessage(ev.Response))

	case "error":
		*sawTerminal = true
		term.Status = "failed"
		return fmt.Errorf("codex sse: error event: %s", redactCodexError(ev.Error))
	}
	return nil
}

// dispatchCodexOutputItem inspects a completed output item and emits tool calls.
func dispatchCodexOutputItem(item json.RawMessage, sink codexSSESink) {
	var it struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	if json.Unmarshal(item, &it) != nil {
		return
	}
	if it.Type == "function_call" {
		callID := it.CallID
		if callID == "" {
			callID = it.ID
		}
		sink.onFunctionCall(callID, it.Name, it.Arguments)
	}
}

func extractCodexUsage(resp json.RawMessage, term *codexTerminal, sink codexSSESink) {
	var r struct {
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(resp, &r) == nil {
		term.InputTokens = r.Usage.InputTokens
		term.OutputTokens = r.Usage.OutputTokens
		if r.Usage.InputTokens != 0 || r.Usage.OutputTokens != 0 {
			sink.onUsage(r.Usage.InputTokens, r.Usage.OutputTokens)
		}
	}
}

func extractIncompleteDetails(resp json.RawMessage) json.RawMessage {
	var r struct {
		IncompleteDetails json.RawMessage `json:"incomplete_details"`
	}
	if json.Unmarshal(resp, &r) == nil {
		return r.IncompleteDetails
	}
	return nil
}

func codexErrorMessage(resp json.RawMessage) string {
	var r struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(resp, &r) == nil {
		return redactCodexError(r.Error)
	}
	return "unknown"
}

// redactCodexError extracts only the error type/message code, never echoing a full
// payload that could contain sensitive content.
func redactCodexError(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "unknown"
	}
	var e struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil {
		parts := make([]string, 0, 2)
		if e.Type != "" {
			parts = append(parts, e.Type)
		}
		if e.Code != "" {
			parts = append(parts, e.Code)
		}
		if len(parts) > 0 {
			return strings.Join(parts, "/")
		}
		if e.Message != "" {
			return e.Message
		}
	}
	return "error"
}

// reconstructTextFromItems rebuilds assistant text from completed message output
// items when text deltas were not emitted.
func reconstructTextFromItems(items []json.RawMessage) string {
	var b strings.Builder
	for _, raw := range items {
		var it struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(raw, &it) != nil || it.Type != "message" {
			continue
		}
		for _, c := range it.Content {
			if c.Type == "output_text" {
				b.WriteString(c.Text)
			}
		}
	}
	return b.String()
}
