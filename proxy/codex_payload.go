package proxy

import (
	"encoding/json"
	"strings"
)

// codexInclude is the fixed include list: always request encrypted reasoning so
// signed reasoning items can be captured and replayed (Phase 05).
var codexInclude = []string{"reasoning.encrypted_content"}

// codexPayloadOptions controls optional payload fields.
type codexPayloadOptions struct {
	Model           string
	Thinking        bool
	ReasoningEffort string        // e.g. "low"/"medium"/"high"; empty = omit reasoning
	Tools           []OpenAITool  // client tool definitions (Chat or Responses shape)
	PriorInputItems []json.RawMessage // already-formatted Responses input items to prepend (replay)
}

// buildCodexPayload converts a normalized OpenAI message list into a Codex
// Responses request body. System/developer content is merged into `instructions`
// (Codex maps system→developer); the remaining turns become Responses input items.
// The pinned invariants are applied: stream=true, store=false, encrypted-reasoning
// include, and — when tools are present — parallel_tool_calls=true. Unsupported
// sampling fields are simply never emitted.
func buildCodexPayload(msgs []OpenAIMessage, opts codexPayloadOptions) ([]byte, error) {
	instructions, items := codexInputFromMessages(msgs)

	input := make([]interface{}, 0, len(opts.PriorInputItems)+len(items))
	for _, it := range opts.PriorInputItems {
		input = append(input, json.RawMessage(it))
	}
	for _, it := range items {
		input = append(input, it)
	}

	payload := map[string]interface{}{
		"model":   opts.Model,
		"stream":  true,
		"store":   false,
		"include": codexInclude,
		"input":   input,
	}
	// instructions must not be null; default to a minimal developer instruction.
	if strings.TrimSpace(instructions) == "" {
		instructions = "You are a helpful assistant."
	}
	payload["instructions"] = instructions

	if len(opts.Tools) > 0 {
		payload["tools"] = codexToolsFromOpenAI(opts.Tools)
		payload["parallel_tool_calls"] = true
	}
	if opts.Thinking && opts.ReasoningEffort != "" {
		payload["reasoning"] = map[string]interface{}{"effort": opts.ReasoningEffort}
	}

	return json.Marshal(payload)
}

// codexInputFromMessages splits messages into merged instructions (system/
// developer) and Responses input items for the remaining turns.
func codexInputFromMessages(msgs []OpenAIMessage) (instructions string, items []interface{}) {
	var sys []string
	for _, m := range msgs {
		role := strings.ToLower(m.Role)
		switch role {
		case "system", "developer":
			if txt := openAIMessageText(m); txt != "" {
				sys = append(sys, txt)
			}
		case "assistant":
			// Assistant tool calls become function_call items; text becomes an
			// assistant message item.
			if len(m.ToolCalls) > 0 {
				for _, tc := range m.ToolCalls {
					items = append(items, map[string]interface{}{
						"type":      "function_call",
						"call_id":   tc.ID,
						"name":      tc.Function.Name,
						"arguments": tc.Function.Arguments,
					})
				}
			}
			if txt := openAIMessageText(m); txt != "" {
				items = append(items, codexMessageItem("assistant", "output_text", txt))
			}
		case "tool":
			// Tool results become function_call_output items keyed by call id.
			items = append(items, map[string]interface{}{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
				"output":  openAIMessageText(m),
			})
		default: // user
			items = append(items, codexMessageItem("user", "input_text", openAIMessageText(m)))
		}
	}
	return strings.Join(sys, "\n\n"), items
}

// codexMessageItem builds a Responses message input item with a single text part.
func codexMessageItem(role, partType, text string) map[string]interface{} {
	return map[string]interface{}{
		"type": "message",
		"role": role,
		"content": []interface{}{
			map[string]interface{}{"type": partType, "text": text},
		},
	}
}

// codexToolsFromOpenAI converts client tool definitions to the Responses tool
// shape (name/description/parameters at the top level).
func codexToolsFromOpenAI(tools []OpenAITool) []interface{} {
	out := make([]interface{}, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]interface{}{
			"type":        "function",
			"name":        t.Function.Name,
			"description": t.Function.Description,
			"parameters":  t.Function.Parameters,
		})
	}
	return out
}

// openAIMessageText extracts plain text from an OpenAI message Content, which may
// be a string or an array of content parts.
func openAIMessageText(m OpenAIMessage) string {
	switch c := m.Content.(type) {
	case string:
		return c
	case []interface{}:
		var b strings.Builder
		for _, part := range c {
			pm, ok := part.(map[string]interface{})
			if !ok {
				continue
			}
			// text parts (chat: {"type":"text","text":...}; responses: input_text/output_text)
			if txt, ok := pm["text"].(string); ok {
				b.WriteString(txt)
			}
		}
		return b.String()
	default:
		return ""
	}
}
