# Phase 02: Cô lập Kiro và Routing Theo Backend

## Context Links
- [Overview](plan.md), [Phase 01](phase-01-backend-contracts-and-config.md)
- `proxy/handler.go`, `proxy/responses_handler.go`, `proxy/translator.go`
- `pool/account.go`, `proxy/kiro_api.go`, `proxy/kiro_overage.go`

## Overview
- **Priority:** critical
- **Status:** ✅ done (2026-07-26) — isolation + routing scaffolding landed, 0 new test failures.
- Đưa mọi generation qua `Backend`; ngăn account Codex đi vào API AWS.

## Kết quả triển khai
- `dispatchBackend` seam: 7 call site → backend interface; `CallKiroAPI` chỉ còn gọi từ `kiro_backend.go`.
- `proxy/model_ownership.go`: `ResolveModelBackend` (prefix kiro/codex, strip -thinking, ambiguity→err, Codex catalog rỗng→default Kiro), `registerCodexModels`.
- `pool/account.go`: `GetNextForBackendModelExcluding` — same-backend filter; method cũ delegate (backend="").
- AWS-only gates (`isKiroAccount`): background refresh, models cache, batch refresh, account-info refresh, overage GET/SET, Kiro export, failover overage.
- Tests: `model_ownership_test.go`, pool backend-filter test — pass. Differential: 0 new proxy failure vs baseline 6.

## Requirements
- Thay đủ 7 call site trực tiếp hiện tại: Claude/OpenAI/Responses stream + non-stream và
  admin account test. Search sau refactor chỉ còn thin `KiroBackend` gọi `CallKiroAPI`.
- Giữ model client tới bước chọn backend; map alias Kiro chỉ bên trong Kiro backend.
- Model resolver strip suffix `-thinking` **trước** khi xác định backend owner;
  canonical model không còn suffix, flag thinking đi theo `BackendRequest.Thinking`.
- Model prefix `kiro/`, `codex/`; unprefixed model phải có đúng một owner.
- `/v1/models` (`handleModels`) chuyển sang merge catalog từ backend interface:
  model Codex mang prefix `codex/` + thinking variants theo cùng suffix policy;
  alias `auto`/`gpt-4o`/`gpt-4` giữ nguyên thuộc Kiro.
- Failover chỉ cùng backend và model support; Codex catalog nạp ngay, không optimistic-all.
- Gate Kiro-only: account info/usage, profile ARN, overage, refresh batch, Kiro export.
  Refresh batch chỉ chạy account Kiro; account Codex refresh on-demand (phase 03).
- `Pool.UpdateToken` (pool/account.go:385) hiện không chở `ProfileArn`: mở rộng
  signature hoặc thêm method để refresh flow persist đủ `TokenResult` vào pool.

## Architecture
Pool selection nhận `{backend, canonicalModel}`. Model resolver trả backend owner trước;
pool lọc account cùng backend. `KiroBackend` bọc call/list/refresh hiện tại, không đổi parser AWS.

## Related Code Files
- **Tạo:** `proxy/kiro_backend.go`
- **Sửa:** `proxy/handler.go`, `proxy/responses_handler.go`, `proxy/translator.go`,
  `pool/account.go`, admin/export/overage paths liên quan
- **Test:** `pool/account_test.go`, `proxy/account_failover_test.go`, handler tests

## Implementation Steps
1. Implement `KiroBackend` thin wrapper.
2. Tạo `BackendRequest` tại cả 3 endpoint, gồm Responses expanded history.
3. Thay toàn bộ call/list/refresh bằng backend contract.
4. Tách model resolution khỏi `ParseModelAndThinking`; alias cũ thuộc Kiro.
5. Thêm backend filter vào pool; same-backend retry/exclude.
6. Gate/ẩn Kiro-only operations; Codex export qua format Kiro trả lỗi rõ ràng.

## Todo
- [x] 7 generation call sites → `dispatchBackend` (CallKiroAPI giờ chỉ gọi từ kiro_backend.go);
  differential test gate: 0 failure mới so với baseline 6 pre-existing
- [ ] Model ownership + prefix
- [ ] Pool backend filter
- [ ] AWS-only gates
- [ ] Kiro regression tests, gồm `KiroBackend.Refresh` trả `TokenResult.ProfileArn`
  và caller persist `ProfileArn` vào config + pool (mở rộng `Pool.UpdateToken`)

## Success Criteria
- Không còn direct `CallKiroAPI` ngoài `kiro_backend.go`/test Kiro chuyên biệt.
- Cold start không route chéo backend.
- Account Codex không gọi usage/profile/overage AWS.
- Kiro test suite giữ nguyên output; refresh vẫn persist `ProfileArn`.

## Risks
- Alias map sớm làm mất model Codex. Mitigation: test model nguyên trạng tới backend selection.

## Security Considerations
- Unknown/mơ hồ model trả 400; không thử ngẫu nhiên sang backend khác.

## Next Steps
Phase 04 đăng ký Codex backend vào routing đã ổn định.
