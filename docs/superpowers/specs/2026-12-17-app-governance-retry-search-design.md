# 应用治理、通知检索与失败重试设计

- 日期：2026-12-17
- 状态：待确认
- 基线：`v0.8.0`
- 关联版本：功能与 DB migration 发布 MINOR（预计 `v0.9.0`，禁止自动发版）

## 1. 意图

在现有应用、发送密钥、通知与投递模型上补齐三项高频能力：

1. 应用级停用/恢复，以及发送密钥使用统计和配置克隆式轮换。
2. 幂等键按应用隔离，通知记录增强检索、导出与单条删除。
3. 投递尝试历史与失败渠道手动重试（不引入异步队列）。

## 2. 目标与非目标

### 目标

- 停用应用后立即阻止其全部发送密钥鉴权，保留密钥、历史和配置；恢复后未过期密钥继续可用。
- 记录发送密钥最近使用时间和使用次数；管理台轮换时自动带入原密钥允许渠道，并可在新密钥创建后确认删除旧密钥。
- 修复不同应用复用同一 `Idempotency-Key` 时发生冲突或互相重放的问题。
- 通知记录支持时间范围、关键词、渠道、投递状态筛选，支持 CSV/JSON 导出和单条删除。
- 投递记录保存每次尝试明细；管理员可手动重试通知的所有失败投递渠道，更新状态并保留历史尝试。

### 非目标

- 不实现后台异步 worker、自动重试或死信队列（留待后续）。
- 不实现应用删除/归档、应用级默认渠道权限或应用级限流。
- 不实现 FTS5 全文索引；关键词用标题/内容子串匹配。
- 不实现按单个投递渠道选择性重试；每次重试该通知当前所有失败渠道。
- 不修改管理员密钥、Web 会话、渠道/发信配置模型和通知保留策略。

## 3. 迁移与数据模型

新增三个迁移：

### 3.1 `012_application_disable_key_usage.sql`

```sql
ALTER TABLE applications ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE send_keys ADD COLUMN last_used_at TEXT;
ALTER TABLE send_keys ADD COLUMN use_count INTEGER NOT NULL DEFAULT 0;
```

- 既有应用默认启用；既有发送密钥 `last_used_at` 为空、`use_count=0`。
- `model.Application` 增加 `Enabled bool`（JSON `enabled`）。
- `model.SendKey` 增加 `LastUsedAt *time.Time`（JSON `last_used_at`）、`UseCount int64`（JSON `use_count`）。

### 3.2 `013_idempotency_scope.sql`

```sql
DROP INDEX IF EXISTS idx_notifications_idempotency_key;
CREATE UNIQUE INDEX idx_notifications_idempotency_key_scope
    ON notifications(COALESCE(application_id, ''), idempotency_key)
    WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';
```

- 发送密钥作用域为其 `application_id`；管理员密钥/Web 会话作用域为空字符串；旧通知 `application_id IS NULL` 视作空作用域。
- 迁移前全局唯一，故新复合唯一索引不会冲突。

### 3.3 `014_delivery_attempts.sql`

```sql
CREATE TABLE delivery_attempts (
    delivery_id TEXT NOT NULL REFERENCES deliveries(id) ON DELETE CASCADE,
    attempt     INTEGER NOT NULL,
    status      TEXT NOT NULL,
    error       TEXT NOT NULL DEFAULT '',
    started_at  TEXT NOT NULL,
    finished_at TEXT,
    PRIMARY KEY (delivery_id, attempt)
);

INSERT INTO delivery_attempts (delivery_id, attempt, status, error, started_at, finished_at)
SELECT id, 1, status, error, created_at, finished_at FROM deliveries;
```

- `model.DeliveryAttempt`：`attempt`、`status`、`error`、`started_at`、`finished_at`。
- `model.Delivery` 增加 `Attempts []DeliveryAttempt`（JSON `attempts,omitempty`）。
- 既有投递回填为第 1 次尝试；删除通知/渠道/保留清理通过 `deliveries` 外键级联删除尝试。

## 4. 应用停用与密钥轮换

### 4.1 行为

- 新建应用默认 `enabled=true`。
- `PATCH /api/v1/applications/{id}` 支持部分更新，字段均可选但至少提供一个：
  - `name`：非空、trim、最长 100 字符；
  - `enabled`：布尔。
  - 返回更新后的应用对象；空请求体/字段均无效返回 `400`；重名 `409`；不存在 `404 application_not_found`。
- 停用应用：
  - `GetSendKeyByHash` 鉴权查询额外要求 `applications.enabled = 1`，因此停用应用的所有发送密钥后续请求返回 `401`。
  - 已存在密钥、通知历史和配置保留；`GET /send-keys` 仍可查看和删除。
  - 停用后禁止新建发送密钥：`POST /send-keys` 返回 `400 invalid_request`（application is disabled）；`enabled=false` 的应用可重新启用，未过期密钥恢复可用。
- 发送密钥使用统计：
  - 每次发送密钥鉴权成功时更新 `last_used_at=now`、`use_count=use_count+1`。
  - 统计更新失败仅记录 warning，不阻塞鉴权。
- 轮换：
  - 管理台密钥行增加「轮换」按钮，打开新建密钥弹窗并预填原密钥的 `allowed_channels`（按渠道 ID 或名称匹配）；名称留空供用户填写，过期时间留空。
  - 旧密钥不自动删除。新密钥一次性弹窗提示旧密钥名称，并提供「删除旧密钥」按钮（需确认）；删除成功后保持新密钥弹窗并提示旧密钥已删除。
  - 停用应用行隐藏/禁用「新建密钥」和「轮换」，保留查看/删除密钥。

### 4.2 API/模型变化

- Application JSON 增加 `enabled`。
- SendKey 列表/创建响应增加 `last_used_at`（`null` 或 RFC3339）与 `use_count`。
- Service `UpdateApplication(ctx, id, ApplicationUpdate{Name *string, Enabled *bool})`；保留 `RenameApplication` 作为仅改名校验入口。
- Store `UpdateApplication` 同时保存 `name/enabled/updated_at`；`CreateApplication` 保存 `enabled`；新增 `TouchSendKeyUsage(ctx, id, usedAt)`。
- Service `CreateSendKey` 校验应用存在且启用；`FindSendKeyByHash` 在过期校验通过后记录一次使用。

## 5. 幂等作用域、通知检索与导出

### 5.1 幂等键按应用隔离

- Store `GetNotificationByIdempotencyKey(ctx, applicationID, key)` 按 `COALESCE(application_id,'') = ? AND idempotency_key = ?` 查询。
- `service.Send` 使用 `in.ApplicationID` 作为作用域；管理员和 Web 会话发送作用域为空。
- 不同应用可独立使用同一 `Idempotency-Key`；同一应用内行为保持：指纹相同返回原通知、不同返回 `409`。
- 如两应用并发同 key 插入，唯一索引约束按作用域生效，冲突后按现有逻辑重查本作用域通知。

### 5.2 通知列表筛选

`GET /api/v1/notifications` 在现有 `status`、`severity`、`application_id`、`limit`、`offset` 基础上支持：

| 参数 | 规则 |
| --- | --- |
| `from` | RFC3339 时间；`created_at >= from`；非法返回 `400` |
| `to` | RFC3339 时间；`created_at <= to`；非法或 `from > to` 返回 `400` |
| `q` | trim 后关键词，最长 100 字符；在标题和内容中做 ASCII 大小写不敏感的子串匹配 |
| `channel` | 渠道 ID 或名称；匹配存在对应投递记录的 `deliveries.channel_id` 或 `deliveries.channel_name` |
| `delivery_status` | `pending`、`success` 或 `failed`；匹配存在该状态投递记录的通知；其他值返回 `400` |

- 所有条件以 AND 组合，列表总数和分页同步应用相同条件。
- `channel` 与 `delivery_status` 同时提供时，两者必须匹配**同一条投递记录**（单个 `EXISTS` 条件同时校验渠道与状态）；例如通知对渠道 A 成功、对渠道 B 失败时，`channel=A&delivery_status=failed` 不匹配。
- `model.NotificationFilter` 增加 `From/To *time.Time`、`Keyword`、`Channel`、`DeliveryStatus`。

### 5.3 导出

- 新接口 `GET /api/v1/notifications/export`，仅管理员密钥或管理员会话可访问。
- 查询参数：`format=csv|json`（默认 `csv`，其他值返回 `400`），复用 5.2 的全部筛选参数，忽略分页参数，按创建时间倒序导出全部匹配通知。
- 响应头：
  - `Content-Type: text/csv; charset=utf-8` 或 `application/json; charset=utf-8`
  - `Content-Disposition: attachment; filename="notifications-YYYYMMDD-HHMMSS.csv|json"`
- CSV 表头：`id,application_id,application_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,channels`；`channels` 以 `渠道名:状态` 用 `;` 连接。
- JSON 返回 `{"items":[通知对象]}`，包含 `deliveries` 及 `attempts`；为避免大范围导出敏感目标，JSON/CSV 均不包含 `channel_config` 快照。
- Store 新增导出查询/详情读取方法，确保只导出匹配通知的投递与尝试。

### 5.4 单条删除

- 新接口 `DELETE /api/v1/notifications/{id}`，仅管理员；不存在返回 `404`，成功返回 `204`。
- 同一事务删除通知及其投递记录（外键级联尝试），释放该通知在对应作用域的幂等键。
- Web 管理台通知详情弹窗增加「删除通知」按钮，二次确认后删除并刷新列表。

### 5.5 Web 管理台筛选/导出

- 通知记录筛选区增加渠道、投递状态、开始时间、结束时间、关键词输入；`datetime-local` 转为 UTC RFC3339 提交，开始时间晚于结束时间时提示并不提交；重置清空全部筛选。
- 通知记录卡片头部增加「导出 CSV」「导出 JSON」链接，携带当前筛选参数。
- 加载筛选下拉选项时同时加载应用列表与渠道列表。

## 6. 投递尝试历史与手动重试

### 6.1 尝试记录

- Store 以新方法 `RecordDeliveryAttempt(ctx, deliveryID, status, errorMessage, startedAt, finishedAt)` 替代 `UpdateDeliveryResult`：同一事务更新 `deliveries.status/error/finished_at` 并向 `delivery_attempts` 追加 `attempt = max + 1` 的记录。
- 初次发送投递时记录 `started_at`（真正调用渠道前）和 `finished_at`；`persistDeliveryResult` 继续保留现有 3 次持久化重试。
- 启动恢复 `RecoverInterrupted` 时，待处理投递标记失败，并同步将对应待处理尝试记录更新为失败或补齐一条失败尝试。
- 通知详情/导出返回的 Delivery 包含按 attempt 升序排列的 `attempts`。

### 6.2 手动重试

- 新接口 `POST /api/v1/notifications/{id}/retry`，仅管理员密钥或管理员会话可访问。
- 行为：
  1. 读取通知及投递；不存在返回 `404`。
  2. 若通知状态为 `processing` 或存在任意 `pending` 投递，返回 `409 notification_processing`（避免与仍在进行的初次发送竞争；服务层面同时检查以防外部可见的中间状态）。
  3. 取 `status=failed` 的投递；没有失败投递返回 `409 no_failed_deliveries`。
  4. 使用当前渠道配置重试所有失败渠道：按 `deliveries.channel_id` 读取当前渠道并解析共享发信配置；渠道已删除、已禁用或邮件发信配置不可用时，该渠道记录一次失败尝试及明确错误，不发起投递。
  5. 复用当前 `NOTIFY_DISPATCH_TIMEOUT`、并发槽位 `deliverySlots` 和整体超时语义；每个渠道尝试成功后更新该投递并追加尝试记录，投递快照/渠道名称保持原记录，`sent_at` 使用通知原创建时间。
  6. 重试结束后按全部投递最新状态汇总通知状态：全部成功 `success`、有成功有失败 `partial`、无成功 `failed`，更新通知 `finished_at`，返回最新通知对象（含投递和尝试）。
- 使用 Service 级互斥锁串行化重试操作，避免同一通知被并发重试造成重复尝试；普通发送不受影响。获取锁后重新读取通知并执行上述 `processing`/`pending` 检查。
- 重试失败仍返回 `200` 和更新后的通知状态，不返回 5xx；仅请求本身错误/冲突返回 400/404/409。
- 指标：重试中的每个渠道尝试计入 `notify_hub_deliveries_total{type,status}` 与 `notify_hub_deliveries_in_flight`；重试完成新增 `notify_hub_notification_retries_total{status}` 计数；**不重复增加** `notify_hub_notifications_total`（该指标仍只统计首次创建通知的最终状态）。
- 不自动重试、不新增异步队列；后续可在尝试表基础上演进后台 worker。

### 6.3 Web 管理台

- 通知详情投递项展示尝试次数和尝试历史（第几次、状态、错误、开始/结束时间）。
- 若通知存在失败投递，详情弹窗显示「重试失败渠道（N）」按钮；点击调用重试接口、展示加载状态，成功后刷新详情和通知列表，并提示结果。

## 7. 安全与兼容

- `enabled`、`last_used_at`、`use_count`、尝试记录均不包含密钥明文/摘要或渠道原始密文；导出继续脱敏且不导出 `channel_config`。
- 停用应用的密钥鉴权统一返回 `401`，不暴露应用停用细节；现有限流、CSRF、权限边界不变。
- 新迁移只新增列/表/索引并回填；升级默认保留数据。
- 旧版本程序不感知应用停用、作用域幂等和尝试记录：迁移后旧程序可能绕过应用停用/写入不完整尝试；如需完整回滚到旧版本，按部署手册恢复升级前数据备份。
- 文档同步更新 `docs/api.md`、`docs/design.md`、`docs/integration.md`、`docs/operations.md`、`README.md`、`web/README.md`、`AGENTS.md`（发布前不修改版本号、不自动发版）。

## 8. 验收与测试

- Store：迁移 012/013/014 从旧库升级并回填；应用启停与更新；密钥使用计数；分作用域幂等查询；筛选/导出/单删；尝试记录与级联删除；通知读取带尝试。
- Service：停用应用密钥鉴权失败、启用恢复、停用应用拒绝新密钥；轮换配置预填逻辑由前端验证；不同应用幂等隔离；列表筛选组合；失败渠道重试成功/部分/全部失败、无失败冲突、渠道不可用记录尝试。
- HTTP：PATCH 应用部分更新/鉴权 401/400/409；密钥使用统计响应；通知筛选参数与错误（含同一条投递记录匹配的 `channel`+`delivery_status` 组合）；导出 CSV/JSON 头与内容、不泄露 `channel_config`；删通知级联与幂等释放；重试接口权限/404/409（`notification_processing`、`no_failed_deliveries`）/200，验证重试指标不增加 `notifications_total` 而增加重试/投递指标。
- E2E：应用停用/恢复、密钥轮换、应用作用域幂等、通知筛选/导出/删除、失败投递重试全链路。
- Web 控制台 JSDOM 冒烟：应用启停/轮换带出渠道/删除旧密钥、通知筛选/导出/删除、尝试历史/重试按钮。
