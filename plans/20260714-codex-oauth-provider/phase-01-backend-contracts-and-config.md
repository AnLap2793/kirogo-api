# Phase 01: Backend Contracts và Config

## Context Links
- [Overview](plan.md)
- [Phase 00 feasibility gate](phase-00-protocol-feasibility-spike.md)
- `config/config.go`, `proxy/kiro.go`, `proxy/responses_types.go`

## Overview
- **Priority:** critical
- **Status:** ✅ done (2026-07-26) — contracts + config landed, tests xanh, build/vet sạch.
- Định nghĩa contract tối thiểu để Kiro và Codex cùng chạy mà không mất request gốc.

## Kết quả triển khai
- `config/backend.go`: `BackendKiro/BackendCodex/AuthMethodCodexOAuth`, `EffectiveBackend()`,
  `IsCodexBackend()`, `ValidateBackend()`, `ValidateAccountBackend()`.
- `config/config.go`: thêm `Account.Backend`, `Account.CodexAccountID` (omitempty);
  wire `ValidateAccountBackend` vào `AddAccount`/`UpdateAccount`.
- `proxy/backend.go`: `RequestFormat`, `BackendRequest`, `TokenResult`, `BackendModel`,
  `Backend` interface, `ResolveBackend()` (Kiro ok; Codex → lỗi tới phase 04; unknown fail-closed).
- `proxy/kiro_backend.go`: `KiroBackend` thin wrapper (Call/ListModels/Refresh) + singleton.
- `proxy/kiro.go`: `KiroStreamCallback.OnOutputItem` optional (nil cho Kiro).
- Tests: `config/backend_test.go`, `proxy/backend_test.go` — all pass.

## Requirements
- `BackendKind`: `kiro`, `codex`; rỗng chỉ được normalize thành Kiro ở load boundary.
- Thêm `Account.Backend`, `CodexAccountID`; tái dùng token/email/expiry hiện có.
- Không persist ID token. `AuthMethod="codex_oauth"` cho Codex.
- `BackendRequest` giữ `Raw`, source format, typed request, expanded Responses history,
  Kiro payload, model client, thinking và session key.
- `TokenResult` có field đặt tên, gồm `ProfileArn` để giữ nguyên refresh Kiro; không dùng tuple/`extra string`.
- `Backend` nhận `context.Context` cho call/list/refresh.
- Registry động không cần: dùng switch nhỏ, unknown backend trả lỗi.
- **External_idp guard:** `Backend` là field authoritative quyết định upstream —
  không có auto-classification từ JWT issuer. LƯU Ý: code external_idp JWT-issuer
  detection (các commit `05366bd`/`6720f15`/`a2b2c4d`) là ancestor qua nhánh merge
  nhưng **không có mặt ở HEAD** (`f3cde52` viết lại `auth/oidc.go` không kèm nó;
  `git grep external_idp HEAD` rỗng). Vì vậy guard này hiện chỉ là bất biến "Backend
  authoritative". Nếu external_idp quay lại tree, phải đảm bảo resolve Backend TRƯỚC
  issuer-detection và token issuer `auth.openai.com` không bị classify thành Kiro idp.
- Mở rộng `KiroStreamCallback` với optional `OnOutputItem` ngay phase này (no-op với
  Kiro) để phase 05 capture signed reasoning item mà không đổi interface lần nữa.

## Architecture
Handler parse request một lần → tạo `BackendRequest` → router chọn backend/account → backend
đọc representation phù hợp. Kiro dùng `Kiro`; Codex dùng typed/raw source, không dịch ngược.

## Related Code Files
- **Tạo:** `proxy/backend.go`
- **Sửa:** `config/config.go`
- **Test:** `config/config_test.go`, `proxy/backend_test.go`

## Implementation Steps
1. Thêm constants, helpers `EffectiveBackend()` và validation tại Add/Update/import boundary.
2. Thêm `CodexAccountID`; validate account Codex phải có access/refresh/account ID sau login.
3. Định nghĩa request/refresh contracts trong `proxy/backend.go`.
4. Implement switch backend tạm chỉ trả Kiro; Codex được thêm phase 04.
5. Bổ sung migration test: config cũ không có `backend` vẫn là Kiro.
6. Thêm guard + test: import token issuer `auth.openai.com` không bị external_idp
   detection nhận nhầm (đối chiếu `proxy/import_credentials_test.go` hiện có).
7. Thêm `OnOutputItem` optional vào `KiroStreamCallback`; Kiro path không gọi.

## Todo
- [x] Config fields + validation
- [x] Backend request/token contracts
- [x] Backend resolver switch
- [~] External_idp guard — N/A ở HEAD (code không tồn tại); ghi chú giữ cho tương lai
- [x] `OnOutputItem` callback mở rộng
- [x] Compatibility tests

## Success Criteria
- Config cũ load không đổi.
- Unknown backend bị reject, không fallback âm thầm.
- `go build ./...` và test phase xanh.

## Risks
- `Provider` bị dùng nhầm. Mitigation: không đổi field này; test JSON round-trip.

## Security Considerations
- API admin không serialize token/refresh token/ID token.

## Next Steps
Phase 02 chuyển Kiro qua contract và cô lập các đường AWS-only.
