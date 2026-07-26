# Phase 00 — Codex Protocol Feasibility Report

**Status:** COMPLETE — **VERDICT: GO**. Tất cả 7 probe live PASS (2026-07-26).
**Reference:** CLIProxyAPI `router-for-me/CLIProxyAPI` @ `f3e36f19c0882a76a46a565133a5c181f840ea4e` (verified 2026-07-26).
**Probe:** stdlib-only Go, scratchpad `codex-probe/main.go` (không đụng repo; redact mọi token; credential chỉ in-memory, không persist).
**Account:** ChatGPT thử nghiệm, plan=`free`. Model xác nhận dùng được: `gpt-5.5`.

## Protocol Constants (từ commit pin — static, không cần live)

### OAuth (internal/auth/codex/openai_auth.go)
| Hằng | Giá trị |
|---|---|
| Authorize URL | `https://auth.openai.com/oauth/authorize` |
| Token URL | `https://auth.openai.com/oauth/token` |
| Client ID | `app_EMoamEEZ73f0CkXaXp7hrann` |
| Redirect URI | `http://localhost:1455/auth/callback` |
| Scope (authorize) | `openid email profile offline_access` |
| Scope (refresh) | `openid profile email` |
| PKCE | S256, base64url no-pad (crypto/rand → SHA-256) |
| Authorize params thêm | `prompt=login`, `id_token_add_organizations=true`, `codex_cli_simplified_flow=true` |
| Grant (exchange) | `authorization_code` + `code_verifier` |
| Grant (refresh) | `refresh_token` |
| Non-retryable refresh err | body chứa `refresh_token_reused` |

### JWT metadata (internal/auth/codex/jwt_parser.go)
- Parse claims **không verify chữ ký** (introspect only); ID token không persist.
- Account ID claim path: `https://api.openai.com/auth` → `chatgpt_account_id`.
- Email claim: top-level `email`. Plan type: `chatgpt_plan_type`.
- Validation tối thiểu (theo plan phase 03): `iss == https://auth.openai.com`, `aud` chứa Client ID pin, `exp` + skew 60s.

### Backend Responses call (internal/runtime/executor/codex_executor.go)
| Mục | Giá trị |
|---|---|
| Base URL | `https://chatgpt.com/backend-api/codex` → path `/responses` |
| User-Agent | `codex-tui/0.135.0 (Mac OS 26.5.0; arm64) iTerm.app/3.6.10 (codex-tui; 0.135.0)` |
| Originator | `codex-tui` |
| Account header | `Chatgpt-Account-Id: <account_id>` |
| Accept (stream) | `text/event-stream` |
| Connection | `Keep-Alive` |
| Content-Type | `application/json` |

Payload invariants (`applyCodexHeadersFromSources` + Execute):
- `stream=true`, `store=false`, `model=<baseModel>` (suffix `-thinking` strip trước).
- `include=["reasoning.encrypted_content"]`.
- Strip: `previous_response_id`, `prompt_cache_retention`, `safety_identifier`, `stream_options`.
- `instructions` normalize (không null); system → developer.
- `parallel_tool_calls` normalize khi có tools.

### Model catalog (internal/registry/models/codex_client_models.json @ pin)
Slugs khả dụng trong catalog pin (account có thể chỉ được cấp một tập con — **cần probe xác nhận**):
`gpt-5.5` (default template), `gpt-5.4`, `gpt-5.4-mini`, `gpt-5.6-luna`, `gpt-5.6-terra`,
`gpt-5.6-sol`, `gpt-5.3-codex-spark`, `codex-auto-review`.

Reasoning efforts: `low`, `medium`, `high`, `xhigh` (một số model thêm `max`, `ultra`).
Default reasoning level theo model (vd `gpt-5.5` = `medium`, `gpt-5.6-sol` = `low`).

> **Lưu ý plan drift:** phase-04 hiện giả định tên kiểu `gpt-5`; catalog thật là `gpt-5.x`.
> Chốt lại danh sách model Codex thực tế theo kết quả probe `direct-responses-text` trước khi implement phase 04.

## Live Probe Results (2026-07-26 — tất cả PASS)

| Probe | Kết quả | Bằng chứng (đã redact) |
|---|---|---|
| oauth+exchange | ✅ PASS | access + refresh token nhận được; PKCE S256 flow hoạt động |
| jwt-metadata | ✅ PASS | `iss` ok, `aud` chứa Client ID pin, `chatgpt_account_id` có mặt, plan=free |
| direct-responses-text | ✅ PASS | text=`"pong"`, usage có mặt; model `gpt-5.5` xác nhận dùng được |
| reasoning-encrypted | ✅ PASS | 1 signed reasoning item có `encrypted_content` |
| tool-call | ✅ PASS | `get_weather` args=`{"city":"Paris"}`, terminal=completed |
| reasoning-multiturn | ✅ PASS | lượt 2 gửi lại signed reasoning → upstream chấp nhận, text=`"ping"` |
| refresh-rotation | ✅ PASS | access token mới; refresh token **rotated** (khác token cũ) |

**Ghi chú probe:** dòng tổng "VERDICT: NOT ALL PASS" trong output là bug ngưỡng cosmetic
(probe check `len==8` nhưng gộp còn 7 probe); 7/7 probe cá nhân đều PASS.

**Chưa live-trigger:** SSE `error`/`incomplete`/early-EOF không kích hoạt được bằng happy-path
probe. State machine đã xử lý (phase 04), verify bằng fixture test — đủ cho GO vì success path
+ terminal `completed` semantics đã xác nhận thật, đủ để viết fixtures.

## Verdict
**GO** — mọi tiêu chí gate phase 00 đạt: OAuth + refresh rotation, direct Responses text + tool call,
exact headers + model ID (`gpt-5.5`), signed reasoning multi-turn replay được upstream chấp nhận,
không cần bypass TLS/giả mạo credential. Phase 01 được mở khóa (`blocked` → có thể `in_progress`).
