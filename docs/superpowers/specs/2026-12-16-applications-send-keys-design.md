# 应用与发送密钥归属设计

- 日期：2026-12-16
- 状态：待确认
- 关联版本：开发完成后按语义化版本发布 MINOR（预计 `v0.7.0`，不自动发版）

## 1. 意图与背景

当前发送密钥和管理员密钥都是独立密钥，通知记录不保存任何创建者信息。密钥过期或删除后再创建新密钥，无法把新密钥发出的通知与旧密钥历史关联起来，无法支撑“同一业务系统轮换密钥后仍能连续查看历史通知”。

本方案引入稳定的“应用（Application）”主体：应用代表调用方/业务系统，发送密钥挂在应用下，可创建多个、按需轮换；通知记录保存 `application_id`，从而在单个密钥过期或删除后仍能通过应用查询完整历史。

## 2. 目标

1. 新增稳定应用实体，支持创建、查看、重命名，不提供删除。
2. 发送密钥必须归属某个应用；一个应用可拥有多个发送密钥。
3. 同一应用内支持创建新密钥 → 业务切换 → 删除旧密钥的密钥轮换流程，无需专用轮换接口。
4. 发送密钥创建的通知保存 `application_id`，通知列表/详情返回应用信息，并支持按应用筛选。
5. 升级时自动迁移现有发送密钥：每个旧发送密钥生成同名应用并挂载，旧密钥继续可用。
6. Web 管理台增加应用管理页，发送密钥页展示所属应用，通知页展示并筛选所属应用。
7. 保持管理员密钥、鉴权权限、允许渠道、过期时间、通知投递和保留清理等既有行为不变。

## 3. 非目标

- 不把管理员密钥归属到应用；管理员密钥和 Web 会话继续是全局管理凭据。
- 不提供删除应用、合并应用或应用级配额/限流。
- 不提供自动轮换或一键轮换接口。
- 不回溯升级前已存在的通知归属（历史上没有记录密钥，无法可靠推断）。
- 不改变幂等键语义：`Idempotency-Key` 仍保持全局唯一，不按应用隔离。
- 不做按密钥维度的通知历史归属（只关联应用）。

## 4. 方案选择

已比较三种方式：

1. **应用只管发送密钥（采用）**：新增 `applications` 表，`send_keys.application_id` 关联应用，`notifications.application_id` 可空；管理员密钥不变。改动集中在发送密钥与通知展示，风险可控。
2. **应用统一管理发送密钥和管理员密钥（放弃）**：需要重构管理员密钥接口、权限和迁移，收益不足、回归面大。
3. **只加应用标签字符串、不建应用实体（放弃）**：实现最小但无法管理应用名称和密钥归属约束，后续仍需迁移。

## 5. 数据模型与迁移

新增迁移 `internal/store/migrations/011_applications.sql`：

### 5.1 `applications` 表

```sql
CREATE TABLE IF NOT EXISTS applications (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
```

- 应用 ID 使用现有 `newID()`（UUID v7）。
- `name` 去除首尾空白后必填，最长 100 个字符，全局唯一。
- 支持重命名，更新 `updated_at`。
- 不提供删除，保证历史通知始终能关联到应用。

### 5.2 `send_keys` 表重建

SQLite 需要重建表以增加非空外键并调整唯一约束：

- 新增 `application_id TEXT NOT NULL REFERENCES applications(id)`。
- 唯一约束从 `UNIQUE(name)` 改为 `UNIQUE(application_id, name)`，允许不同应用使用相同密钥名称。
- 迁移现有数据：为每个现有 `send_keys` 记录创建同名应用，应用 ID 复用旧发送密钥 ID（保证唯一且为 UUID），`created_at`/`updated_at` 取旧密钥创建时间；重建后的密钥写入相同 `id`、`application_id = id`，并保留 `name`、`key_hash`、`key_hint`、`allowed_channels`、`expires_at`、`created_at`。
- 旧发送密钥升级后无需修改即可继续鉴权和发送。

### 5.3 `notifications` 表

```sql
ALTER TABLE notifications ADD COLUMN application_id TEXT REFERENCES applications(id);
CREATE INDEX IF NOT EXISTS idx_notifications_application_id ON notifications(application_id);
```

- 使用发送密钥创建的通知写入该密钥的 `application_id`。
- 使用管理员密钥或 Web 会话创建的通知 `application_id` 为空。
- 升级前已有通知 `application_id` 为空，无法回溯归属。
- 应用名称不冗余存储；读取通知时 `LEFT JOIN applications` 返回当前应用名称，重命名后历史记录显示新名称。

## 6. API 设计

### 6.1 应用接口（仅管理员）

- `GET /api/v1/applications`
  - 返回 `{"items":[...]}`，按 `name` 排序。
  - 对象字段：`id`、`name`、`created_at`、`updated_at`。
- `GET /api/v1/applications/:id`
  - 返回单个应用；不存在返回 `404 application_not_found`。
- `POST /api/v1/applications`
  - 请求体 `{"name":"支付系统"}`；成功返回 `201` 和应用对象。
  - 名称为空/超长返回 `400`；重名返回 `409 conflict`。
- `PATCH /api/v1/applications/:id`
  - 请求体 `{"name":"新名称"}`；成功返回 `200` 和应用对象。
  - 校验和错误同上；不存在返回 `404 application_not_found`。
- 不提供 `DELETE /applications/:id`。

### 6.2 发送密钥接口

- `GET /api/v1/send-keys`
  - 响应项新增 `application_id`、`application_name`；排序调整为按应用名称、密钥名称排序。
  - 其他字段保持不变。
- `POST /api/v1/send-keys`
  - 请求体新增必填 `application_id`；缺失或为空返回 `400 invalid_request`。
  - `application_id` 不存在返回 `400 invalid_request`（提示 application not found）。
  - `name` 改为应用内唯一；同一应用重名返回 `409 conflict`，不同应用允许同名。
  - `allowed_channels`、`expires_at` 语义不变。
  - 创建响应新增 `application_id`、`application_name`。
- `DELETE /api/v1/send-keys/:id`：不变；删除密钥不删除所属应用、不影响通知历史。
- 不提供专门轮换接口；轮换操作为：在同一应用下创建新密钥，调用方切换到新密钥后删除旧密钥。

### 6.3 通知接口

- 通知 JSON 新增可选字段 `application_id`、`application_name`；无归属（管理员/会话/旧数据）时字段省略。
- `GET /api/v1/notifications` 支持查询参数 `application_id` 筛选，与 `status`、`severity`、`limit`、`offset` 组合；不存在的应用 ID 返回空结果。
- `GET /api/v1/notifications/:id` 返回相同应用字段。
- `POST /api/v1/notifications` 的响应同样携带应用字段。
- 发送密钥的权限、允许渠道校验、限流（仍按每个发送密钥独立计数）不变。

## 7. 鉴权与发送归属

- 发送密钥鉴权成功后，中间件将密钥的 `application_id` 写入请求上下文；管理员密钥和 Web 会话不设置。
- `service.SendInput` 新增 `ApplicationID`；创建通知时写入 `notifications.application_id`。
- 应用信息用于响应查询而非投递内容，不写入通知 `metadata`，不改变通知指纹。
- 审计日志：新增应用创建/重命名审计记录；发送密钥创建/删除审计补充 `application_id`，不记录密钥明文或摘要。

## 8. Web 管理台

- 侧边栏新增「应用」页面：
  - 展示应用名称、ID、密钥数、创建/更新时间。
  - 支持新建应用、重命名应用、为应用快捷打开「新建发送密钥」弹窗。
  - 不提供删除应用按钮。
- 「发送密钥」页面：
  - 列表新增「所属应用」列。
  - 新建发送密钥弹窗新增必选应用下拉框；没有应用时提示先创建应用。
  - 保留允许渠道、过期时间和一次性完整密钥展示。
- 「通知记录」页面：
  - 列表新增「应用」列，无归属显示 `—`。
  - 筛选区新增应用下拉框，对应 `application_id` 查询参数；重置筛选时清空。
  - 通知详情展示应用名称和 ID（若有）。
- 「管理员密钥」页面保持不变。

## 9. 兼容与安全

- 升级默认完整保留数据库和现有数据；迁移 011 仅新增表/列并重建 `send_keys`，保留全部密钥字段与现有通知。
- 现有生产数据中 1 个发送密钥自动迁移为同名应用并继续可用；升级前 2 条通知没有应用归属，保持为空。
- 新密钥必须指定应用，因此 0.x 阶段 `POST /send-keys` 属于 API 行为变更，按 MINOR 版本发布。
- 新旧版本兼容边界：迁移后 `send_keys.application_id` 为 `NOT NULL`，旧版本程序可读取既有密钥、继续发送通知和删除密钥，但用旧版本新建发送密钥会因缺少 `application_id` 失败；旧版本写入的通知也不带 `application_id`。因此升级前必须停服备份；如需回滚到旧版本并恢复完整的密钥新建能力，按部署手册回滚镜像并同时恢复升级前数据备份。部署手册升级流程保持先停服备份。
- 不记录密钥明文/摘要到日志；通知列表对发送密钥仍维持管理员专属，发送密钥只能发送和查询可用渠道。

## 10. 测试与验收

- Store 测试：
  - 应用创建/查询/重命名、重名冲突。
  - 发送密钥按应用关联、同应用重名冲突、跨应用同名成功。
  - 通知写入/读取/按 `application_id` 筛选和 `LEFT JOIN` 应用名称。
  - 从 010 数据库升级到 011：旧发送密钥完整保留并自动获得同名应用；旧通知 `application_id` 为空。
- Service 测试：
  - 应用校验、发送密钥必须指定有效应用。
  - 密钥轮换场景：同一应用创建密钥 A 发送通知 → 删除/过期 A → 创建密钥 B 发送通知 → 按应用筛选能查到两条记录。
- HTTP API 测试：
  - 应用 CRUD/错误码/鉴权（发送密钥访问应用接口返回 403）。
  - 创建发送密钥缺少或错误 `application_id`、跨应用同名、同应用重名。
  - 发送密钥创建的通知带应用字段；管理员密钥/会话创建的通知无应用字段；`?application_id=` 筛选正确。
  - 删除密钥后历史通知及筛选仍保留应用归属。
- E2E：创建应用、创建发送密钥发送通知、轮换密钥后验证两条通知归属同一应用并可筛选。
- Web UI 冒烟：应用页创建/重命名/新建密钥入口；发送密钥弹窗必选应用；通知页应用列与筛选。

## 11. 文档更新

- `docs/api.md`：应用接口、发送密钥新字段与约束、通知应用字段和筛选参数、错误码。
- `docs/design.md`：应用/密钥/通知归属模型与安全边界，移除“密钥轮换/多密钥支持后续按需引入”的过期描述。
- `README.md`、`docs/integration.md`、`docs/operations.md`、`web/README.md`：接入步骤先创建应用、密钥归属与轮换说明、升级保留数据说明。
- `AGENTS.md`：补充发送密钥归属应用、通知记录保存 `application_id` 的安全约定。

## 12. 实现时已定调用

- 管理员密钥不归属应用。
- 不提供应用删除与自动轮换接口。
- 发送密钥名称在应用内唯一。
- 应用重命名即时反映到历史通知展示；不额外存储应用名称快照。
- 幂等键继续全局唯一，不在本次按应用拆分。
