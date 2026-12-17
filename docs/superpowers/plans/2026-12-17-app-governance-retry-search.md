# 应用治理、通知检索与失败重试实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在 `v0.8.0` 基础上实现应用停用/恢复、发送密钥使用统计与轮换预填、按应用隔离幂等键、通知检索/导出/单删，以及投递尝试历史与失败渠道手动重试。

**Architecture:** 新增三个 SQLite 迁移（012 应用启停与密钥使用字段、013 作用域幂等索引、014 投递尝试表与回填）；Store 扩展应用/密钥/通知查询、导出、删除和尝试记录；Service 增加应用部分更新、使用计数、按作用域幂等和同步手动重试；HTTP/管理台补齐接口、筛选导出/删除、尝试展示和重试按钮。

**Tech Stack:** Go 1.27.5、Gin、SQLite（modernc.org/sqlite）、原生 JS 管理台、Python E2E。

**Spec:** `docs/superpowers/specs/2026-12-17-app-governance-retry-search-design.md`

## Global Constraints

- 不自动创建 tag、不发布 GitHub Release、不部署、不自动升级版本号；完成开发后停在 `main` 并报告 commit/CI。
- 迁移文件名固定为 `012_application_disable_key_usage.sql`、`013_idempotency_scope.sql`、`014_delivery_attempts.sql`。
- 停用应用的发送密钥统一返回 `401`；停用应用新建发送密钥返回 `400 invalid_request`；应用/密钥/历史保留。
- 新接口 `PATCH /applications/{id}`、`GET /notifications/export`、`DELETE /notifications/{id}`、`POST /notifications/{id}/retry` 均仅管理员密钥或管理员会话可用；发送密钥访问返回 `403`。
- `channel` 与 `delivery_status` 同时提供时必须匹配同一条投递记录；导出不包含 `channel_config`。
- 重试只处理 `status=failed` 的投递；通知 `processing` 或存在 `pending` 投递时返回 `409 notification_processing`；无失败返回 `409 no_failed_deliveries`。
- 重试不增加 `notify_hub_notifications_total`，增加 `notify_hub_deliveries_total`/`in_flight` 和新的 `notify_hub_notification_retries_total{status}`。
- 不在日志、响应、测试输出中打印完整密钥、摘要、密码或 Webhook 鉴权头。

## Review Focus

- 停用应用后其所有未过期发送密钥立即返回 401，历史和密钥保留；重新启用恢复；停用期间新建密钥 400。
- 不同应用使用相同 `Idempotency-Key` 互不冲突/重放；同一应用内仍按指纹重放或 409；管理员/会话空作用域独立。
- `channel=A&delivery_status=failed` 只匹配对 A 的投递失败的通知，不匹配 A 成功但 B 失败的通知。
- 通知 `processing`/含 `pending` 投递时重试返回 409；手动重试只追加失败渠道的尝试记录，成功后重算通知状态，重试指标不重复计通知创建。
- 导出不泄露 `channel_config`；删除通知级联删除投递/尝试并释放对应作用域幂等键。

---

### Task 1: 模型、迁移 012–014 与 Store 持久层

**Files:**
- Create: `internal/store/migrations/012_application_disable_key_usage.sql`
- Create: `internal/store/migrations/013_idempotency_scope.sql`
- Create: `internal/store/migrations/014_delivery_attempts.sql`
- Modify: `internal/model/model.go`
- Modify: `internal/store/store.go`
- Modify: `internal/store/applications.go`
- Modify: `internal/store/send_keys.go`
- Modify: `internal/store/sqlite.go`
- Modify: `internal/store/applications_test.go`
- Modify: `internal/store/send_keys_test.go`
- Modify: `internal/store/sqlite_test.go`
- Modify: `internal/store/migration_test.go`

**Interfaces:**
- `model.Application` 增加 `Enabled bool`（JSON `enabled`）
- `model.SendKey` 增加 `LastUsedAt *time.Time`（`last_used_at`）、`UseCount int64`（`use_count`）
- `model.DeliveryAttempt{Attempt int; Status DeliveryStatus; Error string; StartedAt time.Time; FinishedAt *time.Time}`，JSON 字段 `attempt/status/error/started_at/finished_at`
- `model.Delivery` 增加 `Attempts []DeliveryAttempt`（JSON `attempts,omitempty`）
- `model.NotificationFilter` 增加 `From *time.Time`、`To *time.Time`、`Keyword string`、`Channel string`、`DeliveryStatus DeliveryStatus`
- Store 接口：
  - `TouchSendKeyUsage(ctx context.Context, id string, usedAt time.Time) error`
  - `GetNotificationByIdempotencyKey(ctx context.Context, applicationID, key string) (*model.Notification, error)`
  - `RecordDeliveryAttempt(ctx context.Context, deliveryID string, status model.DeliveryStatus, errMessage string, startedAt, finishedAt time.Time) error`（替代 `UpdateDeliveryResult`）
  - `ExportNotifications(ctx context.Context, filter model.NotificationFilter) ([]model.Notification, error)`
  - `DeleteNotification(ctx context.Context, id string) error`

- [ ] **Step 1: 写迁移与 Store 失败测试**

`internal/store/migration_test.go` 增加：
- `TestMigration012ApplicationControlsAndKeyUsage`：应用 001–011 迁移并插入应用/密钥，执行 `Open` 后断言旧应用 `Enabled == true`、旧密钥 `LastUsedAt == nil`、`UseCount == 0`，并验证 `schema_migrations` 含 012。
- `TestMigration013ScopesIdempotencyKeys`：迁移到 012 后打开升级，验证 `schema_migrations` 含 013，并可通过 Store 为两个应用写入相同 `IdempotencyKey`，同应用同 key 第二次写入失败。
- `TestMigration014BackfillsDeliveryAttempts`：迁移到 013 并插入带 `success`/`failed` 投递的通知，升级后 `GetNotification` 返回每条投递 1 条 attempt，字段等于原投递 status/error/created_at/finished_at。

`internal/store/applications_test.go` 更新 `TestApplicationStoreLifecycle`：创建时 `Enabled=true`，`UpdateApplication` 同时修改 `Name` 和 `Enabled=false` 并回读验证。

直接通过 Store seed `model.Application` 且后续需要 `GetSendKeyByHash` 成功的测试须显式设置 `Enabled: true`。

`internal/store/send_keys_test.go` 更新 `TestSendKeyStoreLifecycle`：
- 应用下创建密钥并验证初始 `LastUsedAt==nil`、`UseCount==0`；
- `TouchSendKeyUsage(ctx,"send-key-1",now)` 后 `GetSendKeyByID` 返回 `UseCount=1`、`LastUsedAt=now`，再次调用变 2；
- 将应用 `Enabled=false` 后 `GetSendKeyByHash` 返回 `ErrNotFound`，但 `GetSendKeyByID`/`ListSendKeys` 仍返回该密钥；恢复启用后 `GetSendKeyByHash` 成功。

`internal/store/sqlite_test.go` 增加：
- `TestNotificationIdempotencyScope`：写入 app_a/app_b/空作用域通知，三者可用相同 key；按作用域查询返回各自通知；同作用域重复 key 插入失败。
- `TestNotificationSearchExportDelete`：创建 3 条通知（不同时间、应用、标题/内容、渠道与投递状态，其中一条 A 渠道成功+B 渠道失败，另一条 A 失败），验证：
  - `from/to` 组合匹配边界（含 `from`、`to`）；
  - `Keyword` 对标题/内容 ASCII 大小写不敏感匹配；
  - `Channel` 匹配渠道 ID 或名称；
  - `DeliveryStatus` 匹配存在该状态投递；
  - `Channel="A"` + `DeliveryStatus="failed"` 不匹配“A 成功-B 失败”通知，但 `Channel="B"` + failed 匹配；
  - `ExportNotifications` 返回全部匹配通知并带 deliveries/attempts（无分页）；
  - `DeleteNotification` 删除后 `GetNotification` 返回 `ErrNotFound`，deliveries 和 delivery_attempts 行均被删除，重复删除返回 `ErrNotFound`。
- `TestDeliveryAttemptsAndRetryStorage`：为投递依次调用 `RecordDeliveryAttempt`（attempt1 failed、attempt2 success），`GetNotification` 返回 attempts 按 attempt 升序且 delivery 最终状态为 success；不存在的 delivery 返回 `ErrNotFound`。
- 更新 `TestRecoverInterruptedNotifications`：pending 投递被恢复为 failed 后，尝试记录最新状态为 failed，错误包含恢复原因。

- [ ] **Step 2: 运行 Store 测试确认失败**

Run: `go test ./internal/store`

Expected: FAIL（缺少迁移、模型字段、Store 方法或签名不匹配）。

- [ ] **Step 3: 实现模型与三个迁移**

按设计文档写入三个 SQL 文件，并更新 `internal/model/model.go` 的 Application、SendKey、Delivery、DeliveryAttempt、NotificationFilter。

- [ ] **Step 4: 实现 Store 持久层**

- `applications.go`：Create/Get/List 读写 `enabled`；Update 更新 `name/enabled/updated_at`。
- `send_keys.go`：Create 初始化 `last_used_at=NULL/use_count=0`；Get/List 扫描新列；`GetSendKeyByHash` 增加 `JOIN applications ... AND a.enabled = 1`；`GetSendKeyByID`/List 不过滤 enabled；实现 `TouchSendKeyUsage`（`UPDATE send_keys SET last_used_at=?, use_count=use_count+1 WHERE id=?`，RowsAffected 0 返回 `ErrNotFound`）。
- `sqlite.go`：`GetNotificationByIdempotencyKey` 按 `COALESCE(application_id,'')` 与 `idempotency_key` 查询；`ListNotifications` 在 `where` 中追加 from/to/keyword/channel/delivery_status 条件，`channel` 与 `delivery_status` 同时存在时使用单个 `EXISTS` 同时匹配同一 deliveries 行；`ExportNotifications` 返回全部匹配通知并复用详情加载逻辑带 deliveries/attempts；`DeleteNotification` 事务删除通知（级联或先删 deliveries 再删通知）；`RecordDeliveryAttempt` 事务更新 deliveries 并追加 attempt；`GetNotification` 批量加载 attempts；`RecoverInterrupted` 同步收尾 pending attempts。
- `store.go` 更新接口签名并移除 `UpdateDeliveryResult`。

Run: `go test ./internal/store`

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/model/model.go internal/store
git commit -m "feat(store): add app controls, scoped idempotency and delivery attempts"
```

---

### Task 2: Service 层应用更新、密钥统计、幂等作用域、重试与指标

**Files:**
- Modify: `internal/service/service.go`
- Modify: `internal/service/applications.go`
- Modify: `internal/service/send_keys.go`
- Create: `internal/service/retry.go`
- Modify: `internal/metrics/metrics.go`
- Modify: `internal/service/applications_test.go`
- Modify: `internal/service/send_keys_test.go`
- Modify: `internal/service/service_test.go`（现有 UpdateDeliveryResult 调用适配）
- Create: `internal/service/retry_test.go`

**Interfaces:**
- `type ApplicationUpdate struct { Name *string; Enabled *bool }`
- `func (s *Service) UpdateApplication(ctx context.Context, id string, in ApplicationUpdate) (*model.Application, error)`
- `var ErrNotificationProcessing = errors.New("notification is still processing")`
- `var ErrNoFailedDeliveries = errors.New("no failed deliveries")`
- `func (s *Service) RetryNotification(ctx context.Context, id string) (*model.Notification, error)`
- `func (s *Service) ExportNotifications(ctx context.Context, filter model.NotificationFilter) ([]model.Notification, error)`
- `func (s *Service) DeleteNotification(ctx context.Context, id string) error`
- `metrics.NotificationRetriesTotal`（`notify_hub_notification_retries_total{status}`）

- [ ] **Step 1: 写 Service 失败测试**

`internal/service/applications_test.go`：
- `TestApplicationUpdatesAndDisable`：`CreateApplication` 默认 `Enabled=true`；`UpdateApplication` 仅改名称、仅改 `enabled=false`、同时改两者；空更新/空名称返回 `ErrInvalidInput`；不存在返回 `ErrApplicationNotFound`；重名返回 `store.ErrConflict`；`RenameApplication` 保持原名修改语义。
- `TestSendKeyUnderDisabledApplication`：停用应用后 `CreateSendKey` 返回 `ErrInvalidInput`；已有密钥 `FindSendKeyByHash` 返回 `ErrSendKeyNotFound`；重新启用后查找成功。

`internal/service/send_keys_test.go`：
- `TestSendKeyUsageTracking`：对新建密钥调用 `FindSendKeyByHash` 两次，断言 `ListSendKeys` 中 `UseCount==2`、`LastUsedAt != nil`；不存在/过期密钥不增加计数。
- 更新现有测试中 Store 应用创建/`UpdateDeliveryResult` 签名变化导致的调用。

`internal/service/service_test.go` 新增 `TestSendIdempotencyScopedByApplication`：
- 创建两个应用和 log 渠道；用相同 `Idempotency-Key`、不同内容分别通过两个应用的 `SendInput.ApplicationID` 发送，均成功且通知 ID 不同；
- 同应用同 key 同内容返回原通知；同应用同 key 不同内容返回 `ErrIdempotencyConflict`；
- `ApplicationID=""` 管理员作用域同 key 独立发送成功。

`internal/service/retry_test.go`：
- `TestRetryNotificationSuccessAndMetrics`：httptest Webhook 先返回 500 再切换为 200；创建渠道发送通知（失败），记录 `metrics.NotificationsTotal` delta/计数与 retry counter；调用 `RetryNotification`，返回通知状态 `success`，投递 status success、attempts 长度 2（第一次 failed、第二次 success），通知 `finished_at` 更新；`NotificationRetriesTotal` 增加而 `NotificationsTotal` 不增加。
- `TestRetryNotificationRejectsProcessingAndNoFailures`：手工写入 `processing` 通知或有 `pending` 投递的通知，`RetryNotification` 返回 `ErrNotificationProcessing`；全部成功/无失败投递通知返回 `ErrNoFailedDeliveries`；不存在通知返回 `store.ErrNotFound`。
- `TestRetryUnavailableChannelRecordsFailedAttempt`：首次投递失败的渠道随后禁用；重试返回通知仍为 `failed`，新增一条 failed attempt，错误信息包含渠道不可用/禁用说明，不发起网络请求。

- [ ] **Step 2: 运行 Service 测试确认失败**

Run: `go test ./internal/service`

Expected: FAIL（缺少字段、方法或错误定义）。

- [ ] **Step 3: 实现 Service 与指标**

- `service.go`：新增错误定义、`retryMu sync.Mutex` 字段、`Send` 的 `GetNotificationByIdempotencyKey(ctx, in.ApplicationID, ...)` 与启停/幂等适配、`ExportNotifications`/`DeleteNotification` 包装；`dispatch` 捕获 `startedAt` 并调用 `persistDeliveryResult(..., startedAt, finishedAt)`。
- `applications.go`：`CreateApplication` 默认启用；实现 `UpdateApplication`；`RenameApplication` 委托更新名称。
- `send_keys.go`：`CreateSendKey` 拒绝停用应用；`FindSendKeyByHash` 成功后调用 `TouchSendKeyUsage`，失败仅 warning。
- `retry.go`：`RetryNotification` 按设计文档加锁、校验 processing/pending、筛选 failed、逐渠道解析当前渠道/发信配置、并发重试、记录尝试、重算通知状态、返回最新通知；不可用渠道记录 failed attempt。
- `metrics.go`：新增并注册 `NotificationRetriesTotal`。
- 修改 `persistDeliveryResult` 调用 `RecordDeliveryAttempt`。

Run: `go test ./internal/store ./internal/service`

Expected: PASS。

- [ ] **Step 4: 提交**

```bash
git add internal/service internal/metrics
git commit -m "feat(service): add application updates, scoped idempotency and manual retry"
```

---

### Task 3: HTTP API 接口、错误映射与测试

**Files:**
- Modify: `internal/httpapi/application_handlers.go`
- Modify: `internal/httpapi/handlers.go`
- Modify: `internal/httpapi/router.go`
- Modify: `internal/httpapi/send_key_handlers.go`
- Modify: `internal/httpapi/notification_handlers.go`
- Modify: `internal/httpapi/api_test.go`
- Modify: `internal/httpapi/audit_test.go`

**Interfaces:**
- `PATCH /api/v1/applications/{id}` 支持 `{"name"?: string, "enabled"?: bool}`
- Application/SendKey JSON 视图增加字段
- `GET /api/v1/notifications` 增加 `from/to/q/channel/delivery_status`
- `GET /api/v1/notifications/export`、`DELETE /api/v1/notifications/{id}`、`POST /api/v1/notifications/{id}/retry`
- 新 HTTP 错误映射：`409 notification_processing`、`409 no_failed_deliveries`

- [ ] **Step 1: 写 HTTP 测试**

`internal/httpapi/api_test.go`：
- `TestApplicationDisableAndUpdateAPI`：
  - PATCH 仅改名、仅禁用、同时改两者均返回 200 且对象字段正确；`{}`、空白名称返回 400；重名 409；不存在 404 application_not_found。
  - 禁用应用后该应用发送密钥调用 `GET /send/channels` 和 `POST /notifications` 返回 401；`POST /send-keys` 返回 400 invalid_request；管理员查询通知历史仍可见；启用后使用原密钥发送成功。
  - 发送密钥列表/创建响应包含 `enabled` 相关应用状态（密钥字段 `last_used_at`、`use_count`），鉴权后读取列表显示 `use_count >= 1`、`last_used_at != nil`。
- `TestNotificationSearchExportAndDeleteAPI`：
  - 使用 Store 构造多应用/多时间/多渠道通知与尝试；验证 `from`/`to`、`q`、`channel`、`delivery_status` 及同投递行组合筛选；非法 from/to/q/delivery_status/format 返回 400。
  - `GET /notifications/export?format=csv` 检查 `Content-Type`/`Content-Disposition`、表头、中文内容、渠道汇总、不包含 `channel_config` 或密钥；`format=json` 返回 `items` 带 deliveries/attempts 且每项无 `channel_config`；默认 format 为 csv。
  - `DELETE /notifications/{id}` 返回 204，再查 404；删除后同应用使用原幂等键可重新发送成功；发送密钥访问 export/delete/retry 返回 403。
- `TestRetryNotificationAPI`：发送失败 Webhook 通知后修复 Webhook，`POST /notifications/{id}/retry` 返回 200/成功状态和两条 attempts；再重试返回 409 no_failed_deliveries；不存在 404；手工构造 processing/pending 通知返回 409 notification_processing；校验指标增量为 retry/delivery 而非 notifications_total（使用 prometheus testutil 或 service 计数测试互补）。
- `TestIdempotencyScopeHTTP`：两个应用发送密钥使用同 `Idempotency-Key` 不同内容均 201；同应用同 key 不同内容 409；管理员密钥同 key 独立 201。
- 更新现有发送密钥/通知测试断言新 JSON 字段（缺失字段默认不破坏解码处无需修改）；`audit_test.go` 适配 PATCH/应用审计字段如涉及。

- [ ] **Step 2: 运行 HTTP 测试确认失败**

Run: `go test ./internal/httpapi`

Expected: FAIL（新路由缺失/字段缺失/错误码不符）。

- [ ] **Step 3: 实现 HTTP 层**

- `application_handlers.go`：`applicationView` 增加 `Enabled`；`createApplication` 响应 enabled；`renameApplication` 改为解析 `Name *string`/`Enabled *bool` 调用 `UpdateApplication`；审计记录更新后的名称/启用状态。
- `send_key_handlers.go`：视图与构造增加 `LastUsedAt *time.Time`、`UseCount int64`（创建响应也包含零值/null）。
- `notification_handlers.go`：
  - 抽取 `parseNotificationFilter(c) (model.NotificationFilter, error)` 处理现有 application_id/status/severity 与新增 from/to/q/channel/delivery_status 校验；
  - `listNotifications` 复用解析并保留分页；
  - 新增 `exportNotifications`：format 解析，生成 CSV（`encoding/csv`，表头 `id,application_id,application_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,channels`）或 JSON；设置 Content-Type/Content-Disposition；清除 `ChannelConfig`；文件名 UTC `notifications-YYYYMMDD-HHMMSS.csv|json`；
  - 新增 `deleteNotification`、`retryNotification`。
- `handlers.go`：`serviceError` 增加 `ErrNotificationProcessing` → 409 `notification_processing`，`ErrNoFailedDeliveries` → 409 `no_failed_deliveries`。
- `router.go`：在 `adminAPI` 注册 `GET /notifications/export`（放在 `/notifications/:id` 前）、`DELETE /notifications/:id`、`POST /notifications/:id/retry`。

Run: `go test ./internal/httpapi`

Expected: PASS。

- [ ] **Step 4: 提交**

```bash
git add internal/httpapi
git commit -m "feat(api): add app controls, notification filters/export/retry"
```

---

### Task 4: Web 管理台交互

**Files:**
- Modify: `web/app.js`
- Modify: `web/styles.css`
- Test: `node --check web/app.js` 与 JSDOM 冒烟（如有本地测试脚本）

- [ ] **Step 1: 应用页停用/轮换/使用统计**

在 `web/app.js`：
- 应用对象新增 `enabled`；`renderApplicationsPage` 每行显示启用/禁用徽标（如 `badge-success` 已启用 / `badge-muted` 已禁用），操作新增 `toggle-application`（禁用/启用，二次确认）：
  - 调用 `PATCH /applications/:id` `{"enabled": !app.enabled}`；成功后 `loadApplications()`；审计不涉及管理台。
  - 禁用的应用禁用/隐藏「新建密钥」「轮换」按钮；展开区查看/删除密钥保留。
- 密钥行显示 `最近使用` 列：有 `last_used_at` 时展示 `formatTime(last_used_at) · use_count 次`，否则「从未使用」；操作新增「轮换」`data-action="rotate-send-key" data-id`。
- `openSendKeyEditor(applicationId, sourceKey)` 记录 `editor.sourceKeyId/sourceKeyName/prefillAllowedChannels`；`renderSendKeyEditorModal` 标题/提示根据是否轮换变化，允许渠道 checkbox 对 `prefillAllowedChannels` 包含渠道 ID 或名称时置 `checked`；名称留空，占位改为 `例如：原名称-rotated`；过期时间留空。
- `handleSendKeySubmit` 保持使用 `editor.applicationId`，创建成功后记录轮换来源到 `state.newSendKey.rotateFromId/rotateFromName`；`renderNewSendKeyModal` 显示原密钥提示和「删除旧密钥」按钮（确认后调用 DELETE `/send-keys/{sourceId}`，成功后更新弹窗状态并 `loadApplications()`）。
- 新增相关 actions（`toggle-application`、`rotate-send-key`、`delete-rotated-source-key`）。

- [ ] **Step 2: 通知筛选/导出/删除/重试/尝试记录**

在 `web/app.js`：
- `emptyNotificationState().filters` 增加 `channel:'', deliveryStatus:'', from:'', to:'', q:''`；`loadNotifications` 并发获取 `/notifications?...`、`/applications`、`/channels`，参数包含 `channel`、`delivery_status`、`from`、`to`、`q`；保持应用/渠道下拉选项可用。
- 筛选表单增加渠道、投递状态、开始时间/结束时间（`datetime-local`）、关键词输入；`handleFilterSubmit` 转换 `from/to` 为 UTC ISO（ID 绑定 `filter-from`/`filter-to`），开始晚于结束提示并不提交；`reset-filters` 重置全部字段；必要时调整 `.filter-grid` CSS 使多字段布局可用。
- 通知记录卡片头部增加「导出 CSV」「导出 JSON」链接（`<a>`，带当前筛选查询参数，不含 limit/offset）；实现统一查询参数拼装函数供加载/导出复用。
- 通知详情 `renderNotificationDetail`：
  - 显示失败投递数量及「重试失败渠道（N）」按钮 `data-action="retry-notification" data-id`；点击调用 `POST /notifications/:id/retry`，更新 `state.detail.data` 并刷新通知列表；
  - 投递项渲染 attempts 历史（次数、状态、错误、开始/结束时间，可用 `<details>`）；
  - 详情增加「删除通知」按钮 `data-action="delete-notification" data-id`，确认后 DELETE、关闭弹窗、刷新列表。
- 补充 CSS：`.attempt-list`/`.attempt-item` 等样式，保证详情和嵌套面板可读。

- [ ] **Step 3: 验证并提交**

Run: `/tmp/opencode/node-v22.24.0-linux-x64/bin/node --check web/app.js`（不可用则 `node --check web/app.js`）

Expected: 退出码 0。若本地存在 `/tmp/opencode/ui-test`，运行/扩展 JSDOM 冒烟验证应用启停、轮换预填与删除旧密钥、通知筛选/导出链接/删除、重试按钮和尝试记录。

```bash
git add web/app.js web/styles.css
git commit -m "feat(web): add app governance, notification filters and retry UI"
```

---

### Task 5: E2E 覆盖新增功能

**Files:**
- Modify: `scripts/e2e_test.py`

- [ ] **Step 1: 扩展 E2E 流程**

在 `scripts/e2e_test.py`（在已有应用/发送密钥/通知流程基础上）增加：
- **应用停用/恢复**：创建第二个应用与密钥；禁用应用后密钥请求 401、在该应用创建新密钥 400，管理员仍可读取原通知；重新启用后原密钥恢复；更新应用启用的 PATCH 校验（空请求 400/不存在 404）。
- **密钥使用统计**：发送密钥请求成功后 `GET /send-keys` 对应 key `last_used_at` 非空且 `use_count` 增加。
- **作用域幂等**：两个应用密钥使用相同 `Idempotency-Key`、不同内容均 201；同应用同 key 不同内容 409；管理员同 key 独立。
- **通知检索/导出/删除**：用创建的不同通知验证 `q`、`channel`、`delivery_status`、`from`/`to`（宽范围）；导出 CSV 响应头/表头/内容且无 `channel_config`，导出 JSON 含 attempts；删除一条通知 204 后详情 404，再用同 key 发送可成功。
- **手动重试**：创建指向失败 mock Webhook 的渠道并发送一条失败通知；PATCH 渠道 URL 到成功 mock 路径后 POST retry，校验 200、通知成功、投递 attempts 两条（failed→success）；再次 retry 返回 409 no_failed_deliveries；权限校验发送密钥访问 retry/export/delete 返回 403。

- [ ] **Step 2: 运行 E2E**

Run: `python3 scripts/e2e_test.py --build`

Expected: `E2E 结果: PASS=N FAIL=0`（N 大于原 117，失败 0）。

- [ ] **Step 3: 提交**

```bash
git add scripts/e2e_test.py
git commit -m "test(e2e): cover app disable, scoped idempotency, filters and retry"
```

---

### Task 6: 文档与全量验证

**Files:**
- Modify: `docs/api.md`
- Modify: `docs/design.md`
- Modify: `README.md`
- Modify: `docs/integration.md`
- Modify: `docs/operations.md`
- Modify: `web/README.md`
- Modify: `AGENTS.md`

- [ ] **Step 1: 更新文档**

- `docs/api.md`：应用对象/`PATCH` 部分更新与启停语义/401/400；发送密钥 `last_used_at`/`use_count` 与轮换说明；通知查询新参数及错误码、同投递行匹配规则；导出接口参数/响应头/CSV 列/JSON 结构/不含 channel_config；删除通知；重试接口请求响应/409 错误/尝试结构；指标新指标说明。
- `docs/design.md`：应用停用/密钥使用/轮换、作用域幂等索引、通知筛选导出单删、投递尝试与手动重试、指标语义、迁移 012–014 与回滚边界；更新已知取舍（不自动重试/异步队列仍在后续）。
- `README.md`、`docs/integration.md`、`docs/operations.md`、`web/README.md`：管理台应用启停与轮换、发送密钥最近使用/次数、通知筛选导出删除/重试/尝试记录说明；运维升级数据保留与迁移 012–014/回滚提示。
- `AGENTS.md`：补充应用停用/轮换、作用域幂等、导出不泄露配置、重试与尝试记录安全约定。

- [ ] **Step 2: 全量验证**

Run:
```bash
test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 -shuffle=on ./...
govulncheck ./...
python3 scripts/e2e_test.py --build
node --check web/app.js
git diff --check
```
Expected: 所有命令退出码 0；`govulncheck` 输出 `No vulnerabilities found.`；E2E `FAIL=0`。

- [ ] **Step 3: 提交**

```bash
git add README.md AGENTS.md docs/api.md docs/design.md docs/integration.md docs/operations.md web/README.md
git commit -m "docs: document app governance, notification search and retry"
```
