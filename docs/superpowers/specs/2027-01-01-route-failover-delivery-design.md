# Route Failover Delivery Design

> 日期：2027-01-01
> 状态：已批准

## 目标

在现有按渠道最低级别筛选并全部投递的 `broadcast` 模式之外，为任务路由增加 `failover`（顺序故障转移）模式：按配置顺序依次尝试渠道，第一个发送成功即停止，后续渠道不再发送。

## 非目标

- 不改变 `broadcast` 的现有行为、状态和重试语义。
- 不新增按路由独立的派发超时配置；沿用现有全局派发超时预算。
- 不改变发送密钥幂等作用域（仍为 `route:<route_id>`）。
- 不改变 `im_push_bridge`/QQ 机器人 Agent 等渠道自身实现。

## 方案选择

推荐并采用**路由级 `delivery_mode` + 有序渠道绑定**：

- 一个路由只有一种策略，语义清晰，兼容旧路由（默认 `broadcast`）。
- 相比每个渠道单独开关“失败后是否继续”，更容易表达完整主备链。
- 相比调用方自行循环调用多个路由，保留统一幂等、历史、状态、指标和重试能力。

## 数据模型

新增迁移 `017_route_delivery_mode.sql`：

- `send_routes.delivery_mode TEXT NOT NULL DEFAULT 'broadcast'`，取值 `broadcast` / `failover`。
- `send_route_channels.position INTEGER NOT NULL DEFAULT 0`，新写入按提交数组顺序保存 1..N；历史行保持 0，在 `broadcast` 中继续按渠道名称排序显示。
- `notifications.delivery_mode TEXT NOT NULL DEFAULT 'broadcast'`，创建通知时保存路由模式快照。
- `deliveries.position INTEGER NOT NULL DEFAULT 0`，保存该通知内渠道的投递顺序快照，供 failover 调度、展示和重试使用。

历史路由默认 `broadcast`；已有路由在接口响应中仍按渠道名称排序。`failover` 路由按 `position` 排序，返回时保持顺序。

## API 与模型

路由对象新增 `delivery_mode`（默认 `broadcast`），`channels` 数组顺序即 `failover` 顺序：

```json
{
  "delivery_mode": "failover",
  "channels": [
    {"channel_id": "webhook-primary", "min_severity": "info"},
    {"channel_id": "qq-backup", "min_severity": "warning"}
  ]
}
```

- `POST /routes`：`delivery_mode` 可省略，默认 `broadcast`；非法值返回 `400 invalid_request`。绑定按请求数组顺序写入。
- `PATCH /routes/{id}`：支持 `delivery_mode`，可单独修改；`channels` 替换时按新数组顺序写入。空请求、非法值和未知字段仍返回 `400`。
- `min_severity` 在两种模式中都保留：不满足级别、渠道禁用或不可用按现有原因 `skipped`，failover 中继续尝试下一渠道。
- `GET /send/context` 增加 `delivery_mode`；failover 的 `channels` 按路由顺序返回，broadcast 保持按名称排序。
- 通知对象增加 `delivery_mode`（历史/手动通知为 `broadcast`），投递对象增加 `position`（0 时省略）；CSV 导出列保持固定不变。

## failover 投递规则

发送密钥请求路由时：

1. 先按现有规则计算每个绑定的资格：不可用/缺失/禁用/低于 `min_severity` 的绑定记为 `skipped`，不阻塞后续渠道。
2. 对有资格的渠道按 `position` 顺序串行投递。
3. 某渠道成功：记录 `success`，立即停止；后续尚未尝试的渠道记录 `skipped`，新增跳过原因 `previous_channel_succeeded`，不调用渠道。
4. 某渠道失败：记录 `failed` 与尝试记录，继续下一个。
5. 全局派发超时耗尽：正在尝试或下一个渠道按失败记录，剩余未尝试渠道记录 `skipped`，原因 `dispatch_timeout`。
6. 通知总状态：任一渠道成功 → `success`；无成功且有实际失败 → `failed`；全部跳过 → `skipped`。前序失败记录保留用于审计展示。
7. 指标：实际尝试计入 `notify_hub_deliveries_total`，后续跳过计入 `notify_hub_deliveries_skipped_total{type,reason}`，通知总状态计入 `notify_hub_notifications_total`。

幂等重放直接返回原通知，不重新尝试任何渠道。

## 重试语义

- `broadcast`：保持现状，手动重试全部 `failed` 投递。
- `failover`：
  - 只要存在一个 `success` 投递，手动重试返回 `409 no_failed_deliveries`，避免主渠道恢复后重复发送。
  - 无成功投递时，只重试 `failed` 投递，按快照 `position` 顺序串行执行；首个成功后停止，剩余失败投递保持原失败记录，整体状态变为 `success`。
  - 解析失败/渠道不可用等重试错误仍记录失败尝试，并继续尝试下一个失败渠道。

## Web UI

- 路由编辑弹窗增加“投递模式”下拉：`全部投递（broadcast）`、`顺序故障转移（failover）`。
- `failover` 下渠道绑定显示序号及上移/下移按钮，调整顺序后保存；`broadcast` 不显示排序操作。
- 路由列表/选择器摘要显示顺序，例如 `顺序：webhook → qq → bark`。
- 跳过原因新增中文标签：前序渠道已成功、派发超时。
- 通知详情中 failover 已有成功投递时隐藏“重试失败渠道”按钮；显示投递顺序号。

## 兼容与测试

- 现有 `broadcast` 路由、发送密钥、通知和客户端调用不改变。
- 迁移保留所有历史路由、通知、投递和幂等键；旧通知默认 `broadcast`，旧投递 `position=0` 继续按渠道名排序。
- 测试覆盖：迁移；路由 CRUD/模式/顺序校验；send context；failover 成功即停、失败回退、跳过不阻塞、全失败、全跳过、超时；状态/指标/幂等；重试防重复与顺序；HTTP/API 与浏览器 E2E。
