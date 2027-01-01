# notify-hub 外部程序接入指南

本文档面向需要向 notify-hub 发送通知的外部程序（业务系统、脚本、CI/CD、监控告警等）。外部程序只需持有**发送密钥**，通过 HTTP API 投递通知，不需要也不能管理渠道、发信配置或查询历史记录。

## 1. 接入概览

接入只需要三步：

1. 由管理员在 notify-hub 中创建并启用目标渠道，创建归属接入方的应用，在应用下创建任务路由（配置渠道绑定及各渠道最低告警级别），再创建绑定该任务路由的发送密钥并提供给接入方。
2. 外部程序调用 `GET /api/v1/send/context` 查询当前密钥对应的应用、任务路由、路由启用状态及可用渠道与 `min_severity`（推荐在启动或配置校验时调用）。
3. 外部程序调用 `POST /api/v1/notifications` 提交标题、内容、严重级别和 metadata；**不要传 `channels`**，服务端按密钥绑定的任务路由自动选择并过滤渠道。

生产环境地址（以管理员提供的实际地址为准）：

```text
管理台：https://notify.example.com/
API 基础地址：https://notify.example.com/api/v1
```

- 外部调用必须使用 HTTPS。
- 不要把 API Key 放在 URL 查询参数、前端页面、源码仓库、日志或错误上报中。
- 外部程序只应使用发送密钥，不要使用管理员密钥。管理员需先在 Web 管理台「应用」为不同业务系统创建应用，在应用下配置任务路由（渠道绑定与最低级别），再展开该应用并点击「新建密钥」创建发送密钥（必须选择所属任务路由，完整密钥只在创建时显示一次）。密钥轮换时在同一应用下新建并选择相同任务路由的密钥，接入方切换后再删除旧密钥；历史通知仍归属该应用与路由。
- 管理员 API 密钥默认关闭；外部程序通常不需要。若确需程序化管理（管理渠道、查看历史通知等），由管理员在 Web 管理台「管理员密钥」页面按需创建。

## 2. 接入前准备

由管理员完成以下准备：

1. **创建渠道**：在 Web 管理台或管理员 API 中创建并启用目标渠道。
   - Webhook 渠道：配置目标 URL、方法、请求头等。
   - 邮件渠道：先创建共享「发信配置」（SMTP 主机、账号、密码、发件人），再创建邮件渠道并填写收件人。
   - IM 推送桥渠道：填写上游 DSH `im-push-bridge` 的完整 `/send` 端点、至少 16 字符的推送密钥和超时；推荐填写可选 `alias`（上游 DSH Plugins 中的别名，可从 `GET /api/dsh-im-push/chats` 返回的 `aliases` 查看），仅在需要覆盖别名目标时填写高级覆盖项 `target` / `bot`。
   - Bark 渠道：填写 Bark 服务地址、Bark App 中的设备密钥 `device_key`（只写字段，后续编辑留空保留）、可选通知分组 `group`（默认 `notify-hub`）、可选通知级别 `level`（默认 `active`，支持 `active`/`passive`/`timeSensitive`/`critical`）和可选超时。
   - QQ 官方机器人渠道：先在「渠道管理 → 机器人账号」创建共享账号（手动填写 `name`、`app_id`、只写 `client_secret`，或点击「扫码绑定机器人」由管理员用手机 QQ 扫码授权；`app_id` 创建后不可修改），再创建 `qq_bot` 渠道选择账号、目标类型（群聊 `group` / 单聊 `c2c`）、目标 openid、沙箱开关和超时；编辑渠道时可点击「获取最近目标 ID」从机器人最近收到的群聊/私聊消息候选（需先在群内 `@机器人` 或私聊机器人发消息）选择目标并查看脱敏连接状态；群聊主动消息需群主开启「机器人主动在群聊内发言」，正文含 URL 时需在 QQ 开放平台配置消息 URL 白名单。接入方无需也绝不应获取机器人 AppID/AppSecret。
   - 日志渠道：写入 notify-hub 本地日志。
2. **创建应用、任务路由并分配发送密钥**：先在 Web 管理台「应用」创建归属业务系统的应用；展开该应用，在「任务路由」区域创建路由，填写名称、启用状态、至少一个渠道绑定及该渠道的最低接收级别（`info`/`warning`/`critical`；同一路由不能重复绑定同一渠道）。再点击「新建密钥」创建发送密钥并选择所属任务路由，把完整密钥通过安全渠道提供给接入方。完整内容只在创建时显示一次，关闭创建结果弹窗后无法再次查看。创建时可设置可选过期时间，到期后请求返回 `401`，需要管理员在同一应用下创建新密钥并重新分配（旧密钥可随后删除，历史通知仍关联原应用与路由）。管理员可随时停用应用：停用后该应用所有发送密钥的请求立即返回 `401` 且无法新建密钥，历史与密钥保留，重新启用后未过期密钥恢复可用。管理台发送密钥列表展示最近使用时间（`last_used_at`）与鉴权成功次数（`use_count`）；「轮换」会预填原密钥的任务路由，新密钥创建后可确认删除旧密钥（不会自动删除）；旧密钥无路由绑定时可用「调整路由」补绑。
3. **确定任务投递策略**：路由按每个渠道绑定的 `min_severity` 过滤通知：`info < warning < critical`，通知级别低于渠道最低级别的记录为 `skipped`（原因 `severity_below_minimum`）且不会调用该渠道；已禁用渠道记录 `skipped`（`channel_disabled`），渠道缺失/不可用记录 `skipped`（`channel_unavailable`）。上下文查询接口返回密钥对应的应用/路由信息，以及绑定路由中已启用的渠道及 `min_severity`。同一应用可配置多个路由供不同业务任务使用，同一路由可被多个发送密钥共享；应用内发送密钥名称唯一，不同应用可以使用相同名称。
4. **提供接入信息**：API 基础地址、发送密钥、所属应用与任务路由（用于理解投递范围和级别阈值）、各渠道最低级别约定、通知级别约定、幂等键命名约定（如有）。使用发送密钥发送的通知会归属该密钥所属应用与任务路由，管理员可在通知记录中按应用或路由查询；管理员还可按时间范围、关键词、渠道、通知状态/投递状态（含 `skipped`）筛选、导出 CSV/JSON、删除通知，并查看每次投递尝试历史或在通知详情中手动重试失败渠道（`skipped` 不重试）。

外部程序不需要也不应获取 SMTP 密码、Webhook 鉴权头、IM 推送桥密钥、Bark 设备密钥、QQ 机器人 `client_secret`/token、管理员密钥或 Web 登录账号。

## 3. 基础约定

### 请求头

```http
X-API-Key: <发送密钥>
Content-Type: application/json
```

也支持 Bearer 方式：

```http
Authorization: Bearer <发送密钥>
```

本文档示例统一使用 `X-API-Key`。API Key 通过请求头传递，不要放在 query string 中。

### 响应格式

成功和失败响应均为 JSON（`204` 除外）。错误响应格式固定为：

```json
{
  "error": {
    "code": "invalid_request",
    "message": "invalid input: severity is required (info, warning or critical)"
  }
}
```

### 通用限制

| 项目 | 限制 |
| --- | --- |
| 请求体大小 | 最大 1 MiB |
| 未知 JSON 字段 | 拒绝并返回 `400`，请确保字段拼写正确 |
| 时间格式 | RFC 3339 UTC，例如 `2026-12-16T08:00:00Z` |
| 默认限流 | 约 20 RPS、突发 40（按凭据分别计数，以服务端配置为准） |
| 鉴权失败限流 | 同一 IP 每分钟默认 10 次，超过后返回 `429` |
| 同步投递超时 | 服务端默认 15 秒；客户端请求超时建议不小于 25 秒 |
| 通知保留期 | 默认 30 天（以服务端 `NOTIFY_RETENTION_DAYS` 配置为准） |

## 4. 查询当前密钥上下文与可用渠道

```http
GET /api/v1/send/context
X-API-Key: <发送密钥>
```

仅发送密钥可用；管理员密钥或 Web 会话调用返回 `403 forbidden`。返回当前密钥元数据、所属应用、绑定任务路由和绑定路由中可投递的**已启用**渠道，不包含渠道配置、完整密钥或密钥摘要：

```json
{
  "key_id": "0199c0b0-...",
  "key_name": "production-sender",
  "key_hint": "nh_send_…a1b2",
  "expires_at": null,
  "application_id": "0199c0b5-...",
  "application_name": "告警系统",
  "route_id": "0199c0d0-...",
  "route_name": "生产告警",
  "route_enabled": true,
  "channels": [
    {
      "id": "0199c0a1-...",
      "name": "ops-mail",
      "type": "email",
      "min_severity": "warning"
    },
    {
      "id": "0199c0a4-...",
      "name": "ops-webhook",
      "type": "webhook",
      "min_severity": "info"
    }
  ]
}
```

字段：

| 字段 | 说明 |
| --- | --- |
| `key_id` / `key_name` / `key_hint` / `expires_at` | 当前发送密钥的 ID、名称、提示和过期时间；不返回完整密钥或摘要 |
| `application_id` / `application_name` | 当前密钥所属应用 |
| `route_id` / `route_name` / `route_enabled` | 当前绑定的任务路由及启用状态 |
| `channels` | 绑定路由中已启用渠道的 `id`/`name`/`type`/`min_severity`；仅用于说明/排查，发送时不传渠道 |

说明：

- 密钥有效时返回 `200`，即使路由未绑定、不可用或已禁用；此时 `route_enabled=false` 且 `channels=[]`（未绑定旧密钥的 `route_id`/`route_name` 为空；路由不可用时保留存储的 `route_id`、`route_name` 为空）。
- `channels` 只包含已启用渠道，按渠道名称稳定排序，不含配置；路由禁用/未绑定/不可用或没有已启用渠道时为空数组。
- 路由停用、未绑定或不可用时，新发送请求仍按原因返回 `403 route_not_configured` / `route_unavailable` / `route_disabled`；已有幂等键重放不受路由禁用影响。
- 应用/路由禁用或调整后上下文随之变化；调用方应按 `POST /notifications` 返回的 `status`/`deliveries` 判断每次投递结果。
- 旧 `GET /api/v1/send/channels` 接口已移除，调用返回 `404`；请改为 `/api/v1/send/context` 并读取 `channels` 字段。

## 5. 发送通知

```http
POST /api/v1/notifications
X-API-Key: <发送密钥>
Content-Type: application/json
Idempotency-Key: <可选，建议填写>
```

请求体（发送密钥不得传 `channels`）：

```json
{
  "title": "支付回调失败",
  "content": "订单 12345 连续重试 3 次仍失败",
  "severity": "critical",
  "metadata": {
    "service": "payment",
    "env": "prod",
    "order_id": "12345"
  }
}
```

字段说明：

| 字段 | 必填 | 类型 | 说明 |
| --- | --- | --- | --- |
| `title` | 是 | string | 标题，最长 200 字符；同时作为邮件主题 |
| `content` | 是 | string | 正文，最长 100000 字符，不能为空白 |
| `severity` | 是 | string | `info`、`warning` 或 `critical`；省略或非法返回 `400` |
| `metadata` | 否 | object | JSON 对象，最大 64KB；省略时服务端记录为 `{}` |
| `channels` | 禁止 | — | 发送密钥请求体不得出现该字段（含 `[]`、`null` 或非数组均返回 `400 invalid_request`）；目标完全由绑定任务路由决定 |

`channels` 与路由规则：

- 发送密钥**不能指定也不能覆盖**目标渠道；不要沿用旧接入代码在请求中继续传 `channels`，包含该字段会直接返回 `400`，不会发送。
- 每个路由绑定 1-100 个渠道，彼此独立按 `severity >= min_severity` 判定。渠道记录不存在/不可读取 → `skipped`/`channel_unavailable`；渠道禁用 → `skipped`/`channel_disabled`；`severity < min_severity` → `skipped`/`severity_below_minimum`；否则实际投递。
- 被跳过的渠道仍出现在响应 `deliveries` 中，`status` 为 `skipped`、`skip_reason` 为上述原因之一、`error` 为空、`attempts` 为空、`finished_at` 等于通知创建时间；不会发起外部调用。
- 若所有绑定渠道均被跳过，仍返回 `201`，通知 `status` 为 `skipped`，`finished_at` 存在；不要将其视为失败，也不要用同一幂等键期待重新触发。
- 若目标包含 IM 推送桥渠道且未被跳过，发送文本为「`title` + 换行 + `content`」，按 JavaScript 字符串长度（UTF-16 码元）最多 4000 字符；超限时只有该渠道投递失败，不会截断文本或影响其他渠道，建议针对这类渠道控制内容长度。
- 管理员/Web 会话手动发送仍要求显式提供非空 `channels`（最多 100 个、禁用/不存在返回 `400`、不会隐式广播），并同样要求 `severity` 必填；该路径创建的通知不归属应用或路由。

### 成功响应

成功创建通知返回 `201 Created`，响应体是最终通知对象，`Location` 头指向通知详情（该详情接口仅管理员可访问）：

```json
{
  "id": "0199c0a2-...",
  "title": "支付回调失败",
  "content": "订单 12345 连续重试 3 次仍失败",
  "severity": "critical",
  "metadata": {
    "service": "payment",
    "env": "prod",
    "order_id": "12345"
  },
  "status": "success",
  "created_at": "2026-12-16T08:00:00Z",
  "finished_at": "2026-12-16T08:00:01Z",
  "deliveries": [
    {
      "id": "0199c0a3-...",
      "notification_id": "0199c0a2-...",
      "channel_id": "0199c0a1-...",
      "channel_name": "ops-mail",
      "channel_type": "email",
      "status": "success",
      "created_at": "2026-12-16T08:00:00Z",
      "finished_at": "2026-12-16T08:00:01Z"
    }
  ]
}
```

**注意：HTTP `201` 只代表通知已创建并完成本次投递尝试，不保证每个渠道都成功。** 业务程序应根据整体 `status` 和 `deliveries` 判断投递结果：

- `notification.status`：
  - `success`：实际投递的渠道全部成功（被跳过的渠道不影响状态）
  - `partial`：实际投递中部分成功、部分失败
  - `failed`：实际投递的渠道全部失败
  - `skipped`：所有绑定渠道均被跳过，没有实际投递
  - `processing`：处理中（正常情况下同步请求返回时已完成）
- `delivery.status`：`pending`、`success`、`failed` 或 `skipped`
- 失败时 `delivery.error` 包含渠道返回的错误信息（最长 1000 字符）；`skipped` 时 `error` 为空并给出 `skip_reason`
- `delivery.attempts` 按顺序记录实际投递的每次尝试（`attempt`、`status`、`error`、`started_at`、`finished_at`）；`skipped` 投递无尝试记录；`POST /notifications` 响应中通常包含实际投递的首次尝试，管理员手动重试后管理员查询详情/导出可见追加的尝试记录
- 使用发送密钥调用时，投递记录不包含 `channel_config` 快照（包括 `skipped` 投递），这是正常行为；通知导出也始终不包含 `channel_config`
- 通知对象包含 `route_id`/`route_name`（发送密钥路径），管理员/Web 会话手动发送不包含应用/路由字段

发送接口会等待所有目标渠道投递完成（受服务端整体超时控制），因此客户端应预留足够超时时间。

## 6. 幂等与重试

### Idempotency-Key

建议每次业务事件生成一个稳定的幂等键：

```http
Idempotency-Key: payment-order-12345-failed-20261216-1
```

规则：

- 最长 200 字符。
- 发送密钥的幂等键按**绑定任务路由**隔离（内部作用域 `route:<route_id>`）：同一路由内相同 key 且请求内容（标题、内容、严重级别、metadata）相同，不会重复投递，直接返回首次创建的通知。路由的渠道绑定或 `min_severity` 调整不会改变作用域，已创建通知仍可重放。
- 同一应用的不同路由可以使用相同的 `Idempotency-Key`，互不冲突也不互相重放；同一路由下密钥轮换前后共享作用域，可重放同一业务事件；管理员密钥/Web 会话使用独立的空作用域。
- 同一作用域内相同 key 但请求内容不同：返回 `409 idempotency_conflict`。
- 路由被禁用后，已有幂等键的重放仍返回首次通知（`201`）；但使用新幂等键的新发送返回 `403 route_disabled`。等待管理员重新启用路由。
- 幂等键的返回结果包含首次投递结果；如果首次投递失败或全部 `skipped`，用相同幂等键重试**不会重新投递**，只会返回原来的结果。如需重新发送，请使用新的幂等键，或联系管理员在通知详情中手动重试失败渠道（手动重试使用当前渠道配置，不影响幂等键；`skipped` 不重试）。
- 通知超过保留期被清理或被管理员删除后，对应幂等键也会释放。
- 管理员停用所属应用后，该应用所有发送密钥请求返回 `401`；重新启用后未过期密钥恢复可用。该状态不会改变历史通知或已用幂等键结果。若迁移后旧密钥未绑定路由，发送和查询可用渠道返回 `403 route_not_configured`，需管理员通过 `PATCH /api/v1/send-keys/{id}` 补绑任务路由后才能继续使用。

### 重试建议

| 状态码 / 情况 | 建议处理 |
| --- | --- |
| `201` | 根据响应中的 `status` 和 `deliveries` 判断投递结果（`skipped` 表示被路由策略跳过，不是失败） |
| `400` | 参数、必填 `severity`、metadata 或发送密钥请求中的 `channels` 等校验失败，修正请求后再发，不要原样重试 |
| `401` | 发送密钥缺失、错误、已过期、已删除或所属应用已停用，联系管理员确认密钥和应用状态 |
| `403` | 发送密钥访问了仅管理员接口；或路由未绑定（`route_not_configured`）、路由不可用（`route_unavailable`）、路由已禁用（`route_disabled`）；联系管理员检查应用下的任务路由与密钥绑定 |
| `409` | 幂等键被用于了不同请求内容，检查请求内容或更换幂等键（仅管理员可见的手动重试接口还会返回 `notification_processing` / `no_failed_deliveries`） |
| `413` | 请求体超过 1 MiB，缩短内容或 metadata |
| `429` | 触发限流或鉴权失败限流，读取 `Retry-After` 后延迟重试 |
| `5xx`、网络超时 | 可能存在“请求已落库/已投递但响应丢失”，使用**同一幂等键**退避重试以获取首次结果，避免重复通知 |

建议的重试策略：

- 使用指数退避 + 随机抖动，例如 1s、2s、4s、8s。
- 优先遵守 `Retry-After` 响应头。
- 不要无限重试：业务告警本身可能持续失败，重试次数应设上限并记录日志。
- 同一个业务事件的所有重试都复用同一个幂等键；只有明确确认需要重新通知时才生成新幂等键。

## 7. 错误码说明

错误响应格式：

```json
{
  "error": {
    "code": "forbidden",
    "message": "channel is not allowed for this API key: \"ops-webhook\""
  }
}
```

常见错误：

| HTTP 状态 | `error.code` | 常见原因 |
| --- | --- | --- |
| `400` | `invalid_request` | 缺少标题/内容/`severity`、`severity` 非法、发送密钥请求包含 `channels`、metadata 非对象、未知字段等 |
| `401` | `unauthorized` | 未提供 API Key、API Key 错误、已过期/删除，或发送密钥所属应用已停用 |
| `403` | `route_not_configured` | 发送密钥迁移后未绑定任务路由，需管理员创建路由并通过 `PATCH /api/v1/send-keys/{id}` 补绑 |
| `403` | `route_unavailable` | 绑定路由不存在、已被删除或不属于密钥所属应用，联系管理员修复密钥路由绑定 |
| `403` | `route_disabled` | 绑定任务路由已禁用；新发送/查询可用渠道被拒绝，已有幂等键重放仍可用 |
| `403` | `forbidden` | 发送密钥访问仅管理员接口，或会话/CSRF 校验失败 |
| `404` | `not_found` | 接口路径不存在（或服务端版本不支持该接口） |
| `405` | `method_not_allowed` | HTTP 方法错误 |
| `409` | `idempotency_conflict` | 同一幂等键用于不同请求内容 |
| `413` | `payload_too_large` | 请求体超过 1 MiB |
| `429` | `rate_limited` / `too_many_auth_failures` | 超过请求限流或鉴权失败次数限制，查看 `Retry-After` |
| `500` | `internal_error` | 服务端内部错误，可用同一幂等键退避重试 |

## 8. 调用示例

以下示例中目标渠道由管理员配置的任务路由决定；`GET /api/v1/send/context` 可用于核对密钥对应的应用/路由及启用渠道名称与 `min_severity`，但发送请求无需也不会传渠道。

### curl

设置环境变量（不要把真实密钥提交到仓库）：

```bash
export NOTIFY_HUB_BASE='https://notify.example.com'
export NOTIFY_HUB_SEND_KEY='<由管理员安全提供的发送密钥>'
```

查询当前密钥对应的应用、路由与可用渠道：

```bash
curl -sS "$NOTIFY_HUB_BASE/api/v1/send/context" \
  -H "X-API-Key: $NOTIFY_HUB_SEND_KEY"
```

发送通知：

```bash
curl -sS -X POST "$NOTIFY_HUB_BASE/api/v1/notifications" \
  -H "X-API-Key: $NOTIFY_HUB_SEND_KEY" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: payment-order-12345-failed-20261216-1' \
  -d '{
    "title": "支付回调失败",
    "content": "订单 12345 连续重试 3 次仍失败",
    "severity": "critical",
    "metadata": {"service": "payment", "env": "prod", "order_id": "12345"}
  }'
```

### Python

以下示例使用 `requests`（`pip install requests`），兼容 Python 3.8+：

```python
import os
import requests

BASE_URL = os.environ.get("NOTIFY_HUB_BASE", "https://notify.example.com").rstrip("/")
SEND_KEY = os.environ["NOTIFY_HUB_SEND_KEY"]


def get_context(timeout=10):
    """返回当前发送密钥的应用/路由上下文及可用渠道。"""
    resp = requests.get(
        f"{BASE_URL}/api/v1/send/context",
        headers={"X-API-Key": SEND_KEY},
        timeout=timeout,
    )
    resp.raise_for_status()
    return resp.json()


def send_notification(
    title,
    content,
    severity,
    metadata=None,
    idempotency_key=None,
    timeout=25,
):
    """发送通知，返回最终通知对象；HTTP 错误抛出 RuntimeError。"""
    if not severity:
        raise ValueError("severity is required")

    headers = {"X-API-Key": SEND_KEY}
    if idempotency_key:
        headers["Idempotency-Key"] = idempotency_key

    # 发送密钥路径不得包含 channels，渠道与最低级别由绑定任务路由决定。
    payload = {"title": title, "content": content, "severity": severity}
    if metadata is not None:
        payload["metadata"] = metadata

    resp = requests.post(
        f"{BASE_URL}/api/v1/notifications",
        headers=headers,
        json=payload,
        timeout=timeout,
    )

    if resp.status_code == 201:
        return resp.json()

    try:
        error = resp.json().get("error", {})
    except ValueError:
        error = {"code": "non_json", "message": resp.text[:200]}

    retry_after = resp.headers.get("Retry-After")
    raise RuntimeError(
        f"notify-hub error {resp.status_code}: "
        f"code={error.get('code')} message={error.get('message')} "
        f"retry_after={retry_after}"
    )


if __name__ == "__main__":
    context = get_context()
    print("application:", context["application_name"], "route:", context["route_name"], "enabled:", context["route_enabled"])
    print("route channels:", [(item["name"], item["min_severity"]) for item in context["channels"]])

    result = send_notification(
        title="部署完成",
        content="payment-api v2.3.1 已部署到生产环境",
        severity="info",
        metadata={"service": "payment-api", "env": "prod"},
        idempotency_key="deploy-payment-api-2.3.1-prod",
    )
    print("notification:", result["id"], "status:", result["status"])
    for delivery in result.get("deliveries", []):
        if delivery["status"] == "skipped":
            print("skipped:", delivery["channel_name"], delivery.get("skip_reason"))
```

## 9. 投递行为说明

外部程序不需要知道渠道内部配置，但了解路由过滤和不同渠道的呈现方式有助于编写通知内容：

- **统一发送时间**：所有实际外发渠道消息（Webhook `content`、邮件正文、IM 推送桥 `text`、Bark `body`、QQ 机器人文本及本地日志 `content`）在每次实际投递尝试时自动于正文末尾追加一行 `发送时间：YYYY-MM-DD HH:mm:ss`（北京时间 Asia/Shanghai，UTC+8）；通知保存、API 响应与导出中的 `content` 保持原始输入不变；手动重试和 `failover` 各渠道尝试分别使用当时的发送时间；渠道长度限制按追加后的最终文本计算，超限仍失败不截断。
- **路由过滤**：每个绑定渠道独立判断 `severity >= min_severity`；通知级别不足、渠道禁用或渠道不可用时记录 `skipped` 投递与对应 `skip_reason`，不发起外部调用、没有尝试记录；全部跳过时通知整体 `status=skipped`。查询可用渠道不会包含已禁用渠道，且返回每项 `min_severity` 供排查。

- **Webhook**：以 JSON POST 到管理员配置的地址，载荷包含 `notification_id`、`title`、`content`（末尾带发送时间行）、`severity`、`metadata`、`sent_at`；目标返回 HTTP 2xx 视为成功。
- **邮件**：主题为 `title`，正文为纯文本，包含带发送时间行的 `content`、严重级别、通知 ID 和 metadata；收件人由邮件渠道配置决定。
- **IM 推送桥**：以 `{"text":"<title>\n<content>"}`（`content` 末尾带发送时间行）推送到上游桥发送端点，配置了非空 `alias`/`target`/`bot` 时请求体附带对应字段（`alias` 推荐，`target`/`bot` 覆盖别名的对应部分），使用 `x-push-secret` 鉴权；上游返回 HTTP 2xx 且未明确 `sent=false`/非 `confirmed` 状态视为成功，纯文本最长 4000 字符，目标聊天由渠道别名/覆盖字段或上游唯一会话决定。
- **日志**：写入 notify-hub 服务日志，级别由渠道配置决定。
- **Bark**：向自建 Bark 服务的 `/push` 发送 JSON `{"device_key":"...","title":"<title>","body":"<content>","group":"<group>","level":"<level>"}`（`body` 末尾带发送时间行），`group`/`level` 由渠道配置决定（默认 `notify-hub`/`active`），调用方无需也不能在发送请求中指定；不附加额外的严重级别或 metadata；HTTP 2xx 且响应 JSON 无显式非 200 `code` 视为成功，禁止重定向；`device_key` 只写保存，不会在响应或投递快照中返回明文。
- **QQ 官方机器人**：向绑定账号的群聊或单聊发送纯文本「`title` + 换行 + `content`」（`content` 末尾带发送时间行），最多 5000 个 UTF-16 码元，超限时该渠道投递失败且不截断；不附加严重级别、metadata 或通知 ID。机器人账号缺失/不可解密按 `channel_unavailable` 跳过，实际调用平台失败记录 `failed`（错误脱敏且最多 512 字节），管理员可手动重试；主动消息频控/权限和 URL 白名单由 QQ 开放平台决定。

实际投递是同步并发执行的，不会自动重试；每次实际投递尝试会记录尝试历史，`skipped` 投递不产生尝试记录。若需要失败重发，由调用方使用新的幂等键重新发送（如果路由规则或级别未变，低级别渠道仍会跳过），或联系管理员在通知详情中手动重试失败渠道（管理员重试使用当前渠道配置，只重试 `failed`，不改变已成功或已跳过投递，也不改变已有尝试记录）。

发送密钥只能调用发送接口和上下文查询接口，不能查询通知历史、投递详情或管理渠道；需要历史记录或排查详情时联系管理员使用管理员密钥或 Web 管理台。

## 10. 上线检查清单

- [ ] 外部程序使用发送密钥，而不是管理员密钥。
- [ ] 发送密钥通过环境变量或密钥管理系统注入，未写入代码、配置文件模板或日志。
- [ ] 请求使用 HTTPS 基础地址，并设置客户端超时（建议 25 秒以上）。
- [ ] 每次发送都显式传入 `severity`（`info`/`warning`/`critical`），且**不传 `channels`**；目标由管理员配置的任务路由决定。
- [ ] 根据响应中的 `status` 和 `deliveries` 判断投递结果，不只看 HTTP 201；正确处理 `skipped` 状态与 `skip_reason`。
- [ ] 为业务事件生成稳定的 `Idempotency-Key`，重试时复用，内容变化时更换；同一业务事件由同一任务路由下的发送密钥发送。
- [ ] 对 `429`、`5xx` 和网络超时实现退避重试，尊重 `Retry-After`。
- [ ] 对 `403 route_not_configured` / `route_unavailable` / `route_disabled` 记录明确告警并联系管理员检查任务路由绑定与启停状态，不要盲目重试。
- [ ] 不在日志中打印 API Key、邮件密码、Webhook 鉴权头、IM 推送桥密钥、Bark 设备密钥或 QQ 机器人 `client_secret`/token。
- [ ] 若管理员调整了任务路由渠道绑定/最低级别或渠道启停，程序能通过重新查询可用渠道与响应状态/跳过原因感知；密钥被删除、过期或所属应用被停用后请求返回 `401`，需联系管理员在所属应用下恢复/分配新密钥（通知历史仍归属原应用与路由）。

## 11. 兼容性说明

本文档描述包含以下能力的 notify-hub 接口版本：

- 管理员 API 密钥默认关闭，仅通过管理台/管理员 API 创建和删除，不从环境变量读取；
- 发送密钥仅通过管理台/管理员 API 创建和删除，不再从环境变量读取；发送密钥必须归属启用的应用并绑定该应用下的任务路由；
- 应用下支持多个任务路由（名称、启用状态、渠道绑定与每渠道 `min_severity`），路由不提供删除；发送密钥可通过 `PATCH /api/v1/send-keys/{id}` 补绑/调整路由；
- 发送密钥发送 `POST /api/v1/notifications` 时必须提供 `severity`，禁止传 `channels`（任何形式均返回 `400`）；管理员/Web 会话手动发送仍需显式非空 `channels` 且 `severity` 必填；
- 按路由 `min_severity`、渠道启用/可用状态过滤，跳过投递记录 `skipped` 与 `skip_reason`，全部跳过时通知 `status=skipped`；混合结果仅按实际投递汇总；
- 使用发送密钥创建的通知保存 `application_id`/`route_id`，可按应用或路由查询，返回 `route_id`/`route_name`；删除、过期密钥或停用应用不影响历史归属；
- 应用/路由支持启用/停用，停用应用的发送密钥统一返回 `401` 且禁止新建密钥；禁用路由的新发送返回 `403 route_disabled`；
- 发送密钥记录 `last_used_at` 与 `use_count`，管理台支持轮换预填任务路由并确认删除旧密钥；旧密钥未绑定路由返回 `403 route_not_configured`，不会自动把旧空 `allowed_channels` 转成广播；
- 幂等键按绑定路由作用域隔离，不同路由/应用可复用同一 `Idempotency-Key`，同路由密钥轮换共享作用域；路由禁用后已有幂等键仍可重放；
- `GET /api/v1/send/context` 仅发送密钥可用，返回密钥/应用/路由元数据及路由绑定中已启用渠道与 `min_severity`；管理员调用返回 `403`；路由未绑定/不可用/禁用时仍返回 `200`（`route_enabled=false`、`channels=[]`）；旧 `/api/v1/send/channels` 已移除返回 `404`；
- 渠道类型新增 `bark`，支持自建 Bark 服务基础推送（`url`/只写 `device_key`/`timeout_seconds`/`group`/`level`），不支持其它高级参数；`group`/`level` 仅在管理员渠道配置中设置，下游发送请求不变；
- 通知状态与投递状态筛选支持 `skipped`，通知筛选支持 `route_id`，管理员可导出 CSV/JSON（不含 `channel_config`；CSV 含 `route_id`/`route_name`/`skipped_count`）、删除通知、查看投递尝试历史并手动重试失败渠道（不重试 `skipped`）；渠道仍被路由绑定时禁止删除（`409 channel_in_use`）。

接入前建议先调用一次 `GET /api/v1/send/context` 验证版本与密钥：`200` 时核对返回的应用/路由信息和 `route_enabled`，若 `route_enabled=false` 或 `channels=[]` 联系管理员检查路由绑定、渠道状态或启停；`401` 时检查密钥是否过期/删除或应用是否停用；`404` 说明当前服务端版本尚未包含该接口，请联系管理员确认部署版本。旧版本可能仍要求传 `channels`，请勿同时兼容发送 `channels`，因为本版本会拒绝携带 `channels` 的发送密钥请求。
