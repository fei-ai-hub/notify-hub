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

管理员密钥可访问全部管理接口（`GET /send/context` 仅发送密钥可用，管理员调用返回 `403 forbidden`）。发送密钥只能调用 `POST /notifications` 和 `GET /send/context`；访问应用管理、任务路由、渠道管理、发信配置、QQ 机器人账号管理、发送密钥管理、管理员密钥管理、通知列表/详情/导出/删除/重试或指标返回 `403`。发送密钥必须绑定所属应用下的任务路由，渠道与最低级别由路由决定（不再使用 `allowed_channels`）；删除、过期或所属应用停用后立即失效（返回 `401`）。使用发送密钥创建的通知记录保存所属应用的 `application_id` 与任务路由的 `route_id`，删除或过期单个密钥、或停用应用后历史通知仍归属该应用与路由。删除管理员密钥同样立即生效。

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
| `400` | 参数、查询条件或渠道/路由配置校验失败；创建发送密钥缺少/不存在 `application_id`、`route_id` 不属于应用或所属应用已停用；发送密钥请求包含 `channels`；QQ 机器人账号字段非法或在 `PATCH` 中出现 `app_id`；使用 `bind_session_id` 创建/更新账号时会话过期/已消费（`bind_session_expired`）或未完成（`invalid_request`）；`qq_bot` 渠道引用不存在账号或配置字段非法；导出 `format` 非法 |
| `401` | API Key/登录凭据缺失或错误、密钥已过期或已删除、发送密钥所属应用已停用、会话无效 |
| `403` | 发送密钥访问了仅管理员可用的接口、管理员密钥/会话调用 `GET /send/context`（`forbidden`）、发送通知时路由未绑定（`route_not_configured`）/不存在或不属所属应用（`route_unavailable`）/已禁用（`route_disabled`）、会话需要先改密或 CSRF token 无效 |
| `404` | 资源不存在；应用不存在返回 `application_not_found`；路由不存在返回 `route_not_found`；发送密钥不存在返回 `send_key_not_found`；QQ 机器人账号不存在返回 `qq_bot_account_not_found`；通知不存在返回 `not_found` |
| `409` | 应用/路由/渠道/发信配置/发送密钥/管理员密钥/QQ 机器人账号名称或唯一约束冲突、发信配置仍被渠道引用（`sender_in_use`）、QQ 机器人账号仍被 `qq_bot` 渠道引用（`qq_bot_account_in_use`）、扫码更新已有账号时 AppID 不一致（`qq_bot_account_app_id_mismatch`）、渠道仍被任务路由绑定（`channel_in_use`）、`Idempotency-Key` 被用于不同的请求内容，或手动重试/删除遇到 `notification_processing` / `no_failed_deliveries` |
| `503` | QQ 机器人内部桥不可用（`qq_bot_bridge_unavailable`，如网络失败、账号未加载或桥内部服务不可达） |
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
- `notify_hub_notifications_total{status}`：初次创建通知的最终状态计数（`success`/`partial`/`failed`/`skipped`）；手动重试不重复增加该指标
- `notify_hub_deliveries_total{type,status}`：各渠道实际投递尝试结果计数，包含手动重试产生的尝试；`skipped` 投递不发起外呼，不计入该指标
- `notify_hub_deliveries_in_flight`：当前正在进行的实际投递数，包含手动重试；`skipped` 投递不计入
- `notify_hub_deliveries_skipped_total{type,reason}`：按渠道类型与跳过原因统计的跳过投递数，`reason` 为 `severity_below_minimum`、`channel_disabled`、`channel_unavailable`、`previous_channel_succeeded` 或 `dispatch_timeout`
- `notify_hub_notification_retries_total{status}`：手动重试完成后的通知状态计数

## 发信配置

发信配置是可复用的 SMTP 发送端，多个邮件渠道可以共享同一发信配置。仅管理员可访问。

发信配置对象：

```json
{
  "id": "0199c0a4-...",
  "name": "示例发件配置",
  "config": {
    "host": "smtp.example.com",
    "port": 465,
    "username": "notify@example.com",
    "password": "***",
    "from": "notify@example.com",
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
  "name": "示例发件配置",
  "config": {
    "host": "smtp.example.com",
    "port": 465,
    "username": "notify@example.com",
    "password": "smtp-auth-code",
    "from": "notify@example.com",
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
- 停用应用后，其所属发送密钥的后续请求统一返回 `401`；已有密钥、通知历史和配置保留，仍可在 `GET /send-keys` 查看、删除，亦可通过 `PATCH /send-keys/{id}` 调整路由绑定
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

## 任务路由

任务路由属于应用，用于描述一个业务任务的渠道投递策略与最低级别过滤。应用可创建多个路由，发送密钥必须绑定一个所属应用的路由。路由支持创建、查看、编辑和启用/停用，**不提供删除**；仅管理员密钥或管理员会话可访问，发送密钥访问 `/routes` 返回 `403`。

路由对象：

```json
{
  "id": "0199c0d0-...",
  "application_id": "0199c0b5-...",
  "application_name": "支付系统",
  "name": "payment-alerts",
  "enabled": true,
  "delivery_mode": "broadcast",
  "channels": [
    {
      "channel_id": "0199c0a1-...",
      "channel_name": "ops-webhook",
      "channel_type": "webhook",
      "channel_enabled": true,
      "min_severity": "warning"
    }
  ],
  "created_at": "2026-12-24T08:00:00Z",
  "updated_at": "2026-12-24T08:00:00Z"
}
```

- `application_id` 必须引用已存在的应用，缺失或不存在返回 `400 invalid_request`
- `name` 去除首尾空白后 1-100 个 Unicode 字符，同一应用内唯一；冲突返回 `409 conflict`，空白/超长返回 `400`
- `enabled` 创建时可选，默认 `true`
- `delivery_mode` 创建时可选，取值 `broadcast`（默认，按最低级别筛选后向全部有资格渠道并行投递）或 `failover`（按 `channels` 数组顺序串行投递，首个成功即停止）；非法值返回 `400 invalid_request`
- `channels` 必填，1-100 项；每项 `{channel_id, min_severity}`，`channel_id` 去除空白后不能为空、不能重复，且必须引用已存在渠道（允许绑定已禁用渠道）；数组顺序即 `failover` 的投递顺序；`min_severity` 为 `info`/`warning`/`critical`，创建时省略默认 `info`；PATCH 替换 `channels` 时每项都必须显式提供合法 `min_severity`
- 响应中 `channels` 包含渠道当前名称、类型、启用状态；`failover` 按保存的投递顺序返回，`broadcast` 保持按渠道名称、渠道 ID 稳定排序；不包含任何渠道配置
- 未知字段（含 `channels` 内未知字段）返回 `400`；渠道绑定不存在返回 `400 invalid_request`

### `GET /routes`

返回全部路由（按应用名称、路由名称排序），可选查询参数 `application_id` 过滤：

```json
{"items": [/* 路由对象 */]}
```

### `POST /routes`

```json
{
  "application_id": "0199c0b5-...",
  "name": "payment-alerts",
  "enabled": true,
  "delivery_mode": "failover",
  "channels": [
    {"channel_id": "0199c0a1-...", "min_severity": "info"},
    {"channel_id": "0199c0a2-...", "min_severity": "warning"}
  ]
}
```

成功返回 `201 Created`、`Location: /api/v1/routes/{id}` 和路由对象。审计日志记录路由 ID、名称、应用、启用状态、渠道数与绑定摘要，不记录渠道配置。

### `GET /routes/{id}`

返回单个路由；不存在返回 `404 route_not_found`。

### `PATCH /routes/{id}`

部分更新，字段均可选但至少提供一个：`name`、`enabled`、`delivery_mode`、`channels`：

```json
{
  "name": "payment-alerts-prod",
  "enabled": false,
  "delivery_mode": "failover",
  "channels": [
    {"channel_id": "0199c0a1-...", "min_severity": "info"}
  ]
}
```

- 提供 `channels` 时整体替换原有绑定列表并按数组顺序保存顺序，必须至少 1 项、最多 100 项且每项显式提供合法 `min_severity`；空数组、`null`、对象/字符串等非数组返回 `400`；`delivery_mode` 可单独修改，空字符串或非法值返回 `400`
- 路由名称冲突返回 `409 conflict`，空请求或未知字段返回 `400`，不存在返回 `404 route_not_found`
- 成功返回 `200` 和重新读取的路由对象（含最新渠道元数据）；审计日志记录修改事件与绑定摘要，不记录渠道配置
- 无 `DELETE /routes/{id}`；调用返回 `405`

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

发送密钥用于外部程序调用发送接口和查询自身密钥/应用/路由信息，每个发送密钥必须归属一个启用的应用并绑定该应用下的一个任务路由。应用下可创建多个发送密钥用于轮换：在同一应用下新建密钥（管理台「轮换」会预填原密钥的任务路由，但不会自动删除旧密钥）→ 业务切换到新密钥 → 删除旧密钥；删除、过期单个密钥或停用所属应用只影响鉴权，不会删除历史通知，历史通知仍通过 `application_id`、`route_id` 归属于该应用和路由。

仅管理员密钥或管理员会话可管理；发送密钥访问 `/send-keys` 返回 `403`。发送密钥名称在所属应用内唯一，不同应用可以创建同名发送密钥。发送密钥接口不再读取或返回 `allowed_channels`；升级前旧密钥 `route_id` 为空时发送返回 `403 route_not_configured`，`GET /send/context` 仍返回 `200`（`route_enabled=false`、`channels=[]`），需创建任务路由后通过 `PATCH /send-keys/{id}` 补绑，不会把旧空 `allowed_channels` 自动转换为全渠道广播。

发送密钥列表对象（不含完整密钥）：

```json
{
  "id": "0199c0b0-...",
  "application_id": "0199c0b5-...",
  "application_name": "支付系统",
  "route_id": "0199c0d0-...",
  "route_name": "payment-alerts",
  "name": "primary",
  "key_hint": "nh_send_…a1b2",
  "expires_at": "2027-01-01T00:00:00Z",
  "last_used_at": "2026-12-16T09:30:00Z",
  "use_count": 12,
  "created_at": "2026-12-16T08:00:00Z"
}
```

- `application_id` 必填，必须引用已存在的应用且该应用处于启用状态；不存在或应用已停用返回 `400 invalid_request`
- `route_id` 创建时必填（PATCH 时同样必填），必须引用属于该 `application_id` 的已存在路由；允许路由当前被禁用（实际发送时再返回 `403 route_disabled`）；缺失、不存在或属于其他应用返回 `400 invalid_request`
- `name` 必填且去除首尾空白后最长 100 个字符；同一应用内唯一，冲突返回 `409 conflict`
- `expires_at` 可选：RFC 3339 时间且必须晚于创建时的当前时间；省略或 `null` 表示永不过期，响应中为 `null` 或时间字符串
- `route_name` 通过当前路由名称返回，路由重命名后反映最新名称；`route_id` 为空时 `route_name` 为空字符串
- `last_used_at` 为最近一次发送密钥鉴权成功的时间；从未使用时为 `null`
- `use_count` 为发送密钥鉴权成功次数，初始为 `0`；每次成功鉴权递增 1。统计写入失败只记录 warning，不阻塞鉴权
- 完整发送密钥格式为 `nh_send_<随机值>`，只在创建响应中返回一次；数据库只保存 SHA-256 摘要和非敏感提示 `key_hint`
- 到期、删除发送密钥或停用所属应用后，使用该密钥的后续请求立即返回 `401`；已创建的通知和投递记录不受影响，仍归属于原应用与路由
- 过期发送密钥、停用应用下的密钥不会自动从列表删除，仍可查看、删除和调整路由；重新启用应用后未过期密钥恢复可用
- 使用发送密钥创建的通知保存 `application_id` 与 `route_id`；管理员密钥或 Web 会话创建的通知不归属应用或路由

### `GET /send-keys`

返回全部托管发送密钥（不含完整密钥和摘要），按应用名称、密钥名称排序：

```json
{"items": [/* 发送密钥列表对象 */]}
```

### `POST /send-keys`

```json
{
  "application_id": "0199c0b5-...",
  "route_id": "0199c0d0-...",
  "name": "primary",
  "expires_at": "2027-01-01T00:00:00Z"
}
```

成功返回 `201 Created`：

```json
{
  "id": "0199c0b0-...",
  "application_id": "0199c0b5-...",
  "application_name": "支付系统",
  "route_id": "0199c0d0-...",
  "route_name": "payment-alerts",
  "name": "primary",
  "key_hint": "nh_send_…a1b2",
  "expires_at": "2027-01-01T00:00:00Z",
  "last_used_at": null,
  "use_count": 0,
  "created_at": "2026-12-16T08:00:00Z",
  "api_key": "nh_send_<完整密钥，仅此一次返回>"
}
```

- 缺少/空白/不存在 `application_id`，或所属应用已停用返回 `400 invalid_request`
- 缺少/空白/不存在 `route_id`，或路由不属于该应用返回 `400 invalid_request`
- 同一应用名称重复返回 `409 conflict`；不同应用允许同名
- `expires_at` 格式非 RFC 3339 或不在未来返回 `400`；其他请求体校验失败（含未知字段）返回 `400`
- 审计日志记录创建事件、密钥 ID、名称、`application_id` 与 `route_id`，不记录完整密钥或摘要

### `PATCH /send-keys/{id}`

为旧密钥补绑路由或调整任务路由。请求体**只允许** `route_id`，且不能为空或未知字段：

```json
{"route_id": "0199c0d0-..."}
```

- `route_id` 必填，必须引用属于该密钥所属应用的已存在路由（允许禁用路由）；缺失、不存在或属于其他应用返回 `400 invalid_request`
- `name`、`expires_at`、`allowed_channels` 等其他字段一律按未知字段返回 `400`；密钥名称和过期时间不可修改，需要时通过轮换新密钥
- 密钥不存在返回 `404 send_key_not_found`；所属应用停用不阻止补绑/调整，但该密钥仍无法用于发送
- 成功返回 `200` 和更新后的发送密钥列表对象（`route_id`/`route_name` 为最新绑定）；审计日志记录修改事件、密钥 ID、`application_id` 与 `route_id`，不记录完整密钥或摘要

### `DELETE /send-keys/{id}`

成功返回 `204 No Content`；不存在返回 `404 send_key_not_found`。删除会立即吊销该密钥。

## QQ 机器人账号

QQ 官方机器人凭证作为共享账号单独管理，仅管理员密钥/管理员会话可访问；发送密钥访问返回 `403`。账号对象字段：

```json
{
  "id": "01...",
  "name": "ops-bot",
  "app_id": "1000000001",
  "client_secret": "***",
  "created_at": "2026-12-31T00:00:00Z",
  "updated_at": "2026-12-31T00:00:00Z"
}
```

- `client_secret` 为只写敏感字段：手动创建时必填；扫码创建/更新时由 `bind_session_id` 提供，不在请求/响应中出现。响应/列表/详情恒为 `***`，日志、错误和投递快照不包含明文或摘要；数据库使用 `NOTIFY_SECRET_KEY` 以 AES-256-GCM 加密。
- `name` 去除首尾空白后 1-100 个 Unicode 字符且全局唯一；`app_id` 去除首尾空白后 1-64 位数字且全局唯一，创建后不可修改；`client_secret` 去除首尾空白后 1-256 个 Unicode 字符且禁止控制字符，手动创建时 `***` 无效。
- 创建/更新支持顶层可选临时字段 `bind_session_id`：会话必须属于当前管理员凭据且已扫码成功，服务端一次性消费后立即销毁（保存失败也会销毁，不能复用）；与显式 `client_secret` 同时提供返回 `400 invalid_request`；创建时显式 `app_id` 与扫码结果不一致返回 `400`；更新已有账号时扫码 AppID 与原账号不一致返回 `409 qq_bot_account_app_id_mismatch`；会话过期/已消费返回 `400 bind_session_expired`，未完成/失败返回 `400 invalid_request`。`bind_session_id` 不落库、不出现在响应中。
- `PATCH` 可部分更新 `name`/`client_secret`/`bind_session_id`；省略 `client_secret` 或传 `***` 保留旧值，传入新值则替换；请求出现 `app_id` 字段（即使值与原来相同或 `null`）返回 `400`。
- 通过 `bind_session_id` 创建或更新账号保存成功后，notify-hub 会临时激活该账号的默认（`sandbox=false`）bot-bridge 连接 5 分钟，即使尚无 `qq_bot` 渠道引用；用于让手机 QQ 连接页观察到机器人上线并自动完成连接。5 分钟后若仍未被渠道引用则自动断开；手动创建或未通过扫码更新的账号仍只在被渠道引用后建立连接。
- 删除仍被任一 `qq_bot` 渠道引用的账号返回 `409 qq_bot_account_in_use`；先删除或改绑相关渠道。

### `POST /qqbot/bind-sessions`

仅管理员可用；创建管理员凭据专属的内存扫码绑定会话（TTL 5 分钟，每 principal 最多 3 个待处理会话，超出时取消最旧会话；全桥最多 64 个活跃会话，超出返回 `503 bridge_busy`）。返回 `201`：

```json
{"id": "<session-id>", "qr_svg_url": "/api/v1/qqbot/bind-sessions/<session-id>/qr", "expires_at": "2026-12-31T12:05:00Z"}
```

浏览器不直接访问 bot-bridge；响应不包含 `client_secret`。notify-hub 重启或崩溃会使所有未消费会话失效。

### `GET /qqbot/bind-sessions/{id}`

轮询会话状态，仅会话所属管理员凭据可访问；返回 `{"status":"pending","qr_svg_url":"/api/v1/qqbot/bind-sessions/<id>/qr?v=<n>"}`（pending 时带当前二维码版本地址，connector 刷新二维码后版本变化，前端据此更新图片）、`{"status":"succeeded","app_id":"..."}` 或 `{"status":"failed","error":"..."}`，**永不返回** `client_secret`。不存在/已过期/已取消/已消费/属于其他管理员凭据返回 `404 bind_session_expired`。扫码成功后 bot-bridge 仅一次性返回凭证，notify-hub 只在内存缓存并在保存账号时消费。保存账号后机器人会临时上线最多 5 分钟以完成手机 QQ 连接页（点击「连接」后等待 `online_state=1` 才会结束「连接中」状态）。

### `GET /qqbot/bind-sessions/{id}/qr`

返回管理员鉴权的同源二维码图片（`image/svg+xml`，`Cache-Control: no-store`）；会话不存在/过期/其他凭据返回 `404 bind_session_expired`。

### `DELETE /qqbot/bind-sessions/{id}`

取消并清理所属管理员凭据的绑定会话，调用 bot-bridge 停止 connector；成功返回 `204`，不存在/过期/其他凭据返回 `404 bind_session_expired`。

### `GET /channels/{id}/qqbot-targets`

仅管理员可用且仅适用于 `qq_bot` 渠道（其他渠道类型返回 `400 invalid_request`）；按该渠道 `account_id` + `sandbox` 查询 bot-bridge 最近捕获的目标 openid 候选：

```json
{"groups":[{"id":"<group_openid>","last_seen_at":"2026-12-31T12:00:00Z"}],"c2c":[{"id":"<user_openid>","last_seen_at":"2026-12-31T12:01:00Z"}]}
```

无数据时返回空数组（不是错误）。bot-bridge 只在内存保存最近 10 分钟、每类最多 10 个目标，不保存消息正文；群事件中的 `member_openid` 不会作为单聊目标。用户需先在群内 `@机器人` 或私聊机器人发送消息后再刷新。bot-bridge 不可达或账号未加载返回 `503 qq_bot_bridge_unavailable`。

### `GET /channels/{id}/qqbot-status`

仅管理员可用且仅适用于 `qq_bot` 渠道；按渠道 `account_id` + `sandbox` 返回脱敏连接状态 `{"account_key":"...","state":"connected|connecting|disconnected","last_error":"..."}`（`last_error` 省略表示无错误，已脱敏并限制长度），不包含任何凭证。渠道不存在返回 `404`，非 `qq_bot` 返回 `400 invalid_request`，桥不可达返回 `503 qq_bot_bridge_unavailable`。

### `GET /qqbot-accounts`

返回全部 QQ 机器人账号，按名称排序：

```json
{"items": [/* 账号对象，client_secret 均为 *** */]}
```

### `POST /qqbot-accounts`

手动创建账号，请求体：

```json
{"name": "ops-bot", "app_id": "1000000001", "client_secret": "qq-app-secret-example"}
```

扫码创建时改为顶层传 `{"name":"ops-bot","bind_session_id":"<session-id>"}`（不要同时传 `client_secret`；显式 `app_id` 若与扫码结果不一致返回 `400`）。成功返回 `201 Created`、`Location: /api/v1/qqbot-accounts/{id}` 和脱敏账号对象；未知字段返回 `400`；名称或 `app_id` 冲突返回 `409 conflict`；扫码会话过期/已消费返回 `400 bind_session_expired`，未完成返回 `400 invalid_request`。

### `GET /qqbot-accounts/{id}`

返回脱敏账号对象；不存在返回 `404 qq_bot_account_not_found`。

### `PATCH /qqbot-accounts/{id}`

部分更新 `name`/`client_secret`，或通过 `bind_session_id` 替换为扫码凭证（不能与 `client_secret` 同时提供，扫码 AppID 必须与原账号一致否则返回 `409 qq_bot_account_app_id_mismatch`），示例：

```json
{"name": "ops-bot-renamed", "client_secret": "***"}
```

成功返回更新后的脱敏账号对象；未知字段、非法字段或任何 `app_id` 字段返回 `400`；不存在返回 `404 qq_bot_account_not_found`；使用 `bind_session_id` 时会话过期/已消费返回 `400 bind_session_expired`。

### `DELETE /qqbot-accounts/{id}`

成功返回 `204 No Content`；不存在返回 `404`；仍被 `qq_bot` 渠道引用返回 `409 qq_bot_account_in_use`。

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

`type` 支持 `webhook`、`email`、`im_push_bridge`、`bark`、`qq_bot`、`log`。配置字段见 [README](../README.md#渠道配置)。邮件渠道的 `config` 只包含 `sender_id` 和 `to`；SMTP 账号与密码存放在独立发信配置中；`qq_bot` 渠道的 `config` 只包含 `account_id`、`target_type`、`target_id`、`sandbox`、`timeout_seconds`，不包含机器人凭证。

响应中的 `config` 会隐藏敏感值：Webhook `headers` 的所有值显示为 `***`；发信配置的 `password` 显示为 `***`；IM 推送桥的 `secret` 显示为 `***`；Bark 的 `device_key` 显示为 `***`；QQ 机器人账号的 `client_secret` 单独脱敏为 `***`，`qq_bot` 渠道配置和投递快照不含 `client_secret`、AppID 或 token。其他字段原样返回。数据库中的渠道配置、发信配置与 QQ 机器人账号密钥使用 `NOTIFY_SECRET_KEY` 提供的密钥进行 AES-256-GCM 加密存储。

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
- Bark `config` 为 `{"url":"https://bark.example.com","device_key":"example-device-key","group":"notify-hub","level":"active","timeout_seconds":10}`：`url` 必填，仅允许 `http`/`https`、禁止 userinfo/query/fragment，路径仅允许空、`/` 或 `/push`；`device_key` 必填、去除首尾空白后 1-256 个 Unicode 字符且禁止控制字符，是只写字段（响应为 `***`）；`group` 可选、去除首尾空白后为空默认 `notify-hub`、最多 256 个 Unicode 字符且禁止控制字符；`level` 可选、去除首尾空白后为空默认 `active`，仅允许 `active`/`passive`/`timeSensitive`/`critical`（`critical` 需要 iOS 重要警告权限）；`timeout_seconds` 可选且范围 1-120，默认 10；其主机与 Webhook 共用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 白名单策略，默认拒绝回环/私网目标
- `qq_bot` `config` 为 `{"account_id":"<QQ_BOT_ACCOUNT_ID>","target_type":"group","target_id":"<GROUP_OPENID>","sandbox":false,"timeout_seconds":10}`：`account_id` 必须引用已存在的 QQ 机器人账号（不存在返回 `400`）；`target_type` 仅支持 `group`/`c2c`；`target_id` 去除首尾空白后 1-256 个 Unicode 字符且禁止控制字符；`sandbox` 默认 `false` 且为布尔值；`timeout_seconds` 为 1-120 的整数，默认 `10`；渠道配置和投递快照不包含机器人 `client_secret`/AppID/token。向 QQ 发送时文本为 `<title>\n<content>`，其中正文末尾自动追加发送时间行；最多 5000 个 UTF-16 码元（含追加时间行），超限该渠道失败且不截断；不附加严重级别、metadata 或通知 ID。平台主动消息策略、URL 白名单与群聊授权要求见 `docs/qqbot-platform-validation.md` 和 `docs/operations.md`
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
- Bark `device_key` 为只写字段：省略或原样回传 `***` 保留旧密钥，传入新值则替换；无旧值且回传 `***` 返回 `400`；其他字段按整体替换处理，省略 `group`/`level` 时按默认值生效（已有旧配置缺失字段时发送也使用默认值）
- 邮件渠道修改 `config` 时按整体替换 `sender_id` / `to`，并校验发信配置存在
- `qq_bot` 渠道修改 `config` 时整体替换 `account_id`/`target_type`/`target_id`/`sandbox`/`timeout_seconds`，并校验账号存在；不修改渠道类型
- 试图修改 `type` 返回 `400`
- 成功返回更新后的渠道对象

### `DELETE /channels/{id}`

删除请求与手动重试串行执行。**先检查任务路由引用**：若渠道仍被任一 `send_route_channels` 路由绑定，返回 `409 channel_in_use`，需先从所有路由的渠道绑定中移除；该检查优先于 `notification_processing`。解除路由绑定后，若任一包含该渠道投递记录的通知仍处于 `processing` 状态或存在 `pending` 投递，返回 `409 notification_processing` 且不删除任何记录；成功返回 `204 No Content`，在同一事务中删除所有包含该渠道投递记录的通知（以及这些通知的全部投递记录和尝试记录，即使通知同时投递到了其他渠道）并释放对应幂等键；不涉及该渠道的通知保留。重复删除返回 `404`。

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
  "route_id": "0199c0d0-...",
  "route_name": "payment-alerts",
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

`application_id` / `application_name` 与 `route_id` / `route_name` 表示通知归属的应用与任务路由，仅在使用发送密钥创建通知时出现；使用管理员密钥、Web 会话或升级前旧数据创建的通知不包含这些字段（或为空）。`delivery_mode` 为通知创建时的路由模式快照（历史/手动通知为 `broadcast`）；投递对象的 `position` 为该通知内的投递顺序（大于 0 时返回，历史数据可能省略）。`application_name`、`route_name` 通过当前应用/路由名称返回，重命名后反映最新名称。删除或过期发送密钥、停用应用不会影响历史通知的应用与路由归属。

`status` 取值：

- `processing`：正在投递
- `success`：`broadcast` 下实际投递的渠道全部成功；`failover` 下任意渠道成功（后续渠道可能为 `skipped`）
- `partial`：仅 `broadcast` 可能出现，实际投递中部分成功、部分失败
- `failed`：无成功投递且实际投递渠道全部失败
- `skipped`：路由绑定的所有渠道均被跳过，没有任何实际投递

投递记录 `status` 为 `pending`、`success`、`failed` 或 `skipped`。`skipped` 投递来源及 `skip_reason`：

- `channel_unavailable`：渠道记录不存在/不可读取或投递配置不可用（防御性兜底）
- `channel_disabled`：渠道当前被禁用
- `severity_below_minimum`：通知 `severity < min_severity`
- `previous_channel_succeeded`：`failover` 模式中前序渠道已成功，本渠道未尝试
- `dispatch_timeout`：`failover` 模式中全局派发超时，本渠道未尝试

`skipped` 投递不发起外部调用、不创建 `delivery_attempts`（`attempts` 为空/省略），`error` 为空字符串；创建通知时即判定跳过的投递 `finished_at` 等于通知创建时间，`failover` 运行中判定跳过的投递 `finished_at` 为判定时间，仍保存与其他投递一致的脱敏 `channel_config` 快照（发送密钥响应仍不返回该快照）。`attempts` 记录实际投递的尝试历史，按 `attempt` 升序排列（从 1 开始）：`attempt` 为序号，`status` 为 `success` 或 `failed`，`error` 为失败原因（成功时省略），`started_at` / `finished_at` 为本次尝试的开始/结束时间；升级前已有的投递记录会回填为第 1 次尝试。`channel_config` 是投递时的脱敏配置快照，渠道后续修改或删除后仍可追溯当时的 URL、收件人等目标信息；邮件渠道快照包含解析后的 SMTP 主机、发件人、收件人和脱敏密码 `***`，IM 推送桥快照中的 `secret`、Bark 快照中的 `device_key` 同样脱敏为 `***`；Bark 快照保留 `group`/`level` 配置；`qq_bot` 快照仅包含 `account_id`、`target_type`、`target_id`、`sandbox`、`timeout_seconds`，不包含机器人 `client_secret`、AppID 或 token。使用发送密钥调用 `POST /notifications` 时，`deliveries` 中不包含 `channel_config`；管理员密钥始终可见。

服务启动时会收尾上次进程遗留的 `processing` 通知，并修复任何仍包含 `pending` 投递的通知：`failover` 通知中若已有成功投递，剩余 `pending` 投递标记为 `skipped`/`previous_channel_succeeded`；其余 `pending` 投递标记为 `failed` 并写入中断原因并同步补记/更新失败尝试，通知状态按通知的 `delivery_mode` 快照与投递结果重新汇总为 `success` / `partial` / `failed` / `skipped`。这些记录不会自动重新投递。

通知和投递记录默认保留 30 天，由 `NOTIFY_RETENTION_DAYS` 控制（`0` 表示永久保留）。服务启动时及之后每天清理一次过期记录；清理会同时删除对应的幂等键。升级前已存在的历史数据同样受该策略影响，需要保留时请先设为 `0`。

### `GET /send/context`

仅发送密钥可用，用于查询当前密钥对应的应用、任务路由和可用渠道信息，不返回完整密钥、密钥摘要或任何渠道配置。管理员密钥或 Web 会话调用返回 `403 forbidden`。旧 `GET /send/channels` 接口已移除，访问返回 `404 not_found`。

响应示例：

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
  "delivery_mode": "broadcast",
  "channels": [
    {"id": "0199c0a1-...", "name": "ops-mail", "type": "email", "min_severity": "warning"},
    {"id": "0199c0a4-...", "name": "ops-webhook", "type": "webhook", "min_severity": "info"}
  ]
}
```

- `key_id`/`key_name`/`key_hint`/`expires_at`：当前发送密钥元数据；不返回完整密钥或摘要
- `application_id`/`application_name`：当前密钥所属应用；应用停用时鉴权返回 `401`
- `route_id`/`route_name`/`route_enabled`/`delivery_mode`：当前绑定路由、启用状态和投递模式；旧密钥未绑定路由时 `route_id`/`route_name` 为空且 `route_enabled=false`；路由不存在或不属于所属应用时保留存储的 `route_id`、`route_name` 为空且 `route_enabled=false`
- `channels`：仅当路由启用时返回路由绑定的已启用渠道，字段为 `id`/`name`/`type`/`min_severity`，`broadcast` 按渠道名称稳定排序、`failover` 按路由投递顺序返回，不含 `config`；路由禁用/未绑定/不可用或没有已启用渠道时为 `[]`
- 密钥有效时无论路由是否可发送均返回 `200`；`route_enabled=false` 表示当前不能正常发送，新发送请求仍会按原因返回 `403 route_not_configured`/`route_unavailable`/`route_disabled`
- 鉴权与限流规则同其他发送密钥接口；每次鉴权成功更新该密钥的 `last_used_at` 与 `use_count`

### `POST /notifications`

按凭据区分两条路径：发送密钥（`X-API-Key`/Bearer 为发送密钥）按绑定的任务路由投递，请求体不得包含 `channels`；管理员密钥和管理员 Web 会话为手动发送，必须显式提供非空 `channels`。两条路径的 `severity` 均必填（`info`/`warning`/`critical`，不再默认 `info`）。

发送密钥请求体示例：

```json
{
  "title": "支付回调失败",
  "content": "订单 12345 连续重试 3 次仍失败",
  "severity": "warning",
  "metadata": {"service": "payment", "order_id": "12345"}
}
```

管理员/Web 会话请求体示例：

```json
{
  "title": "部署完成",
  "content": "v0.11.0 已上线",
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
| `severity` | 是 | `info`、`warning` 或 `critical`；省略或非法返回 `400` |
| `metadata` | 否 | JSON 对象，最大 64KB；省略记录为 `{}` |
| `channels` | 视凭据而定 | 管理员/Web 会话手动发送必填，至少一个渠道 ID 或名称，省略、`null` 或空数组返回 `400`；发送密钥请求不得包含该字段 |

发送密钥路径规则与顺序：

1. 鉴权与限流：密钥存在、未过期、所属应用启用，否则 `401`；访问 `/routes` 等管理接口返回 `403`
2. 解析密钥绑定路由：`route_id` 为空返回 `403 route_not_configured`；路由不存在或不属于密钥所属应用返回 `403 route_unavailable`
3. 校验请求体（`title`/`content`/必填 `severity`/metadata/幂等键）；请求体包含 `channels`（即使为 `null`、空数组或其他类型）返回 `400 invalid_request`；未知字段继续返回 `400`
4. 按 `(route_id, Idempotency-Key)` 检查幂等重放：已有通知且内容指纹一致返回原结果（不要求路由当前启用）；指纹不同返回 `409 idempotency_conflict`
5. 新请求要求路由启用，否则返回 `403 route_disabled`
6. 按路由绑定逐渠道判定基础资格：渠道缺失/不可读/配置不可用 → `skipped`/`channel_unavailable`；渠道禁用 → `skipped`/`channel_disabled`；`severity < min_severity` → `skipped`/`severity_below_minimum`；其余为有资格投递
7. 持久化通知与全部初始投递（`skipped` 也落库，无尝试记录），并保存 `delivery_mode` 与 `position` 快照；`broadcast` 按现有并发逻辑投递全部有资格渠道；`failover` 按顺序串行尝试，首个成功后剩余渠道更新为 `skipped`/`previous_channel_succeeded`，全局超时后剩余渠道更新为 `skipped`/`dispatch_timeout`（均不发起外呼）
8. 实际外发时，在每次渠道投递尝试的正文末尾（`content`/邮件正文/推送文本/Bark body/QQ 文本/日志 content）追加发送时间行 `\n发送时间：YYYY-MM-DD HH:mm:ss`（北京时间 Asia/Shanghai，UTC+8，使用该次实际尝试时刻；通知保存/响应/导出中的原始 `content` 不变；`failover` 与手动重试各次尝试分别取当时时间；渠道长度限制按追加后的最终文本计算）
9. 返回 `201 Created` 与最终通知对象（含全部 `deliveries`；发送密钥响应隐藏 `channel_config`）。全部跳过仍返回 `201` 且通知 `status=skipped`，`finished_at` 等于创建时间

通知整体状态：`broadcast` 下至少一个实际投递且全部成功为 `success`，有成功有失败为 `partial`，全部失败为 `failed`，全部跳过为 `skipped`；`failover` 下任意渠道成功即 `success`（前序失败记录保留），无成功且有失败为 `failed`，全部跳过为 `skipped`。通知对象含 `route_id`/`route_name`/`delivery_mode`，`route_name` 随路由当前名称变化；管理员/Web 会话发送的通知不归属应用或路由（`delivery_mode=broadcast`）。

管理员/Web 会话手动发送规则：

- `channels` 必填且非空（至少一个渠道 ID 或名称），最多 100 个目标，重复目标自动去重；不会隐式广播到全部渠道
- 指定已禁用或不存在的渠道返回 `400`；`severity` 同样必填
- 目标包含 `im_push_bridge` 渠道时，投递文本为「标题 + 换行 + 正文」，正文末尾自动追加发送时间行，按 JS UTF-16 长度最多 4000 字符（含时间行）；渠道配置了非空 `alias`/`target`/`bot` 时请求体同时携带对应字段（`alias` 推荐，`target`/`bot` 覆盖别名中的对应部分）；超限只会使该渠道投递失败（仍返回 `201`，对应 `delivery.status=failed`），不会截断或影响其他渠道
- 创建的通知 `application_id`、`route_id` 为空，响应不包含应用/路由字段

请求会等待投递完成，返回 `201 Created` 和最终通知对象，`Location` 指向通知详情。`broadcast` 模式实际投递并发执行，`failover` 模式按渠道顺序串行尝试并在首个成功后停止；整体受 `NOTIFY_DISPATCH_TIMEOUT` 限制；所有通知共用的并发出站投递数受 `NOTIFY_MAX_CONCURRENT_DELIVERIES` 限制；`skipped` 投递不占并发、不发外呼。

可选请求头：

```http
Idempotency-Key: deploy-2026-12-10-api
```

幂等键作用域：

- 发送密钥提交：`route:<route_id>`；同一应用不同路由可使用相同 key 且互不冲突/重放；同一路由下密钥轮换共享作用域；路由停用后重放仍返回首次通知
- 旧数据兼容：迁移前应用归属通知使用 `application:<application_id>` 作用域；管理员密钥、Web 会话共享空作用域
- 内容指纹：发送密钥路径为 `title`、`content`、`severity`、`metadata`；管理员/Web 会话路径包含归一化后的显式渠道列表
- 同一作用域内 key 且内容相同，重复请求不重复发送，返回首次创建的通知；内容不同返回 `409 idempotency_conflict`；key 最长 200 个字符；升级前创建的历史通知没有内容指纹，仍按“返回首次通知”处理

未知字段（例如把 `channels` 拼成 `chanels`）返回 `400`，不会被静默忽略；发送密钥传入 `channels` 也返回 `400 invalid_request`。

### `GET /notifications`

查询参数：

仅管理员密钥或管理员会话可用；发送密钥访问返回 `403`。所有筛选条件以 AND 组合，并同时作用于 `total` 和分页结果。

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `limit` | `20` | 1-100，超过 100 按 100 处理 |
| `offset` | `0` | 非负整数 |
| `status` | 空 | 按通知状态筛选：`processing`、`success`、`partial`、`failed`、`skipped`；其他值返回 `400` |
| `severity` | 空 | 按严重级别筛选：`info`、`warning`、`critical`；其他值返回 `400` |
| `application_id` | 空 | 按所属应用 ID 筛选；不存在的应用 ID 返回空列表；管理员密钥/会话及旧通知不归属应用 |
| `route_id` | 空 | 按所属任务路由 ID 筛选；可与 `application_id`、`status`、`delivery_status` 等 AND 组合 |
| `from` | 空 | RFC 3339 时间；匹配 `created_at >= from`（闭区间）；非法返回 `400` |
| `to` | 空 | RFC 3339 时间；匹配 `created_at <= to`（闭区间）；非法或 `from` 晚于 `to` 返回 `400` |
| `q` | 空 | 去除首尾空白后的关键词，最长 100 字符（按 Unicode 字符计）；在标题和内容中做 ASCII 大小写不敏感的子串匹配；超长返回 `400` |
| `channel` | 空 | 渠道 ID 或名称；匹配存在对应投递记录（`channel_id` 或 `channel_name`）的通知 |
| `delivery_status` | 空 | `pending`、`success`、`failed` 或 `skipped`；匹配存在该状态投递记录的通知；其他值返回 `400` |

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
id,application_id,application_name,route_id,route_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,skipped_count,channels
```

其中 `skipped_count` 位于 `pending_count` 与 `channels` 之间；`channels` 以 `渠道名:状态` 用 `;` 连接（`状态` 包含 `success`/`failed`/`pending`/`skipped`）；通知未完成时 `finished_at` 为空。为避免表格软件公式注入，CSV 单元格若以 `=`、`+`、`-`、`@`（允许前导空白）或制表符/回车开头，会在输出值前加一个单引号 `'`；JSON 导出保留原始文本。导出采用分批流式读取与写出：按固定小批次读取通知并关闭查询结果后再加载该批投递与尝试，避免一次性将全部结果集载入内存，也避免并发导出占住外层数据库连接等待内层连接。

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
      "route_id": "0199c0d0-...",
      "route_name": "payment-alerts",
      "delivery_mode": "broadcast",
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
          "position": 1,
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

CSV 与 JSON 导出均不包含投递的 `channel_config` 配置快照，避免批量导出敏感目标信息；JSON 包含完整 `deliveries`、`skip_reason` 与 `attempts`。

### `GET /notifications/{id}`

仅管理员密钥或管理员会话可用。返回包含 `deliveries` 和 `attempts` 的通知详情；不存在返回 `404 not_found`。发送密钥调用返回 `403`，请在发送响应中获取结果。

### `DELETE /notifications/{id}`

仅管理员密钥或管理员会话可用；发送密钥访问返回 `403`。成功返回 `204 No Content`；不存在返回 `404 not_found`。

通知状态为 `processing` 或仍存在 `pending` 投递时（包括初次发送或手动重试进行中）返回 `409 notification_processing`，避免与正在进行的投递竞争；删除请求与手动重试串行执行。

删除在同一事务中级联删除通知的全部投递记录与投递尝试记录，并释放该通知在对应作用域（路由、兼容应用或空作用域）的幂等键，之后可使用同一 `Idempotency-Key` 重新创建通知。

### `POST /notifications/{id}/retry`

仅管理员密钥或管理员会话可用；发送密钥访问返回 `403`。同步重试通知当前 `status=failed` 的投递，使用**当前**渠道配置（含邮件渠道当前引用的发信配置和 QQ 机器人渠道当前引用的机器人账号/目标配置）执行，忽略 `channel_config` 快照。`broadcast` 通知并发重试全部失败投递；`failover` 通知若已有任意成功投递返回 `409 no_failed_deliveries`（防止重复发送），否则按快照 `position` 顺序串行重试失败投递并在首个成功后停止，其余失败投递保留原失败记录。渠道已删除、已禁用、发信配置不可用或 QQ 机器人账号不可解密/缺失时，不发起真实投递，记录一次失败尝试及明确错误；QQ 机器人桥调用错误会经过脱敏（最多 512 字节），不包含 `client_secret`、access token 或消息正文。

规则与响应：

- 通知不存在返回 `404 not_found`
- 通知状态为 `processing` 或仍存在 `pending` 投递时返回 `409 notification_processing`，避免与仍在进行的初次发送竞争
- 没有 `failed` 投递时返回 `409 no_failed_deliveries`（全部跳过的通知也返回该错误）；`failover` 已有成功投递时即使存在历史失败投递也返回该错误
- 只重试 `failed` 渠道，不重试 `success` 或 `skipped` 渠道；已有尝试记录保留，新尝试以递增的 `attempt` 追加
- 重试复用当前投递超时、并发槽位和整体超时语义；`failover` 按 `position` 升序串行重试并在成功后停止；`sent_at` 使用通知原创建时间（发送时间行使用该次实际尝试的北京时间），投递记录保留原渠道名称、类型与配置快照
- 重试结束后按通知 `delivery_mode` 快照重新汇总通知状态：`broadcast` 下全部成功 `success`、部分成功 `partial`、全部失败 `failed`；`failover` 下任一成功即 `success`、无成功且有失败为 `failed`、全部跳过为 `skipped`；更新 `finished_at`，返回 `200` 和最新通知对象（含 `deliveries` 与 `attempts`）
- 渠道重试失败仍返回 `200` 和更新后的通知结果，不会返回 `5xx`
- 每个重试的渠道尝试计入 `notify_hub_deliveries_total{type,status}` 与 `notify_hub_deliveries_in_flight`；重试完成计入 `notify_hub_notification_retries_total{status}`；**不重复增加** `notify_hub_notifications_total`；`skipped` 投递不计入重试投递指标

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

# 创建任务路由（绑定上面创建的 ops-webhook，最低级别 warning）
curl -s -X POST "$BASE/routes" \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "application_id":"<应用 ID>",
    "name":"ops-alerts",
    "channels":[{"channel_id":"<ops-webhook 渠道 ID>","min_severity":"warning"}]
  }'

# 创建绑定路由的发送密钥（完整密钥只返回一次）
curl -s -X POST "$BASE/send-keys" \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"application_id":"<应用 ID>","route_id":"<路由 ID>","name":"primary"}'

# 管理员手动发送：channels 必填、severity 必填
curl -s -X POST "$BASE/notifications" \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"title":"告警","content":"CPU 使用率超过 90%","severity":"critical","channels":["ops-webhook"]}'

# 发送密钥发送：不传 channels
curl -s -X POST "$BASE/notifications" \
  -H "X-API-Key: <发送密钥>" \
  -H 'Content-Type: application/json' \
  -d '{"title":"告警","content":"CPU 使用率超过 90%","severity":"warning"}'

# 查询失败记录
curl -s "$BASE/notifications?status=failed&limit=20" \
  -H "X-API-Key: $API_KEY"
```
