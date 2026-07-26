# Phase 00: Codex Protocol Feasibility Spike

## Context Links
- [Overview](plan.md)
- CLIProxyAPI commit pin trong frontmatter `plan.md`
- `$CLAUDE_JOB_DIR/tmp` cho probe script và dữ liệu tạm

## Overview
- **Priority:** gate bắt buộc
- **Status:** pending
- Xác minh upstream Codex đang hoạt động trước khi sửa production code. Phase 01–07
  bị block cho tới khi có quyết định **GO**.

## Requirements
- Dùng account thử nghiệm riêng; người dùng hoàn tất OAuth tương tác.
- Probe chỉ nằm trong `$CLAUDE_JOB_DIR/tmp`; không thêm source/dependency/config vào repo.
- Không MITM, bypass TLS hay thu credential ngoài account được người dùng cấp quyền.
- Không commit access token, refresh token, callback code, account ID hoặc response thô.
- Mọi fixture giữ lại phải redact định danh, token, signed content nhạy cảm; preserve schema/event type.

## Probe Matrix
| Probe | Bằng chứng cần thu |
|---|---|
| OAuth PKCE | authorize/token endpoint, issuer, audience, expiry, account-ID claim path |
| Direct Responses | một request text tới `/backend-api/codex/responses` thành công |
| Headers | exact required headers; loại bỏ header không cần bằng thử nghiệm tối thiểu |
| Models | catalog/model ID thực tế account dùng được; không dựa tên phỏng đoán |
| Streaming | event sequence text, usage, completed, incomplete và lỗi đã redact |
| Tool call | function call + arguments delta/done + parallel behavior |
| Refresh | token rotation thành công; token cũ reuse trả lỗi dự kiến |
| Reasoning | response có `reasoning.encrypted_content` đã ký; ghi nhận `reasoning` request params (`effort`/`summary`) upstream chấp nhận |
| Multi-turn | gửi lại signed reasoning item ở lượt 2 và upstream chấp nhận |

## Implementation Steps
1. Viết probe Go/std-lib tối thiểu trong `$CLAUDE_JOB_DIR/tmp`; không sửa repo.
2. Sinh PKCE/state, in auth URL; người dùng đăng nhập và cung cấp callback URL trong phiên.
3. Exchange token, validate metadata, giữ credential chỉ trong memory/tmp job.
4. Gọi direct Responses text; ghi exact request contract sau khi redact.
5. Chạy tool/reasoning/multi-turn/incomplete/error probes; lưu fixtures đã redact vào
   `plans/20260714-codex-oauth-provider/research/` chỉ khi không chứa secret/signed payload thật.
6. Refresh token một lần; xác nhận rotation và behavior khi reuse token cũ mà không lặp nhiều lần.
7. Viết `reports/protocol-feasibility-report.md` với bảng PASS/FAIL và protocol constants.
8. Xoá credential/probe output nhạy cảm khỏi `$CLAUDE_JOB_DIR/tmp` sau khi hoàn tất.

## Go/No-Go Criteria
**GO** chỉ khi tất cả điều kiện đạt:
- OAuth + refresh hoạt động bằng account được phép.
- Direct Responses text và tool call thành công.
- Exact headers và ít nhất một model ID được xác nhận.
- SSE terminal/error semantics đủ để viết fixture tests.
- Lượt 2 có signed reasoning replay được upstream chấp nhận.
- Không cần bypass TLS, giả mạo credential hoặc cơ chế ngoài Codex CLI OAuth flow.

**NO-GO** nếu một điều kiện trên fail hoặc API yêu cầu hành vi không phù hợp security/ToS
của dự án. Khi NO-GO: đặt plan `status: blocked`, ghi blocker; không bắt đầu phase 01.

**CONDITIONAL GO** không được dùng. Nếu reasoning replay chưa xác minh, scope phải được người
dùng phê duyệt lại thành single-turn trước khi sửa plan và triển khai.

## Todo
- [ ] OAuth/account metadata probe
- [ ] Direct text + exact headers/model
- [ ] Tool/SSE/error fixtures
- [ ] Refresh rotation
- [ ] Signed reasoning multi-turn
- [ ] Redaction/security check
- [ ] Feasibility report + GO/NO-GO
- [ ] Xoá credential tạm

## Success Criteria
- Báo cáo ghi commit/reference time, environment, PASS/FAIL từng probe và kết luận GO.
- Fixtures đủ viết test nhưng không chứa credential, account ID hoặc encrypted content thật.
- Phase 01 chỉ chuyển `in_progress` sau kết luận GO.

## Risks
- Endpoint nội bộ thay đổi hoặc account không được bật model cần thiết.
- Refresh-token reuse có thể làm hỏng session thử nghiệm; chỉ chạy theo sequence đã kiểm soát.

## Security Considerations
- Cần người dùng phê duyệt trước khi mở auth URL và gửi request ra OpenAI.
- Không hiển thị/log token. Redact trước khi ghi report/fixture.

## Next Steps
GO → phase 01. NO-GO → dừng plan và đánh dấu blocked.
