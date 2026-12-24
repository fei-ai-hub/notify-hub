# notify-hub API

基础路径：`/api/v1`

面向外部业务系统的端到端接入说明见 [`integration.md`](integration.md)。本文档偏重接口参考。

## 鉴权

`GET /healthz` 和 `GET /readyz` 不需要鉴权。其余接口（包括 `GET /metrics`）支持两种鉴权方式：

### 1. API Key（程序化客户端）

管理员 API 密钥默认关闭，不提供默认或环境变量密钥。需要在 Web 管理台「管理员密钥」页面或通过管理员接口 `POST /admin-keys` 创建；创建响应中的完整密钥只返回一次，数据库只保存 SHA-256 摘要。发送密钥必须先创建应用，再在 Web 管理台「应用」页面展开对应应用后创建，或通过 `/send-keys` 接口创建，且每个发送密钥归属一个应用。支持两种请求头：

```http
X-API-Key: <管理员密钥或发送密钥>
```

```http
Authorization: Bearer <管理员密钥或发送密钥>
```

管理员密钥可访问全部接口。发送密钥只能调用 `POST /notifications` 和 `GET /send/channels`；访问应用管理、渠道管理、发信配置、发送密钥管理、管理员密钥管理、通知列表/详情/导出/删除/重试或指标返回 `403`。发送密钥可配置每个密钥允许使用的渠道（`allowed_channels`），删除、过期或所属应用停用后立即失效（返回 `401`）；发送密钥指定未授权渠道时返回 `403`。使用发送密钥创建的通知记录会保存所属应用的 `application_id`，删除或过期单个密钥、或停用应用后历史通知仍归属该应用。删除管理员密钥同样立即生效。

### 2. Web 管理台会话（用户名密码）

Web 管理台只使用用户名密码登录，登录成功后由 HttpOnly Cookie 维持会话：

- 默认账号：`admin`
- 默认密码：`notify-hub`
- 首次登录后必须修改密码，新密码长度 12-72 字节且不能与当前密码相同
- 可通过 `NOTIFY_ADMIN_USERNAME`、`NOTIFY_ADMIN_PASSWORD` / `NOTIFY_ADMIN_PASSWORD_FILE` 配置用户名、首次密码或重置密码；重置后首次登录仍需修改密码

会话 Cookie 名为 `notify_hub_session`，设置 `HttpOnly`、`SameSite=Strict`，在 HTTPS 或可信代理转发 `X-Forwarded-Proto: https` 时设置 `Secure`。使用会话 Cookie 的 `POST` / `PATCH` / `PUT` / `DELETE` 请求必须在 `X-CSRF-Token` 头携带登录响应返回的 CSRF token。

会话端点（不需要 API Key）：

- `GET /session`：返回当前会话；无有效会话返回 `401`
- `POST /session`：登录，请求体 `{"username":"...","password":"..."}`，`Content-Type: application/json`；返回：
  ```json
  {
    "username": "admin",
    "csrf_token": "...",
    "expires_at": "2026-12-16T00:00:00Z",
    "must_change_password": true
  }
  ```
- `POST /session/password`：修改密码，需会话 Cookie、`X-CSRF-Token` 和 JSON 请求体 `{"current_password":"...","new_password":"..."}`；成功后旧会话全部失效并返回新的会话响应
- `DELETE /session`：退出登录，需会话 Cookie 和 `X-CSRF-Token`；成功返回 `204`

`must_change_password=true` 的会话只能访问 `GET /session`、`POST /session/password` 和 `DELETE /session`，访问其他接口返回 `403 password_change_required`。如果同时提供 `X-API-Key` / `Authorization` 和会话 Cookie，API Key 必须有效，不会回退到 Cookie 会话。

未提供有效凭据、密钥错误、密钥已删除或密钥已过期返回 `401`；会话校验失败、CSRF 校验失败返回 `403`。

## 通用约定

- 请求和响应均为 JSON，时间使用 RFC 3339 UTC 格式
- 请求体上限 1 MiB
- 响应不允许被缓存（`Cache-Control: no-store`）
- 未知 JSON 字段会被拒绝并返回 `400`，避免拼写错误导致意外行为；`404` / `405` 也返回统一 JSON 错误格式
- 空渠道列表返回 `{"items":[]}`
- 所有 `/api/v1` 接口在鉴权后按凭据限流：管理员密钥和管理员会话共享管理员桶，每个发送密钥使用独立桶。超过限制返回 `429`，并带 `Retry-After` 头。可通过 `NOTIFY_RATE_LIMIT_RPS` / `NOTIFY_RATE_LIMIT_BURST` 调整，`RPS=0` 关闭
- 同一客户端 IP 连续鉴权失败会触发独立限流（默认每分钟 10 次），超限返回 `429 too_many_auth_failures`；已通过鉴权的请求不会被该限制阻断
- 错误格式：

```json
{
  "error": {
    "code": "invalid_request",
    "message": "invalid input: title is required"
  }
}
```

常见状态码：

| 状态码 | 场景 |
| --- | --- |
| `400` | 参数、查询条件或渠道配置校验失败；创建发送密钥缺少/不存在 `application_id` 或所属应用已停用；导出 `format` 非法 |
| `401` | API Key/登录凭据缺失或错误、密钥已过期或已删除、发送密钥所属应用已停用、会话无效 |
| `403` | 发送密钥访问了仅管理员可用的接口、使用了未授权渠道、会话需要先改密或 CSRF token 无效 |
| `404` | 资源不存在；应用不存在返回 `application_not_found`；通知不存在返回 `not_found` |
| `409` | 应用名称冲突、渠道/发信配置/发送密钥/管理员密钥名称冲突（发送密钥在同一应用内唯一）、发信配置仍被渠道引用（`sender_in_use`）、`Idempotency-Key` 被用于不同的请求内容，或手动重试遇到 `notification_processing` / `no_failed_deliveries` |
| `413` | 请求体过大 |
| `429` | 超过请求速率限制，或同一 IP 的鉴权失败次数过多 |
| `500` | 服务内部错误 |

## 健康检查

### `GET /healthz`

无需鉴权，仅表示进程存活。

```json
{"status": "ok"}
```

### `GET /readyz`

无需鉴权，检查 SQLite 是否可用。数据库不可用时返回 `503`，Compose healthcheck 使用该接口。

```json
{"status": "ready"}
```

## 指标

### `GET /metrics`

需要管理员 API 密钥或管理员会话，输出 Prometheus 文本格式。该接口不经过业务限流，发送密钥访问返回 `403`。

主要指标：

- `notify_hub_http_requests_total{method,route,status}`
- `notify_hub_http_request_duration_seconds{method,route}`
- `notify_hub_notifications_total{status}`：初次创建通知的最终状态计数；手动重试不重复增加该指标
- `notify_hub_deliveries_total{type,status}`：各渠道投递尝试结果计数，包含手动重试产生的尝试
- `notify_hub_deliveries_in_flight`：当前正在进行的投递数，包含手动重试
- `notify_hub_notification_retries_total{status}`：手动重试完成后的通知状态计数

## 发信配置

发信配置是可复用的 SMTP 发送端，多个邮件渠道可以共享同一发信配置。仅管理员可访问。

发信配置对象：

```json
{
  "id": "0199c0a4-...",
  "name": "163 发件配置",
  "config": {
    "host": "smtp.163.com",
    "port": 465,
    "username": "notify@163.com",
    "password": "***",
    "from": "notify@163.com",
    "tls_mode": "implicit"
  },
  "created_at": "2026-12-15T12:00:00Z",
  "updated_at": "2026-12-15T12:00:00Z"
}
```

- `config.host` 必填且不能带端口；`port` 默认 587，范围 1-65535
- `config.tls_mode`：`starttls`（默认）、`implicit`、`none`；`none` 且配置认证时只允许 localhost/回环地址
- `config.username` 与 `config.password` 必须同时设置或同时为空
- `config.from` 必须是合法邮件地址
- `config.password` 是只写字段：响应中显示为 `***`；PATCH 时省略或回传 `***` 表示保留旧密码
- 发信配置密码使用 AES-256-GCM 加密落库，错误日志与审计日志不包含配置内容

### `GET /senders`

返回全部发信配置：

```json
{"items": [/* 发信配置对象 */]}
```

### `POST /senders`

```json
{
  "name": "163 发件配置",
  "config": {
    "host": "smtp.163.com",
    "port": 465,
    "username": "notify@163.com",
    "password": "smtp-auth-code",
    "from": "notify@163.com",
    "tls_mode": "implicit"
  }
}
```

- `name` 必填且唯一，最长 100 个字符
- 成功返回 `201 Created`，`Location` 指向 `/api/v1/senders/{id}`；名称冲突返回 `409`

### `GET /senders/{id}`

成功返回发信配置对象；不存在返回 `404 sender_not_found`。

### `PATCH /senders/{id}`

部分更新，字段均可选：`name`、`config`。密码保留规则与渠道一致：省略或 `***` 保留原密码；修改后所有引用该发信配置的邮件渠道立即使用新配置。成功返回更新后的发信配置对象。

### `DELETE /senders/{id}`

成功返回 `204 No Content`。仍被任一邮件渠道引用时返回 `409 sender_in_use`，必须先修改或删除相关渠道。

## 应用

应用是稳定的调用方主体，用于归属发送密钥并关联通知历史。应用名称全局唯一，最长 100 个字符；支持创建、查看、重命名和启用/停用，**不提供删除**，以保持历史通知归属稳定。仅管理员密钥或管理员会话可访问；发送密钥访问应用接口返回 `403`。

应用对象：

```json
{
  "id": "0199c0b5-...",
  "name": "支付系统",
  "enabled": true,
  "created_at": "2026-12-16T08:00:00Z",
  "updated_at": "2026-12-16T08:00:00Z"
}
```

- `enabled` 表示应用是否启用，新建应用默认为 `true`
- 停用应用后，其所属发送密钥的后续请求统一返回 `401`；已有密钥、通知历史和配置保留，仍可在 `GET /send-keys` 查看和删除
- 停用期间禁止新建发送密钥（`POST /send-keys` 返回 `400 invalid_request`）；重新启用后未过期密钥恢复可用
- 应用重命名或启停会写入审计日志（包含应用 ID、名称与启用状态，不含任何密钥或配置敏感信息）

### `GET /applications`

返回全部应用，按名称排序：

```json
{"items": [/* 应用对象 */]}
```

### `GET /applications/{id}`

返回单个应用；不存在返回 `404 application_not_found`。

### `POST /applications`

```json
{"name": "支付系统"}
```

- `name` 必填，去除首尾空白后最长 100 个字符；为空、超长或包含非法 JSON 字段返回 `400`
- 名称重复返回 `409 conflict`
- 成功返回 `201 Created` 和应用对象
- 审计日志记录创建/重命名事件、应用 ID 和名称

### `PATCH /applications/{id}`

部分更新应用名称和/或启用状态，字段均可选但至少提供一个：

```json
{"name": "支付系统-新", "enabled": false}
```

- `name`：去除首尾空白后非空、最长 100 字符，校验和重名错误同创建
- `enabled`：布尔值；`false` 停用，`true` 启用
- 空请求体或未提供任何有效字段返回 `400`；不存在返回 `404 application_not_found`，重名返回 `409 conflict`
- 成功返回 `200` 和更新后的应用对象并更新 `updated_at`
- 历史通知通过 `application_id` 关联应用，响应中的 `application_name` 为当前应用名称

## 管理员密钥

管理员 API 密钥默认关闭：初始没有任何管理员密钥，程序化管理员 API 调用返回 `401`；Web 管理台用户名密码会话仍可登录并创建管理员密钥。仅管理员密钥或管理员会话可管理；发送密钥访问 `/admin-keys` 返回 `403`。

管理员密钥列表对象（不含完整密钥）：

```json
{
  "id": "0199c0c0-...",
  "name": "部署脚本",
  "key_hint": "nh_admin_…a1b2",
  "expires_at": "2027-01-01T00:00:00Z",
  "created_at": "2026-12-16T08:00:00Z"
}
```

- `name` 必填且唯一，最长 100 个字符
- `expires_at` 可选：RFC 3339 时间且必须晚于创建时的当前时间；省略或 `null` 表示永不过期，响应中为 `null` 或时间字符串
- 完整管理员密钥格式为 `nh_admin_<随机值>`，只在创建响应中返回一次；数据库只保存 SHA-256 摘要和非敏感提示 `key_hint`
- 管理员密钥拥有完整管理权限；到期或删除后使用该密钥的后续请求立即返回 `401`
- 过期密钥不会自动从列表删除，仍可查看和删除；删除过期密钥不影响已有通知记录

### `GET /admin-keys`

返回全部管理员密钥（不含完整密钥和摘要），按名称排序：

```json
{"items": [/* 管理员密钥列表对象 */]}
```

### `POST /admin-keys`

```json
{
  "name": "部署脚本",
  "expires_at": "2027-01-01T00:00:00Z"
}
```

成功返回 `201 Created`：

```json
{
  "id": "0199c0c0-...",
  "name": "部署脚本",
  "key_hint": "nh_admin_…a1b2",
  "expires_at": "2027-01-01T00:00:00Z",
  "created_at": "2026-12-16T08:00:00Z",
  "api_key": "nh_admin_<完整密钥，仅此一次返回>"
}
```

- 名称重复返回 `409`；`expires_at` 格式非 RFC 3339 或不在未来返回 `400`；其他请求体校验失败返回 `400`
- 审计日志记录创建事件、密钥 ID 和名称，不记录完整密钥或摘要

### `DELETE /admin-keys/{id}`

成功返回 `204 No Content`；不存在返回 `404 admin_key_not_found`。删除会立即吊销该密钥。

## 发送密钥

发送密钥用于外部程序调用发送接口和查询自身可用渠道，每个发送密钥必须归属一个应用。应用下可创建多个发送密钥用于轮换：在同一应用下新建密钥（管理台「轮换」会预填原密钥的允许渠道，但不会自动删除旧密钥）→ 业务切换到新密钥 → 删除旧密钥；删除、过期单个密钥或停用所属应用只影响鉴权，不会删除历史通知，历史通知仍通过 `application_id` 归属于该应用。

仅管理员密钥或管理员会话可管理；发送密钥访问 `/send-keys` 返回 `403`。发送密钥名称在所属应用内唯一，不同应用可以创建同名发送密钥。

发送密钥列表对象（不含完整密钥）：

```json
{
  "id": "0199c0b0-...",
  "application_id": "0199c0b5-...",
  "application_name": "支付系统",
  "name": "primary",
  "key_hint": "nh_send_…a1b2",
  "allowed_channels": ["0199c0a1-..."],
  "expires_at": "2027-01-01T00:00:00Z",
  "last_used_at": "2026-12-16T09:30:00Z",
  "use_count": 12,
  "created_at": "2026-12-16T08:00:00Z"
}
```

- `application_id` 必填，必须引用已存在的应用且该应用处于启用状态；不存在或应用已停用返回 `400 invalid_request`
- `name` 必填，最长 100 个字符；同一应用内唯一，冲突返回 `409 conflict`
- `allowed_channels` 可省略或为空数组，表示允许所有已启用渠道；非空时按渠道 ID 或名称匹配，自动去重并忽略首尾空白；最多 100 项，不能包含空字符串或超过 200 字节的值
- `expires_at` 可选：RFC 3339 时间且必须晚于创建时的当前时间；省略或 `null` 表示永不过期，响应中为 `null` 或时间字符串
- `last_used_at` 为最近一次发送密钥鉴权成功的时间；从未使用时为 `null`
- `use_count` 为发送密钥鉴权成功次数，初始为 `0`；每次成功鉴权递增 1。统计写入失败只记录 warning，不阻塞鉴权
- 完整发送密钥格式为 `nh_send_<随机值>`，只在创建响应中返回一次；数据库只保存 SHA-256 摘要和非敏感提示 `key_hint`
- 到期、删除发送密钥或停用所属应用后，使用该密钥的后续请求立即返回 `401`；已创建的通知和投递记录不受影响，仍归属于原应用
- 过期发送密钥、停用应用下的密钥不会自动从列表删除，仍可查看和删除；重新启用应用后未过期密钥恢复可用
- 使用发送密钥创建的通知保存 `application_id`；管理员密钥或 Web 会话创建的通知不归属应用

### `GET /send-keys`

返回全部托管发送密钥（不含完整密钥和摘要），按应用名称、密钥名称排序：

```json
{"items": [/* 发送密钥列表对象 */]}
```

### `POST /send-keys`

```json
{
  "application_id": "0199c0b5-...",
  "name": "primary",
  "allowed_channels": ["0199c0a1-...", "ops-webhook"],
  "expires_at": "2027-01-01T00:00:00Z"
}
```

成功返回 `201 Created`：

```json
{
  "id": "0199c0b0-...",
  "application_id": "0199c0b5-...",
  "application_name": "支付系统",
  "name": "primary",
  "key_hint": "nh_send_…a1b2",
  "allowed_channels": ["0199c0a1-...", "ops-webhook"],
  "expires_at": "2027-01-01T00:00:00Z",
  "last_used_at": null,
  "use_count": 0,
  "created_at": "2026-12-16T08:00:00Z",
  "api_key": "nh_send_<完整密钥，仅此一次返回>"
}
```

- 缺少/空白/不存在 `application_id`，或所属应用已停用返回 `400 invalid_request`
- 同一应用名称重复返回 `409 conflict`；不同应用允许同名
- `expires_at` 格式非 RFC 3339 或不在未来返回 `400`；其他请求体校验失败返回 `400`
- 审计日志记录创建事件、密钥 ID、名称和 `application_id`，不记录完整密钥或摘要

### `DELETE /send-keys/{id}`

成功返回 `204 No Content`；不存在返回 `404 send_key_not_found`。删除会立即吊销该密钥。

## 渠道

渠道对象：

```json
{
  "id": "0199c0a1-...",
  "name": "ops-webhook",
  "type": "webhook",
  "enabled": true,
  "config": {"url": "https://example.com/hook"},
  "created_at": "2026-12-10T12:00:00Z",
  "updated_at": "2026-12-10T12:00:00Z"
}
```

`type` 支持 `webhook`、`email`、`im_push_bridge`、`log`。配置字段见 [README](../README.md#渠道配置)。邮件渠道的 `config` 只包含 `sender_id` 和 `to`；SMTP 账号与密码存放在独立发信配置中。

响应中的 `config` 会隐藏敏感值：Webhook `headers` 的所有值显示为 `***`；发信配置的 `password` 显示为 `***`；IM 推送桥的 `secret` 显示为 `***`。其他字段原样返回。数据库中的渠道配置与发信配置使用 `NOTIFY_SECRET_KEY` 提供的密钥进行 AES-256-GCM 加密存储。

### `GET /channels`

返回全部渠道：

```json
{"items": [/* 渠道对象 */]}
```

### `POST /channels`

```json
{
  "name": "ops-webhook",
  "type": "webhook",
  "enabled": true,
  "config": {"url": "https://example.com/hook"}
}
```

- `name` 必填且唯一，最长 100 个字符
- `type` 必填，创建后不可修改
- `enabled` 可选，默认 `true`
- `config` 必填，按渠道类型校验；渠道配置内的未知字段同样返回 `400`
- Webhook 自定义 `headers` 会校验名称和值，并禁止覆盖 `Host`、`Content-Length` 等客户端管理的头
- 配置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 后，Webhook URL 的主机必须在白名单内，否则创建/更新返回 `400`
- IM 推送桥 `config` 为 `{"url":"<完整 /send 端点>","secret":"<至少 16 字符>","timeout_seconds":10,"alias":"<可选>","target":"<可选>","bot":"<可选>"}`：`url` 必须为不含用户信息的 `http`/`https` 地址，`timeout_seconds` 可选且范围 1-120；`alias`（上游 `im-push-bridge` 别名，推荐）、`target`（`targetId` 或 `botId/targetId`，覆盖 alias）与 `bot`（`botId`，覆盖 alias）均可选，去除首尾空白后为空视为未设置并从请求体省略，非空最多 256 个 Unicode 字符且不允许控制字符；其主机与 Webhook 共用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 白名单策略，默认拒绝回环/私网目标
- 邮件渠道 `config` 为 `{"sender_id":"...","to":["..."]}`：`sender_id` 必须引用已存在的发信配置，`to` 至少包含一个合法收件地址；多个收件人属于同一渠道
- 邮件渠道禁止内联 SMTP 字段；旧版本内联配置会在升级启动时自动迁移为共享发信配置

成功返回 `201 Created` 和渠道对象，`Location` 头指向新资源。名称重复返回 `409`。

### `GET /channels/{id}`

成功返回渠道对象；不存在返回 `404`。

### `PATCH /channels/{id}`

部分更新，字段均可选：

```json
{
  "name": "new-name",
  "enabled": false,
  "config": {"url": "https://example.com/new-hook"}
}
```

- 修改 `config` 时按原渠道类型重新校验
- Webhook 敏感字段保留旧值：省略 `headers`，或把值原样回传 `***`；其他字段按整体替换处理
- IM 推送桥 `secret` 为只写字段：省略或原样回传 `***` 保留旧密钥，传入新值则替换；其他字段按整体替换处理，省略 `alias`/`target`/`bot` 会移除对应目标键
- 邮件渠道修改 `config` 时按整体替换 `sender_id` / `to`，并校验发信配置存在
- 试图修改 `type` 返回 `400`
- 成功返回更新后的渠道对象

### `DELETE /channels/{id}`

删除请求与手动重试串行执行。若任一包含该渠道投递记录的通知仍处于 `processing` 状态或存在 `pending` 投递，返回 `409 notification_processing` 且不删除任何记录；成功返回 `204 No Content`，在同一事务中删除所有包含该渠道投递记录的通知（以及这些通知的全部投递记录和尝试记录，即使通知同时投递到了其他渠道）并释放对应幂等键；不涉及该渠道的通知保留。重复删除返回 `404`。

## 通知

通知对象：

```json
{
  "id": "0199c0a2-...",
  "title": "部署完成",
  "content": "v0.9.1 已上线",
  "severity": "info",
  "metadata": {"env": "prod"},
  "status": "success",
  "application_id": "0199c0b5-...",
  "application_name": "支付系统",
  "created_at": "2026-12-10T12:00:00Z",
  "finished_at": "2026-12-10T12:00:01Z",
  "deliveries": [
    {
      "id": "0199c0a3-...",
      "notification_id": "0199c0a2-...",
      "channel_id": "0199c0a1-...",
      "channel_name": "ops-webhook",
      "channel_type": "webhook",
      "channel_config": {"url": "https://example.com/hook", "headers": {"Authorization": "***"}},
      "status": "success",
      "created_at": "2026-12-10T12:00:00Z",
      "finished_at": "2026-12-10T12:00:01Z",
      "attempts": [
        {
          "attempt": 1,
          "status": "success",
          "started_at": "2026-12-10T12:00:00Z",
          "finished_at": "2026-12-10T12:00:01Z"
        }
      ]
    }
  ]
}
```

`application_id` / `application_name` 表示通知归属的应用，仅在使用发送密钥创建通知时出现；使用管理员密钥、Web 会话或升级前旧数据创建的通知不包含这些字段。`application_name` 通过当前应用名称返回，应用重命名后会反映最新名称。删除或过期发送密钥不会影响历史通知的应用归属。

`status` 取值：

- `processing`：正在投递
- `success`：全部渠道成功
- `partial`：部分渠道成功
- `failed`：全部渠道失败

投递记录 `status` 为 `pending`、`success` 或 `failed`，失败时包含 `error`。`attempts` 记录该投递的尝试历史，按 `attempt` 升序排列（从 1 开始）：`attempt` 为序号，`status` 为 `success` 或 `failed`，`error` 为失败原因（成功时省略），`started_at` / `finished_at` 为本次尝试的开始/结束时间；升级前已有的投递记录会回填为第 1 次尝试。`channel_config` 是投递时的脱敏配置快照，渠道后续修改或删除后仍可追溯当时的 URL、收件人等目标信息；邮件渠道快照包含解析后的 SMTP 主机、发件人、收件人和脱敏密码 `***`，IM 推送桥快照中的 `secret` 同样脱敏为 `***`。使用发送密钥调用 `POST /notifications` 时，`deliveries` 中不包含 `channel_config`；管理员密钥始终可见。

服务启动时会收尾上次进程遗留的 `processing` 通知，并修复任何仍包含 `pending` 投递的通知：`pending` 投递标记为 `failed` 并写入中断原因并同步补记/更新失败尝试，通知状态根据已完成的投递重新汇总为 `success` / `partial` / `failed`。这些记录不会自动重新投递。

通知和投递记录默认保留 30 天，由 `NOTIFY_RETENTION_DAYS` 控制（`0` 表示永久保留）。服务启动时及之后每天清理一次过期记录；清理会同时删除对应的幂等键。升级前已存在的历史数据同样受该策略影响，需要保留时请先设为 `0`。

### `GET /send/channels`

返回当前 API Key 可以投递的启用渠道，不包含任何渠道配置。管理员密钥（或管理员会话）返回全部启用渠道；发送密钥按创建时配置的 `allowed_channels` 过滤（为空表示全部启用渠道，按渠道 ID 或名称匹配）。

```json
{
  "items": [
    {"id": "0199c0a1-...", "name": "ops-mail", "type": "email"},
    {"id": "0199c0a4-...", "name": "ops-webhook", "type": "webhook"}
  ]
}
```

- 只返回已启用的渠道；禁用渠道不能作为发送目标，不会出现在结果中
- 结果按渠道名称排序，不含 `config`，可安全提供给外部程序用于选择或校验 `POST /notifications` 的 `channels`
- 未鉴权返回 `401`；发送密钥访问 `GET /channels` 仍返回 `403`

### `POST /notifications`

```json
{
  "title": "部署完成",
  "content": "v0.9.1 已上线",
  "severity": "warning",
  "metadata": {"env": "prod", "service": "api"},
  "channels": ["ops-webhook", "ops-mail"]
}
```

字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `title` | 是 | 最长 200 字符 |
| `content` | 是 | 最长 100000 字符 |
| `severity` | 否 | `info`（默认）、`warning`、`critical` |
| `metadata` | 否 | JSON 对象，最大 64KB |
| `channels` | 是 | 至少一个渠道 ID 或名称；省略、`null` 或空数组返回 `400`，不会发送 |

约束：

- 最多指定 100 个渠道，重复目标自动去重
- 指定已禁用或不存在的渠道返回 `400`
- 必须显式指定至少一个可用渠道，不会隐式广播到全部渠道
- 发送密钥配置了允许渠道限制时（`allowed_channels`），只能使用允许且已启用的渠道；未授权渠道返回 `403`，可先调用 `GET /send/channels` 查询当前密钥可用渠道
- 目标包含 `im_push_bridge` 渠道时，投递文本为「标题 + 换行 + 正文」，按 JS UTF-16 长度最多 4000 字符；渠道配置了非空 `alias`/`target`/`bot` 时请求体同时携带对应字段（`alias` 推荐，`target`/`bot` 覆盖别名中的对应部分）；超限只会使该渠道投递失败（仍返回 `201`，对应 `delivery.status=failed`），不会截断或影响其他渠道
- 使用发送密钥创建的通知自动保存该密钥的 `application_id`，响应中包含 `application_id` 和 `application_name`；管理员密钥或 Web 会话发送的通知不归属应用

请求会等待投递完成，返回 `201 Created` 和最终通知对象，`Location` 指向通知详情。渠道投递并发执行，整体受 `NOTIFY_DISPATCH_TIMEOUT` 限制；所有通知共用的并发出站投递数受 `NOTIFY_MAX_CONCURRENT_DELIVERIES` 限制。

可选请求头：

```http
Idempotency-Key: deploy-2026-12-10-api
```

幂等键按应用作用域隔离：使用发送密钥时为该发送密钥所属应用的 `application_id`；管理员密钥、Web 会话和升级前无归属的通知共享空作用域。不同应用可独立使用同一 key，互不冲突也不互相重放；同一作用域内 key 且请求内容（标题、内容、严重级别、metadata 和目标渠道列表）相同，重复请求不会重复发送，而是返回首次创建的通知。key 最长 200 个字符；若同一作用域内同一 key 用于不同内容，返回 `409`（`idempotency_conflict`）。升级前创建的历史通知没有内容指纹，仍按“返回首次通知”处理。

未知字段（例如把 `channels` 拼成 `chanels`）返回 `400`，不会被静默忽略。

### `GET /notifications`

查询参数：

仅管理员密钥或管理员会话可用；发送密钥访问返回 `403`。所有筛选条件以 AND 组合，并同时作用于 `total` 和分页结果。

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `limit` | `20` | 1-100，超过 100 按 100 处理 |
| `offset` | `0` | 非负整数 |
| `status` | 空 | 按通知状态筛选：`processing`、`success`、`partial`、`failed`；其他值返回 `400` |
| `severity` | 空 | 按严重级别筛选：`info`、`warning`、`critical`；其他值返回 `400` |
| `application_id` | 空 | 按所属应用 ID 筛选；不存在的应用 ID 返回空列表；管理员密钥/会话及旧通知不归属应用 |
| `from` | 空 | RFC 3339 时间；匹配 `created_at >= from`（闭区间）；非法返回 `400` |
| `to` | 空 | RFC 3339 时间；匹配 `created_at <= to`（闭区间）；非法或 `from` 晚于 `to` 返回 `400` |
| `q` | 空 | 去除首尾空白后的关键词，最长 100 字符（按 Unicode 字符计）；在标题和内容中做 ASCII 大小写不敏感的子串匹配；超长返回 `400` |
| `channel` | 空 | 渠道 ID 或名称；匹配存在对应投递记录（`channel_id` 或 `channel_name`）的通知 |
| `delivery_status` | 空 | `pending`、`success` 或 `failed`；匹配存在该状态投递记录的通知；其他值返回 `400` |

同时提供 `channel` 与 `delivery_status` 时，两者必须匹配**同一条投递记录**：例如通知对渠道 A 投递成功、对渠道 B 投递失败，`channel=A&delivery_status=failed` 不匹配该通知，`channel=B&delivery_status=failed` 才匹配。

响应：

```json
{
  "items": [/* 通知对象，不含 deliveries */],
  "total": 42,
  "limit": 20,
  "offset": 0
}
```

### `GET /notifications/export`

仅管理员密钥或管理员会话可用；发送密钥访问返回 `403`。使用与 `GET /notifications` 相同的筛选参数，`limit` / `offset` 会被忽略，按创建时间倒序导出全部匹配通知。

查询参数：

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `format` | `csv` | `csv` 或 `json`；其他值返回 `400` |

响应头：

- `Content-Type: text/csv; charset=utf-8` 或 `application/json; charset=utf-8`
- `Content-Disposition: attachment; filename="notifications-YYYYMMDD-HHMMSS.csv"`（JSON 同理，后缀为 `.json`，时间为 UTC）

CSV 表头固定为：

```text
id,application_id,application_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,channels
```

其中 `channels` 以 `渠道名:状态` 用 `;` 连接；通知未完成时 `finished_at` 为空。为避免表格软件公式注入，CSV 单元格若以 `=`、`+`、`-`、`@`（允许前导空白）或制表符/回车开头，会在输出值前加一个单引号 `'`；JSON 导出保留原始文本。导出采用分批流式读取与写出：按固定小批次读取通知并关闭查询结果后再加载该批投递与尝试，避免一次性将全部结果集载入内存，也避免并发导出占住外层数据库连接等待内层连接。

JSON 响应结构：

```json
{
  "items": [
    {
      "id": "0199c0a2-...",
      "title": "部署完成",
      "content": "v0.9.1 已上线",
      "severity": "info",
      "metadata": {},
      "status": "success",
      "application_id": "0199c0b5-...",
      "application_name": "支付系统",
      "created_at": "2026-12-10T12:00:00Z",
      "finished_at": "2026-12-10T12:00:01Z",
      "deliveries": [
        {
          "id": "0199c0a3-...",
          "notification_id": "0199c0a2-...",
          "channel_id": "0199c0a1-...",
          "channel_name": "ops-webhook",
          "channel_type": "webhook",
          "status": "success",
          "created_at": "2026-12-10T12:00:00Z",
          "finished_at": "2026-12-10T12:00:01Z",
          "attempts": [
            {
              "attempt": 1,
              "status": "success",
              "started_at": "2026-12-10T12:00:00Z",
              "finished_at": "2026-12-10T12:00:01Z"
            }
          ]
        }
      ]
    }
  ]
}
```

CSV 与 JSON 导出均不包含投递的 `channel_config` 配置快照，避免批量导出敏感目标信息；JSON 包含完整 `deliveries` 与 `attempts`。

### `GET /notifications/{id}`

仅管理员密钥或管理员会话可用。返回包含 `deliveries` 和 `attempts` 的通知详情；不存在返回 `404 not_found`。发送密钥调用返回 `403`，请在发送响应中获取结果。

### `DELETE /notifications/{id}`

仅管理员密钥或管理员会话可用；发送密钥访问返回 `403`。成功返回 `204 No Content`；不存在返回 `404 not_found`。

通知状态为 `processing` 或仍存在 `pending` 投递时（包括初次发送或手动重试进行中）返回 `409 notification_processing`，避免与正在进行的投递竞争；删除请求与手动重试串行执行。

删除在同一事务中级联删除通知的全部投递记录与投递尝试记录，并释放该通知在对应作用域（应用或空作用域）的幂等键，之后可使用同一 `Idempotency-Key` 重新创建通知。

### `POST /notifications/{id}/retry`

仅管理员密钥或管理员会话可用；发送密钥访问返回 `403`。同步重试通知当前所有 `status=failed` 的投递，使用**当前**渠道配置（含邮件渠道当前引用的发信配置）执行，忽略 `channel_config` 快照。渠道已删除、已禁用或发信配置不可用时，不发起真实投递，记录一次失败尝试及明确错误。

规则与响应：

- 通知不存在返回 `404 not_found`
- 通知状态为 `processing` 或仍存在 `pending` 投递时返回 `409 notification_processing`，避免与仍在进行的初次发送竞争
- 没有 `failed` 投递时返回 `409 no_failed_deliveries`
- 只重试失败渠道，不重试已成功渠道；已有尝试记录保留，新尝试以递增的 `attempt` 追加
- 重试复用当前投递超时、并发槽位和整体超时语义；`sent_at` 使用通知原创建时间，投递记录保留原渠道名称、类型与配置快照
- 重试结束后按全部投递最新状态重新汇总通知状态（全部成功 `success`、部分成功 `partial`、全部失败 `failed`），更新 `finished_at`，返回 `200` 和最新通知对象（含 `deliveries` 与 `attempts`）
- 渠道重试失败仍返回 `200` 和更新后的通知结果，不会返回 `5xx`
- 每个重试的渠道尝试计入 `notify_hub_deliveries_total{type,status}` 与 `notify_hub_deliveries_in_flight`；重试完成计入 `notify_hub_notification_retries_total{status}`；**不重复增加** `notify_hub_notifications_total`

同一通知的重试请求在服务内串行化，避免并发重试产生重复尝试。

## curl 示例

```bash
API_KEY='your-key'
BASE='http://127.0.0.1:8080/api/v1'

# 创建 Webhook 渠道
curl -s -X POST "$BASE/channels" \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"name":"ops-webhook","type":"webhook","config":{"url":"https://example.com/hook"}}'

# 发送通知
curl -s -X POST "$BASE/notifications" \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"title":"告警","content":"CPU 使用率超过 90%","severity":"critical","channels":["ops-webhook"]}'

# 查询失败记录
curl -s "$BASE/notifications?status=failed&limit=20" \
  -H "X-API-Key: $API_KEY"
```
