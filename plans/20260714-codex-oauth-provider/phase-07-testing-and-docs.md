# Phase 07: Testing, Verify và Docs

## Context Links
- [Overview](plan.md), tất cả phase trước
- `README.md`, test hiện có trong `auth/`, `config/`, `pool/`, `proxy/`

## Overview
- **Priority:** critical
- **Status:** 🔄 tests+docs done; `-race` (no local gcc) + real-verify (needs user) deferred.
- Chứng minh Kiro không regression và Codex hoạt động qua ba protocol client.

## Tiến độ
- [x] Unit/integration matrix: ~78 test mới (config/backend, pool backend-filter, model ownership,
  auth/codex oauth+sessions, codex SSE, codex backend e2e, admin codex auth, reasoning replay). All green.
- [x] `go build ./...` xanh. `go test ./...`: mọi package xanh trừ proxy có **7 pre-existing fail**
  (Kiro translator image + network/env tests) — verified qua worktree HEAD; **0 new failure** từ Codex.
- [x] Differential gate mỗi commit: 0 regression Kiro.
- [x] README: Codex login (headless), model prefix, multi-turn session-key limits, rollback, ToS disclaimer.
- [ ] `go test -race ./...` — máy local thiếu gcc/cgo; chạy trong CI.
- [ ] Real OAuth/backend verify — cần user + account thử nghiệm (như Phase 00): login, model list,
  1 stream, 1 non-stream, 1 tool call, 1 multi-turn reasoning. Không bật mặc định trước khi verify.

## Test Matrix
| Nhóm | Case bắt buộc |
|---|---|
| Config | legacy empty backend; unknown reject; token không serialize (external_idp misclassification test: N/A ở HEAD, thêm lại nếu feature quay về tree) |
| Routing | prefixed/unprefixed; ambiguous 400; cold start; same-backend failover; `-thinking` suffix strip trước backend selection; `/v1/models` liệt kê cả hai backend đúng prefix |
| Kiro | Claude/chat/responses stream + non-stream; usage/overage/profile không đổi; refresh trả và persist `ProfileArn` |
| OAuth | PKCE; URL params; state mismatch/expiry/reuse; JWT claims; refresh concurrency; on-demand refresh trước call khi token sắp hết hạn |
| Payload | Claude/chat/responses; tools; images; developer instructions; strip fields |
| SSE | text/reasoning; parallel tools; >64 KiB; failed/error/early EOF; incomplete stream/non-stream giữ details/output/usage và không success-cache |
| Replay | multi-turn encrypted item; account/model/session isolation; invalid signature eviction |
| Admin | auth required; body limit; callback validation; Codex capability gates |

## Requirements
- Không dùng credential/endpoint production trong test tự động; dùng `httptest.Server`/fixtures đã redact.
- `go test ./...` và `go test -race ./...` xanh.
- Verify thật tối thiểu: login, model list, một request stream, một non-stream,
  một tool call, một multi-turn reasoning; không ghi token vào artifact.
- README ghi cách login, model prefix, giới hạn session key, ToS disclaimer và rollback.

## Related Code Files
- **Tạo/sửa:** test cạnh package; không tạo framework test mới.
- **Sửa:** `README.md`, `README_CN.md` nếu tính năng được công bố song ngữ.

## Implementation Steps
1. Hoàn tất matrix bằng fixtures từ protocol commit pin, không chứa credential.
2. Chạy build/unit/race; sửa mọi lỗi, không skip test đỏ.
3. Chạy verify thật với account thử nghiệm; redact log/artifact.
4. Code review tập trung security, routing isolation, stream termination, race.
5. Cập nhật README và trạng thái tất cả phase/plan.

## Todo
- [ ] Unit/integration matrix
- [ ] `go build ./...`
- [ ] `go test ./...`
- [ ] `go test -race ./...`
- [ ] Real OAuth/backend verification
- [ ] Security/code review
- [ ] README + plan sync

## Success Criteria
- 100% test xanh; race detector xanh.
- Verify thật hoàn tất toàn bộ flow bắt buộc.
- Không có direct cross-backend failover hoặc AWS call từ account Codex.

## Risks
- Không có account thử nghiệm sẽ chặn verify thật. Mitigation: code có thể merge nội bộ nhưng
  không công bố/toggle bật mặc định trước khi verify.

## Security Considerations
- Kiểm tra git diff và logs không có token, callback code, account ID hoặc fixture thật.

## Next Steps
Chỉ phát hành sau khi phase này completed; rollback bằng disable Codex backend routing.
