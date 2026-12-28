# Bark Channel Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a basic `bark` channel type that posts notification title/body to a self-hosted Bark server using a write-only `device_key`.

**Architecture:** Add `bark` to channel types; implement a dedicated `BarkSender` with strict URL/device-key validation, shared outbound host policy, JSON `POST /push`, redirects disabled and key redaction; extend config redaction/merge; add Web UI fields and tests/docs. No database migration.

**Tech Stack:** Go 1.27, Gin, modernc SQLite, Prometheus client, embedded vanilla JS/CSS UI, Docker E2E, Playwright UI E2E.

**Spec:** `docs/superpowers/specs/2026-12-28-bark-channel-design.md`

## Global Constraints

- 首版只支持 `url`、`device_key`、`timeout_seconds` 三个配置字段；不实现 Bark 高级参数。
- 请求体只包含 `device_key`、`title`、`body`，不附加严重级别、metadata、通知 ID 或页脚。
- `device_key` 为写-only 敏感字段：API/投递快照响应为 `***`，PATCH 省略或 `***` 保留旧值，错误信息不泄露完整值，数据库整段配置继续 AES-256-GCM 加密。
- Bark 出站复用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` SSRF 策略；禁止重定向；仅 2xx 且无显式非 200 `code` 视为成功。
- 文档和示例统一使用 `https://bark.example.com`、`example-device-key` 等占位值，不得写入真实服务器域名或设备密钥。
- 不修改版本号，不自动发版、不部署生产。

## Review Focus

- `url` 输入带 `/push`、末尾 `/`、query、fragment、userinfo、非 http(s) scheme 时行为符合规范。
- `device_key` 省略或 `***` PATCH 时保留原值，旧值不存在时返回 400；新响应及错误片段不包含明文密钥。
- Bark 返回 HTTP 200 但 JSON `code != 200` 时应判失败；HTTP 非 2xx 时应截断并脱敏错误。
- 受限 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 下只允许列表主机；未配置白名单时私有/回环主机被拒绝。
- UI 编辑渠道不回显明文 `device_key`，留空保存保持原密钥。

---

### Task 1: Bark Channel, Config Redaction, and Server Tests

**Files:**
- Create: `internal/channel/bark.go`
- Create: `internal/channel/bark_test.go`
- Modify: `internal/channel/channel.go`
- Modify: `internal/channel/redact.go`
- Modify: `internal/channel/redact_test.go`
- Modify: `internal/channel/config_test.go`
- Modify: `internal/model/model.go`

**Interfaces:**
- `model.ChannelTypeBark ChannelType = "bark"` added to `Valid()`.
- `BarkSender` implements `channel.Sender`; registered in `NewRegistryWithPolicy` and validated by `Registry.ValidateConfig` with shared `webhookHostPolicy`.
- `RedactConfig(model.ChannelTypeBark, raw)` masks `device_key` to `***`.
- `MergeRedactedConfig(model.ChannelTypeBark, existing, patch)` preserves `device_key` when omitted or `***`, errors when no existing key; rejects non-object config through existing helpers.

- [ ] **Step 1: Write failing tests** for config validation (valid base URL, `/push`, invalid scheme/userinfo/query/fragment/path, missing/blank `device_key`, timeout bounds, unknown fields), URL normalization, redaction/merge, successful request payload/headers, HTTP error + redacted snippet, JSON `code != 200`, redirect rejection, and `NOTIFY_WEBHOOK_ALLOWED_HOSTS` allow/deny behavior.
- [ ] **Step 2: Run `go test ./internal/channel ./internal/model`** and confirm tests fail for missing Bark type/implementation.
- [ ] **Step 3: Implement** `ChannelTypeBark` registration, `bark.go` sender/config/validation/HTTP behavior, and redaction/merge cases in `redact.go`.
- [ ] **Step 4: Run `go test ./internal/channel ./internal/model`** and confirm pass.
- [ ] **Step 5: Commit** `internal/model/model.go`, `internal/channel/channel.go`, `internal/channel/bark.go`, tests.

### Task 2: HTTP API Redaction and Persistence Tests

**Files:**
- Modify: `internal/httpapi/api_test.go`
- Test: add `internal/httpapi/bark_test.go` (or focused test in `api_test.go`)

**Interfaces:**
- Uses existing channel HTTP handlers; Bark channel creation accepts `{"name","type":"bark","config":{"url","device_key","timeout_seconds"}}`.
- Response `config.device_key` is `***`; stored channel config can be inspected in package tests via `api.st.GetChannel` to verify old key preservation/new key replacement.

- [ ] **Step 1: Write failing HTTP test** creating Bark channel, listing/getting redaction, invalid config `400`, PATCH omitting `device_key` preserving raw stored key, PATCH `device_key:"***"` preserving, PATCH new key replacing, and PATCH `***` with no existing key error path if feasible.
- [ ] **Step 2: Run `go test ./internal/httpapi`** and confirm failure for missing `bark` support/redaction.
- [ ] **Step 3: Fix any HTTP/service integration gaps** (expected minimal once Task 1 completes; service channel validation/update and redaction are shared).
- [ ] **Step 4: Run `go test ./internal/httpapi`** and confirm pass.
- [ ] **Step 5: Commit** HTTP tests/fixes.

### Task 3: Web Console Bark Form and Browser E2E

**Files:**
- Modify: `web/app.js`, `web/styles.css` only if needed
- Modify: `web/README.md`
- Modify: `scripts/ui_test.mjs`

**Interfaces:**
- `CHANNEL_TYPE_LABELS.bark = 'Bark'`; type selector option `bark`.
- Form field IDs: `#channel-bark-url`, `#channel-bark-device-key`, `#channel-bark-timeout`.
- `renderChannelConfigFields` renders Bark fields; `readChannelConfig` returns `{url, timeout_seconds}` plus `device_key` only when non-empty and not `***`.
- Summary shows URL and `device_key=***`.

- [ ] **Step 1: Add browser test coverage** in `scripts/ui_test.mjs`: create Bark channel with example URL/device key, assert response redacts key and summary hides key; edit timeout/URL leaving key blank, assert PATCH succeeds and existing key summary remains masked.
- [ ] **Step 2: Implement** UI labels, form rendering, config reading, and summary; add minimal styles only if existing styles are insufficient.
- [ ] **Step 3: Validate** with JS syntax/Chromium UI flow if Node/Playwright unavailable locally, plus `node scripts/ui_test.mjs` in CI; update `web/README.md`.
- [ ] **Step 4: Commit** UI and browser test changes.

### Task 4: Docker E2E Mock Bark

**Files:**
- Modify: `scripts/e2e_test.py`

**Interfaces:**
- Mock HTTP server handles `POST /push` with JSON `{"code":200,"message":"success","timestamp":...}` and records payload in webhook log or dedicated Bark log.
- E2E creates Bark channel with mock URL (base without `/push`) and `device_key`; sends notification through admin channel; verifies delivered, payload has only `device_key`/`title`/`body`, response hides key; PATCH preserving key and resending verifies old key retained.

- [ ] **Step 1: Add E2E assertions** and verify current script fails as expected.
- [ ] **Step 2: Add mock handler and channel flow** in `scripts/e2e_test.py`.
- [ ] **Step 3: Run `python3 scripts/e2e_test.py --build`** and confirm all checks pass; clean generated `__pycache__`.
- [ ] **Step 4: Commit** `scripts/e2e_test.py`.

### Task 5: Documentation, Full Verification, and PR

**Files:**
- Modify: `README.md`, `AGENTS.md`, `docs/api.md`, `docs/design.md`, `docs/integration.md`, `docs/operations.md`
- Verify: docs examples use placeholders only; no real Bark domain/device key added.

- [ ] **Step 1: Update documentation** for `bark` channel type, basic config, request format, write-only redaction/PATCH semantics, SSRF allowlist, troubleshooting and supported types.
- [ ] **Step 2: Run full checks**: `make check`, `make test-race`, `make scripts-test`, `make release-check` (version unchanged), and `python3 scripts/e2e_test.py --build`.
- [ ] **Step 3: Review diff**, verify no sensitive values in docs, commit changes with coding-bot identity, push only the `feat/bark-channel` branch via `with-coding-bot`, and open a public-repo PR to `main` via coding-bot. Do not Approve/merge/release/deploy.
