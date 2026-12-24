# notify-hub 外部程序接入指南

本文档面向需要向 notify-hub 发送通知的外部程序（业务系统、脚本、CI/CD、监控告警等）。外部程序只需持有**发送密钥**，通过 HTTP API 投递通知，不需要也不能管理渠道、发信配置或查询历史记录。

## 1. 接入概览

接入只需要三步：

1. 由管理员在 notify-hub 中创建并启用目标渠道，创建归属接入方的应用，再向接入方提供发送密钥和可用的渠道信息。
2. 外部程序调用 `GET /api/v1/send/channels` 查询当前密钥可用的渠道（可选，但推荐在启动或配置校验时调用）。
3. 外部程序调用 `POST /api/v1/notifications` 显式指定渠道并发送通知。

生产环境地址（以管理员提供的实际地址为准）：

```text
管理台：https://notify.pfei.online/
API 基础地址：https://notify.pfei.online/api/v1
```

- 外部调用必须使用 HTTPS。
- 不要把 API Key 放在 URL 查询参数、前端页面、源码仓库、日志或错误上报中。
- 外部程序只应使用发送密钥，不要使用管理员密钥。管理员需先在 Web 管理台「应用」为不同业务系统创建应用，再展开该应用并点击「新建密钥」创建发送密钥（完整密钥只在创建时显示一次），并按业务需要配置允许渠道。密钥轮换时在同一应用下新建密钥，接入方切换后再删除旧密钥；历史通知仍归属该应用。
- 管理员 API 密钥默认关闭；外部程序通常不需要。若确需程序化管理（管理渠道、查看历史通知等），由管理员在 Web 管理台「管理员密钥」页面按需创建。

## 2. 接入前准备

由管理员完成以下准备：

1. **创建渠道**：在 Web 管理台或管理员 API 中创建并启用目标渠道。
   - Webhook 渠道：配置目标 URL、方法、请求头等。
   - 邮件渠道：先创建共享「发信配置」（SMTP 主机、账号、密码、发件人），再创建邮件渠道并填写收件人。
   - IM 推送桥渠道：填写上游 DSH `im-push-bridge` 的完整 `/send` 端点、至少 16 字符的推送密钥和超时；推荐填写可选 `alias`（上游 DSH Plugins 中的别名，可从 `GET /api/dsh-im-push/chats` 返回的 `aliases` 查看），仅在需要覆盖别名目标时填写高级覆盖项 `target` / `bot`。
   - 日志渠道：写入 notify-hub 本地日志。
2. **创建应用并分配发送密钥**：先在 Web 管理台「应用」创建归属业务系统的应用；再展开该应用并点击「新建密钥」创建发送密钥，把完整密钥通过安全渠道提供给接入方。完整内容只在创建时显示一次，关闭创建结果弹窗后无法再次查看。创建时可设置可选过期时间，到期后请求返回 `401`，需要管理员在同一应用下创建新密钥并重新分配（旧密钥可随后删除，历史通知仍关联原应用）。管理员可随时停用应用：停用后该应用所有发送密钥的请求立即返回 `401` 且无法新建密钥，历史与密钥保留，重新启用后未过期密钥恢复可用。管理台发送密钥列表展示最近使用时间（`last_used_at`）与鉴权成功次数（`use_count`）；「轮换」会预填原密钥允许渠道，新密钥创建后可确认删除旧密钥（不会自动删除）。
3. **限制可用渠道**：创建发送密钥时勾选允许的渠道；不勾选表示该密钥可使用所有已启用渠道。配置后，该密钥只能使用允许且已启用的渠道，查询接口只返回这些渠道。同一应用内发送密钥名称唯一，不同应用可以使用相同名称。
4. **提供接入信息**：API 基础地址、发送密钥、允许使用的渠道名称或 ID、通知级别约定、幂等键命名约定（如有）。使用发送密钥发送的通知会归属该密钥所属应用，管理员可在通知记录中按应用查询；管理员还可按时间范围、关键词、渠道、投递状态筛选、导出 CSV/JSON、删除通知，并查看每次投递尝试历史或在通知详情中手动重试失败渠道。

外部程序不需要也不应获取 SMTP 密码、Webhook 鉴权头、IM 推送桥密钥、管理员密钥或 Web 登录账号。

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
    "message": "invalid input: channels is required and must contain at least one channel"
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

## 4. 查询当前密钥可用渠道

```http
GET /api/v1/send/channels
X-API-Key: <发送密钥>
```

返回当前密钥可投递的**已启用**渠道，不包含渠道配置或任何敏感信息：

```json
{
  "items": [
    {
      "id": "0199c0a1-...",
      "name": "ops-mail",
      "type": "email"
    },
    {
      "id": "0199c0a4-...",
      "name": "ops-webhook",
      "type": "webhook"
    }
  ]
}
```

字段：

| 字段 | 说明 |
| --- | --- |
| `id` | 渠道 ID，可作为 `channels` 的值 |
| `name` | 渠道名称，可作为 `channels` 的值 |
| `type` | 渠道类型：`webhook`、`email`、`im_push_bridge` 或 `log` |

说明：

- 已禁用渠道不会返回。
- 发送密钥配置了允许渠道时（`allowed_channels`），只返回允许且已启用的渠道；不限制时返回所有已启用渠道。
- 没有可用渠道时返回 `{"items":[]}`，此时发送请求会返回 `400` 或 `403`。
- 接入方可缓存该结果，但渠道可能被管理员启停或修改；建议启动时查询并在收到渠道相关错误时重新查询。
- 若调用返回 `404` 或路由不存在，说明服务端版本较旧，尚未提供该接口。

## 5. 发送通知

```http
POST /api/v1/notifications
X-API-Key: <发送密钥>
Content-Type: application/json
Idempotency-Key: <可选，建议填写>
```

请求体：

```json
{
  "title": "支付回调失败",
  "content": "订单 12345 连续重试 3 次仍失败",
  "severity": "critical",
  "metadata": {
    "service": "payment",
    "env": "prod",
    "order_id": "12345"
  },
  "channels": ["ops-mail", "ops-webhook"]
}
```

字段说明：

| 字段 | 必填 | 类型 | 说明 |
| --- | --- | --- | --- |
| `title` | 是 | string | 标题，最长 200 字符；同时作为邮件主题 |
| `content` | 是 | string | 正文，最长 100000 字符，不能为空白 |
| `severity` | 否 | string | `info`（默认）、`warning`、`critical` |
| `metadata` | 否 | object | JSON 对象，最大 64KB；省略时服务端记录为 `{}` |
| `channels` | 是 | string[] | 至少一个渠道 ID 或名称；省略、`null` 或空数组返回 `400` |

`channels` 约束：

- 必须显式填写，**不会隐式广播到全部渠道**。
- 最多 100 个目标；重复的目标会自动去重。
- 可混用渠道 ID 和渠道名称；建议使用 `GET /api/v1/send/channels` 返回的 `name` 或 `id`。
- 目标不存在或被禁用返回 `400`。
- 发送密钥无权使用该渠道（不在该密钥的允许渠道中）返回 `403`。
- 数组中的空字符串也会返回 `400`。
- 若目标包含 IM 推送桥渠道，发送文本为「`title` + 换行 + `content`」，按 JavaScript 字符串长度（UTF-16 码元）最多 4000 字符；超限时只有该渠道投递失败，不会截断文本或影响其他渠道，建议针对这类渠道控制内容长度。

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
  - `success`：全部渠道投递成功
  - `partial`：部分渠道成功、部分失败
  - `failed`：全部渠道失败
  - `processing`：处理中（正常情况下同步请求返回时已完成）
- `delivery.status`：`pending`、`success` 或 `failed`
- 失败时 `delivery.error` 包含渠道返回的错误信息（最长 1000 字符）
- `delivery.attempts` 按顺序记录该投递的每次尝试（`attempt`、`status`、`error`、`started_at`、`finished_at`）；`POST /notifications` 响应中通常包含首次尝试，管理员手动重试后管理员查询详情/导出可见追加的尝试记录
- 使用发送密钥调用时，投递记录不包含 `channel_config` 快照，这是正常行为；通知导出也始终不包含 `channel_config`

发送接口会等待所有目标渠道投递完成（受服务端整体超时控制），因此客户端应预留足够超时时间。

## 6. 幂等与重试

### Idempotency-Key

建议每次业务事件生成一个稳定的幂等键：

```http
Idempotency-Key: payment-order-12345-failed-20261216-1
```

规则：

- 最长 200 字符。
- 幂等键按发送密钥所属应用隔离：同一应用（相同 `application_id`）内相同 key 且请求内容（标题、内容、严重级别、metadata、`channels`）相同，不会重复投递，直接返回首次创建的通知。
- 不同应用可以独立使用相同的 `Idempotency-Key`，互不冲突也不互相重放；管理员密钥/Web 会话使用独立的空作用域。
- 同一应用内相同 key 但请求内容不同：返回 `409 idempotency_conflict`。
- 幂等键的返回结果包含首次投递结果；如果首次投递失败，用相同幂等键重试**不会重新投递**，只会返回原来的失败结果。如需重新发送，请使用新的幂等键，或联系管理员在通知详情中手动重试失败渠道（手动重试使用当前渠道配置，不影响幂等键）。
- 通知超过保留期被清理或被管理员删除后，对应幂等键也会释放。
- 管理员停用所属应用后，该应用所有发送密钥请求返回 `401`；重新启用后未过期密钥恢复可用。该状态不会改变历史通知或已用幂等键结果。

### 重试建议

| 状态码 / 情况 | 建议处理 |
| --- | --- |
| `201` | 根据响应中的 `status` 和 `deliveries` 判断投递结果 |
| `400` | 参数、渠道或 `channels` 校验失败，修正请求后再发，不要原样重试 |
| `401` | 发送密钥缺失、错误、已过期、已删除或所属应用已停用，联系管理员确认密钥和应用状态 |
| `403` | 密钥无权使用该渠道或访问了错误接口，联系管理员确认渠道白名单 |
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
| `400` | `invalid_request` | 缺少标题/内容、`channels` 为空、渠道不存在或已禁用、metadata 非对象、未知字段等 |
| `401` | `unauthorized` | 未提供 API Key、API Key 错误、已过期/删除，或发送密钥所属应用已停用 |
| `403` | `forbidden` | 发送密钥访问仅管理员接口，或使用了不在白名单中的渠道 |
| `404` | `not_found` | 接口路径不存在（或服务端版本不支持该接口） |
| `405` | `method_not_allowed` | HTTP 方法错误 |
| `409` | `idempotency_conflict` | 同一幂等键用于不同请求内容 |
| `413` | `payload_too_large` | 请求体超过 1 MiB |
| `429` | `rate_limited` / `too_many_auth_failures` | 超过请求限流或鉴权失败次数限制，查看 `Retry-After` |
| `500` | `internal_error` | 服务端内部错误，可用同一幂等键退避重试 |

## 8. 调用示例

以下示例中的 `ops-mail`、`ops-webhook` 仅为占位名称，请替换为 `GET /api/v1/send/channels` 返回的实际渠道名或 ID。

### curl

设置环境变量（不要把真实密钥提交到仓库）：

```bash
export NOTIFY_HUB_BASE='https://notify.pfei.online'
export NOTIFY_HUB_SEND_KEY='<由管理员安全提供的发送密钥>'
```

查询当前可用渠道：

```bash
curl -sS "$NOTIFY_HUB_BASE/api/v1/send/channels" \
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
    "metadata": {"service": "payment", "env": "prod", "order_id": "12345"},
    "channels": ["ops-mail", "ops-webhook"]
  }'
```

### Python

以下示例使用 `requests`（`pip install requests`），兼容 Python 3.8+：

```python
import os
import requests

BASE_URL = os.environ.get("NOTIFY_HUB_BASE", "https://notify.pfei.online").rstrip("/")
SEND_KEY = os.environ["NOTIFY_HUB_SEND_KEY"]


def list_channels(timeout=10):
    """返回当前发送密钥可用的渠道列表。"""
    resp = requests.get(
        f"{BASE_URL}/api/v1/send/channels",
        headers={"X-API-Key": SEND_KEY},
        timeout=timeout,
    )
    resp.raise_for_status()
    return resp.json()["items"]


def send_notification(
    title,
    content,
    channels,
    severity="warning",
    metadata=None,
    idempotency_key=None,
    timeout=25,
):
    """发送通知，返回最终通知对象；HTTP 错误抛出 RuntimeError。"""
    if not channels:
        raise ValueError("channels must contain at least one channel")

    headers = {"X-API-Key": SEND_KEY}
    if idempotency_key:
        headers["Idempotency-Key"] = idempotency_key

    payload = {
        "title": title,
        "content": content,
        "severity": severity,
        "channels": channels,
    }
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
    available = list_channels()
    print("available channels:", [item["name"] for item in available])

    result = send_notification(
        title="部署完成",
        content="payment-api v2.3.1 已部署到生产环境",
        channels=["ops-mail"],
        severity="info",
        metadata={"service": "payment-api", "env": "prod"},
        idempotency_key="deploy-payment-api-2.3.1-prod",
    )
    print("notification:", result["id"], "status:", result["status"])
```

## 9. 投递行为说明

外部程序不需要知道渠道内部配置，但了解不同渠道的呈现方式有助于编写通知内容：

- **Webhook**：以 JSON POST 到管理员配置的地址，载荷包含 `notification_id`、`title`、`content`、`severity`、`metadata`、`sent_at`；目标返回 HTTP 2xx 视为成功。
- **邮件**：主题为 `title`，正文为纯文本，包含 `content`、严重级别、通知 ID 和 metadata；收件人由邮件渠道配置决定。
- **IM 推送桥**：以 `{"text":"<title>\n<content>"}` 推送到上游桥发送端点，配置了非空 `alias`/`target`/`bot` 时请求体附带对应字段（`alias` 推荐，`target`/`bot` 覆盖别名的对应部分），使用 `x-push-secret` 鉴权；上游返回 HTTP 2xx 且未明确 `sent=false`/非 `confirmed` 状态视为成功，纯文本最长 4000 字符，目标聊天由渠道别名/覆盖字段或上游唯一会话决定。
- **日志**：写入 notify-hub 服务日志，级别由渠道配置决定。

投递是同步并发执行的，不会自动重试，每次投递尝试会记录尝试历史。若需要失败重发，由调用方使用新的幂等键重新发送，或联系管理员在通知详情中手动重试失败渠道（管理员重试使用当前渠道配置，不改变已有尝试记录）。

发送密钥只能调用发送接口和渠道查询接口，不能查询通知历史、投递详情或管理渠道；需要历史记录或排查详情时联系管理员使用管理员密钥或 Web 管理台。

## 10. 上线检查清单

- [ ] 外部程序使用发送密钥，而不是管理员密钥。
- [ ] 发送密钥通过环境变量或密钥管理系统注入，未写入代码、配置文件模板或日志。
- [ ] 请求使用 HTTPS 基础地址，并设置客户端超时（建议 25 秒以上）。
- [ ] 每次发送都显式传入非空 `channels`，且渠道来自 `GET /api/v1/send/channels` 或管理员确认。
- [ ] 根据响应中的 `status` 和 `deliveries` 判断投递结果，不只看 HTTP 201。
- [ ] 为业务事件生成稳定的 `Idempotency-Key`，重试时复用，内容变化时更换。
- [ ] 对 `429`、`5xx` 和网络超时实现退避重试，尊重 `Retry-After`。
- [ ] 不在日志中打印 API Key、邮件密码或 Webhook 鉴权头。
- [ ] 若管理员调整了密钥允许渠道或渠道启停，程序能通过重新查询渠道列表或告警提示处理；密钥被删除、过期或所属应用被停用后请求返回 `401`，需联系管理员在所属应用下恢复/分配新密钥（通知历史仍归属原应用）。

## 11. 兼容性说明

本文档描述包含以下能力的 notify-hub 接口版本：

- 管理员 API 密钥默认关闭，仅通过管理台/管理员 API 创建和删除，不从环境变量读取；
- 发送密钥仅通过管理台/管理员 API 创建和删除，不再从环境变量读取；发送密钥必须归属应用；
- 使用发送密钥创建的通知保存 `application_id`，可按应用查询；删除、过期密钥或停用应用不影响历史归属；
- 应用支持启用/停用，停用应用的发送密钥统一返回 `401` 且禁止新建密钥；
- 发送密钥记录 `last_used_at` 与 `use_count`，管理台支持轮换预填允许渠道并确认删除旧密钥；
- 幂等键按应用作用域隔离，不同应用可复用同一 `Idempotency-Key`；
- 管理台/管理员 API 可按密钥配置允许渠道；
- `GET /api/v1/send/channels` 按密钥查询当前可用渠道；
- `POST /api/v1/notifications` 要求 `channels` 必填，省略或空数组不会发送；
- 通知查询支持时间范围/关键词/渠道/投递状态筛选，管理员可导出 CSV/JSON（不含 `channel_config`）、删除通知、查看投递尝试历史并手动重试失败渠道。

接入前建议先调用一次 `GET /api/v1/send/channels` 验证版本与密钥。若返回 `404`，说明当前服务端版本尚未包含该接口，请联系管理员确认部署版本；在旧版本中仍应始终显式传入 `channels`，避免触发旧版本的广播行为。
