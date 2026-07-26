package proxy

import (
	"encoding/json"
	"fmt"
	"strings"
)

// claudeToOpenAIMessages converts a Claude Messages request into the OpenAI
// message intermediate used to build a Codex payload. It handles system text,
// user/assistant text, tool_use (→ assistant tool_calls), and tool_result
// (→ tool messages). Images are not yet forwarded to Codex (text is preserved);
// that is a follow-up.
func claudeToOpenAIMessages(req *ClaudeRequest) ([]OpenAIMessage, []OpenAITool, error) {
	if req == nil {
		return nil, nil, fmt.Errorf("codex: nil claude request")
	}
	var msgs []OpenAIMessage

	if sys := claudeSystemText(req.System); sys != "" {
		msgs = append(msgs, OpenAIMessage{Role: "system", Content: sys})
	}

	for _, m := range req.Messages {
		switch content := m.Content.(type) {
		case string:
			msgs = append(msgs, OpenAIMessage{Role: m.Role, Content: content})
		case []interface{}:
			converted := claudeBlocksToMessages(m.Role, content)
			msgs = append(msgs, converted...)
		}
	}

	tools := make([]OpenAITool, 0, len(req.Tools))
	for _, t := range req.Tools {
		var ot OpenAITool
		ot.Type = "function"
		ot.Function.Name = t.Name
		ot.Function.Description = t.Description
		ot.Function.Parameters = t.InputSchema
		tools = append(tools, ot)
	}
	return msgs, tools, nil
}

// claudeBlocksToMessages converts one Claude message's content blocks into one or
// more OpenAI messages, splitting tool_use/tool_result into their own entries.
func claudeBlocksToMessages(role string, blocks []interface{}) []OpenAIMessage {
	var out []OpenAIMessage
	var text strings.Builder
	var toolCalls []ToolCall

	flushText := func() {
		if text.Len() > 0 {
			out = append(out, OpenAIMessage{Role: role, Content: text.String()})
			text.Reset()
		}
	}

	for _, raw := range blocks {
		blk, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		switch stringField(blk, "type") {
		case "text":
			if t, ok := blk["text"].(string); ok {
				text.WriteString(t)
			}
		case "tool_use":
			var tc ToolCall
			tc.ID = stringField(blk, "id")
			tc.Type = "function"
			tc.Function.Name = stringField(blk, "name")
			if input, ok := blk["input"]; ok {
				if b, err := json.Marshal(input); err == nil {
					tc.Function.Arguments = string(b)
				}
			}
			toolCalls = append(toolCalls, tc)
		case "tool_result":
			// A tool_result becomes a standalone tool message.
			flushText()
			out = append(out, OpenAIMessage{
				Role:       "tool",
				ToolCallID: stringField(blk, "tool_use_id"),
				Content:    claudeToolResultText(blk["content"]),
			})
		}
	}

	if len(toolCalls) > 0 {
		msg := OpenAIMessage{Role: role, ToolCalls: toolCalls}
		if text.Len() > 0 {
			msg.Content = text.String()
			text.Reset()
		}
		out = append(out, msg)
	} else {
		flushText()
	}
	return out
}

// claudeSystemText flattens the Claude system field (string or []block).
func claudeSystemText(system interface{}) string {
	switch s := system.(type) {
	case string:
		return s
	case []interface{}:
		var b strings.Builder
		for _, part := range s {
			if pm, ok := part.(map[string]interface{}); ok {
				if t, ok := pm["text"].(string); ok {
					b.WriteString(t)
				}
			}
		}
		return b.String()
	default:
		return ""
	}
}

// claudeToolResultText extracts text from a Claude tool_result content, which may
// be a string or an array of blocks.
func claudeToolResultText(content interface{}) string {
	switch c := content.(type) {
	case string:
		return c
	case []interface{}:
		var b strings.Builder
		for _, part := range c {
			if pm, ok := part.(map[string]interface{}); ok {
				if t, ok := pm["text"].(string); ok {
					b.WriteString(t)
				}
			}
		}
		return b.String()
	default:
		return ""
	}
}
