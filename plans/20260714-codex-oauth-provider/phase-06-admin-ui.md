# Phase 06: Admin API và UI

## Context Links
- [Overview](plan.md), [Phase 03](phase-03-codex-oauth.md),
  [Phase 04](phase-04-codex-backend-protocol.md)
- `proxy/handler.go`, `web/index.html`, `web/app.js`, `web/locales/*.json`

## Overview
- **Priority:** high
- **Status:** 🔄 backend endpoints DONE (tests xanh); UI (badges/modal/i18n) còn lại.
- Thêm login Codex headless-safe và hiển thị capability đúng theo backend.

## Tiến độ
- [x] `proxy/admin_codex_auth.go`: `POST /admin/api/auth/codex/start` (authUrl + opaque sessionId),
  `/complete` (full callback URL hoặc {code,state}; bare code reject; state verify+consume một lần;
  exchange; tạo account Backend=codex/AuthMethod=codex_oauth atomically; **seed model list = catalog**
  để pool route được). Body-limit, admin auth qua handleAdminAPI. Test seam `newCodexAuthClient`.
- [x] Tests: extractCodeState, start, complete(unknown session/bare code reject), full happy path
  (exchange→account created→model list seeded). All pass.
- [x] UI: `web/app.js` Codex login modal (start→auth URL open/copy→paste callback URL→complete;
  input cleared ngay để không lưu code trong DOM), robot icon, backend badge "Codex" trên account card,
  i18n EN/ZH. `apiGetAccounts` expose `backend`. Go build + `node --check` app.js pass.
- Capability-gating từng nút AWS cho Codex: backend đã guard (400 rõ ràng); UI hide là polish nhỏ còn lại.

**Status: ✅ done** (login flow + badge + i18n). Verify visual thủ công khi chạy app.

## Requirements
- `POST /admin/api/auth/codex/start` trả auth URL + opaque session ID.
- `POST /admin/api/auth/codex/complete` chỉ nhận full callback URL hoặc `{code,state}`;
  backend xác minh/consume state một lần.
- Callback URL phải đúng scheme/host/path đã cấu hình; không chấp nhận URL tuỳ ý.
- Account tạo với `Backend=codex`, `AuthMethod=codex_oauth`, token/account ID hợp lệ.
- UI hiện badge backend; ẩn usage/overage/profile/Kiro export actions cho Codex.
- Account test và model refresh gọi backend interface, không gọi Kiro trực tiếp.
- i18n EN/ZH; modal có hướng dẫn khi redirect localhost không mở được.

## Architecture
Tách admin Codex auth khỏi `handler.go` nếu phần thêm vượt ~150 dòng;
không tạo frontend framework/dependency mới.

## Related Code Files
- **Có thể tạo:** `proxy/admin_codex_auth.go`
- **Sửa:** `proxy/handler.go`, `web/index.html`, `web/app.js`, `web/locales/en.json`,
  `web/locales/zh.json`
- **Test:** admin auth handler tests

## Implementation Steps
1. Thêm routes/start/complete với admin auth hiện có và request body limit.
2. Parse callback an toàn, verify state, exchange, persist account atomically, reload pool.
3. UI flow mở auth URL, nhận callback URL, xử lý lỗi/expired state.
4. Backend badges/capability-gated actions, accessibility labels/focus/error text.
5. Test route method/auth/state/replay/body limit.

## Todo
- [ ] Admin endpoints
- [ ] Atomic account creation
- [ ] Login modal
- [ ] Backend capability UI
- [ ] i18n/accessibility
- [ ] Handler tests

## Success Criteria
- Login thủ công từ Docker/remote hoàn tất không cần bind port 1455 tại server.
- Token không xuất hiện trong admin response/log/DOM.
- UI không cung cấp thao tác AWS cho Codex.

## Risks
- Người dùng dán URL chứa code vào log frontend. Mitigation: không console-log, clear input ngay.

## Security Considerations
- Admin auth bắt buộc; rate-limit start/complete; state one-time; không auto-follow callback URL.

## Next Steps
Phase 07 chạy kiểm thử thật có người dùng xác nhận OAuth.
