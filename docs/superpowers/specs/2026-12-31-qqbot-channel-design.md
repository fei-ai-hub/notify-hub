# QQ 官方机器人渠道设计

> 日期：2026-12-31（修订版）
> 状态：待实现
> 参考：QQ 官方机器人 API v2、`@tencent-connect/qqbot-nodejs`、`@tencent-connect/qqbot-connector`

## 1. 背景与目标

为 notify-hub 增加 QQ 官方机器人通知渠道，采用 QQ 开放平台官方 API 与 WebSocket 事件网关，实现：

- notify-hub 向 QQ 群聊（`group_openid`）或单聊（`user_openid`）单向发送通知文本；
- QQ 官方 Node.js SDK 运行在独立的 `bot-bridge` 容器中，notify-hub 通过内部 Docker 网络调用；
- 机器人凭证统一作为可复用的「机器人账号」管理，多个 QQ 渠道可共享同一机器人凭证，避免在每个渠道重复保存 AppSecret；
- 渠道配置、路由绑定、投递历史、失败重试、加密存储和 Web 管理界面继续集中在 notify-hub；
- 可选提供 Web 管理台扫码绑定机器人，以及通过手机向机器人发消息捕获目标 `openid` 的辅助能力。

为降低耦合，第一版严格限定为**单向发送**：

- 不做用户消息回复、机器人对话、命令路由或多后端事件转发；
- 不提供 bot-bridge 独立 Web 管理界面；
- 不改动现有 `im_push_bridge` 渠道（DSH `im-push-bridge` 专用）及其协议；
- 不迁移现有 Webhook、SMTP、Bark、IM 推送桥、日志渠道配置。

## 2. 非目标与边界

以下内容明确不在本期范围：

- Telegram 等其他 IM 平台实现（bot-bridge 内部保留 adapter 扩展边界，但本期不实现）；
- 被动回复、消息接收业务处理、AI/Agent 对话接入；
- 扫码登录个人 QQ 号、OneBot/NapCat/Lagrange 等非官方协议；
- 将全部渠道配置迁移到 bot-bridge；
- 多实例 notify-hub 下的分布式连接归属/选举；
- 文件、图片、语音、卡片、按钮等富媒体消息；本期仅文本。

## 3. 总体架构

```text
管理员浏览器
   │ HTTPS（管理台登录会话 + CSRF）
   ▼
Caddy（前沿反向代理）
   ▼
┌─────────────────────────────────────────────────────────────┐
│ notify-hub 容器 (Go)                                        │
│                                                             │
│  Web 管理台 / REST API / 鉴权 / 限流 / 审计                  │
│  应用 / 任务路由 / 发送密钥 / 通知历史                       │
│  渠道配置（加密 SQLite）                                     │
│   ├─ qq_bot_accounts（新增共享机器人账号，加密保存 secret）  │
│   ├─ im_push_bridge（DSH 专用，保持现状）                    │
│   └─ webhook / email / bark / log（保持现状）                │
│   └─ qq_bot 渠道（新增，引用 account_id）                    │
│         │ 固定内部地址 http://bot-bridge:8080                │
│         │ 专用内部接口，无 token（依赖专用 Docker 网络）     │
└─────────┼───────────────────────────────────────────────────┘
          │
          ▼
┌─────────────────────────────────────────────────────────────┐
│ bot-bridge 容器 (Node.js)                                    │
│                                                             │
│  - 官方 SDK：@tencent-connect/qqbot-nodejs                   │
│  - 机器人账号运行时：token 刷新、WebSocket、重连/resume      │
│  - 单向发送执行                                              │
│  - 扫码绑定 connector：@tencent-connect/qqbot-connector      │
│  - 最近目标 openid 内存缓存（用于界面辅助获取）              │
│  - 凭证仅保存在内存，不持久化、不写日志                      │
└─────────┬───────────────────────────────────────────────────┘
          │ HTTPS / WSS（固定 QQ 官方域名）
          ▼
QQ 开放平台（AppID/AppSecret、Gateway WS、发送消息 API）
```

下游业务系统仍只调用 notify-hub 的 `POST /api/v1/notifications`（发送密钥）或管理员手动发送接口；QQ 渠道通过任务路由绑定参与现有的 `severity`/`min_severity`、`skipped`、并发投递和历史记录逻辑。

## 4. 共享机器人账号：`qq_bot_accounts`

### 4.1 为什么单独建模账号

同一 QQ 官方机器人可能对应多个 notify-hub 渠道（例如多个 QQ 群或多个单聊目标），`AppSecret` 属于机器人账号，不属于单个通知目标：

- 避免每个渠道重复保存同一 `client_secret`，防止轮换时各渠道不一致；
- 扫码绑定一次即可复用于多个目标；
- 与现有共享 SMTP 发信配置（`senders`）的共享资源模式一致。

新增表（迁移 `016_qq_bot_accounts.sql`）：

```text
qq_bot_accounts
  id              TEXT PRIMARY KEY
  name            TEXT NOT NULL UNIQUE
  app_id          TEXT NOT NULL UNIQUE       -- 明文（非敏感字段）
  client_secret   TEXT NOT NULL              -- AES-256-GCM 密文列
  created_at      TEXT NOT NULL
  updated_at      TEXT NOT NULL
```

- `name`：去除首尾空白后 1-100 个字符，全局唯一；
- `app_id`：必填，去除首尾空白后为 1-64 位数字字符串（实现前按 QQ 官方当前 AppID 格式复核）；使用独立明文列 `app_id` 并建立 `UNIQUE` 约束，支持索引/并发判重，避免在加密 JSON 内藏字段导致无法建立唯一约束；创建后**不可修改**；
- `client_secret`：必填，只写敏感字段，去除首尾空白后 1-256 个 Unicode 字符且禁止控制字符；使用现有 AES-256-GCM 机制加密后写入 `client_secret` 密文列（列中只保存密文）；
- API 响应、列表、快照和日志中的 `client_secret` 一律脱敏为 `***`；任何情况下不得把明文写入数据库、日志或错误响应；
- `group_openid`/`user_openid` 按机器人 AppID（及环境）隔离；`app_id` 不可修改，重新扫码绑定到另一个 AppID 时必须新建账号，不能覆盖已有账号，否则引用该账号的渠道目标 ID 会失效；切换渠道 `sandbox` 环境后也可能需要重新获取目标 ID。

### 4.2 机器人账号管理 API（管理员）

所有接口沿用管理员会话/管理员密钥权限、限流与审计；不向发送密钥开放。

| 方法与路径 | 作用 |
| --- | --- |
| `GET /api/v1/qqbot-accounts` | 列表，返回 `id/name/app_id/client_secret="***"/created_at/updated_at` |
| `POST /api/v1/qqbot-accounts` | 创建：`{name, app_id?, client_secret?, bind_session_id?}`；手动需 `app_id`+`client_secret`；扫码可用 `bind_session_id` 替代/补齐凭证 |
| `GET /api/v1/qqbot-accounts/{id}` | 获取单个账号（secret 脱敏） |
| `PATCH /api/v1/qqbot-accounts/{id}` | 仅更新 `name`、`client_secret` 或通过 `bind_session_id` 重新绑定；`client_secret` 省略或 `***` 保留旧值，无旧值且回传 `***` 返回 `400`；请求包含 `app_id` 字段返回 `400`；扫码返回不同 `app_id` 返回 `409 qq_bot_account_app_id_mismatch` |
| `DELETE /api/v1/qqbot-accounts/{id}` | 删除账号；仍被任一 `qq_bot` 渠道引用时返回 `409 qq_bot_account_in_use` |

- `bind_session_id` 只作为创建/更新账号请求的顶层临时控制字段，**不写入账号配置或渠道配置**；
- 通过 `bind_session_id` 创建账号时使用扫码返回的 `app_id`；若请求同时提供 `app_id` 且不一致返回 `400`；通过 `bind_session_id` 更新已有账号时，若扫码返回的 `app_id` 与账号原 `app_id` 不一致，返回 `409 qq_bot_account_app_id_mismatch`（必须新建账号，不能改绑 AppID）；
- 账号 `app_id` 全局唯一、名称唯一冲突返回 `409 conflict`；不存在返回 `404 qq_bot_account_not_found`；
- 账号创建/更新/删除后触发 bot-bridge 账号同步；删除账号前必须先解除所有 `qq_bot` 渠道引用（渠道改绑或删除）。

## 5. 渠道配置：`qq_bot`

### 5.1 配置结构

`qq_bot` 渠道只保存引用和发送目标，不重复保存机器人密钥：

```json
{
  "name": "ops-qq-group",
  "type": "qq_bot",
  "config": {
    "account_id": "<QQ_BOT_ACCOUNT_ID>",
    "target_type": "group",
    "target_id": "<GROUP_OPENID>",
    "sandbox": false,
    "timeout_seconds": 10
  }
}
```

字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `account_id` | 是 | 引用已存在的 `qq_bot_accounts.id`；不存在返回 `400 invalid_request` |
| `target_type` | 是 | 仅支持 `group`（群聊）或 `c2c`（单聊） |
| `target_id` | 是 | `group_openid` 或 `user_openid`；去除首尾空白后 1-256 个 Unicode 字符且禁止控制字符 |
| `sandbox` | 否 | 布尔值，默认 `false`；为 `true` 时使用 QQ 沙箱环境 API/网关 |
| `timeout_seconds` | 否 | 1-120 的整数，默认 `10`；用于本次通知投递超时 |

未知字段按现有渠道校验规则返回 `400 invalid_request`。

### 5.2 脱敏与 PATCH 语义

- 渠道配置中没有 `client_secret`；密钥只在 `qq_bot_accounts` 管理，并按其只写规则脱敏/保留。
- 渠道 PATCH 按整体替换 `config`（`account_id`、`target_type`、`target_id`、`sandbox`、`timeout_seconds`）；未知字段拒绝。
- `target_id` 与账号 AppID（以及环境）绑定；更换 `account_id` 或切换 `sandbox` 后，管理员应重新获取目标 ID，旧目标 ID 无法保证有效。
- 投递快照 `channel_config` 只包含 `account_id`、`target_type`、`target_id`、`sandbox`、`timeout_seconds` 等非敏感目标信息，不包含 `client_secret`、`AppID` 或任何 token；账号后续修改不影响历史快照。
- 删除仍被 `qq_bot` 渠道引用的账号返回 `409 qq_bot_account_in_use`；删除渠道后释放引用。

### 5.3 发送语义

- 接收 notify-hub 通知的 `title` 作为标题、`content` 作为正文；发送内容为：

  ```text
  <title>
  <content>
  ```

- 不附加严重级别、metadata、通知 ID 或页脚（与现有 IM 推送桥/Bark 保持一致）。
- 通过 bot-bridge 调用 QQ 官方 API：
  - 群聊使用 `group_openid`，单聊使用 `user_openid`；
  - 文本消息 `msg_type=0`；
  - 重试只重新发送当前通知内容，不改变消息内容。
- 发送文本长度上限按 QQ 官方当前接口限制校验；超限时投递失败，不截断。正文包含 URL 时需在 QQ 开放平台后台配置消息 URL 白名单，否则平台可能拒绝发送（文档需提示运维）。
- 仅 HTTP 2xx 且无业务错误视为成功；失败时记录脱敏后的错误信息（最多 512 字节），不包含 `client_secret`、`access_token`、`user_openid`/`group_openid` 之外的额外敏感内容。
- bot-bridge 不可达、机器人未连接、token 获取失败、QQ 官方返回权限/频控/主动消息错误等，都记录为对应投递 `failed`，不影响其他渠道和通知最终状态汇总。
- 现有通知重试接口可对失败的 QQ 投递重新发送；不新增自动重试/异步队列。

## 6. bot-bridge 服务设计（Node.js）

### 6.1 技术选型与构建

- 运行时：Node.js 22 LTS 固定精确版本（写入 Dockerfile；使用 `package-lock.json` + `npm ci` 构建）。
- 官方 SDK：`@tencent-connect/qqbot-nodejs`（固定精确版本，已确认当前包为 MIT、要求 Node >=20），使用其 WebSocket Gateway/Token/HTTP 发送能力；不使用旧 `bot-node-sdk`。
- 扫码绑定：`@tencent-connect/qqbot-connector`（固定精确版本；当前包为 `UNLICENSED`，集成前需确认许可与随镜像分发合规性）。如不允许，则扫码绑定保持 P1 可选，第一版只支持手动 AppID/AppSecret。
- 镜像内创建固定 UID/GID `10001:10001` 运行 Node 进程，设置 `HOME=/tmp`（配合只读根文件系统和 `/tmp` tmpfs）。
- 健康检查使用镜像内可用的 `wget` 或 Node `fetch`（构建时验证，不依赖不存在的工具）。
- 服务仅监听容器内 `0.0.0.0:8080`，不发布宿主机端口；只接受内部网络请求。

### 6.2 账号与连接管理

- 运行时账号键为 `accountKey = account_id + ":" + sandbox`（同一账号的正式/沙箱目标可独立连接，同账号同环境的所有渠道共享一条连接）。
- 账号凭证 `{app_id, client_secret}` 由 notify-hub 通过内部接口同步，bot-bridge **只保存在内存**，不写入文件/数据库；notify-hub 重启或账号/渠道变更时重新同步。
- 同一 `accountKey` 的凭证更新时，bot-bridge 使旧 token/连接失效并按新凭证重建；不同 `accountKey` 互不影响。
- WebSocket 链路：
  - 启动后获取 token、连接官方网关、按官方 SDK 处理心跳/断线重连/resume；
  - 消息事件只提取目标 openid 和连接状态（用于 P1 目标辅助），不保存消息正文、不做回复；
  - 记录连接状态和最近错误摘要，不记录 token/secret；
  - 进程优雅退出时关闭连接；异常退出由容器 `restart` 拉起后由 notify-hub 重新同步。
- 账号同步范围与生命周期：
  - 默认只同步至少被一个 `qq_bot` 渠道引用的账号；账号未被任何渠道引用时不建立 WS 连接；例外：通过 `bind_session_id` 扫码创建/更新的账号保存后临时激活默认非沙箱连接 5 分钟，以便手机 QQ 连接页观察到机器人上线并完成连接，到期仍无渠道引用则断开；
  - 渠道禁用时仍保留账号连接（禁用只表示发送时由 notify-hub 记录 `skipped`，连接可供编辑和启用后立即使用）；
  - 账号被最后一个渠道解除引用或账号被删除后，notify-hub 调用 `DELETE` 释放 bot-bridge 连接；
  - notify-hub 启动/账号或渠道变更时同步，后台周期（如 30 秒）对账；发送前发现 bot-bridge 不认识该账号时重新同步并重试一次发送（仅一次，不改变通知幂等语义）；
  - 账号同步失败不阻塞 notify-hub 启动与 `/readyz`，记录日志并退避重试；失败状态供管理台/运维排查。

### 6.3 单向发送与并发/超时

- 校验 `accountKey`、目标 `target_type`/`target_id`；
- 调用官方 SDK 发送文本消息；
- 每账号默认最大并发发送数为 `4`，可通过 `BOT_BRIDGE_MAX_CONCURRENT_SENDS_PER_ACCOUNT`（范围 1-32）配置；使用信号量限制，不建立无界队列；在超时预算内拿不到执行机会返回 `bridge_busy`（内部 HTTP 503），不无限排队；
- `timeout_seconds` 作为单次发送总预算，覆盖等待账号连接/令牌就绪（含懒重连）和调用 QQ 官方 API；预算耗尽返回 `bridge_timeout`（HTTP 504）；notify-hub 内部 HTTP 超时设置为 `timeout_seconds + 1s` 但不突破全局派发超时；
- QQ 平台返回 429/频控、权限错误或其他业务错误时返回 `platform_error`（保留平台错误码/消息摘要，脱敏、最多 512 字节），不在 bot-bridge 内自动重试；notify-hub 可按现有机制记录失败并手动重试；
- 结构化内部错误统一为 `{error:{code,message}}`，错误码至少包括 `invalid_request`、`account_unavailable`、`bridge_busy`、`bridge_timeout`、`platform_error`；不泄漏 secret/token；bot-bridge 不记录完整消息正文，仅记录目标/状态/错误摘要。

### 6.4 目标 openid 捕获辅助（P1）

- 机器人已加入群聊时，用户在群里 `@机器人` 发一条消息；单聊时用户直接给机器人发消息。
- bot-bridge 从收到的官方事件中提取：
  - 群聊：`group_openid`（记录群目标）；
  - 单聊：`user_openid`（记录单聊目标）。
- 仅在内存保存最近若干目标 ID 及时间戳（TTL 10 分钟，按账号隔离，每类最多保留最近 10 个目标），不保存消息正文，不用于回复逻辑；接口返回候选目标供 notify-hub 管理台填入 `target_id`；
- 未捕获到任何目标时接口返回 `200` 和空数组 `{"groups":[],"c2c":[]}`，不作为错误；候选过期后自动清理；
- 群事件中的 `member_openid` 不得混用为私聊 `user_openid`；私聊目标必须来自 `C2C_MESSAGE_CREATE` 事件；群目标需要机器人被 @ 且具备接收消息权限。
- 若未启用目标捕获，用户仍可从 QQ 开放平台事件日志/调试面板复制 `group_openid`/`user_openid` 手动填写。

### 6.5 扫码绑定流程（P1）

```text
管理台「QQ 机器人账号」点击扫码绑定
  → notify-hub 调用 bot-bridge 创建 bind session
  → bot-bridge 通过官方 connector 生成二维码 URL
  → notify-hub 生成同源二维码图片/页面展示
  → 管理员手机 QQ 扫码并选择机器人确认授权
  → bot-bridge 轮询官方 connector 获取 app_id + client_secret
  → bot-bridge 内部接口一次性返回凭证给 notify-hub
  → notify-hub 后端将凭证保存到临时绑定会话（内存，TTL 如 5 分钟）
  → 浏览器轮询只看到状态和 app_id，永不收到 client_secret
  → 管理员保存账号时消费临时会话，将凭证加密写入 qq_bot_accounts
  → 临时会话立即销毁
  → 通过 bind_session_id 保存的账号临时连接 bot-bridge 5 分钟（即使尚无渠道引用）
  → 手机 QQ 连接页检测到机器人上线（online_state=1）后自动完成连接
```

- 二维码过期自动刷新或提示重新生成；关闭弹窗/超时清理绑定会话；绑定会话使用高熵随机 ID（至少 128 bit）、管理员鉴权后才可查询；
- 绑定会话生命周期：默认 TTL 5 分钟，每个管理员凭据（Web 会话 ID 或管理员密钥 ID，需在鉴权上下文记录 principal）最多并发 3 个待处理会话，超过时优先取消最旧会话或返回 `409`；过期/取消/消费后立即从内存清理；
- notify-hub 重启或进程崩溃会使所有未消费绑定会话失效，后续轮询返回 `bind_session_expired`/`404`，前端提示重新扫码；待保存的 secret 仅存在 notify-hub 进程内存，不持久化；
- bot-bridge 侧绑定结果接口返回 secret 仅允许 notify-hub 领取一次，notify-hub 领取后立即 `DELETE` 该绑定会话；若领取后账号保存失败（如名称冲突），临时 secret 不再可复用，用户需重新扫码；日志/错误响应不得包含 secret；
- 手机 QQ 连接页在用户选择机器人并点击「连接」后会轮询机器人是否上线（`online_state=1`）；因此扫码保存账号（创建/更新带 `bind_session_id`）后必须临时激活该账号的默认非沙箱连接 5 分钟，即使尚无 `qq_bot` 渠道引用；到期仍无引用则断开，已被渠道引用则保持连接；手动创建或普通编辑不触发临时激活。
- 如果 connector 许可或平台流程不稳定，保留手动填写 `app_id`/`client_secret` 的主路径，扫码绑定不阻塞 P0。

### 6.6 未来多 IM 扩展边界

bot-bridge 内部按平台 adapter 组织，公共层只提供内部 RPC 路由、健康检查、请求限制和错误格式；本期只实现 `qq` adapter。未来新增 Telegram 等平台时，notify-hub 增加对应账号/渠道类型，bot-bridge 增加 adapter，不改变 `im_push_bridge`/DSH 链路。

## 7. notify-hub 集成设计

### 7.1 内部调用配置

notify-hub 使用固定的部署环境变量连接 bot-bridge，不通过渠道配置暴露任意内部 URL：

```ini
NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080
```

- 仅允许配置的固定 `NOTIFY_BOT_BRIDGE_URL`（要求 http/https、无 userinfo/query/fragment，推荐默认 `http://bot-bridge:8080`）；不提供 per-channel bridge URL 配置。
- 内部 HTTP 客户端禁止重定向，限制响应体大小，超时跟随渠道 `timeout_seconds`（并设置内部调用安全上限）。
- **不经过** `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 的普通渠道白名单，避免把其他 Webhook/Bark/IM 渠道的可配置目标放宽到内部 `bot-bridge` 主机；`qq_bot` 使用专用内部客户端。
- 由于 bot-bridge 仅在专用内部 Docker 网络且无端口发布，本期不设置内部 token 鉴权；该决定依赖第 8 节网络约束，未来网络边界扩大时必须恢复 token 鉴权。

### 7.2 内部接口契约（bot-bridge 提供）

所有接口仅内部网络可达、JSON、无公网端口；限制请求体大小（如 64 KiB）、超时和响应大小：

| 方法与路径 | 作用 |
| --- | --- |
| `PUT /internal/qqbot/accounts/{accountKey}` | 同步账号凭证 `{app_id, client_secret}`，确保 token 和 WS 连接；同一 key 凭证变更时重建连接 |
| `DELETE /internal/qqbot/accounts/{accountKey}` | 移除账号并关闭连接 |
| `POST /internal/qqbot/send` | 单向发送：`{account_key, target_type, target_id, text, timeout_seconds}` |
| `GET /internal/qqbot/accounts/{accountKey}/status` | 返回连接状态、最近错误摘要（不含敏感信息） |
| `GET /internal/qqbot/accounts/{accountKey}/observed-targets` | 返回最近捕获的 `group_openid`/`user_openid` 候选及时间 |
| `POST /internal/qqbot/bind-sessions` | 创建扫码绑定会话，返回会话 ID、二维码 URL、过期时间 |
| `GET /internal/qqbot/bind-sessions/{id}` | 查询绑定状态；成功时**一次性**返回 `app_id` + `client_secret`，领取后失效 |
| `DELETE /internal/qqbot/bind-sessions/{id}` | 取消绑定会话并清理 |
| `GET /healthz` | 进程存活检查（不要求 QQ 账号必须已连接） |

`accountKey` 由 `(account_id, sandbox)` 稳定派生；同一 `accountKey` 的不同凭证更新视为轮换并重建连接，不存在渠道间凭证冲突。

### 7.3 管理端接口

新增管理员接口（沿用管理员会话/管理员密钥权限、限流和审计规范）：

- `POST /api/v1/qqbot/bind-sessions`：创建扫码绑定会话，返回 `{id, qr_svg_url, expires_at}`；服务端调用 bot-bridge 获取 QR URL，并生成同源二维码图片/数据；浏览器不接触 bot-bridge，也不接收 secret；绑定会话绑定到发起请求的管理员凭据 principal（Web 会话 ID 或管理员密钥 ID，鉴权中间件需记录该标识），同一凭据的并发/过期规则见 6.5。
- `GET /api/v1/qqbot/bind-sessions/{id}`：轮询返回 `{status, app_id?, error?}`，永不返回 `client_secret`；会话不存在/已过期/属于其他管理员凭据时返回 `404`（或 `bind_session_expired`），不泄露其他会话信息。
- `GET /api/v1/qqbot/bind-sessions/{id}/qr`：返回本次会话二维码图片（同源、管理员鉴权，`image/svg+xml` 或 PNG）。
- `DELETE /api/v1/qqbot/bind-sessions/{id}`：取消并清理会话。
- 创建/更新账号 `POST/PATCH /api/v1/qqbot-accounts` 时支持顶层 `bind_session_id`；服务端校验会话属于当前管理员凭据、未过期/未消费后取 `app_id`+`client_secret`，加密写入账号并立即销毁临时会话；会话不可用/已被消费返回 `400 invalid_request` 或 `bind_session_expired`，响应仍只显示 `client_secret: "***"`。
- `GET /api/v1/channels/{id}/qqbot-targets`：管理员查询该渠道账号最近捕获的候选目标 `{groups:[{id,last_seen_at}], c2c:[{id,last_seen_at}]}`，无数据时返回空数组；用于前端填入 `target_id`（P1）。
- `GET /api/v1/channels/{id}/qqbot-status`：可选，返回账号连接状态/最近错误摘要；不得泄露凭证。

### 7.4 投递行为

- 路由/发送密钥/手动发送的选择、`min_severity` 过滤、`skipped` 判定和投递快照全部沿用现有逻辑；`qq_bot` 渠道被禁用时由 notify-hub 直接记录 `skipped`/`channel_disabled`，不调用 bot-bridge。
- 实际投递前由 notify-hub 解析 `account_id` 与渠道配置：
  - 渠道记录缺失/不可读、`account_id` 引用缺失、账号配置无法解密或读取 → 与现有 `channel_unavailable` 语义一致，记录 `skipped`/`channel_unavailable`，不发起外呼；
  - 配置可用后调用 bot-bridge；bot-bridge 不可达、账号不可用、`bridge_timeout`/`bridge_busy`、QQ 平台拒绝等属于实际投递失败，记录 `failed` 及尝试记录；成功/失败及手动重试、通知状态汇总完全复用现有流程。
- `channel_config` 快照包含 `account_id`、`target_type`、`target_id`、`sandbox`、`timeout_seconds`，不包含任何机器人凭证。
- 旧数据库升级：新增 `016_qq_bot_accounts.sql` 创建表；升级前按运维规范停容器备份；不修改既有表结构/历史数据。

## 8. Web 管理台设计

- 渠道管理页新增「机器人账号」二级标签（与现有「渠道」「发信配置」并列），管理共享 QQ 机器人账号：
  - 列表展示名称、AppID、`client_secret=***`、创建/更新时间，状态可选显示连接状态；
  - 新建/编辑弹窗：名称、AppID、Client Secret（密码框，编辑留空保留）、「扫码绑定机器人」按钮（P1，二维码展示/轮询/取消）；
  - 账号被渠道引用时不能删除（提示引用数量/渠道）。
- `qq_bot` 渠道弹窗：
  - 选择机器人账号（下拉），无可选账号时提示先到「机器人账号」创建/扫码绑定；
  - 目标类型（群聊/单聊）；
  - 目标 ID 输入 + 「获取最近目标 ID」辅助（P1，提示先在群内 @机器人或私聊机器人发消息后刷新）；
  - 沙箱开关；
  - 超时秒数；
  - 渠道类型徽章增加 QQ 机器人颜色。
- 渠道列表摘要显示账号名称/ID、目标类型、目标 ID、沙箱标记；`client_secret` 不出现。
- 浏览器不直接请求 bot-bridge；所有请求经 notify-hub 管理 API，沿用登录会话、CSRF、权限与审计。
- 管理台需提示：`target_id` 与机器人 AppID/环境绑定，切换账号或沙箱后需重新获取；机器人账号更换 AppID 必须新建账号，不能修改已有账号。

## 9. 网络部署方案

### 9.1 部署拓扑

采用两个容器部署在同一台 oci-jp 上，共用现有 notify-hub 网络，**不发布 bot-bridge 宿主机端口**：

```text
公网
  │ 仅 Caddy 80/443
  ▼
Caddy ──> notify-hub 容器 (127.0.0.1:8081)
              │
              │ Docker 内置 DNS：http://bot-bridge:8080
              │ 无 token；依赖专用网络隔离
              ▼
          bot-bridge 容器
              │ 仅出站 HTTPS/WSS 到 QQ 官方域名
              ▼
          QQ 开放平台
```

当前节点网络（已核实）：

- 网络名：`notify-hub_default`（由 notify-hub Compose 项目创建）
- 网段：`172.23.0.0/16`，网关 `172.23.0.1`
- 当前该网络成员只有 `notify-hub`（实测）
- `172.23.0.1:31790` 为既有 Caddy → DSH 内部入口，不使用该端口
- 本方案不占用宿主机端口，不需要 Caddy/Cloudflare 变更

### 9.2 bot-bridge Compose 要求

独立服务目录 `/home/xpf/services/bot-bridge/`（部署时按节点手册记录），Compose 使用固定 GHCR 镜像 tag，不在部署节点构建：

```yaml
name: bot-bridge

services:
  bot-bridge:
    image: ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z
    container_name: bot-bridge
    restart: unless-stopped
    init: true
    networks:
      - notify-hub_default
    # 禁止 ports:；不发布任何宿主机/公网端口
    environment:
      NODE_ENV: production
      PORT: "8080"
      HOME: /tmp
      LOG_LEVEL: info
      TZ: Asia/Shanghai
    read_only: true
    tmpfs:
      - /tmp:size=64m,mode=1777
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    user: "10001:10001"
    pids_limit: 256
    mem_limit: "512m"
    cpus: "1.0"
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    healthcheck:
      test: ["CMD", "node", "-e", "fetch('http://127.0.0.1:8080/healthz').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"]
      interval: 30s
      timeout: 3s
      retries: 3
      start_period: 5s

networks:
  notify-hub_default:
    external: true
    name: notify-hub_default
```

说明：

- bot-bridge 无持久化数据，不需要数据卷（不创建命名卷或数据目录）；渠道配置/账号凭证在 notify-hub SQLite，bot-bridge 仅内存缓存。
- 容器只连接 `notify-hub_default`；该网络必须保持只有 notify-hub 与 bot-bridge 两个成员（见 9.4 安全约束）。
- bot-bridge 需要出站访问 QQ 官方域名；`notify-hub_default` 默认 bridge 网络允许 NAT 出站，无需绑定宿主端口。
- 镜像发布走组织 GHCR reusable workflow 和固定版本 tag；部署只执行 `docker compose pull && docker compose up -d`。

### 9.3 notify-hub 配置调整

notify-hub `compose.yaml` 透传固定内部地址：

```yaml
environment:
  NOTIFY_BOT_BRIDGE_URL: "${NOTIFY_BOT_BRIDGE_URL:-http://bot-bridge:8080}"
```

notify-hub `.env`（权限 600）新增：

```ini
NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080
```

- 不新增 `NOTIFY_BOT_BRIDGE_TOKEN`（网络隔离信任边界，见 9.4）；未来网络边界扩大时再加回。
- `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 保持原值，不加入 `bot-bridge`；`qq_bot` 内部客户端使用专用固定 URL，不受普通渠道出站白名单影响。
- 现有 `im_push_bridge` 渠道、DSH 内部入口和 `172.23.0.1:31790` 不受影响。
- 本次升级包含数据库迁移 `016_qq_bot_accounts.sql`：部署前按运维手册停容器备份数据目录，再启动新版本并验证迁移与既有数据完整性。

### 9.4 内部鉴权与网络隔离约束

本方案不设置内部 token 鉴权，适用的前提必须写入部署/运维检查：

1. bot-bridge **不配置 `ports:`**，宿主机不监听 bot-bridge 端口；
2. `notify-hub_default` 中只能有 `notify-hub` 和 `bot-bridge` 两个容器，不接入 DSH、tickd 等其他服务；
3. notify-hub 只使用固定 `NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080`，渠道配置不接受自定义 bridge URL；
4. bot-bridge 只接受内部 API 请求，限制请求体大小、超时、并发和允许的目标类型/ID；绑定会话 secret 一次性返回；
5. 任何未来网络边界变化（增加容器、跨主机、发布端口、让其他后端访问 bot-bridge）都必须先恢复内部 token 鉴权（可在请求头增加 Bearer token，并更新文档/测试）。

### 9.5 网络生命周期注意

- `notify-hub_default` 当前由 notify-hub Compose 项目拥有；bot-bridge 通过 `external: true` 且显式 `name: notify-hub_default` 加入，避免 Compose 项目名前缀导致网络查找不一致。
- 升级/重建 notify-hub 网络前先确认已有网络存在（`docker network inspect notify-hub_default`）；不要在 bot-bridge 仍在运行时删除该网络。
- 如果未来接入更多服务或希望解耦网络所有权，迁移到独立的外部共享网络（例如 `notify-internal`），两个 Compose 都声明 external，并同步更新本设计与节点部署手册。
- 部署顺序：先保证 `notify-hub_default` 存在并创建/启动 bot-bridge（或让 bot-bridge 先启动等待网络），再升级启动 notify-hub；bot-bridge 缺失时 notify-hub 仍可启动，QQ 渠道发送失败并记录，恢复后通过账号对账自动重连。

### 9.6 部署验证

部署后至少验证：

```bash
# 确认 bot-bridge 未发布任何宿主机端口（注意宿主 8080 可能被其他服务使用，不能只 grep 8080）
docker port bot-bridge
docker inspect bot-bridge --format '{{json .HostConfig.PortBindings}}'

# 确认网络成员仅包含 notify-hub 与 bot-bridge
docker network inspect notify-hub_default --format '{{range .Containers}}{{.Name}} {{end}}'

# 确认 notify-hub 可通过 Docker DNS 访问 bot-bridge
docker exec notify-hub wget -qO- http://bot-bridge:8080/healthz

# 确认现有内部 DSH 通路未受影响
ss -ltn | grep -E ':(31790|3179)\b'

# 容器安全属性保持
docker inspect bot-bridge --format 'readonly={{.HostConfig.ReadonlyRootfs}} capdrop={{.HostConfig.CapDrop}} user={{.Config.User}}'
```

功能验证：在管理台创建/编辑 QQ 机器人账号（手动凭证及可选扫码绑定），创建 `qq_bot` 渠道并绑定路由，验证测试通知、错误脱敏、投递历史、失败重试和账号删除保护；确认 bot-bridge 重启后 notify-hub 能重新同步账号并恢复发送；验证数据库迁移保留既有全部数据。

## 10. 风险、平台限制与前置门槛

### 10.1 实现前 Go/No-Go 前置验证

**在开始实现之前**必须用真实 QQ 官方机器人（建议沙箱）验证：

1. 机器人当前控制台允许 WebSocket 事件订阅并成功连接；
2. 能向目标 QQ 群（群内 @机器人触发的会话上下文之外）或单聊主动发送一条文本消息，不返回主动消息无权限/策略错误；
3. 若目标包含 URL，确认 QQ 平台消息 URL 白名单要求；
4. 确认官方 SDK 当前安装版本与 Node 版本可用。

若第 1 或第 2 步失败，停止实现并重新评估方案（例如仅做被动回复、改用其他已支持渠道或等待平台开放），不得绕过平台限制；该验证结果应记录到实现 PR/部署文档。

### 10.2 其他风险

- **官方 WebSocket 链路**：QQ 官方已公告 WebSocket 事件链路逐步下线/不再维护；仍有可用窗口时按本方案实现，但需接受平台未来变更风险。
- **主动消息策略**：官方自 2025-04-21 起收紧/停止部分主动消息推送能力；无用户触发上下文的主动通知可能返回权限/频控/策略错误。短信道记录失败，不做绕过。
- **Node connector 许可**：`@tencent-connect/qqbot-connector` 标记 `UNLICENSED`，随镜像分发前需确认许可；不允许时第一版只支持手动 AppID/AppSecret，扫码绑定保持后续增强。
- **单实例限制**：bot-bridge 连接状态在内存，notify-hub 当前单实例 SQLite；多副本部署需要额外协调连接归属和账号同步。
- **无鉴权网络**：依赖第 9 节网络隔离；网络边界扩大时必须加鉴权。
- **SDK 版本漂移**：Node SDK、connector、Node 运行时均固定精确版本并提交 lockfile；升级需单独验证。
- **AppID/内容限制**：AppID 格式、文本长度上限、URL 白名单以实现时 QQ 官方文档为准；超限失败不截断。
- **网络所有权**：`notify-hub_default` 由 notify-hub 项目拥有；重建网络需注意 bot-bridge 重新接入。

## 11. 测试与验收方向

实现阶段需覆盖：

- Go 单元/HTTP 测试：`qq_bot_accounts` 加密/脱敏/唯一约束/删除引用冲突/`app_id` 不可变/扫码不同 AppID 冲突、`qq_bot` 配置校验、`account_id` 引用校验、`skipped`/`channel_unavailable` 与失败重试、内部客户端错误映射、账号同步/对账、绑定会话管理员凭据绑定/重启失效/过期清理；
- Node 单元/集成测试：`qq` adapter 发送载荷、账号共享连接/凭证更新重建、token/WS 重连、错误脱敏、并发/超时/忙错误、扫码绑定会话一次性和目标 openid 提取（禁止群成员 ID 当 `user_openid`、空候选返回空数组）；
- 数据库测试：`016_qq_bot_accounts.sql` 新表/既有数据保留、旧库升级；
- Docker E2E：mock QQ 官方 API/WS 服务验证完整通知投递、失败记录、重试和账号/渠道同步，验证既有 `im_push_bridge` 不受影响；
- 浏览器 E2E：机器人账号管理（创建/编辑/脱敏/引用保护/扫码占位流程）、`qq_bot` 渠道创建/编辑、摘要脱敏、目标捕获辅助和路由/跳过；
- 真实沙箱冒烟：按 10.1 验证 WS 连接、主动发送、扫码绑定、手机发消息捕获目标 ID（以平台权限为准）；
- 部署验收：第 9.6 节网络/安全命令、数据库备份与迁移、节点部署手册更新。

## 12. 分期建议

- **P0（必做）**：`qq_bot_accounts` 表/API/UI + `qq_bot` 渠道（引用账号）+ bot-bridge 两容器 + 内部网络固定 URL 无鉴权 + 手动 AppID/AppSecret + 单向文本发送 + 投递历史/重试 + 测试与文档。
- **P1（可选）**：界面扫码绑定（取决于 connector 许可与协议稳定性）+ 最近目标 openid 捕获辅助 + 渠道/账号连接状态展示。
- **P2（后续）**：bot-bridge 内部 adapter 抽象接入 Telegram 等其他平台；按需增加内部 token 鉴权或独立共享网络。
