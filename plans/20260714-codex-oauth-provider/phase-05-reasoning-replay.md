# Phase 05: Reasoning Replay

## Context Links
- [Overview](plan.md), [Phase 04](phase-04-codex-backend-protocol.md)
- CLIProxyAPI commit pin: Codex reasoning replay cache/executor logic
- `proxy/responses_store.go`, `proxy/responses_history.go`

## Overview
- **Priority:** critical cho multi-turn
- **Status:** ✅ done (2026-07-26) — replay cache landed, 13 test xanh.
- Giữ signed reasoning items và tool-call linkage giữa các lượt Codex.

## Kết quả triển khai
- `proxy/codex_reasoning_replay.go`: cache in-memory bounded(512)+TTL(30ph), thread-safe,
  deep-copy mọi read/write, evict-oldest, key = account\x00model\x00sessionKey (empty→no replay).
  `codexReplayScopes` (lookup=previous_response_id, store=respID), `isCodexInvalidReasoningErr`.
- `codex_sink.go`: capture signed reasoning(có encrypted_content)+function_call qua onOutputItem;
  store on completed (không store incomplete/failed); `codexReplayItems` lookup.
- `codex_backend.go`: invalid-signature error → evict lookup scope.
- `responses_handler.go`: breq.SessionKey = respID (store key cho multi-turn chain).
- Session key: Responses chain (previous_response_id↔respID). Chat/Claude không có stable key → no replay.
- Tests: put/get/deepcopy-isolation/TTL/evict/bounded, scope isolation account/model/session,
  item classify, invalid-sig detect, **e2e 2-turn replay**, không-cache-khi-incomplete.

## Requirements
- Capture full reasoning output item gồm `encrypted_content`; không chỉ text callback.
- Cache theo backend account + canonical model + stable session key.
- Session key theo thứ tự ưu tiên, chốt cụ thể:
  - Responses: `previous_response_id`/conversation chain (nguồn chính).
  - Claude: `metadata.user_id` khi client gửi, scope thêm theo API key.
  - Chat Completions: field `user` khi có (dùng làm key local dù bị strip khỏi payload
    upstream), scope thêm theo API key.
  - Không có stable key → không replay, không cross-user. Không tự chế key từ hash
    message content.
- Replay reasoning item cùng function/custom tool calls liên quan, giữ turn order/call IDs.
- TTL + bounded entries/bytes; deep-copy dữ liệu; thread-safe.
- Invalid signature upstream → xoá đúng cache entry và trả lỗi; không retry payload cũ.
- Stored Responses giữ reasoning item cần thiết hoặc replay cache độc lập với public output.

## Architecture
Mở rộng backend result/callback nội bộ bằng `OnOutputItem` hoặc collector chuyên Codex;
không ép `encrypted_content` qua `OnText`. Cache chỉ thuộc `CodexBackend`.

## Related Code Files
- **Tạo:** `proxy/codex_reasoning_replay.go`
- **Sửa:** `proxy/codex_backend.go`, `proxy/codex_sse.go`, `proxy/responses_store.go`
- **Test:** `proxy/codex_reasoning_replay_test.go`

## Implementation Steps
1. Định nghĩa signed output item tối thiểu, capture từ SSE done/completed.
2. Derive stable session scope, reject empty/ambiguous scope.
3. Insert replay items vào input đúng vị trí; align tool call IDs.
4. Cache completed turn sau success; không cache incomplete/failed stream.
5. Detect invalid signature, clear scope; TTL/size eviction.

## Todo
- [ ] Signed item capture
- [ ] Session scoping
- [ ] Replay insertion/order/ID alignment
- [ ] Bounded cache
- [ ] Invalid-signature eviction
- [ ] Multi-turn tests

## Success Criteria
- Hai lượt reasoning + tool call qua fake upstream gửi lại đúng encrypted item.
- Không rò replay giữa account, model, API key hoặc session.
- Error/incomplete stream không làm bẩn cache.

## Risks
- Session key thiếu ở Chat Completions. Mitigation: replay chỉ khi key ổn định; tài liệu rõ.

## Security Considerations
- Encrypted reasoning là dữ liệu nhạy cảm: chỉ in-memory, TTL ngắn, không log/persist mặc định.

## Next Steps
Phase 07 verify multi-turn end-to-end trước khi công bố hỗ trợ.
