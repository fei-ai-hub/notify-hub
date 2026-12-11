# notify-hub API

基础路径：`/api/v1`

## 鉴权

除 `GET /healthz` 外，所有接口都需要 API Key。支持两种请求头：

```http
X-API-Key: <NOTIFY_API_KEY>
```

```http
Authorization: Bearer <NOTIFY_API_KEY>
```

未提供或密钥错误返回 `401`。

## 通用约定

- 请求和响应均为 JSON，时间使用 RFC 3339 UTC 格式
- 请求体上限 1 MiB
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
| `400` | 参数或渠道配置校验失败 |
| `401` | API Key 缺失或错误 |
| `404` | 资源不存在 |
| `409` | 渠道名称冲突 |
| `413` | 请求体过大 |
| `500` | 服务内部错误 |

## 健康检查

### `GET /healthz`

无需鉴权。

```json
{"status": "ok"}
```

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

`type` 支持 `webhook`、`email`、`log`。配置字段见 [README](../README.md#渠道配置)。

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
- `config` 必填，按渠道类型校验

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
- 试图修改 `type` 返回 `400`
- 成功返回更新后的渠道对象

### `DELETE /channels/{id}`

成功返回 `204 No Content`。历史投递记录保留渠道名称和类型快照。

## 通知

通知对象：

```json
{
  "id": "0199c0a2-...",
  "title": "部署完成",
  "content": "v0.1.0 已上线",
  "severity": "info",
  "metadata": {"env": "prod"},
  "status": "success",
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
      "finished_at": "2026-12-10T12:00:01Z"
    }
  ]
}
```

`status` 取值：

- `processing`：正在投递
- `success`：全部渠道成功
- `partial`：部分渠道成功
- `failed`：全部渠道失败

投递记录 `status` 为 `pending`、`success` 或 `failed`，失败时包含 `error`。

### `POST /notifications`

```json
{
  "title": "部署完成",
  "content": "v0.1.0 已上线",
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
| `channels` | 否 | 渠道 ID 或名称数组；省略或为空时发送到全部启用渠道 |

约束：

- 最多指定 100 个渠道，重复目标自动去重
- 指定已禁用的渠道返回 `400`
- 没有任何可用渠道返回 `400`

请求会等待投递完成，返回 `201 Created` 和最终通知对象，`Location` 指向通知详情。渠道投递并发执行，整体受 `NOTIFY_DISPATCH_TIMEOUT` 限制。

### `GET /notifications`

查询参数：

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `limit` | `20` | 1-100，超过 100 按 100 处理 |
| `offset` | `0` | 非负整数 |
| `status` | 空 | 按通知状态筛选 |
| `severity` | 空 | 按严重级别筛选 |

响应：

```json
{
  "items": [/* 通知对象，不含 deliveries */],
  "total": 42,
  "limit": 20,
  "offset": 0
}
```

### `GET /notifications/{id}`

返回包含 `deliveries` 的通知详情；不存在返回 `404`。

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
