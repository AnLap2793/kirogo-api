---
status: planned
priority: high
blockedBy: []
blocks: []
cliproxyapiRepo: https://github.com/router-for-me/CLIProxyAPI # đã xác nhận 2026-07-26
cliproxyapiCommit: f3e36f19c0882a76a46a565133a5c181f840ea4e
---

# OpenAI Codex OAuth Backend

## Overview
Thêm tài khoản ChatGPT/Codex OAuth làm upstream song song với Kiro/AWS. Giữ nguyên
`/v1/messages`, `/v1/chat/completions`, `/v1/responses`; không đổi hành vi Kiro.

## Quyết định đã chốt
- `Account.Provider` giữ nghĩa identity provider; field upstream mới là `Backend`.
- `Backend` chỉ có `kiro|codex`; rỗng tương đương `kiro`; giá trị lạ bị reject.
- Dùng `BackendRequest` envelope giữ request nguồn + `KiroPayload`; không coi
  `KiroPayload` là normalized format và không xây abstraction provider tổng quát.
- Model được chọn backend trước khi map alias. Chỉ failover giữa account cùng backend.
- Prefix `kiro/` và `codex/` cho phép chọn rõ; model không prefix phải có một owner.
  Model mơ hồ trả 400. Alias cũ `auto`, `gpt-4o`, `gpt-4`, `gpt-3.5-turbo` thuộc Kiro.
- Codex model catalog được nạp tĩnh khi startup; không dùng optimistic "supports all".
- Các API usage/overage/profile/export kiểu Kiro bị gate `Backend==kiro`.
- Codex implement reasoning replay ngay; không quảng cáo multi-turn trước phase 05.
- OAuth complete bắt buộc full callback URL hoặc `{code,state}`; code-only bị reject.
- Không persist Codex ID token; chỉ lưu access/refresh token, account ID, email, expiry.
- Không thêm OpenAI API-key/OpenRouter trong scope này.
- Phase 00 là feasibility gate bắt buộc. Phase 01–07 không bắt đầu trước kết luận GO.
- `Backend` được resolve/validate **trước** external_idp JWT-issuer detection ở mọi
  Add/Update/import boundary; token issuer `auth.openai.com` không bao giờ bị classify
  thành external_idp Kiro.
- `KiroStreamCallback` mở rộng optional `OnOutputItem` ngay phase 01 (no-op với Kiro)
  để phase 05 không phải đổi interface sau khi đã wire 7 call sites.
- Codex refresh: on-demand trước call khi token sắp hết hạn, coalesced; không tham gia
  Kiro refresh batch. Background scheduler riêng cho Codex ngoài scope.
- Stats nội bộ cho Codex: chỉ RequestCount/ErrorCount + token usage từ SSE;
  không dùng các field credits/UsageLimit/Overage của AWS.
- Suffix `-thinking` được strip tại model resolver (trước backend selection);
  `Thinking=true` với Codex map sang `reasoning` params theo commit pin (xác nhận
  phase 00), với Kiro giữ hành vi hiện tại.
- `/v1/models` công khai merge catalog cả hai backend, model Codex mang prefix `codex/`.

## Contract cốt lõi
```go
type BackendRequest struct {
    Source RequestFormat // claude | chat_completions | responses
    Raw []byte           // bản gốc, không mutate
    Claude *ClaudeRequest
    Chat *OpenAIRequest
    Responses *ResponsesRequest
    ExpandedChat *OpenAIRequest // history local của /v1/responses đã expand
    Kiro *KiroPayload
    ClientModel string
    Thinking bool
    SessionKey string
}

type TokenResult struct {
    AccessToken, RefreshToken, AccountID, Email, ProfileArn string
    ExpiresAt int64
}

type Backend interface {
    Kind() BackendKind
    Call(context.Context, *config.Account, *BackendRequest, *KiroStreamCallback) error
    ListModels(context.Context, *config.Account) ([]ModelInfo, error)
    Refresh(context.Context, *config.Account) (TokenResult, error)
}
```

## Phases
| # | Phase | Trạng thái | Phụ thuộc |
|---|---|---|---|
| 00 | [Protocol feasibility spike](phase-00-protocol-feasibility-spike.md) | ✅ GO | - |
| 01 | [Contracts và config](phase-01-backend-contracts-and-config.md) | ✅ done | 00 (GO) |
| 02 | [Cô lập Kiro và routing](phase-02-kiro-isolation-and-routing.md) | ✅ done | 01 |
| 03 | [Codex OAuth](phase-03-codex-oauth.md) | ✅ done | 01 |
| 04 | [Codex protocol/backend](phase-04-codex-backend-protocol.md) | ✅ done | 02, 03 |
| 05 | [Reasoning replay](phase-05-reasoning-replay.md) | ✅ done | 04 |
| 06 | [Admin UI](phase-06-admin-ui.md) | ✅ done | 03, 04 |
| 07 | [Test, verify, docs](phase-07-testing-and-docs.md) | 🔄 tests+docs done; race+real-verify deferred | 05, 06 |

## Success Criteria
- Phase 00 kết luận GO bằng OAuth, direct Responses, refresh rotation và signed reasoning
  multi-turn thật; NO-GO dừng toàn bộ implementation.
- Kiro regression: `go test ./...` xanh; request Kiro cũ không đổi output/routing.
- Ba endpoint công khai chạy stream/non-stream qua Codex, gồm tool calls và usage.
- Model không bao giờ failover chéo backend; cold start không route nhầm.
- Codex OAuth refresh rotation persist atomically, không log credential.
- Multi-turn reasoning giữ `encrypted_content`; invalid signature xoá replay cache.
- Account Codex không bị gọi API AWS usage/overage/profile/export.

## Rủi ro
- Endpoint nội bộ ChatGPT có thể đổi; protocol pin theo CLIProxyAPI commit trong frontmatter.
- Dùng subscription ChatGPT ngoài client chính thức có rủi ro ToS/khoá tài khoản.

## Câu hỏi chưa giải quyết
- Không còn blocker thiết kế. Tên model Codex cụ thể phải lấy từ catalog đã pin tại lúc triển khai,
  không hardcode tên phỏng đoán trong plan.
- (Đã đóng 2026-07-26) URL repo CLIProxyAPI xác nhận resolve đúng commit `f3e36f19`;
  `internal/auth/codex/` và `codex_executor.go` (`applyCodexHeaders`) tồn tại tại commit pin.
