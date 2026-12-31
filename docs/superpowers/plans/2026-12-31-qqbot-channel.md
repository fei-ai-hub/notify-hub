# QQ 官方机器人渠道 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为 notify-hub 增加 QQ 官方机器人单向通知渠道：共享加密机器人账号、`qq_bot` 渠道、独立 `bot-bridge` Node.js 服务、专用内部网络、手动凭证主路径，以及受许可与平台验证约束的 P1 扫码绑定/目标辅助。

**Architecture:** notify-hub 继续负责账号/渠道配置、加密存储、路由、投递历史、重试和管理台；`bot-bridge` 只保存内存凭证、维护 QQ 官方 SDK WebSocket 连接并通过内部 HTTP API 执行单向文本发送。两容器通过仅含二者的 `notify-hub_default` 网络通信，bot-bridge 不发布任何宿主机端口；P0 手动填写 AppID/AppSecret，P1 在 connector 许可和平台验证通过后增加同源扫码绑定与最近 openid 捕获。

**Tech Stack:** Go 1.27.5、Gin、modernc SQLite、AES-256-GCM（现有 `internal/secure`）、Node.js `22.24.0-alpine3.24`、`@tencent-connect/qqbot-nodejs@1.1.0`、可选 `@tencent-connect/qqbot-connector@1.2.0`（UNLICENSED）、`rsc.io/qr@v0.2.0`（P1 SVG 二维码）、Docker Compose、Playwright、Python Docker E2E。

**Spec:** `docs/superpowers/specs/2026-12-31-qqbot-channel-design.md`

## Global Constraints

- 只新增 `qq_bot` 渠道类型与 `qq_bot_accounts` 共享账号；不复用、不修改现有 `im_push_bridge` / DSH 协议，不改动既有 Webhook、SMTP、Bark、日志渠道数据。
- 严格单向发送：群聊 `group` / 单聊 `c2c`，文本仅为 `<title>\n<content>`；不支持回复、对话、命令、富媒体、其他 IM 平台，不提供 bot-bridge 独立 Web UI。
- 账号凭证只加密存于 notify-hub SQLite：`client_secret` 列为 AES-256-GCM 密文；API/列表/快照/日志/错误响应中一律不出现明文或摘要，API 掩码固定为 `***`；`app_id` 创建后不可修改；`bind_session_id` 只是创建/更新账号请求的顶层临时控制字段，不落库。
- 渠道配置固定字段：`account_id`、`target_type`（`group`/`c2c`）、`target_id`、`sandbox`（默认 `false`）、`timeout_seconds`（1-120，默认 10）；未知字段返回 `400 invalid_request`。
- 投递快照 `channel_config` 只含非敏感渠道字段，绝不包含 `client_secret`、AppID 或 token；账号缺失/无法解密/账户不可读在路由发送中记为 `skipped`/`channel_unavailable` 且不调用 bot-bridge；实际调用后的失败记为 `failed`。
- `NOTIFY_BOT_BRIDGE_URL` 默认固定 `http://bot-bridge:8080`；专用内部客户端禁止重定向、限制响应体、不经过 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`，也不把 `bot-bridge` 加入该白名单。
- bot-bridge 不配置 `ports:`，不发布宿主机端口；仅加入 `notify-hub_default` external 网络；该网络只允许 notify-hub 与 bot-bridge 两个成员；无内部 token 是依赖该网络边界的明确决定，边界扩大前必须恢复鉴权。
- Node 运行时精确固定 `node:22.24.0-alpine3.24`；SDK 精确 `@tencent-connect/qqbot-nodejs@1.1.0`（MIT）；connector 精确 `@tencent-connect/qqbot-connector@1.2.0`（UNLICENSED，仅在许可确认后用于 P1）；提交 `package-lock.json`，构建用 `npm ci`，不依赖 `latest`。
- bot-bridge 容器固定 `user: "10001:10001"`、`HOME=/tmp`、只读根文件系统、`/tmp` tmpfs、`cap_drop: [ALL]`、`no-new-privileges:true`、`init: true`；健康检查使用 Node `fetch`。
- 每账号默认最大并发发送 4（`BOT_BRIDGE_MAX_CONCURRENT_SENDS_PER_ACCOUNT` 范围 1-32）；`timeout_seconds` 是等待连接/token 就绪与发送的总预算；超时预算内取不到并发名额返回 `bridge_busy`（503），等待连接/发送耗尽返回 `bridge_timeout`（504）；桥内不自动重试平台请求。
- 内部错误统一 `{error:{code,message}}`，错误消息最多 512 字节并脱敏；日志/错误不得含 secret、access token、消息正文；openid 只作为业务字段/渠道快照出现。
- 账号同步只覆盖至少被一个 `qq_bot` 渠道引用的账号（渠道禁用仍保留连接）；启动/变更同步并周期对账 30 秒；发送前遇到 `account_unavailable` 最多重新同步并重试一次；同步失败不阻塞 `/readyz`。
- 迁移 `016_qq_bot_accounts.sql` 只新增表，不改既有表；升级前停 notify-hub 并备份数据目录，`NOTIFY_SECRET_KEY` 需单独备份；回滚使用升级前数据库备份与旧固定镜像。
- 不修改版本号、不自动发版、不触发 release、不部署生产；实现分支为 `feat/qqbot-channel`，提交身份使用现有 coding-bot，不 Approve/合并 PR。
- 所有示例与文档使用占位值，不写入真实 AppID/AppSecret/openid/设备密钥或代理凭据。

## Review Focus

- **凭证泄漏边界**：账号创建/更新响应、列表、投递快照、错误、日志、绑定会话轮询/二维码接口在任意输入（含平台错误回显 secret/token/正文）下都不得泄露明文 secret；由 Task 3/4/6/7/11 的脱敏断言覆盖。
- **引用与生命周期**：被引用账号删除返回 `409 qq_bot_account_in_use`；最后一个渠道解除/删除后桥连接释放；缺失或无法解密账号被路由记为 `skipped/channel_unavailable` 而非失败，禁用渠道不调用桥；由 Task 2/3/4/5 覆盖。
- **桥超时/并发/恢复**：并发信号量不会无界排队，满额且预算耗尽返回 `bridge_busy`，等待连接/平台耗尽返回 `bridge_timeout`；只有 `account_unavailable` 触发一次重同步重试，平台错误不自动重试；由 Task 4/6/7 覆盖。
- **输入与归属边界**：未知字段、不可变 `app_id`、控制字符/超长目标 ID、超长正文不截断、绑定会话属于其他管理员凭据/TTL/一次性/重启失效；由 Task 2/3/4/11/12 覆盖。
- **部署安全边界**：bot-bridge 无端口发布、只读非 root、仅 notify-hub_default 两个成员、固定内部 URL；由 Task 8 的镜像/E2E 检查与 Task 10 的文档/部署验证覆盖。

## File Structure

- `internal/model/model.go`：新增 `ChannelTypeQQBot`、`QQBotAccount`。
- `internal/store/migrations/016_qq_bot_accounts.sql`：新表；`internal/store/qqbot_accounts.go`：账号 CRUD/加密；`store.go` 接口更新；`migration_test.go`、`qqbot_accounts_test.go`。
- `internal/channel/qq_bot.go`、`redact.go`、`channel.go`、测试：配置解析/校验/脱敏、可选 sender 注入。
- `internal/service/qqbot_accounts.go`、`channels.go`、`service.go`、测试：账号用例、引用校验、投递前可用性解析、同步通知钩子。
- `internal/qqbot/client.go`、`sender.go`、`sync.go`、`redact.go`、`bind_sessions.go`、`qr.go`、测试：内部 HTTP 客户端、发送器、同步器、P1 内存绑定会话与二维码。
- `internal/httpapi/qqbot_account_handlers.go`、`qqbot_bind_handlers.go`、`handlers.go`、`middleware.go`、`router.go`、测试：账号/绑定/目标/状态接口、管理员 principal 上下文。
- `internal/config/config.go`、`cmd/notify-hub/main.go`：`NOTIFY_BOT_BRIDGE_URL`、依赖装配与生命周期。
- `bot-bridge/package.json`、`package-lock.json`、`Dockerfile`、`.dockerignore`、`src/{server,app,config,errors,accounts}.js`、`src/adapters/qq/*`、`test/*.test.js`：Node 内部服务、QQ adapter、P1 connector/目标捕获。
- `web/app.js`、`web/styles.css`、`web/README.md`、`scripts/ui_test.mjs`：机器人账号标签/弹窗、`qq_bot` 渠道表单与摘要、P1 扫码/目标辅助。
- `compose.yaml`、`compose.e2e.yaml`、`.github/workflows/ci.yml`、`.github/workflows/release.yml`、`scripts/e2e_test.py`：内部 URL、双容器 E2E、CI/第二镜像发布。
- `docs/api.md`、`docs/design.md`、`docs/operations.md`、`docs/integration.md`、`README.md`、`AGENTS.md`、`docs/qqbot-platform-validation.md`：接口、部署/备份/网络约束与验证记录。

---

### Task 0: 平台 Go/No-Go 前置门槛（阻塞）

**Files:**
- Create: `docs/qqbot-platform-validation.md`

**Interfaces:**
- 产出非敏感验证结论：SDK/Node 精确版本、官方 API/WS 域名与 `sandbox` 映射、AppID 格式、文本最大长度、主动发送结果、URL 白名单要求、connector 许可决定；后续任务只读取本文件记录的值，不猜平台限制。

- [ ] **Step 1: 用真实 QQ 机器人（优先沙箱）执行隔离验证**

  在仓库外用临时脚本/容器运行 `node:22.24.0-alpine3.24` + `@tencent-connect/qqbot-nodejs@1.1.0`，凭证只通过临时环境变量提供且不写入 shell history/仓库。验证并记录：

  1. WebSocket Gateway 能完成 token、HELLO、IDENTIFY、READY 且保持连接；
  2. 对目标群 `group_openid` 与单聊 `user_openid` 各主动发送一条文本（不带 `msg_id`），记录成功或官方错误码/消息；
  3. 若文本含 URL，记录平台 URL 白名单要求；
  4. 核对当前 AppID 格式、文本长度上限、正式/沙箱 API 与 token base URL（或沙箱是否仍独立）；把 `sandbox` 布尔值应映射到哪些 SDK `baseUrl`/`tokenBaseUrl` 写清楚；
  5. 核查 `@tencent-connect/qqbot-connector@1.2.0` 的 UNLICENSED 条款是否允许随内部容器镜像分发；没有明确许可结论时标记 P1 不实施。

- [ ] **Step 2: 判定并停止或继续**

  若 WS 不能连接或任一目标无法主动发送，立即停止后续实现，在 `docs/qqbot-platform-validation.md` 记录失败原因和错误码，不绕过平台限制。只有 WS 与目标主动发送均成功才继续。

- [ ] **Step 3: 记录并提交**

  文档只写非敏感结论（不含 AppID/secret/openid/token），包含验证日期、版本、域名、长度限制、结果与 P1 许可结论。

```bash
git add docs/qqbot-platform-validation.md
git commit -m "docs: record QQ bot platform validation"
```

---

### Task 1: QQ 机器人账号表、模型与加密存储

**Files:**
- Modify: `internal/model/model.go`
- Create: `internal/store/migrations/016_qq_bot_accounts.sql`
- Modify: `internal/store/store.go`
- Create: `internal/store/qqbot_accounts.go`
- Test: `internal/store/qqbot_accounts_test.go`, `internal/store/migration_test.go`

**Interfaces:**
- `model.ChannelTypeQQBot ChannelType = "qq_bot"`，加入 `Valid()`。
- `model.QQBotAccount{ID, Name, AppID, ClientSecret string; CreatedAt, UpdatedAt time.Time}`，其中 `ClientSecret` 标记 `json:"-"`。
- Store 新方法：`CreateQQBotAccount(ctx, *model.QQBotAccount) error`、`GetQQBotAccount(ctx, id string) (*model.QQBotAccount, error)`、`ListQQBotAccounts(ctx) ([]model.QQBotAccount, error)`、`UpdateQQBotAccount(ctx, *model.QQBotAccount) error`、`DeleteQQBotAccount(ctx, id string) error`；不存在的 Get/Update/Delete 返回 `store.ErrNotFound`，唯一冲突返回 `store.ErrConflict`。

- [ ] **Step 1: 写失败测试**

  在 `qqbot_accounts_test.go` 断言：创建后原始 `client_secret` 列以 `enc:v1:` 开头且不含明文；`Get` 返回原明文；更新 secret 后密文变化、旧明文不残留；错误密钥读取失败；重复 `name` 与 `app_id` 均映射 `ErrConflict`；删除后 Get 返回 `ErrNotFound`。在 `migration_test.go` 按现有旧库辅助方式先应用 001-015、写入既有渠道/通知，再重开应用 `016_qq_bot_accounts.sql`，断言新表列与唯一约束存在且既有数据完整、`schema_migrations` 记录 016。

- [ ] **Step 2: 运行测试确认失败**

  Run: `go test ./internal/store -run 'QQBot|Migration016'`
  Expected: FAIL（缺少类型、表、方法）。

- [ ] **Step 3: 实现**

  迁移 SQL 只创建：

  ```sql
  CREATE TABLE qq_bot_accounts (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    app_id TEXT NOT NULL UNIQUE,
    client_secret TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
  );
  ```

  在 `qqbot_accounts.go` 使用 `s.cipher.Encrypt([]byte(account.ClientSecret))` 写入密文列，读取时 `Decrypt`；对明文为空或非加密值拒绝解密，错误信息不含明文/密文。

- [ ] **Step 4: 运行测试确认通过**

  Run: `go test ./internal/store`
  Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/model/model.go internal/store/migrations/016_qq_bot_accounts.sql internal/store/store.go internal/store/qqbot_accounts.go internal/store/qqbot_accounts_test.go internal/store/migration_test.go
git commit -m "feat: add encrypted QQ bot account storage"
```

---

### Task 2: `qq_bot` 渠道配置校验与账号引用

**Files:**
- Create: `internal/channel/qq_bot.go`, `internal/channel/qq_bot_test.go`
- Modify: `internal/channel/channel.go`, `internal/channel/redact.go`, `internal/channel/redact_test.go`, `internal/channel/config_test.go`
- Modify: `internal/service/channels.go`, `internal/service/service_test.go` 或新增 `channels_qqbot_test.go`

**Interfaces:**
- `channel.QQBotConfig{AccountID, TargetType, TargetID string; Sandbox bool; TimeoutSeconds int}`。
- `channel.ParseQQBotConfig(raw json.RawMessage) (QQBotConfig, error)` 返回归一化值；`channel.QQBotAccountID(raw json.RawMessage) (string, error)` 只取/校验账号引用。
- `ValidateConfig(ChannelTypeQQBot, raw)` 校验上述字段；`RedactConfig` 对 `qq_bot` 返回不含秘密的配置副本；`MergeRedactedConfig` 对 `qq_bot` 接受整体 patch 并由服务层重新校验。

- [ ] **Step 1: 写失败测试**

  覆盖：有效配置默认 `sandbox=false`、`timeout_seconds=10`；显式 `timeout_seconds` 0/121/非整数失败，1/120 成功；`target_type` 仅 `group`/`c2c`；`target_id` 去空白后 1-256 Unicode 字符且禁止控制字符；`account_id` 去空白后非空；未知字段、缺失必填字段失败；`RedactConfig` 不改变非敏感字段且不含 secret 键。

- [ ] **Step 2: 运行测试确认失败**

  Run: `go test ./internal/channel -run QQBot`
  Expected: FAIL。

- [ ] **Step 3: 实现配置解析与渠道服务引用校验**

  `qq_bot.go` 用带指针的临时字段区分省略 `timeout_seconds` 与显式 0，并使用 `decodeConfig` 拒绝未知字段；校验/归一化后返回 `QQBotConfig`。`Service.CreateChannel`/`UpdateChannel` 在 `ValidateConfig` 后，对 `qq_bot` 调用 `channel.QQBotAccountID` 并 `store.GetQQBotAccount`：`store.ErrNotFound` 返回 `ErrInvalidInput`（`400 invalid_request`），其他读取/解密错误按内部错误返回且不泄露密文。不要在渠道配置中注入账号 secret。

- [ ] **Step 4: 运行测试确认通过**

  Run: `go test ./internal/channel ./internal/service -run 'QQBot|Channel'`
  Expected: PASS；现有 `im_push_bridge` 测试不受影响。

- [ ] **Step 5: 提交**

```bash
git add internal/channel internal/service/channels.go internal/service/*test.go
git commit -m "feat: validate qq_bot channel configuration"
```

---

### Task 3: 机器人账号服务、管理员 API 与 principal 上下文

**Files:**
- Create: `internal/service/qqbot_accounts.go`, `internal/service/qqbot_accounts_test.go`
- Create: `internal/httpapi/qqbot_account_handlers.go`, `internal/httpapi/qqbot_accounts_test.go`
- Modify: `internal/service/service.go`, `internal/httpapi/handlers.go`, `internal/httpapi/middleware.go`, `internal/httpapi/router.go`, `internal/httpapi/audit_test.go`

**Interfaces:**
- Service：`QQBotAccountInput{Name, AppID, ClientSecret string}`、`QQBotAccountPatch{Name, ClientSecret *string}`；`ListQQBotAccounts`、`GetQQBotAccount`、`CreateQQBotAccount`、`UpdateQQBotAccount`、`DeleteQQBotAccount`。
- 错误：`ErrQQBotAccountNotFound`、`ErrQQBotAccountInUse`、`ErrQQBotAccountAppIDMismatch`（映射 `409 qq_bot_account_app_id_mismatch`；`ErrQQBotAccountInUse` 映射 `409 qq_bot_account_in_use`；不存在映射 `404 qq_bot_account_not_found`）。
- 路由：`GET/POST /api/v1/qqbot-accounts`、`GET/PATCH/DELETE /api/v1/qqbot-accounts/:id`，全部仅管理员会话/管理员密钥。
- Principal：鉴权中间件为 admin key 设置 `admin-key:<id>`，为 Web 会话设置 `session:<id>`；提供 `adminPrincipalFrom(c *gin.Context) string`。

- [ ] **Step 1: 写失败测试**

  HTTP 测试覆盖：管理员密钥和已登录 Web 会话均能 CRUD；发送密钥返回 403；创建/列表/详情响应 `client_secret` 恒为 `***`；PATCH 省略或传 `***` 保留原密钥，传新值替换；PATCH 请求包含 `app_id`（无论值）返回 400；创建重复 name/app_id 返回 409；缺少/非法 name（去空白后 1-100 Unicode）、app_id（1-64 位数字，按 Task 0 复核结果）、client_secret（去空白后 1-256 Unicode、禁控制字符）返回 400；创建时传 `***` 作为 secret 返回 400；删除仍被 `qq_bot` 渠道引用返回 409 且不删除；解除引用后删除成功；日志不含 secret；不同管理员凭据得到不同 principal 标识。

- [ ] **Step 2: 运行测试确认失败**

  Run: `go test ./internal/httpapi -run QQBot`
  Expected: FAIL。

- [ ] **Step 3: 实现服务、处理器与 principal**

  账号 view 固定返回 `client_secret:"***"`，不序列化模型中的明文；删除前列出全部渠道，仅检查 `type == qq_bot` 并通过 `channel.QQBotAccountID` 匹配引用，命中返回 `ErrQQBotAccountInUse`。PATCH 的 `app_id` 由 handler 单独读取原始 JSON 字段检测并显式返回 400；`client_secret` 使用现有 write-only 语义。更新/创建不因同步失败回滚（同步由 Task 5 异步触发）。审计日志只记录账号 id/name/action，不记录 secret。

- [ ] **Step 4: 运行测试确认通过**

  Run: `go test ./internal/service ./internal/httpapi`
  Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/service/qqbot_accounts.go internal/service/qqbot_accounts_test.go internal/service/service.go internal/httpapi/qqbot_account_handlers.go internal/httpapi/qqbot_accounts_test.go internal/httpapi/handlers.go internal/httpapi/middleware.go internal/httpapi/router.go internal/httpapi/audit_test.go
git commit -m "feat: add QQ bot account admin API"
```

---

### Task 4: 内部桥客户端、发送器与投递集成

**Files:**
- Create: `internal/qqbot/client.go`, `internal/qqbot/account_key.go`, `internal/qqbot/sender.go`, `internal/qqbot/redact.go`
- Test: `internal/qqbot/client_test.go`, `internal/qqbot/sender_test.go`
- Modify: `internal/config/config.go`, `internal/config/config_test.go`
- Modify: `internal/channel/channel.go`, `internal/channel/channel_test.go` 或新增测试
- Modify: `internal/service/service.go`, `internal/service/route_send_test.go`、`retry_test.go` 或新增 `qqbot_delivery_test.go`

**Interfaces:**
- `qqbot.AccountKey(accountID string, sandbox bool) string` 返回 `accountID+":"+strconv.FormatBool(sandbox)`。
- `qqbot.NewClient(rawURL string) (*Client, error)`；`PutAccount(ctx, key, AccountCredentials{AppID, ClientSecret string; Sandbox bool}) error`（JSON 必须显式含 `sandbox`）、`DeleteAccount(ctx, key) error`、`Send(ctx, SendRequest{AccountKey, TargetType, TargetID, Text string; TimeoutSeconds int}) error`；错误为 `*BridgeError{StatusCode, Code, Message}`。
- `qqbot.Sender` 实现 `channel.Sender`，依赖接口 `AccountStore.GetQQBotAccount`、可选 `Resyncer.SyncAccount(ctx, accountID, sandbox)`。
- `channel.RegistryOptions{ExtraSenders map[model.ChannelType]Sender}`，新增 `channel.NewRegistryWithOptions(logger, allowedHosts, opts)`；现有 `NewRegistry`/`NewRegistryWithPolicy` 调用空 options。
- Config：`Config.BotBridgeURL string`，由 `NOTIFY_BOT_BRIDGE_URL` 读取，默认 `http://bot-bridge:8080`，拒绝非 http/https、userinfo、query、fragment。

- [ ] **Step 1: 写失败测试**

  客户端测试：请求路径/方法与 JSON（含显式 `sandbox` 与 `timeout_seconds`）；非 2xx 解析 `{error:{code,message}}` 为 `BridgeError`；3xx 不跟随；响应超过 64 KiB 截断/报错；URL 校验拒绝非法 scheme/userinfo/query/fragment；错误消息中的 secret/token/正文被移除并截断到 512 字节。发送器测试：文本严格为 `title+"\n"+content`、`target_type`/`target_id` 正确、上下文超时为 `timeout_seconds+1s`；超过 Task 0 记录的最大长度时直接失败且不截断；`account_unavailable` 触发一次 `SyncAccount` 后重试一次，第二次失败不再重试；`platform_error`/`bridge_timeout` 不触发重同步/重试；网络失败摘要脱敏。Service 测试：路由发送成功、桥失败记为 `failed` 并有 attempt、禁用渠道 `skipped/channel_disabled` 且桥零调用、账号缺失/不可解密 `skipped/channel_unavailable` 且零调用、快照不含 secret/AppID、手动重试使用当前渠道/账号配置。

- [ ] **Step 2: 运行测试确认失败**

  Run: `go test ./internal/qqbot ./internal/config ./internal/channel ./internal/service -run 'QQBot|Bridge'`
  Expected: FAIL。

- [ ] **Step 3: 实现客户端、发送器与投递解析**

  客户端使用专用 `http.Client{CheckRedirect: func(...) error { return http.ErrUseLastResponse }}` 和 `io.LimitReader`，所有请求受调用方 context 控制；不得使用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`。`Sender.Send` 每次从 store 读取当前账号（不复用旧 secret），解析渠道配置，先按 Task 0 记录的最大 UTF-16 单元数校验正文；调用客户端超时设为渠道 `timeout_seconds` + 1s（父 context 更短则自然受父 context 限制）。`resolveDeliveryConfigs` 对 `qq_bot` 调用 `GetQQBotAccount` 验证存在且可解密，失败返回 `ErrChannelUnavailable`，但保持配置不注入 secret。main 装配留到 Task 5。

- [ ] **Step 4: 运行测试确认通过**

  Run: `go test ./internal/qqbot ./internal/config ./internal/channel ./internal/service`
  Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/qqbot internal/config internal/channel internal/service/service.go internal/service/*test.go
git commit -m "feat: deliver notifications through QQ bot bridge"
```

---

### Task 5: 账号同步、周期对账与 main 生命周期

**Files:**
- Create: `internal/qqbot/sync.go`, `internal/qqbot/sync_test.go`
- Modify: `internal/service/service.go`、`internal/service/qqbot_accounts.go`、`internal/service/channels.go`、相关 service 测试
- Modify: `cmd/notify-hub/main.go`、`internal/config/config_test.go` 如需

**Interfaces:**
- `qqbot.Syncer` 持 `store.Store`、`*Client`、logger、30s interval；方法 `Run(ctx)`、`Trigger()`、`Reconcile(ctx) error`、`SyncAccount(ctx, accountID string, sandbox bool) error`。
- Service 新接口 `QQBotSyncNotifier{Trigger()}` 与 `SetQQBotSyncNotifier`；账号创建/更新/删除、渠道创建/更新/删除后调用 `Trigger()`（非阻塞，失败不影响响应）。
- main：构造 client、sender、syncer；以 `NewRegistryWithOptions` 注册 `qqbot.Sender`；设置 notifier；启动 `go syncer.Run(ctx)`；`Ready` 仍只检查 store。

- [ ] **Step 1: 写失败测试**

  用 `httptest.Server` 假桥断言：首次对账只对至少被一个 `qq_bot` 渠道引用的账号 `PUT`；渠道禁用仍 `PUT`；同一账号被正式与沙箱渠道引用生成两个 `accountKey` 且两个请求均显式携带对应 `sandbox`；账号/渠道变更触发 `Trigger` 并合并多次触发；最后一个引用解除或账号删除后对不再需要的 key 调用 `DELETE`；`PUT` 失败不返回错误阻塞调用方并在下一次对账重试；`DELETE` 失败保留待清理 key 重试；`SyncAccount` 单账号同步可供发送器重试；同步失败时 `Ready(ctx)` 仍成功；secret 不出现在日志/错误中。

- [ ] **Step 2: 运行测试确认失败**

  Run: `go test ./internal/qqbot ./internal/service -run 'Sync|Reconcile|Trigger'`
  Expected: FAIL。

- [ ] **Step 3: 实现同步器与装配**

  `Reconcile` 读取全部账号与全部 `qq_bot` 渠道配置，计算 desired key 集合；按 key `PUT` 凭证；维护进程内已同步/待删除 key 集合，删除 `PUT` 成功的 key 时调用 `DELETE`，失败项下轮重试。账号读取/解密失败记录脱敏告警并跳过；不因为同步错误影响启动/就绪。`Trigger` 使用带容量 1 的信号 channel，`Run` 启动立即对账一次后按 30 秒 ticker 运行直到 context 取消。Service 变更钩子只发信号不等待。

- [ ] **Step 4: 运行测试确认通过**

  Run: `go test ./internal/qqbot ./internal/service ./internal/httpapi`
  Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/qqbot/sync.go internal/qqbot/sync_test.go internal/service cmd/notify-hub/main.go internal/config/config_test.go
git commit -m "feat: synchronize QQ bot accounts with bridge"
```

---

### Task 6: bot-bridge P0 内部服务、账号运行时与并发/超时

**Files:**
- Create: `bot-bridge/package.json`, `bot-bridge/package-lock.json`（由 Node 22.24.0 `npm install --package-lock-only` 生成）
- Create: `bot-bridge/src/config.js`, `errors.js`, `accounts.js`, `app.js`, `server.js`
- Test: `bot-bridge/test/{config,accounts,server}.test.js`（使用 Node 内置 `node:test` 与注入 fake adapter）

**Interfaces:**
- `package.json` 固定 `"dependencies": {"@tencent-connect/qqbot-nodejs": "1.1.0"}`、`"scripts": {"test": "node --test"}`、`engines.node >=22.24.0`。
- `config.loadConfig(env)`：`PORT`（默认 8080）、`BOT_BRIDGE_MAX_CONCURRENT_SENDS_PER_ACCOUNT`（默认 4，仅接受 1-32 整数）、日志级别、测试用 API/token base URL 覆盖（生产 compose 不设置）。
- `AccountRegistry` 方法：`putAccount(key, {app_id, client_secret, sandbox})`、`deleteAccount(key)`、`send({account_key, target_type, target_id, text, timeout_seconds})`、`getStatus(key)`；构造时注入 `createAdapter(credentials, {sandbox, config})`。
- HTTP 路由：`PUT/DELETE /internal/qqbot/accounts/:key`、`POST /internal/qqbot/send`、`GET /internal/qqbot/accounts/:key/status`、`GET /healthz`；请求体上限 64 KiB；错误统一 `{error:{code,message}}`。

- [ ] **Step 1: 写失败测试**

  测试路由与 body：`PUT` 204、`DELETE` 幂等 204、`GET status`、`GET /healthz`、未知路由/方法；超过 64 KiB 拒绝；账号 key 必须匹配 `<id>:(true|false)` 且 body 的 `sandbox` 显式布尔并与后缀一致；无效 app_id/secret/target/timeout 返回 `invalid_request` 400。运行时测试：相同 key 相同凭证不重建 adapter，变更凭证停止旧 adapter 并创建新 adapter，DELETE 停止 adapter；共享账号并发上限为配置值，满额等待到预算耗尽返回 `bridge_busy` 503，取消等待不泄漏；等待 adapter ready/发送超时返回 `bridge_timeout` 504；平台异常返回 `platform_error` 502，消息最多 512 字节且移除 secret/token/正文；缺失账号或 adapter 不可用返回 `account_unavailable` 503；日志中不出现 secret/token/text。

- [ ] **Step 2: 运行测试确认失败**

  Run（Node 22.24.0 环境/容器）：`cd bot-bridge && npm ci && npm test`
  Expected: FAIL（未实现或依赖未安装）。

- [ ] **Step 3: 实现服务与运行时**

  用 Node 内置 `http` 实现 JSON 服务器，严格限制 body 大小；`AccountRegistry` 每 key 保存凭证、adapter、并发信号量（带超时等待、无无界队列）和状态；`putAccount` 校验/比较凭证后替换并 `stop()` 旧 adapter；`deleteAccount` 幂等停止并移除；`send` 区分等待并发名额超时（`bridge_busy`）与等待连接/发送超时（`bridge_timeout`），错误经过统一脱敏和 512 字节截断。HTTP 服务器不打印请求正文，优雅关闭时停止所有 adapter 并关闭 server。

- [ ] **Step 4: 运行测试确认通过**

  Run: `cd bot-bridge && npm test`
  Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add bot-bridge/package.json bot-bridge/package-lock.json bot-bridge/src bot-bridge/test
git commit -m "feat: add bot-bridge internal QQ send service"
```

---

### Task 7: QQ 官方 SDK adapter 与 mock 平台集成测试

**Files:**
- Create: `bot-bridge/src/adapters/qq/adapter.js`, `bot-bridge/src/adapters/qq/errors.js`
- Test: `bot-bridge/test/qq-adapter.test.js`, `bot-bridge/test/helpers/mock-qq-platform.js`
- Modify: `bot-bridge/package.json`、`package-lock.json`（新增 devDependency `ws` 精确版本 `8.23.4`）

**Interfaces:**
- `createQQAdapter({appId, appSecret, sandbox, config})` 返回：`start()`、`waitReady({deadline, signal})`、`send({targetType, targetId, text, timeoutMs, signal})`、`getStatus()`（`{state, last_error?}`）、`stop()`。
- 使用 `new QQBot({appId, appSecret, baseUrl, tokenBaseUrl, markdownSupport:false, intents, transport:"websocket", logger})`；URL/`sandbox` 映射和 `intents` 取自 Task 0 记录；`send` 调用 `bot.sendText({scope:targetType, targetId}, text, {signal, timeoutMs})`（不传 `msgId`/`eventId`，走主动消息）。
- 状态事件来自 `ready`/`resumed`/`error`/`disconnected` 和 `bot.connectionState`；任何错误摘要不得含 secret/token/text。

- [ ] **Step 1: 写失败测试**

  `mock-qq-platform.js` 启动本地 HTTP + WS mock：token 端点、`/gateway` 返回 ws URL、WS 完成 HELLO/IDENTIFY/READY、群聊/单聊发送端点记录路径与 JSON body 并返回成功或注入平台错误。测试：连上后状态 `connected`；群聊/单聊主动发送路径与 `msg_type:0`、content 正确；等待 ready 超时映射 timeout；平台错误映射 `platform_error` 且脱敏（mock 回显 secret/token/text）；慢响应超时；连接关闭/启动失败进入 disconnected 并记录脱敏 `last_error`；`stop()` 关闭 WS 与定时器且不遗留句柄。

- [ ] **Step 2: 运行测试确认失败**

  Run: `cd bot-bridge && npm test`
  Expected: FAIL（缺 adapter/Mock）。

- [ ] **Step 3: 实现 adapter**

  后台运行 `bot.start(abortController.signal)` 捕获启动终态拒绝；`waitReady` 等待 `connected` 或到期/中止，状态 `disconnected` 且非可恢复时按 `account_unavailable` 处理；`send` 若未连接先 `waitReady`，然后调用 SDK 并捕获 `ApiError`/超时/中止，转换为桥内错误类型；SDK logger 使用仅输出脱敏摘要的包装器，禁止打印 token、secret、消息正文。SDK 自带重连行为不额外加发送重试。

- [ ] **Step 4: 运行测试确认通过**

  Run: `cd bot-bridge && npm test`
  Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add bot-bridge/src/adapters/qq bot-bridge/test/qq-adapter.test.js bot-bridge/test/helpers bot-bridge/package.json bot-bridge/package-lock.json
git commit -m "feat: add QQ official SDK adapter"
```

---

### Task 8: bot-bridge 镜像、双容器 Docker E2E 与 CI

**Files:**
- Create: `bot-bridge/Dockerfile`, `bot-bridge/.dockerignore`
- Modify: `compose.yaml`, `compose.e2e.yaml`
- Modify: `scripts/e2e_test.py`
- Modify: `.github/workflows/ci.yml`

**Interfaces:**
- `bot-bridge/Dockerfile` 基于 `node:22.24.0-alpine3.24`，`npm ci --omit=dev`，创建 UID/GID 10001，`USER 10001:10001`，`ENV HOME=/tmp NODE_ENV=production`，`HEALTHCHECK` 使用 `node -e fetch('http://127.0.0.1:8080/healthz')...`，`CMD ["node","src/server.js"]`。
- `compose.yaml` notify-hub 环境新增 `NOTIFY_BOT_BRIDGE_URL: "${NOTIFY_BOT_BRIDGE_URL:-http://bot-bridge:8080}"`。
- `compose.e2e.yaml` 新增 `bot-bridge` 服务（当前源码 `build: {context: ./bot-bridge}`、read_only、tmpfs、user 10001、无 `ports:`），notify-hub 设置 `NOTIFY_BOT_BRIDGE_URL: http://bot-bridge:8080`；仅 E2E 给 bot-bridge 配置测试 API/token base URL 指向 host mock 与 `extra_hosts: host.docker.internal:host-gateway`。
- CI 新 job `bot_bridge`：`actions/setup-node@v7.2.0` 固定 `node-version: "22.24.0"`、`working-directory: bot-bridge`、`npm ci`、`npm test`；`docker_build` job 增加构建 `bot-bridge/Dockerfile`；聚合 `test` 的 needs/校验加入 `bot_bridge`。

- [ ] **Step 1: 扩展 Docker E2E 断言（先失败）**

  在 `scripts/e2e_test.py` 增加最小 HTTP+WebSocket mock QQ 平台（token、gateway、WS HELLO/IDENTIFY/READY、群/单聊发送），记录请求。测试：管理员创建账号（secret 响应脱敏）→ 创建 `qq_bot` 渠道/路由/发送 → mock 收到正确 token 请求与主动消息；投递 snapshot 无 secret/AppID；平台返回业务错误时 delivery `failed` 且错误脱敏；修复 mock 后手动重试成功；禁用渠道经路由发送得到 `skipped/channel_disabled` 且 mock 发送计数不增；删除渠道后删除账号成功并观察到相应连接/清理；现有 `im_push_bridge` 路径仍通过。Docker Compose inspect 断言 `bot-bridge` 无端口绑定、网络成员仅 notify-hub 与 bot-bridge。

- [ ] **Step 2: 实现镜像与 E2E 配置**

  编写多阶段/单阶段最小 Node 镜像与 `.dockerignore`（排除 `node_modules`、测试输出）；E2E compose 构建 bot-bridge 镜像并接入 notify-hub 默认网络；mock QQ 平台在 host 监听并用 host-gateway 访问。生产 `compose.yaml` 只加内部 URL 透传，不加入测试 API 覆盖、不发布 bot-bridge 端口。

- [ ] **Step 3: 更新 CI**

  在 `.github/workflows/ci.yml` 添加 Node 测试 job 并纳入 `test` 聚合；在 docker build job 增加 bot-bridge 镜像构建步骤；保持现有必需检查名 `test`、`e2e`、`browser-e2e` 不变。

- [ ] **Step 4: 运行验证**

  Run:
  `python3 scripts/e2e_test.py --build`
  `docker build -t bot-bridge:check -f bot-bridge/Dockerfile bot-bridge`
  `docker compose -f compose.yaml -f compose.e2e.yaml config`
  Expected: E2E 全绿；镜像构建成功；config 无 bot-bridge `ports`。

- [ ] **Step 5: 提交**

```bash
git add bot-bridge/Dockerfile bot-bridge/.dockerignore compose.yaml compose.e2e.yaml scripts/e2e_test.py .github/workflows/ci.yml
git commit -m "test: add bot-bridge container end-to-end coverage"
```

---

### Task 9: Web 管理台 P0（机器人账号与 `qq_bot` 渠道）

**Files:**
- Modify: `web/app.js`, `web/styles.css`, `web/README.md`
- Modify: `scripts/ui_test.mjs`

**Interfaces:**
- 状态新增 `qqbotAccounts`、加载接口 `/api/v1/qqbot-accounts`（进入渠道管理/发送页时与 channels/senders 一并加载，失败可重试）；`channelTab` 支持 `channels` / `senders` / `qqbot-accounts`。
- 新表单字段：账号弹窗 `#qqbot-account-name`、`#qqbot-account-app-id`（编辑禁用）、`#qqbot-account-secret`（密码框，编辑空白保留；创建必填）；`qq_bot` 渠道 `#channel-qqbot-account`、`#channel-qqbot-target-type`、`#channel-qqbot-target-id`、`#channel-qqbot-sandbox`、`#channel-qqbot-timeout`。
- 读取渠道配置返回归一化对象 `{account_id,target_type,target_id,sandbox,timeout_seconds}`；摘要显示账号名/ID、目标类型、目标 ID、沙箱标记，不显示任何 secret。

- [ ] **Step 1: 扩展浏览器 E2E 覆盖**

  在 `scripts/ui_test.mjs` 增加：创建 QQ 账号（断言响应 `client_secret:"***"` 且页面无明文）；刷新后仍脱敏；编辑名称且 secret 留空保留原值（再次通过 API 验证读取响应仍为 `***`）；创建 `qq_bot` 渠道并显示正确摘要/徽章；编辑渠道修改目标/超时并保留账号；删除被引用账号显示 409 错误；删除渠道后可删除账号；禁用 `qq_bot` 渠道后路由发送显示 `skipped` 与 `channel_disabled`。不要求浏览器连接 bot-bridge。

- [ ] **Step 2: 实现 UI**

  渠道页添加第三个标签「机器人账号」，表格展示名称、AppID、`***`、时间、操作；账号弹窗手动创建/编辑和删除，失败（含 in-use）展示服务端错误；`qq_bot` 类型加入类型标签和类型颜色；渠道弹窗实现账号下拉、目标类型、目标 ID、沙箱、超时及无可选账号提示；更新 `readChannelConfig`、摘要渲染和编辑回填；确保现有 sender/email/bark/im_push_bridge 表单不变。

- [ ] **Step 3: 运行验证**

  Run: 在带 Playwright 的环境按 CI 方式运行 `node scripts/ui_test.mjs`（或依赖 CI `browser-e2e`）。
  Expected: 所有 UI 断言 PASS，无未捕获页面错误。

- [ ] **Step 4: 提交**

```bash
git add web/app.js web/styles.css web/README.md scripts/ui_test.mjs
git commit -m "feat: add QQ bot accounts and channel UI"
```

---

### Task 10: P0 文档、发布工作流与完成验证

**Files:**
- Modify: `README.md`, `AGENTS.md`, `docs/api.md`, `docs/design.md`, `docs/operations.md`, `docs/integration.md`
- Modify: `.github/workflows/release.yml`
- Modify: `scripts/ui_test.mjs`（如 CI/文档需要）

**Interfaces:**
- release workflow 在 `publish` 成功后串行新增 `publish_bot_bridge` job：调用 `fei-ai-hub/.github/.github/workflows/ghcr-publish.yml@main`，`image_name: bot-bridge`、`context: bot-bridge`、`dockerfile: bot-bridge/Dockerfile`、`version_build_arg: ""`、`visibility: public`（串行避免复用 workflow 固定 concurrency 组互相取消）。
- 文档记录：账号/渠道 API 与错误码、`NOTIFY_BOT_BRIDGE_URL`、bot-bridge 独立 Compose（固定 GHCR tag、external `notify-hub_default`、无 ports、UID 10001/HOME=/tmp/read_only/tmpfs/healthcheck）、网络只有两容器的约束、迁移 016 停服备份、`NOTIFY_SECRET_KEY` 单独备份、回滚恢复备份与旧镜像、平台验证与 URL 白名单/主动消息限制。

- [ ] **Step 1: 更新文档与 release workflow**

  在 `docs/operations.md` 增加升级步骤（停 notify-hub → 备份 `/srv/notify-hub/data` 与 `NOTIFY_SECRET_KEY` → 启动 bot-bridge（如需）→ 拉取并启动固定版本 notify-hub → 验证迁移/账号同步/投递）与回滚步骤（恢复停服备份和上一固定镜像；不手改迁移表）。补充 bot-bridge Compose 示例严格使用设计 9.2 的结构且不写任何真实凭证；说明 `notify-hub_default` 由 notify-hub Compose 项目拥有、重建网络时需重新接入 bot-bridge、Caddy/Cloudflare 无需改动。写入设计 9.6 的部署验证命令：`docker port bot-bridge` 为空、`docker inspect bot-bridge --format '{{json .HostConfig.PortBindings}}'` 为空、`docker network inspect notify-hub_default --format '{{range .Containers}}{{.Name}} {{end}}'` 仅含 notify-hub/bot-bridge、`docker exec notify-hub wget -qO- http://bot-bridge:8080/healthz` 成功、验证现有 `31790/3179` 监听未受影响、检查 `ReadonlyRootfs`/`CapDrop`/`User`，并注明宿主 8080 可能被 tickd 占用，不能用 `ss -ltn | grep 8080` 判断 bot-bridge。更新 API/设计/集成/README/AGENTS 支持类型和运维说明；release workflow 增加第二镜像发布 job。

- [ ] **Step 2: 全量 P0 验证**

  Run:
  `make check`
  `make test-race`
  `make scripts-test`
  `make release-check`
  `cd bot-bridge && npm test`
  `python3 scripts/e2e_test.py --build`
  Expected: 全部 PASS；版本号未改变；无真实凭证/域名写入文档。

- [ ] **Step 3: 检查差异与提交**

  确认 `im_push_bridge` 行为/测试未改动；确认新增测试覆盖 Review Focus；`git status` 不含 `data/`、`node_modules/`、SQLite 或 `__pycache__`。

```bash
git add README.md AGENTS.md docs/api.md docs/design.md docs/operations.md docs/integration.md .github/workflows/release.yml scripts/ui_test.mjs
git commit -m "docs: document QQ bot channel deployment and API"
```

---

### Task 11: P1 扫码绑定后端（Node connector + notify-hub 内存会话）

> 仅当 Task 0 确认 connector 许可允许随镜像分发时实施；否则跳过 Task 11-13 并在文档记录 P1 未启用原因。

**Files:**
- Modify: `bot-bridge/package.json`、`package-lock.json`（固定 `@tencent-connect/qqbot-connector: "1.2.0"`）
- Create: `bot-bridge/src/bindings.js`、`bot-bridge/test/bindings.test.js`
- Modify: `bot-bridge/src/app.js`、`server.js`、`test/server.test.js`
- Modify: `go.mod`、`go.sum`（`rsc.io/qr v0.2.0`）
- Create: `internal/qqbot/bind_sessions.go`、`internal/qqbot/qr.go`、`internal/qqbot/bind_sessions_test.go`, `internal/qqbot/qr_test.go`
- Modify: `internal/qqbot/client.go`、`client_test.go`（增加 Create/Get/Delete bind session 客户端方法）
- Modify: `internal/service/qqbot_accounts.go`、`service.go`、`internal/httpapi/qqbot_account_handlers.go`、`router.go`、`handlers.go`、相关测试
- Create: `internal/httpapi/qqbot_bind_handlers.go`、`qqbot_bind_test.go`

**Interfaces:**
- bot-bridge：`BindSessionManager.create()` → `{id, qr_url, expires_at}`；`get(id)`：pending 返回 `{status:"pending", qr_url, expires_at}`，首次成功返回 `{status:"succeeded", app_id, client_secret}` 并立即删除，过期/已领取/取消返回 404/410 `bind_session_expired`，失败返回 `{status:"failed", error}`（脱敏）；`delete(id)` 幂等取消并停止 connector。TTL 5 分钟；全桥最多 64 活跃，超限 503 `bridge_busy`；定时清理过期并调用 stop；不记录 QR URL/secret 日志。
- 内部路由：`POST /internal/qqbot/bind-sessions`、`GET/DELETE /internal/qqbot/bind-sessions/:id`。
- notify-hub `BindSessionManager`：方法 `Create(ctx, principal)`、`Poll(ctx, principal, id)`、`QRCode(principal, id)`、`Consume(principal, id)`、`Cancel(principal, id)`；TTL 5 分钟，每 principal 最多 3 个（超出取消最旧）；ID 至少 128 bit 随机；只在内存保存 secret。
- Public API：`POST /api/v1/qqbot/bind-sessions` 返回 `{id, qr_svg_url, expires_at}`；`GET /api/v1/qqbot/bind-sessions/:id` 返回 `{status, app_id?, error?}`（永不返回 secret）；`GET .../qr` 返回管理员鉴权的 `image/svg+xml`；`DELETE .../:id` 取消；其他 principal/不存在/重启后返回 404 或 400 `bind_session_expired`。
- 账号创建/更新请求顶层新增可选 `bind_session_id`；服务端消费会话取得 `app_id`+`client_secret`，错误映射：过期/已消费→400 `bind_session_expired`，未完成/其他不可用→400 `invalid_request`，更新已有账号时扫码 AppID 不一致→409 `qq_bot_account_app_id_mismatch`；创建时显式 `app_id` 与扫码不一致→400 `invalid_request`；同时显式提供 `client_secret` 与 `bind_session_id`→400 `invalid_request`。保存失败/成功后临时会话都立即销毁。

- [ ] **Step 1: 写失败测试**

  Node：假 connector 工厂测试创建返回 QR、二维码刷新更新 URL、成功首次 GET 返回凭证后第二次 404、TTL 过期停止 connector、DELETE 停止并清理、64 上限返回 `bridge_busy`、失败消息脱敏且无 secret/token 日志。Go：假 bridge client 测试会话归属 principal、每 principal 3 个淘汰最旧、TTL 过期清理、成功只把 secret 留在内存并 Consume 一次、Cancel 调用 bridge DELETE、重启/未知返回过期、QR SVG 合法且不缓存；HTTP 测试账号用 `bind_session_id` 创建/更新、浏览器响应无 secret、AppID 不一致规则、过期/他人会话拒绝、CSRF 与管理员鉴权。Service 测试保存失败（名称冲突）后会话不可复用。

- [ ] **Step 2: 运行测试确认失败**

  Run: `cd bot-bridge && npm test`；`go test ./internal/qqbot ./internal/service ./internal/httpapi -run QQBot`
  Expected: FAIL。

- [ ] **Step 3: 实现 Node 绑定会话与 Go 会话管理器/API**

  Node 使用 `startQrConnect` 回调风格（`displayQrCodeToConsole:false`），等待 `onQrDisplayed` 后才返回创建响应；用 `AbortController`/stop 清理，成功与取消冻结连接器，定时器 `unref()`。Go 会话保存 `qr_url` 与一次性 `app_id/client_secret`；`Poll` 仅在 pending 时调用桥刷新，成功后缓存，不再请求桥；`Consume` 校验 principal/TTL 后取缓存并通知 bridge DELETE、删除本地会话；`qr.go` 用 `rsc.io/qr` 编码当前离线 URL 为 SVG。账号服务必须先完成所有可本地验证的字段校验/冲突预检再消费会话（名称占用可直接先查重，但保存失败仍销毁会话）。路由加入 adminAPI 组，沿用限流/审计/CSRF。

- [ ] **Step 4: 运行测试确认通过**

  Run: `cd bot-bridge && npm test`；`go test ./internal/qqbot ./internal/service ./internal/httpapi`
  Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add bot-bridge go.mod go.sum internal/qqbot internal/service internal/httpapi
git commit -m "feat: add QQ bot QR binding sessions"
```

---

### Task 12: P1 扫码绑定 UI、最近目标 openid 与连接状态

**Files:**
- Create: `bot-bridge/src/adapters/qq/observed-targets.js`, `bot-bridge/src/adapters/qq/status.js`
- Modify: `bot-bridge/src/adapters/qq/adapter.js`, `accounts.js`, `app.js`, `server.js`, 相关 Node 测试
- Modify: `internal/qqbot/client.go`、`sender.go`、`internal/service/` 或新增 `internal/service/qqbot_runtime.go`、`internal/httpapi/router.go`、测试
- Modify: `web/app.js`, `web/styles.css`, `web/README.md`, `scripts/ui_test.mjs`
- Create: `scripts/mock_qq_bot_bridge.py`（仅测试，提供绑定/目标/状态假响应）
- Modify: `.github/workflows/ci.yml`（browser-e2e 启动 mock bridge 并传 `NOTIFY_BOT_BRIDGE_URL=http://127.0.0.1:<port>`）

**Interfaces:**
- Node adapter 从 SDK `message` 事件仅提取 `replyTarget`：`scope:"group"` 记入 group openid，`scope:"c2c"` 记入 user openid；绝不把 `member_openid` 当 c2c。每账号每类最多 10 个、TTL 10 分钟，仅内存，不保存正文；过期惰性+定时清理。
- 桥路由：`GET /internal/qqbot/accounts/:key/observed-targets` → `{groups:[{id,last_seen_at}], c2c:[...]}`（无数据 200 空数组；未知账号 503 `account_unavailable`）；`GET /internal/qqbot/accounts/:key/status` → `{account_key, state, last_error?}` 无凭证。
- notify-hub 管理员路由：`GET /api/v1/channels/:id/qqbot-targets`（仅 `qq_bot` 渠道，按渠道 `account_id`+`sandbox` 查桥；返回 `{groups, c2c}`，无数据空数组；非 qq_bot 400；桥不可达 503 `qq_bot_bridge_unavailable`）；`GET /api/v1/channels/:id/qqbot-status` 同样校验并返回脱敏状态。
- UI 账号弹窗新增扫码区：创建会话后显示同源 QR SVG 图片、轮询状态；成功保存 `bindSessionId` 后提交时顶层传 `bind_session_id`，不读取/提交 secret；关闭/取消/过期清理会话并提示重新扫码。`qq_bot` 渠道编辑弹窗提供「获取最近目标 ID」（需已保存渠道），展示候选并填入 `target_id`；可展示连接状态与最近错误摘要。

- [ ] **Step 1: 写失败测试**

  Node：group/c2c 事件分别记录正确 ID（构造带 `member_openid` 的群事件，断言不会进入 c2c）、每类最多 10、TTL 过期清理、返回时间戳 RFC3339、无数据空数组、状态不含 secret。Go：targets/status 接口鉴权、非 qq_bot 400、桥错误映射、账号 key 使用 sandbox、空数组透传、错误脱敏。浏览器 E2E（mock bridge）：创建账号选择扫码→二维码可见→轮询成功后保存→页面从不显示 secret→账号出现；模拟绑定 AppID 冲突/过期提示；保存 `qq_bot` 渠道后编辑并点击获取最近目标，候选填入 target_id；关闭弹窗调用取消不遗留轮询。

- [ ] **Step 2: 运行测试确认失败**

  Run: `cd bot-bridge && npm test`；`go test ./internal/qqbot ./internal/service ./internal/httpapi -run QQBot`；按 CI 方式运行 `node scripts/ui_test.mjs`。
  Expected: FAIL。

- [ ] **Step 3: 实现目标捕获/状态/前端流程**

  adapter 仅注册 `message` 监听并忽略非 group/c2c 场景；observed target 结构与 bridge 返回 ISO 时间，不打印消息内容；绑定 UI 轮询用 1.5s 间隔，所有定时器在关闭/卸载时清理，保存成功或失败后销毁本地 `bindSessionId`；渠道编辑器编辑模式调用目标辅助接口并展示可选择候选。CSS 仅补必要样式，与现有 modal/table 风格一致。CI browser-e2e 启动 `scripts/mock_qq_bot_bridge.py`（绑定返回 pending→success 假凭证，目标返回固定 `group_openid`）并确保进程退出清理。

- [ ] **Step 4: 运行测试确认通过**

  Run: `cd bot-bridge && npm test`；`go test ./internal/qqbot ./internal/service ./internal/httpapi`；浏览器 E2E。
  Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add bot-bridge internal/qqbot internal/service internal/httpapi web scripts/ui_test.mjs scripts/mock_qq_bot_bridge.py .github/workflows/ci.yml
git commit -m "feat: add QQ bot binding UI and target helpers"
```

---

### Task 13: 最终验证、P1 文档与 PR

**Files:**
- Modify: `docs/api.md`, `docs/operations.md`, `docs/design.md`, `README.md`（补充 P1 或记录未启用）
- Verify: 全仓库测试与差异

- [ ] **Step 1: 完成 P1 文档**

  补充扫码绑定流程/TTL/每 principal 3 个限制/重启失效/许可风险、目标捕获 TTL/条数/不保存正文、状态接口、mock 仅测试用途、CI 变更；若 P1 因许可跳过，在文档与 PR 描述明确仅交付 P0。

- [ ] **Step 2: 全量验证**

  Run:
  `make check`
  `make test-race`
  `make scripts-test`
  `make release-check`
  `python3 scripts/e2e_test.py --build`
  `docker build -t bot-bridge:check -f bot-bridge/Dockerfile bot-bridge`
  `docker compose -f compose.yaml -f compose.e2e.yaml config`
  Expected: 全部 PASS；release-check 仍为当前版本（未发版）；无敏感信息。

- [ ] **Step 3: 最终审查与提交**

  检查 Review Focus 每一项以及设计文档第 4-12 节要求均有实现和测试；确认未改动 `im_push_bridge`/DSH 行为、未发布端口、未改版本、未部署。提交剩余文档修改：

```bash
git add docs README.md
git commit -m "docs: finalize QQ bot channel documentation"
```

- [ ] **Step 4: 推送分支并创建 PR（实现完成且用户要求交付时）**

  使用组织 coding-bot 推送 `feat/qqbot-channel` 并创建指向 `main` 的 public 仓库 PR，PR 描述包含 Task 0 平台验证结论、数据库迁移/备份要求、bot-bridge 镜像与网络部署说明、测试结果；不 Approve、不合并、不触发发布或部署。

```bash
with-coding-bot git push -u origin feat/qqbot-channel
with-coding-bot gh pr create --base main --head feat/qqbot-channel --title "feat: add QQ official bot channel" --body-file /tmp/qqbot-pr.md
```
