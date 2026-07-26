# Phase 03: Codex OAuth

## Context Links
- [Overview](plan.md), [Phase 01](phase-01-backend-contracts-and-config.md)
- CLIProxyAPI commit pin trong `plan.md`: `internal/auth/codex/`

## Overview
- **Priority:** high
- **Status:** ✅ done (2026-07-26) — auth/codex package landed, tests xanh (race deferred: no gcc/cgo local).
- Implement OAuth Authorization Code + PKCE, token exchange/rotation, metadata JWT.

## Kết quả triển khai
- `auth/codex/pkce.go`: PKCE S256 + random state (crypto/rand, base64url no-pad).
- `auth/codex/jwt.go`: parse ID token metadata (no sig verify), validate iss/aud(clientID)/exp(skew 60s)/account-id; không persist ID token (không nằm trong TokenData).
- `auth/codex/oauth.go`: `CodexAuth` (inject *http.Client), GenerateAuthURL, ExchangeCode, Refresh với **stdlib mutex-map coalescing** (không thêm dependency), body-limit + redact lỗi, `IsRefreshTokenReused`.
- `auth/codex/sessions.go`: bounded (256) one-time-consume store, TTL 10ph, state verify, evict-oldest, cleanup; verifier không rời server.
- Tests: exchange success/bad-issuer/wrong-aud/redact, refresh rotate/fallback/coalesce(1 upstream/8 goroutine), session one-time/expiry/mismatch/bounded. Adapter → `proxy.TokenResult` ở Phase 04.

## Requirements
- Authorize `https://auth.openai.com/oauth/authorize`; token `/oauth/token`.
- Client ID và redirect URI lấy đúng commit pin; PKCE S256; scope
  `openid email profile offline_access`; params Codex simplified flow.
- Complete chỉ nhận full callback URL hoặc `{code,state}`; code-only bị reject.
- Session server-side: random state, verifier, createdAt; TTL 10 phút; max entries; one-time
  atomic consume; cleanup định kỳ; không trả verifier.
- Refresh đồng thời được coalesce bằng stdlib mutex-map, không thêm dependency.
- **Refresh trigger:** on-demand trước mỗi call khi token hết hạn hoặc còn dưới
  ngưỡng skew (~5 phút); account Codex không tham gia Kiro refresh batch scheduler.
  Không thêm background scheduler riêng cho Codex trong scope này (YAGNI).
- JWT chỉ dùng metadata nhưng validate tối thiểu cấu trúc, account ID và claims:
  `iss == "https://auth.openai.com"`; `aud` phải chứa OAuth Client ID đã pin;
  `exp` cho phép clock skew 60 giây. Token có issuer/audience khác bị reject.
- Exchange thành công bắt buộc access token, refresh token và account ID.

## Architecture
`auth/codex` không đọc global mutable client. Constructor nhận `*http.Client` đã áp dụng
proxy. Package auth trả type cục bộ `codex.TokenData`; `CodexBackend` adapter map sang
`proxy.TokenResult`, tránh import cycle `auth/codex` → `proxy`. Caller persist atomically rồi sync pool.

## Related Code Files
- **Tạo:** `auth/codex/oauth.go`, `auth/codex/pkce.go`, `auth/codex/jwt.go`
- **Có thể tạo:** `proxy/codex_oauth_sessions.go`
- **Test:** `auth/codex/*_test.go`

## Implementation Steps
1. PKCE bằng `crypto/rand`, SHA-256, base64url no-padding.
2. Build auth URL và exchange/refresh form requests với context + injected client.
3. Parse/validate JWT metadata; không persist ID token.
4. Implement bounded session store và atomic state consume.
5. Persist rotated tokens/account ID/email/expiry qua typed result.
6. Test bằng `httptest.Server`; không gọi OpenAI thật.

## Todo
- [ ] PKCE + URL
- [ ] Exchange + refresh
- [ ] JWT validation
- [ ] Bounded one-time session store
- [ ] Proxy/client injection
- [ ] Unit tests

## Success Criteria
- State reuse, mismatch và expired session đều bị reject.
- Refresh đồng thời chỉ tạo một upstream request.
- Không log code/callback URL/token.

## Risks
- Refresh-token rotation gây reuse. Mitigation: coalesce + persist trước khi release waiters.

## Security Considerations
- TLS only; giới hạn response body; token lỗi được redact khỏi message/log.

## Next Steps
Phase 04 dùng auth client và `TokenResult`.
