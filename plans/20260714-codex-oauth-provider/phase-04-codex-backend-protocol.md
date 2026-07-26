# Phase 04: Codex Backend Protocol

## Context Links
- [Overview](plan.md), [Phase 02](phase-02-kiro-isolation-and-routing.md),
  [Phase 03](phase-03-codex-oauth.md)
- CLIProxyAPI commit pin: `internal/runtime/executor/codex_executor.go`, `applyCodexHeaders`

## Overview
- **Priority:** critical
- **Status:** 🔄 in_progress — SSE state machine xong + test kỹ; còn payload converters + HTTP backend + handler wiring.
- Gọi Responses API nội bộ ChatGPT và chuyển SSE thành callback trung lập.

## Tiến độ
- [x] `proxy/codex_sse.go` — SSE state machine: text/reasoning/tool deltas, output_item.done,
  usage, terminal completed/incomplete(terminal-không-success, giữ details+usage)/failed/error,
  early-EOF=lỗi, reconstruct text từ items, event ≤50MiB, capture signed reasoning qua onOutputItem.
  10/10 test pass gồm redaction lỗi + >64KiB.
- [ ] `proxy/codex_payload.go` — build Responses payload từ 3 source format (Claude/Chat/Responses).
- [ ] `proxy/codex_backend.go` — HTTP call + pinned headers + SSE→KiroStreamCallback bridge,
  ListModels(catalog tĩnh), Refresh(adapter auth/codex→TokenResult), register backend+catalog.
- [ ] Handler wiring: populate typed request + Source trên BackendRequest, route Codex account.

## Requirements
- URL mặc định `https://chatgpt.com/backend-api/codex/responses`.
- Headers đã pin: JSON content type, bearer, `Accept: text/event-stream`, keep-alive,
  Codex `User-Agent`, `Originator: codex-tui`, `Chatgpt-Account-Id`. Không thêm
  `OpenAI-Beta` phỏng đoán. Cho phép test override base URL.
- Payload: `stream=true`, `store=false`, `parallel_tool_calls=true` khi có tools,
  `include=["reasoning.encrypted_content"]`, system→developer, instructions không null.
- **Thinking mapping (chiều vào):** `BackendRequest.Thinking=true` → `reasoning`
  params (`effort`/`summary`) theo giá trị pin từ commit CLIProxyAPI và fixture
  phase 00; `Thinking=false` dùng default effort, không gửi param phỏng đoán.
  Client Responses gửi `reasoning` trực tiếp thì preserve nguyên trạng.
- Strip: max token variants, temperature, top_p, truncation, user, previous_response_id,
  prompt_cache_retention, safety_identifier, stream_options.
- Hỗ trợ nguồn Claude, Chat Completions, Responses bằng `BackendRequest`; Responses giữ
  raw supported fields và merge history đã expand.
- **Stats nội bộ:** account Codex chỉ cập nhật `RequestCount`/`ErrorCount` và token
  usage lấy từ SSE `response.completed`; không ghi các field credits/UsageLimit/
  Overage/Subscription của AWS (giữ zero-value, UI ẩn theo phase 06).

## SSE State Machine
- Text: output text delta/done → `OnText(..., false)`.
- Reasoning summary delta/done → `OnText(..., true)`; signed item giao phase 05.
- Function call argument delta/done + output item done; hỗ trợ parallel calls.
- Terminal success chỉ là `response.completed`.
- `response.incomplete` là terminal hợp lệ nhưng kết quả không thành công: preserve
  `status`, `incomplete_details`, output và usage; không gọi completion-success path,
  không ghi replay cache. Stream/non-stream phải giữ được chi tiết incomplete.
- Terminal failure: top-level `error`, `response.failed`.
- EOF trước terminal là lỗi. Reconstruct terminal output từ `output_item.done` nếu rỗng.
- Reader hỗ trợ event lớn tối thiểu 50 MiB hoặc dùng `bufio.Reader` không giới hạn token 64 KiB.

## Related Code Files
- **Tạo:** `proxy/codex_backend.go`, `proxy/codex_payload.go`, `proxy/codex_sse.go`
- **Sửa:** `proxy/backend.go`, Responses conversion helpers nếu cần
- **Test:** `proxy/codex_*_test.go`

## Implementation Steps
1. Chụp exact header/model catalog từ commit pin; ghi test fixture, không đoán model.
2. Build payload cho 3 source formats; preserve tool IDs/images/instructions.
3. Implement HTTP call với context, proxy client, status/body limit và typed errors.
4. Implement SSE state machine + usage extraction + tool reconstruction.
5. Register Codex backend/catalog; map 401/403 auth failure, phân biệt 429 quota/rate-limit.

## Todo
- [ ] Exact headers + model catalog
- [ ] Payload converters
- [ ] HTTP executor
- [ ] SSE state machine
- [ ] Error semantics
- [ ] Unit/integration tests bằng fake upstream

## Success Criteria
- Ba endpoint stream/non-stream trả text, tools, usage đúng qua fake Codex upstream.
- Incomplete không đi completion-success path nhưng vẫn giữ status/details/output/usage;
  error/EOF không bị báo success.
- Events >64 KiB và parallel tool calls parse đúng.

## Risks
- Protocol nội bộ đổi. Mitigation: pin commit, gom constants, fixture test.

## Security Considerations
- Body lỗi giới hạn; không log Authorization/account ID/raw callback credential.

## Next Steps
Phase 05 thêm replay cho multi-turn reasoning.
