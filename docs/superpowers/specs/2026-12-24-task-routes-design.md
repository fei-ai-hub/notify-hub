# 任务路由与 API Key 免渠道发送设计

## 背景与目标

当前 `POST /api/v1/notifications` 要求调用方显式传入非空 `channels`。在“调用方只依赖 API Key、由管理员集中配置投递策略”的场景下，这会让每个业务任务都要了解并传递管理员配置的渠道列表，也不利于统一按告警级别控制。

应用下面可能有多个业务任务，每个任务需要不同的渠道和级别规则，例如：

- `payment-alerts`：日志接收全部级别，IM 接收 warning 以上，邮件接收 critical；
- `backup-alerts`：日志接收全部级别，邮件接收 warning 以上；
- `audit-alerts`：只写日志。

因此路由粒度不能是“整个应用”，应为应用下的**任务路由**，发送密钥绑定一个任务路由；调用方只提交内容、级别和 metadata，不传 `channels`。

目标：

- 应用下支持创建多个任务路由（下称“路由”），每个路由独立配置渠道绑定和最低告警级别；
- 发送密钥必须绑定一个路由；调用方使用发送密钥提交时不再传 `channels`；
- 服务端按 `API Key → 应用 → 路由 → 渠道绑定` 解析投递目标，并按 `severity` 过滤；
- 投递结果明确区分成功、失败和按策略跳过，支持审计和历史查询；
- 幂等键按路由隔离，同一应用不同任务互不冲突，同一路由下的密钥轮换保持重放连续；
- 同步更新管理 API、Web 管理台、测试和全部相关文档。

## 非目标

- 不做密钥直接保存一份独立路由配置；路由必须作为应用下的独立实体，供多个密钥共享和轮换；
- 不支持任意表达式或非单调的严重级别集合路由；路由只使用有序级别阈值 `min_severity`；
- 不允许发送密钥在请求中临时指定、覆盖或追加渠道；
- 不提供路由删除；路由可改名、启停和修改渠道绑定，以保持密钥和历史的引用稳定；
- 不自动升级版本或发布。

## 术语与规则

- **应用（Application）**：稳定的调用方主体，拥有发送密钥、任务路由和通知历史。
- **任务路由（Send Route）**：应用下的投递策略，包含名称、启用状态和渠道绑定列表。
- **渠道绑定（Route Channel）**：路由内的一个渠道及其最低接收级别 `min_severity`。
- **严重级别**：`info < warning < critical`。
- **渠道选择规则**：通知只发送给路由中满足 `severity >= min_severity` 且启用的渠道；低于阈值或禁用的渠道记录为 `skipped`，不调用外部系统。
- **管理员发送路径**：管理员密钥和管理员 Web 会话不属于任何应用，继续使用显式 `channels` 进行管理台测试发送；本次改造只改变发送密钥路径。

## 数据模型与迁移

新增迁移 `015_send_routes.sql`，创建路由和路由渠道绑定表，并补充发送密钥、通知和投递字段。

### `send_routes`

| 列 | 说明 |
| --- | --- |
| `id` | 路由 UUID 主键 |
| `application_id` | 所属应用，外键引用 `applications(id)` |
| `name` | 路由名称，去除首尾空白后 1-100 个 Unicode 字符，应用内唯一 |
| `enabled` | 是否启用，默认 `1` |
| `created_at` / `updated_at` | UTC 时间 |

约束：`UNIQUE(application_id, name)`；不同应用可以有同名路由。

### `send_route_channels`

| 列 | 说明 |
| --- | --- |
| `route_id` | 路由 ID，外键引用 `send_routes(id) ON DELETE CASCADE` |
| `channel_id` | 渠道 ID，外键引用 `channels(id)` |
| `min_severity` | `info`、`warning` 或 `critical`，默认 `info` |

约束：主键 `(route_id, channel_id)`；在 `channel_id` 上建立索引用于渠道删除引用检查。路由必须至少有一个渠道绑定，重复渠道不允许。

### `send_keys`

- 增加可空列 `route_id TEXT REFERENCES send_routes(id)`，用于兼容迁移期间暂时未配置路由的旧密钥；所有新建密钥必须提供 `route_id`。
- 移除模型、API 和查询中的 `allowed_channels` 语义；旧数据库列保留但不再读取（不进行自动广播转换）。
- 旧发送密钥升级后 `route_id` 为空，发送时返回配置错误，管理员必须创建路由并通过 `PATCH /send-keys/{id}` 绑定后才能继续使用。不能把旧 `allowed_channels` 为空（原语义为全部渠道）自动转换为路由，避免产生隐式广播。

### 通知与投递

- `notifications` 增加可空列 `route_id TEXT REFERENCES send_routes(id)`；发送密钥创建的通知保存路由 ID，管理员/会话通知及历史通知保持为空。
- `deliveries` 增加 `skip_reason TEXT NOT NULL DEFAULT ''`；新增投递状态 `skipped`。跳过的投递不创建 `delivery_attempts`，`finished_at` 等于通知创建时间；跳过投递仍保存与其他投递一致的脱敏 `channel_config` 快照，发送密钥响应仍不返回该快照。
- `skip_reason` 取值：
  - `severity_below_minimum`：通知级别低于绑定的 `min_severity`；
  - `channel_disabled`：渠道当前被禁用；
  - `channel_unavailable`：防御性兜底，渠道记录不存在/不可读取时也记录跳过而不发起外呼。
- 通知状态新增 `skipped`：仅当所有目标投递均为 `skipped` 时使用。`skipped` 不计入失败；混合结果按实际投递计算 `success` / `partial` / `failed`。

### 迁移与幂等索引

迁移保留历史通知与旧投递记录，历史通知 `route_id` 为空。幂等唯一索引改为按路由作用域隔离，同时妥善容纳旧应用作用域和管理员空作用域：

- 发送密钥通知作用域：`route_id`；
- 管理员/会话通知作用域：空字符串（与现有行为一致）；
- 升级前历史应用通知：保留 `application_id` 作为作用域，避免迁移时已有同键数据产生唯一索引冲突。

实现时使用带前缀或等价表达式建立唯一索引，确保不同作用域使用相同幂等键互不冲突。

## 管理 API 设计

所有管理接口仅管理员密钥或管理员会话可访问；发送密钥访问返回 `403`。路由和渠道配置变更写入审计日志，不包含任何渠道密钥或配置内容。

### 路由接口

- `GET /api/v1/routes`：返回全部路由，按应用名称、路由名称排序；可选查询参数 `application_id` 过滤。
- `POST /api/v1/routes`：创建路由。
- `GET /api/v1/routes/{id}`：返回单个路由；不存在返回 `404 route_not_found`。
- `PATCH /api/v1/routes/{id}`：部分更新 `name`、`enabled`、`channels`；提供 `channels` 时整体替换绑定列表，至少一个渠道。不提供删除接口（路由名称冲突返回 `409`，不存在返回 `404 route_not_found`）。

创建请求：

```json
{
  "application_id": "app-payment",
  "name": "payment-alerts",
  "enabled": true,
  "channels": [
    { "channel_id": "ch-log", "min_severity": "info" },
    { "channel_id": "ch-im", "min_severity": "warning" },
    { "channel_id": "ch-mail", "min_severity": "critical" }
  ]
}
```

响应对象：

```json
{
  "id": "route-payment",
  "application_id": "app-payment",
  "application_name": "支付系统",
  "name": "payment-alerts",
  "enabled": true,
  "channels": [
    {
      "channel_id": "ch-im",
      "channel_name": "ops-im",
      "channel_type": "im_push_bridge",
      "channel_enabled": true,
      "min_severity": "warning"
    }
  ],
  "created_at": "2026-12-24T08:00:00Z",
  "updated_at": "2026-12-24T08:00:00Z"
}
```

校验规则：

- `application_id` 必须指向存在的应用；
- 路由名称 trim 后非空、最多 100 个 Unicode 字符，同一应用内唯一（冲突返回 `409`）；
- `channels` 至少 1 项、最多 100 项，`channel_id` 去重后不能重复，且必须指向存在的渠道；允许绑定当前已禁用的渠道，发送时跳过并记录 `channel_disabled`；
- `min_severity` 必须是 `info` / `warning` / `critical`；创建时省略按 `info` 处理，编辑响应始终返回明确值；
- 未传 `enabled` 创建时默认 `true`；
- 所有未知字段按现有严格 JSON 校验返回 `400`。

### 发送密钥接口

- `POST /api/v1/send-keys` 请求改为：

```json
{
  "application_id": "app-payment",
  "route_id": "route-payment",
  "name": "payment-prod-20261224",
  "expires_at": null
}
```

- `route_id` 必填，且路由必须属于 `application_id` 对应应用；已禁用应用仍按现有规则禁止新建密钥；路由是否存在但被禁用不阻止创建/轮换，实际发送时按路由状态处理；
- 响应和列表移除 `allowed_channels`，增加 `route_id`、`route_name`；
- 新增 `PATCH /api/v1/send-keys/{id}`，请求体**只支持** `{ "route_id": "..." }`，用于给旧密钥补绑路由或调整任务路由；`route_id` 必填，路由必须属于该密钥所属应用；不接受 `name`、`expires_at`、`allowed_channels` 等其他字段（未知字段返回 `400`），密钥名称/过期时间仍不可修改，需要时通过轮换新密钥处理；记录审计日志；
- `DELETE /api/v1/send-keys/{id}` 立即吊销行为不变；
- 轮换操作继续复制原密钥的 `route_id` 到新密钥。

### 渠道删除约束

`DELETE /api/v1/channels/{id}` 在渠道仍被任意路由绑定时返回 `409 channel_in_use`，要求管理员先从路由移除绑定。删除时先检查路由绑定引用，再执行现有的进行中通知检查：若渠道既被路由绑定又存在 `processing`/待处理通知，优先返回 `409 channel_in_use`，解除绑定后才按现有逻辑返回 `409 notification_processing`。其他既有删除语义（通知级联等）保持不变。

## 发送接口设计

`POST /api/v1/notifications` 按调用方凭据区分两条语义：

### 发送密钥路径

请求头：

```http
X-API-Key: nh_send_xxx
Content-Type: application/json
Idempotency-Key: <可选>
```

请求体：

```json
{
  "title": "支付回调失败",
  "content": "订单 12345 连续重试 3 次仍失败",
  "severity": "warning",
  "metadata": {
    "service": "payment",
    "order_id": "12345"
  }
}
```

规则：

- `title`、`content`、`severity` 必填；`severity` 改为必填，不再默认 `info`；
- 禁止传入 `channels`；请求包含 `channels` 字段（即使为空数组）返回 `400 invalid_request`，未知字段继续按现有严格校验拒绝；
- `metadata` 可选，最多 64KB，省略记录为 `{}`；
- 不接受客户端指定应用或路由，目标完全由 API Key 绑定的路由决定。

处理顺序：

1. 鉴权/限流：密钥存在、未过期、所属应用启用，否则 `401`；
2. 校验密钥已绑定路由：未绑定返回 `403 route_not_configured`；路由不存在返回 `403 route_unavailable`；
3. 校验请求体（含 `severity` 必填、禁止 `channels`）和 metadata；
4. 按 `(route_id, Idempotency-Key)` 检查幂等重放：已有通知且指纹一致时返回原结果；指纹不同返回 `409 idempotency_conflict`；重放不要求路由当前启用（避免管理员停用路由后无法查询已创建事件的结果）；
5. 新请求要求路由启用，否则返回 `403 route_disabled`；
6. 读取路由绑定的渠道，逐个决定实际投递或 `skipped`；
7. 持久化通知与全部投递记录；仅对实际投递的渠道并发发送，返回 `201 Created` 和通知对象（含全部 `deliveries`）。

投递状态优先级：

- 渠道记录不存在/不可读取：`skipped` + `channel_unavailable`；
- 渠道禁用：`skipped` + `channel_disabled`；
- `severity < min_severity`：`skipped` + `severity_below_minimum`；
- 否则正常发送，状态为 `success` 或 `failed`。

通知整体状态：

- 至少一个实际投递且全部成功：`success`；
- 实际投递中既有成功又有失败：`partial`；
- 有实际投递但全部失败：`failed`；
- 所有渠道均被跳过：`skipped`；
- 处理中：`processing`（正常同步请求返回前完成）。

全部跳过仍返回 `201` 并保存通知、投递记录和幂等键；不发起任何外呼，`finished_at` 写入当前时间。`deliveries` 包含路由中的全部渠道（包括被跳过的渠道），顺序按渠道名称、渠道 ID 稳定排序。跳过投递有 `skip_reason`、`status: "skipped"`、无 `attempts`、`error` 为空。

### 幂等规则

- 发送密钥请求的幂等作用域为 `route_id`；同一应用的不同路由可使用相同幂等键且互不冲突；同一路由下轮换前后的密钥共享作用域，可重放同一业务事件；
- 发送密钥请求的指纹字段：`title`、`content`、`severity`、`metadata`（渠道/路由由服务端配置，不进入请求指纹）；
- 同一作用域内相同幂等键且指纹相同返回首次创建的通知；指纹不同返回 `409 idempotency_conflict`；
- 路由规则变更不改变幂等作用域；旧幂等键重放仍返回首次通知，新幂等键使用最新路由配置；
- 管理员密钥/会话仍使用原来的空作用域和包含显式 `channels` 的指纹计算。

### 管理员/会话手动发送路径

- 管理员密钥或管理员会话调用 `POST /api/v1/notifications` 时仍必须显式传非空 `channels`，用于管理台手动测试；
- `severity` 同样改为必填；
- 创建的通知 `application_id`、`route_id` 为空，`application_name`、`route_name` 省略；
- 其他行为、权限和响应保持现有语义。

### 投递重试

- `POST /api/v1/notifications/{id}/retry` 继续仅重试 `failed` 投递，使用当前渠道配置；
- `skipped` 投递不会自动或手动重试；修改路由或渠道阈值只影响之后创建的通知；
- 通知没有 `failed` 投递时仍返回 `409 no_failed_deliveries`，包括全部跳过的通知。

### `GET /api/v1/send/channels`

- 发送密钥：返回其路由绑定的已启用渠道，元素包含 `id`、`name`、`type`、`min_severity`；用于排查，不要求调用方在发送时传渠道；
- 管理员密钥/会话：返回全部启用渠道（不含 `min_severity`），供管理台手动发送选择渠道；
- 路由未配置或禁用时与发送接口一致返回对应 `403` 错误；
- 不泄露渠道配置、密钥或其他应用路由信息。

### 通知查询与导出

- 通知对象新增可选 `route_id`、`route_name`（仅发送密钥创建的通知有值，`route_name` 随路由当前名称变化）；
- `GET /api/v1/notifications` 新增可选筛选 `route_id`，可与 `application_id` 等现有筛选组合；
- 导出 CSV 固定列顺序为：
  `id,application_id,application_name,route_id,route_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,skipped_count,channels`；
  `skipped_count` 位于 `pending_count` 与 `channels` 之间，`channels` 列包含 `skipped` 状态；JSON 导出保留完整 `deliveries` 和 `skip_reason`；
- 通知列表 `status` 筛选与投递 `delivery_status` 筛选均支持 `skipped`。

### 指标

- 通知完成时 `notify_hub_notifications_total{status}` 支持 `skipped`，全部跳过的通知计入该状态；混合结果仍按最终整体状态计入 `success` / `partial` / `failed`；
- 被跳过的投递没有发起外部调用，不增加 `notify_hub_deliveries_total`，也不增加 `notify_hub_deliveries_in_flight`；
- 新增 `notify_hub_deliveries_skipped_total{type,reason}` 记录跳过次数，`reason` 取值 `severity_below_minimum`、`channel_disabled`、`channel_unavailable`；
- 手动重试仍只影响 `failed` 投递，重试指标行为保持现有语义。

## Web 管理台设计

### 应用与任务路由

- 应用管理区域展示每个应用下的任务路由列表，包含路由名称、启用状态、渠道绑定摘要（`渠道名>=级别`）和编辑入口；
- 新增/编辑路由弹窗：
  - 路由名称、启用开关；
  - 渠道绑定列表：选择渠道并设置最低级别，至少保留一项，重复渠道校验；
  - 已禁用渠道在选择器中明确标识；
  - 删除绑定前给出确认或直接校验保存；
- 路由不提供删除按钮，可禁用。

### 发送密钥

- 新建和轮换发送密钥弹窗移除允许渠道勾选，改为选择所属应用下的任务路由，必填；
- 应用下没有路由时提示先创建任务路由，并禁止提交；
- 轮换预填原密钥的 `route_id`，不自动删除旧密钥；
- 密钥列表显示所属路由名称；旧密钥未绑定路由时显示提示，允许通过编辑操作补绑路由；
- 密钥页面继续不显示完整密钥或摘要。

### 通知页面

- 通知列表/详情显示应用与任务路由名称；
- 投递状态徽章和筛选支持 `skipped`，详情显示跳过原因；
- 如提供路由筛选，路由选项按应用关联展示；
- 管理台手动发送表单继续显式选择渠道，`severity` 必填并默认选择 `info`。

## 测试与文档

### 测试范围

- 数据库迁移 014 → 015：路由表、绑定表、通知 `route_id`、投递 `skip_reason`、旧数据保留、幂等唯一索引兼容旧应用作用域和管理员作用域；
- store/service：路由 CRUD/唯一性/校验、密钥绑定路由与跨应用拒绝、渠道删除引用冲突、路由级别过滤、禁用渠道/缺失渠道跳过、混合与全部跳过状态、幂等按路由隔离及轮换重放、管理员显式渠道路径、路由禁用与旧密钥未绑定错误；
- HTTP API：路由和密钥接口、`POST /notifications` 禁止 `channels`、`severity` 必填、`skipped` 响应、`GET /send/channels` 双路径、通知 `route_id` 筛选/导出/CSV 列、错误码、审计日志不包含敏感信息；
- browser-e2e：创建路由并配置不同级别、创建绑定路由的发送密钥、发送后展示 `skipped` 投递和原因、密钥轮换保留路由、手动发送仍可用、通知筛选/详情展示路由信息；
- 按项目要求运行 `make check`、`make test-race`、`make scripts-test` 和浏览器 E2E。

### 文档

同步更新 `README.md`、`AGENTS.md`、`web/README.md`、`docs/api.md`、`docs/design.md`、`docs/integration.md`、`docs/operations.md`：

- 移除“发送通知必须显式提供 channels”的通用表述，改为发送密钥按绑定路由路由、管理员手动发送仍显式传渠道；
- 记录任务路由配置、密钥绑定、`severity` 必填、`skipped` 状态、幂等作用域按路由隔离、通知路由归属与筛选导出变化；
- 更新运维升级注意事项：升级前停服备份；旧发送密钥升级后必须创建路由并绑定，不能将空 `allowed_channels` 自动迁移为全渠道广播。

## 验收标准

1. 应用可创建多个任务路由，每个路由独立绑定渠道及最低级别；
2. 发送密钥必须绑定路由，创建/轮换/补绑密钥均保持路由归属正确；
3. 发送密钥提交通知时不传 `channels`；传入 `channels` 返回 `400`；`severity` 必填；
4. 服务端按 `severity >= min_severity` 实际投递，低于阈值的渠道以 `skipped` 记录，不产生外部调用或尝试记录；
5. 全部跳过时返回 `201` 且通知状态为 `skipped`；混合结果按实际投递正确汇总；
6. 幂等键按路由隔离，不同路由重用同一幂等键互不冲突，同一路由下密钥轮换后可重放；
7. 管理员显式渠道手动发送、通知重试、删除和现有安全约束保持可用；
8. 管理台可配置路由和密钥绑定，并展示/筛选 `skipped` 投递与路由信息；
9. 测试与文档全部更新，迁移和回滚注意事项写入运维文档。
