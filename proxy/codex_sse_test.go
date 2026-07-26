package proxy

import (
	"encoding/json"
	"strings"
	"testing"
)

// captureSink records SSE callbacks for assertions.
type captureSink struct {
	text        strings.Builder
	reasoning   strings.Builder
	toolCalls   []struct{ callID, name, args string }
	outputItems int
	inputTok    int
	outputTok   int
}

func (c *captureSink) onTextDelta(t string)      { c.text.WriteString(t) }
func (c *captureSink) onReasoningDelta(t string)  { c.reasoning.WriteString(t) }
func (c *captureSink) onFunctionCall(callID, name, args string) {
	c.toolCalls = append(c.toolCalls, struct{ callID, name, args string }{callID, name, args})
}
func (c *captureSink) onOutputItem(raw json.RawMessage) { c.outputItems++ }
func (c *captureSink) onUsage(in, out int)              { c.inputTok, c.outputTok = in, out }

func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		b.WriteString("data: ")
		b.WriteString(e)
		b.WriteString("\n\n")
	}
	return b.String()
}

func TestCodexSSETextStream(t *testing.T) {
	stream := sse(
		`{"type":"response.output_text.delta","delta":"Hello"}`,
		`{"type":"response.output_text.delta","delta":", world"}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":5,"output_tokens":3}}}`,
	)
	sink := &captureSink{}
	term, err := parseCodexSSE(strings.NewReader(stream), sink)
	if err != nil {
		t.Fatal(err)
	}
	if term.Status != "completed" {
		t.Errorf("status = %q, want completed", term.Status)
	}
	if sink.text.String() != "Hello, world" {
		t.Errorf("text = %q", sink.text.String())
	}
	if term.InputTokens != 5 || term.OutputTokens != 3 {
		t.Errorf("usage = %d/%d, want 5/3", term.InputTokens, term.OutputTokens)
	}
}

func TestCodexSSEReasoningAndTool(t *testing.T) {
	stream := sse(
		`{"type":"response.reasoning_summary_text.delta","delta":"thinking..."}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":10,"output_tokens":2}}}`,
	)
	sink := &captureSink{}
	term, err := parseCodexSSE(strings.NewReader(stream), sink)
	if err != nil {
		t.Fatal(err)
	}
	if sink.reasoning.String() != "thinking..." {
		t.Errorf("reasoning = %q", sink.reasoning.String())
	}
	if len(sink.toolCalls) != 1 || sink.toolCalls[0].name != "get_weather" || sink.toolCalls[0].callID != "call_1" {
		t.Errorf("tool calls = %+v", sink.toolCalls)
	}
	if term.Status != "completed" {
		t.Errorf("status = %q", term.Status)
	}
}

func TestCodexSSEParallelToolCalls(t *testing.T) {
	stream := sse(
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"f1","arguments":"{}"}}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"c2","name":"f2","arguments":"{}"}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":1}}}`,
	)
	sink := &captureSink{}
	if _, err := parseCodexSSE(strings.NewReader(stream), sink); err != nil {
		t.Fatal(err)
	}
	if len(sink.toolCalls) != 2 {
		t.Fatalf("expected 2 parallel tool calls, got %d", len(sink.toolCalls))
	}
}

func TestCodexSSEIncompleteIsTerminalNotSuccess(t *testing.T) {
	stream := sse(
		`{"type":"response.output_text.delta","delta":"partial"}`,
		`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":7,"output_tokens":9}}}`,
	)
	sink := &captureSink{}
	term, err := parseCodexSSE(strings.NewReader(stream), sink)
	if err != nil {
		t.Fatalf("incomplete must NOT be an error: %v", err)
	}
	if term.Status != "incomplete" {
		t.Errorf("status = %q, want incomplete", term.Status)
	}
	if len(term.IncompleteDetails) == 0 || !strings.Contains(string(term.IncompleteDetails), "max_output_tokens") {
		t.Errorf("incomplete details not preserved: %s", term.IncompleteDetails)
	}
	if term.InputTokens != 7 || term.OutputTokens != 9 {
		t.Errorf("usage should be preserved on incomplete: %d/%d", term.InputTokens, term.OutputTokens)
	}
}

func TestCodexSSEFailedIsError(t *testing.T) {
	stream := sse(
		`{"type":"response.failed","response":{"error":{"type":"server_error","message":"boom secret detail"}}}`,
	)
	_, err := parseCodexSSE(strings.NewReader(stream), &captureSink{})
	if err == nil {
		t.Fatal("response.failed must return an error")
	}
	if strings.Contains(err.Error(), "boom secret detail") {
		t.Errorf("error should redact message body: %v", err)
	}
}

func TestCodexSSETopLevelErrorEvent(t *testing.T) {
	stream := sse(`{"type":"error","error":{"type":"rate_limit_exceeded","code":"429"}}`)
	_, err := parseCodexSSE(strings.NewReader(stream), &captureSink{})
	if err == nil {
		t.Fatal("error event must return an error")
	}
	if !strings.Contains(err.Error(), "rate_limit_exceeded") {
		t.Errorf("error should carry type: %v", err)
	}
}

func TestCodexSSEEarlyEOFIsError(t *testing.T) {
	stream := sse(`{"type":"response.output_text.delta","delta":"unterminated"}`)
	_, err := parseCodexSSE(strings.NewReader(stream), &captureSink{})
	if err == nil {
		t.Fatal("EOF before terminal must be an error")
	}
}

func TestCodexSSEReconstructsTextFromItems(t *testing.T) {
	// No text deltas, only a completed message output item.
	stream := sse(
		`{"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"reconstructed"}]}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":1}}}`,
	)
	sink := &captureSink{}
	term, err := parseCodexSSE(strings.NewReader(stream), sink)
	if err != nil {
		t.Fatal(err)
	}
	if term.Text != "reconstructed" {
		t.Errorf("reconstructed text = %q", term.Text)
	}
}

func TestCodexSSELargeEvent(t *testing.T) {
	// A single event well above bufio.Scanner's default 64 KiB token limit.
	big := strings.Repeat("x", 200*1024)
	stream := sse(
		`{"type":"response.output_text.delta","delta":"`+big+`"}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":1}}}`,
	)
	sink := &captureSink{}
	term, err := parseCodexSSE(strings.NewReader(stream), sink)
	if err != nil {
		t.Fatalf("large event should parse: %v", err)
	}
	if term.Status != "completed" || len(sink.text.String()) != 200*1024 {
		t.Errorf("large text not fully captured: %d bytes", len(sink.text.String()))
	}
}

func TestCodexSSECapturesSignedReasoningItem(t *testing.T) {
	// A reasoning output item with encrypted_content must reach onOutputItem so
	// Phase 05 replay can capture it.
	stream := sse(
		`{"type":"response.output_item.done","item":{"type":"reasoning","encrypted_content":"ENC","summary":[]}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":1}}}`,
	)
	var captured []json.RawMessage
	sink := &captureSink{}
	// Wrap to capture raw items.
	term, err := parseCodexSSE(strings.NewReader(stream), &itemCapturingSink{captureSink: sink, items: &captured})
	if err != nil {
		t.Fatal(err)
	}
	if term.Status != "completed" {
		t.Errorf("status = %q", term.Status)
	}
	found := false
	for _, it := range captured {
		if strings.Contains(string(it), "encrypted_content") {
			found = true
		}
	}
	if !found {
		t.Error("signed reasoning item with encrypted_content not delivered to onOutputItem")
	}
}

type itemCapturingSink struct {
	*captureSink
	items *[]json.RawMessage
}

func (s *itemCapturingSink) onOutputItem(raw json.RawMessage) {
	s.captureSink.onOutputItem(raw)
	*s.items = append(*s.items, raw)
}
