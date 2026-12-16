# 应用与发送密钥归属实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 引入稳定的应用实体，让发送密钥归属应用可多密钥轮换，通知记录保存 `application_id` 并按应用查询历史。

**Architecture:** 新增 SQLite `applications` 表，重建 `send_keys` 增加 `application_id` 外键和应用内名称唯一约束，`notifications` 增加可空 `application_id` 并关联查询应用名称；发送密钥鉴权后把应用 ID 传入发送流程，管理台增加应用页、发送密钥应用选择和通知应用筛选。

**Tech Stack:** Go 1.27.5、Gin、SQLite（`modernc.org/sqlite`）、内嵌原生 JS Web 管理台、Python E2E 脚本。

**Spec:** `docs/superpowers/specs/2026-12-16-applications-send-keys-design.md`

## Global Constraints

- 不自动创建 tag、不发布 GitHub Release、不部署；完成后停在 `main` 并报告结果。
- Go 版本固定为 `go.mod` 的 `1.27.5`；数据库迁移文件固定为 `internal/store/migrations/011_applications.sql`。
- 管理员密钥不归属应用，管理员密钥和 Web 会话创建的通知 `application_id` 为空。
- 应用不提供删除；不提供自动轮换接口；发送密钥名称在应用内唯一；`Idempotency-Key` 保持全局唯一。
- 升级前旧通知 `application_id` 保持为空，不回溯归属；旧发送密钥自动迁移为同名同 ID 应用并继续可用。
- 不在日志、测试输出或响应中打印密钥明文、摘要、SMTP 密码或 Webhook 鉴权头。
- 每个任务结束前运行该任务列出的验证命令并提交。

## Review Focus

- 删除或过期发送密钥后，该密钥此前创建的通知仍归属原应用，按应用筛选仍可查到。
- 创建发送密钥时缺少、空白或不存在的 `application_id` 返回 `400 invalid_request`，不是数据库外键 500。
- 不同应用可以创建同名发送密钥；同一应用重名和应用重名返回 `409 conflict`。
- 管理员密钥/Web 会话创建的通知和升级前旧通知不归属任何应用，按应用筛选不会返回它们。
- 应用重命名后历史通知展示新名称，且按 `application_id` 筛选不受影响；发送密钥不能访问应用管理接口（返回 403）。

---

### Task 1: 数据模型、迁移 011、Store 与 Service 归属逻辑

**Files:**
- Create: `internal/store/migrations/011_applications.sql`
- Create: `internal/store/applications.go`
- Create: `internal/store/applications_test.go`
- Create: `internal/service/applications.go`
- Create: `internal/service/applications_test.go`
- Modify: `internal/model/model.go`
- Modify: `internal/store/store.go`
- Modify: `internal/store/send_keys.go`
- Modify: `internal/store/send_keys_test.go`
- Modify: `internal/store/sqlite.go`
- Modify: `internal/store/sqlite_test.go`
- Modify: `internal/store/migration_test.go`
- Modify: `internal/service/service.go`
- Modify: `internal/service/send_keys.go`
- Modify: `internal/service/send_keys_test.go`

**Interfaces:**
- `model.Application{ID, Name string; CreatedAt, UpdatedAt time.Time}`
- `model.SendKey` 新增 `ApplicationID string`、`ApplicationName string`
- `model.Notification` 新增 `ApplicationID string`、`ApplicationName string`；`model.NotificationFilter` 新增 `ApplicationID string`
- Store 接口新增 `CreateApplication(ctx, *model.Application) error`、`GetApplication(ctx, id) (*model.Application, error)`、`ListApplications(ctx) ([]model.Application, error)`、`UpdateApplication(ctx, *model.Application) error`
- Service 新增 `ErrApplicationNotFound`、`ApplicationInput{Name string}`、`ListApplications(ctx)`、`GetApplication(ctx, id)`、`CreateApplication(ctx, in)`、`RenameApplication(ctx, id, in)`
- `service.SendKeyInput` 新增 `ApplicationID string`；`service.SendInput` 新增 `ApplicationID string`

- [ ] **Step 1: 写应用持久层和迁移 011 失败测试**

在 `internal/store/applications_test.go` 写 `TestApplicationStoreLifecycle`：创建 `Application{ID:"app_1", Name:"支付系统", CreatedAt: now, UpdatedAt: now}`；重复名称 `CreateApplication` 返回 `ErrConflict`；`GetApplication("app_1")` 名称正确；`ListApplications` 按名称排序；`UpdateApplication` 改名并更新 `UpdatedAt`；不存在的 `GetApplication`/`UpdateApplication` 返回 `ErrNotFound`。

在 `internal/store/migration_test.go` 写 `TestMigration011MigratesLegacyKeysToApplications`：手工执行 `001`–`010` 迁移并记录 `schema_migrations`，插入两个旧 `send_keys` 记录（不同名称，其中一个带 `expires_at`）和一条旧通知；重新 `Open` 后断言：
- 生成两个 `applications`，每个应用 `id`、`name`、`created_at` 与对应旧发送密钥一致，`updated_at` 等于旧创建时间；
- 旧发送密钥 `application_id` 等于自身 `id`，原 `name`、`key_hash`、`key_hint`、`allowed_channels`、`expires_at`、`created_at` 不变；
- 旧通知 `ApplicationID == ""` 且 `ApplicationName == ""`；
- `schema_migrations` 包含 `011_applications.sql`；
- 再次 `Open` 不报错。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store -run 'TestApplicationStoreLifecycle|TestMigration011MigratesLegacyKeysToApplications'`

Expected: 编译失败（`model.Application` 不存在）或迁移失败。

- [ ] **Step 3: 实现模型、迁移和 Store 应用方法**

在 `internal/model/model.go` 添加 `Application`，并为 `Notification`/`NotificationFilter` 按 Interfaces 增加字段。为 `SendKey` 增加 `ApplicationID`（`json:"application_id"`）和 `ApplicationName`（`json:"application_name,omitempty"`）。

创建 `internal/store/migrations/011_applications.sql`：

```sql
CREATE TABLE IF NOT EXISTS applications (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

INSERT INTO applications (id, name, created_at, updated_at)
SELECT id, name, created_at, created_at FROM send_keys;

CREATE TABLE send_keys_new (
    id               TEXT PRIMARY KEY,
    application_id   TEXT NOT NULL REFERENCES applications(id),
    name             TEXT NOT NULL,
    key_hash         TEXT NOT NULL UNIQUE,
    key_hint         TEXT NOT NULL,
    allowed_channels TEXT NOT NULL DEFAULT '[]',
    expires_at       TEXT,
    created_at       TEXT NOT NULL,
    UNIQUE(application_id, name)
);

INSERT INTO send_keys_new
    (id, application_id, name, key_hash, key_hint, allowed_channels, expires_at, created_at)
SELECT id, id, name, key_hash, key_hint, allowed_channels, expires_at, created_at
FROM send_keys;

DROP TABLE send_keys;
ALTER TABLE send_keys_new RENAME TO send_keys;

ALTER TABLE notifications ADD COLUMN application_id TEXT REFERENCES applications(id);
CREATE INDEX IF NOT EXISTS idx_notifications_application_id ON notifications(application_id);
```

创建 `internal/store/applications.go` 实现四个应用方法（复用 `formatTimestamp`/`parseTimestamp`/`mapConstraintError`，列表 `ORDER BY name`，`UpdateApplication` 更新 `name, updated_at` 并在 `RowsAffected()==0` 返回 `ErrNotFound`）。在 `internal/store/store.go` 接口加入这四个方法。

Run: `go test ./internal/store -run 'TestApplicationStoreLifecycle|TestMigration011MigratesLegacyKeysToApplications'`

Expected: PASS。

- [ ] **Step 4: 写发送密钥归属和通知应用关联失败测试**

更新 `internal/store/send_keys_test.go`：先创建应用，`CreateSendKey` 使用 `ApplicationID`；断言 `GetSendKeyByHash`/`ListSendKeys` 返回 `ApplicationID` 与 `ApplicationName`；同一应用同名返回 `ErrConflict`；新增另一应用后同名密钥创建成功；列表按应用名、密钥名排序。把测试中的重复 hash 冲突也保留。

在 `internal/store/sqlite_test.go` 写 `TestNotificationApplicationAttributionAndFilter`：创建 `app_a`、`app_b`，插入一条 `ApplicationID:"app_a"` 通知、一条 `ApplicationID:"app_b"` 通知和一条无归属通知；断言 `GetNotification` 返回 `ApplicationID` 和当前 `ApplicationName`；`ListNotifications(NotificationFilter{ApplicationID:"app_a"})` 只返回 app_a 记录且 total=1；重命名 app_a 后 `GetNotification` 返回新 `ApplicationName`；无归属通知的 `ApplicationID`/`ApplicationName` 为空。

- [ ] **Step 5: 运行测试确认失败**

Run: `go test ./internal/store -run 'TestSendKeyStoreLifecycle|TestNotificationApplicationAttributionAndFilter'`

Expected: `CreateSendKey` 缺列/或 `ApplicationName` 等断言失败。

- [ ] **Step 6: 实现 Store 发送密钥与通知查询**

`internal/store/send_keys.go`：
- `CreateSendKey` 的 INSERT 增加 `application_id` 列并写入 `key.ApplicationID`。
- `GetSendKeyByHash`/`ListSendKeys` 查询 `send_keys k JOIN applications a ON a.id = k.application_id`，选出 `k.application_id` 与 `a.name AS application_name`；列表 `ORDER BY a.name, k.name`。
- `scanSendKey` 扫描 `ApplicationID`、`ApplicationName` 到模型。

`internal/store/sqlite.go`：
- `CreateNotification` 的 INSERT 增加 `application_id` 列，写入 `nullableString(notification.ApplicationID)`。
- `GetNotification` 和 `ListNotifications` 查询改为 `FROM notifications n LEFT JOIN applications a ON a.id = n.application_id`，额外选出 `COALESCE(n.application_id, '')`、`COALESCE(a.name, '')`；`ListNotifications` 的 where/count 使用 `n.` 前缀，并在 `filter.ApplicationID != ""` 时追加 `n.application_id = ?`。
- `scanNotification` 扫描新列并设置 `ApplicationID`、`ApplicationName`。

Run: `go test ./internal/store`

Expected: PASS。

- [ ] **Step 7: 写 Service 应用和密钥归属失败测试**

创建 `internal/service/applications_test.go`：
- `TestApplicationLifecycle`：创建应用自动生成非空 ID、trim 名称、`CreateApplication` 空名称/超过 100 字符返回 `ErrInvalidInput`、重名返回 `store.ErrConflict`、`ListApplications` 返回创建项、`GetApplication` 不存在的 ID 返回 `ErrApplicationNotFound`、`RenameApplication` 更新名称和 `UpdatedAt`，重名返回 `store.ErrConflict`，不存在返回 `ErrApplicationNotFound`。
- `TestSendKeyApplicationValidation`：`CreateSendKey` 缺少/空白 `ApplicationID` 返回 `ErrInvalidInput`；不存在的 `ApplicationID` 返回 `ErrInvalidInput`；创建密钥返回 `ApplicationID` 和 `ApplicationName`。

在 `internal/service/send_keys_test.go` 更新现有测试：每个 `CreateSendKey` 前先创建应用并传入 `ApplicationID`；`TestSendKeyExpiration` 等直接 seed `model.SendKey` 时也要 seed 应用并设置 `ApplicationID`。新增 `TestSendKeyRotationPreservesApplicationHistory`：创建应用和 log 渠道；创建密钥 A（允许渠道）→ 用 `ApplicationID: app.ID` 调用 `svc.Send` 发通知 1 → 删除 A → 创建密钥 B → 发通知 2 → `ListNotifications(NotificationFilter{ApplicationID: app.ID})` 返回 2 条且均归属该应用；无应用归属的通知不包含在结果中。

- [ ] **Step 8: 运行测试确认失败**

Run: `go test ./internal/service -run 'TestApplicationLifecycle|TestSendKeyApplicationValidation|TestSendKeyRotationPreservesApplicationHistory'`

Expected: 编译失败（`ErrApplicationNotFound`/`ApplicationInput`/新字段未定义）。

- [ ] **Step 9: 实现 Service 应用与归属逻辑**

在 `internal/service/service.go` 添加 `ErrApplicationNotFound = errors.New("application not found")` 和 `SendInput.ApplicationID`；构造通知时写入 `ApplicationID: in.ApplicationID`。

创建 `internal/service/applications.go`：`normalizeApplicationName` 做 trim、非空、`utf8.RuneCountInString <= 100` 校验；实现 `ListApplications`、`GetApplication`（把 `store.ErrNotFound` 映射 `ErrApplicationNotFound`）、`CreateApplication`、`RenameApplication`（校验、查询、更新时间、保存；`store.ErrNotFound` 映射 `ErrApplicationNotFound`，冲突保留 `store.ErrConflict`）。

在 `internal/service/send_keys.go`：`SendKeyInput` 增加 `ApplicationID`；`CreateSendKey` trim 后为空返回 `fmt.Errorf("%w: application_id is required", ErrInvalidInput)`，调用 `s.store.GetApplication`，`store.ErrNotFound` 返回 `fmt.Errorf("%w: application not found", ErrInvalidInput)`；构造密钥时设置 `ApplicationID` 和 `ApplicationName`。

Run: `go test ./internal/store ./internal/service`

Expected: PASS。

- [ ] **Step 10: 提交**

```bash
git add internal/model/model.go internal/store internal/service
git commit -m "feat(applications): persist applications and key ownership"
```

---

### Task 2: HTTP API 应用接口、鉴权归属与通知筛选

**Files:**
- Create: `internal/httpapi/application_handlers.go`
- Modify: `internal/httpapi/handlers.go`
- Modify: `internal/httpapi/middleware.go`
- Modify: `internal/httpapi/router.go`
- Modify: `internal/httpapi/send_key_handlers.go`
- Modify: `internal/httpapi/notification_handlers.go`
- Modify: `internal/httpapi/api_test.go`
- Modify: `internal/httpapi/audit_test.go`

**Interfaces:**
- 应用接口（仅管理员）：`GET/POST /api/v1/applications`、`GET/PATCH /api/v1/applications/:id`
- `sendKeyView`/`createdSendKeyView` 增加 `application_id`、`application_name`
- 鉴权上下文新增 `authApplicationIDKey = "auth_application_id"` 和 `authApplicationIDFrom(c *gin.Context) string`
- `GET /api/v1/notifications?application_id=...` 筛选

- [ ] **Step 1: 写/更新 HTTP 测试**

在 `internal/httpapi/api_test.go` 增加辅助函数 `createTestApplication(t *testing.T, api *testAPI, name string) string`（调用 `POST /api/v1/applications`，要求 `201`，解码 `id`）。

新增 `TestApplicationsAndKeyRotationAttribution`：
- 创建应用 A、B；`GET /applications` 列表包含两者并按名称排序；`GET /applications/:id` 返回正确对象；重名 `POST`/`PATCH` 返回 `409`；`GET/PATCH` 不存在返回 `404 application_not_found`；空名称返回 `400`；
- 创建发送密钥时缺少/空白/不存在 `application_id` 返回 `400 invalid_request`；在 A、B 下创建同名密钥 `primary` 均成功，A 下再次创建同名 `primary` 返回 `409`；创建响应和 `GET /send-keys` 包含 `application_id`、`application_name`；
- 发送密钥访问 `GET /applications`、`POST /applications`、`PATCH /applications/:id` 返回 `403`；
- 用 A 的密钥发送通知，响应包含 A 的 `application_id`/`application_name`；删除该密钥后再次使用返回 `401`；在 A 下创建新密钥发送第二条通知；`GET /notifications?application_id=<A>` 返回这两条且 total=2；`GET /notifications?application_id=<B>` 为空；`GET /notifications/<id>` 返回应用字段；
- 用管理员密钥直接 `POST /notifications`（不带发送密钥）创建无归属通知，响应无应用字段且按 A 筛选不包含它；
- `PATCH /applications/<A>` 改名后，`GET /notifications/<id>` 返回新的 `application_name`，按 A 筛选仍返回两条。

更新 `internal/httpapi/api_test.go` 中所有 `POST /api/v1/send-keys` 和直接 `api.st.CreateSendKey`：
- `TestSendOnlyAPIKeyPermissions`、`TestSendKeyChannelAllowlist`、`TestAdminKeyManagementAndPermissions`、`TestKeyExpiryValidationAndEnforcement`、`TestKeyExpiryNullAndTimezoneNormalization`、`TestSendKeyManagementAndAuthentication`、`TestSendKeysHaveIndependentRateLimits`：先创建测试应用并传 `application_id`；直接 seed 密钥时先 `CreateApplication` 并设置 `ApplicationID`；`TestSendKeyManagementAndAuthentication` 增加缺 `application_id` 返回 400 的断言；`TestKeyExpiryValidationAndEnforcement` 的错误用例都带有效 `application_id`，并验证删除过期密钥后列表不包含但不影响应用。

更新 `internal/httpapi/audit_test.go`：创建发送密钥前先 `POST /applications` 获取 `application_id`；断言日志包含 `application audit`、`send key audit` 中有 `application_id`，且不包含密钥明文/摘要。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi`

Expected: 新测试因 `/applications` 404、发送密钥缺 `application_id` 返回 400 等失败。

- [ ] **Step 3: 实现 HTTP 应用接口和路由**

创建 `internal/httpapi/application_handlers.go`：`applicationView`（`id`/`name`/`created_at`/`updated_at`）及 `newApplicationView`；实现 `listApplications`、`getApplication`、`createApplication`、`renameApplication`、`auditApplication`。请求体结构体 `{Name string \`json:"name"\`}`；创建返回 `201`，重命名返回 `200`，列表返回 `{"items":[...]}`。

`internal/httpapi/handlers.go` 的 `serviceError` 增加 `errors.Is(err, service.ErrApplicationNotFound)` → `404 application_not_found` / `"application not found"`。

`internal/httpapi/router.go` 在 `adminAPI` 注册：
```go
adminAPI.GET("/applications", handlers.listApplications)
adminAPI.POST("/applications", handlers.createApplication)
adminAPI.GET("/applications/:id", handlers.getApplication)
adminAPI.PATCH("/applications/:id", handlers.renameApplication)
```

- [ ] **Step 4: 实现发送密钥归属和鉴权上下文**

`internal/httpapi/send_key_handlers.go`：`sendKeyView`、`createdSendKeyView` 及其构造增加 `ApplicationID string \`json:"application_id"\``、`ApplicationName string \`json:"application_name"\``；创建请求增加 `ApplicationID string \`json:"application_id"\`` 并传给 `service.SendKeyInput`；`auditSendKey` 增加 `applicationID` 参数并记录 `"application_id", applicationID`（删除时传空字符串）。

`internal/httpapi/middleware.go`：增加 `authApplicationIDKey`；发送密钥鉴权成功后 `c.Set(authApplicationIDKey, key.ApplicationID)`；增加 `authApplicationIDFrom(c) string`。管理员密钥和 Web 会话不设置该值。

- [ ] **Step 5: 实现通知归属和筛选**

`internal/httpapi/notification_handlers.go`：`sendNotification` 在 `authScopeSend` 时同时设置 `input.ApplicationID = authApplicationIDFrom(c)`；`listNotifications` 读取 `strings.TrimSpace(c.Query("application_id"))` 写入 `filter.ApplicationID`。

- [ ] **Step 6: 运行测试**

Run: `go test ./internal/httpapi`

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal/httpapi
git commit -m "feat(api): add applications endpoints and notification attribution"
```

---

### Task 3: Web 管理台应用页、发送密钥应用选择、通知应用展示

**Files:**
- Modify: `web/app.js`
- Modify: `web/styles.css`（仅在需要补充布局样式时改动）
- Test: 语法检查 `node --check web/app.js`

**Interfaces:**
- 路由集合增加 `applications`；导航增加「应用」入口
- `state` 增加 `applications`、`applicationsLoading`、`applicationsLoaded`、`applicationsError`、`applicationEditor`
- 通知筛选 `filters` 增加 `applicationId`

- [ ] **Step 1: 实现应用页面与状态**

在 `web/app.js`：
- `ROUTES` 增加 `'applications'`；`renderShell` 页面元信息和导航增加应用入口（放在「发送密钥」前）；`renderPage` 路由到 `renderApplicationsPage`。
- `state` 和 `clearSession` 增加/重置应用相关状态；`emptyNotificationState().filters` 增加 `applicationId: ''`。
- `ensureRouteData` 中 `route === 'applications'` 时调用 `loadApplications()`。
- 新增 `loadApplications()`：并发请求 `/applications`、`/send-keys`、`/channels`、`/senders`，更新 `state.applications`、`state.sendKeys`、`state.channels`、`state.senders` 和加载/错误状态，路由仍为 `applications` 时重绘。
- 修改 `loadSendKeys()` 的并发请求增加 `/applications` 并更新 `state.applications`。
- 新增 `renderApplicationsPage()`：加载/错误/空状态；表格列为名称、ID、密钥数、创建时间、更新时间、操作；密钥数用 `state.sendKeys.filter(k => k.application_id === app.id).length`；操作按钮 `data-action="rename-application"`、`data-action="new-application-key"`，工具栏「刷新」`refresh-applications` 和「新建应用」`new-application`。

- [ ] **Step 2: 实现应用编辑弹窗和发送密钥归属**

在 `web/app.js`：
- 新增 `openApplicationEditor(application)`、`renderApplicationEditorModal()`、`handleApplicationSubmit(form)`：表单 `data-form="application"`、输入框 `application-name`、错误区 `application-error`；创建调 `POST /applications`，重命名调 `PATCH /applications/:id`；成功后重载应用并显示提示。
- `renderModal`、`closeModal`、`openSendKeyEditor` 等所有打开/关闭弹窗函数互斥清空 `state.applicationEditor`；`keydown` 的 Escape 条件包含 `state.applicationEditor`。
- `renderSendKeyEditorModal()` 增加必填应用下拉框 `send-key-application`，选项来自 `state.applications`，默认选中 `state.sendKeyEditor.applicationId`；无应用时显示“请先到「应用」页面创建应用”且禁用提交；名称提示改为“同一应用内名称唯一”。
- `openSendKeyEditor(applicationId)` 记录 `applicationId: applicationId || ''`；`handleSendKeySubmit` 读取 `valueOf('send-key-application')`，缺省报“请选择应用”，请求体新增 `application_id`。
- `renderNewSendKeyModal()` 展示所属应用名称。
- `renderSendKeysPage()` 增加「所属应用」列显示 `key.application_name`；空状态说明应用内密钥；工具栏提示先创建应用。
- 新增 actions：`refresh-applications` → `loadApplications()`，`new-application` → `openApplicationEditor(null)`，`rename-application` → 查找应用并 `openApplicationEditor(app)`，`new-application-key` → `openSendKeyEditor(element.dataset.id)`；`handleAction` 和 `submit` 事件接线新增 `application` 表单。

- [ ] **Step 3: 实现通知应用展示和筛选**

在 `web/app.js`：
- `loadNotifications()` 并发请求通知和 `/applications`，更新 `state.applications`；请求参数包含 `if (state.notifications.filters.applicationId) params.set('application_id', ...)`。
- `renderNotificationsPage()` 表格新增「应用」列显示 `item.application_name || '—'`；筛选区新增 `<select id="filter-application">`，选项为「全部应用」加各应用名称；`handleFilterSubmit` 读取 `applicationId`；`reset-filters` 重置 `status: ''`, `severity: ''`, `applicationId: ''`。
- `renderNotificationDetail()` 的 meta 区域在有 `application_id`/`application_name` 时展示「应用」名称与 ID；`renderSendResult()` 可选展示应用名称。

- [ ] **Step 4: 验证并提交**

Run: `/tmp/opencode/node-v22.24.0-linux-x64/bin/node --check web/app.js`（若不可用则 `node --check web/app.js`）

Expected: 无输出、退出码 0。

```bash
git add web/app.js web/styles.css
git commit -m "feat(web): add application management and key attribution"
```

---

### Task 4: E2E 应用轮换与通知归属流程

**Files:**
- Modify: `scripts/e2e_test.py`

**Interfaces:**
- 所有 `POST /api/v1/send-keys` 请求体增加 `application_id`

- [ ] **Step 1: 更新 E2E 测试流程**

在 `scripts/e2e_test.py`：
- 在创建管理员密钥并验证管理员接口后，通过管理员客户端创建应用 `POST /api/v1/applications`，名称 `f"e2e-app-{self.suffix}"`，检查 `201`、记录 `app_id`、名称匹配；检查 `GET /api/v1/applications` 列表包含该应用。
- 3.5 发送密钥权限测试、3.6 托管发送密钥、3.7 过期时间段的所有 `POST /api/v1/send-keys` 请求体加入 `"application_id": app_id`；在 3.5 检查创建响应 `application_id == app_id` 和 `application_name`。
- 3.6 在已有托管密钥发送成功后，记录两条由发送密钥发出的通知 ID；补充轮换步骤：管理员删除旧托管密钥后，在同一 `app_id` 下创建新发送密钥 `managed-rotated-{suffix}`，发送一条通知；查询 `GET /api/v1/notifications?application_id={app_id}`，校验返回包含轮换前后两条通知且 `application_id == app_id`、`application_name == f"e2e-app-{self.suffix}"`，同时不包含 3.1 管理员密钥创建的早期通知。
- 3.7 非法过期时间用例仍需携带有效 `application_id`，确保覆盖的是过期时间校验。

- [ ] **Step 2: 构建并运行 E2E**

Run: `python3 scripts/e2e_test.py --build`

Expected: 末尾 `E2E 结果: PASS=N FAIL=0`（N 不少于原 112，失败数 0）。

- [ ] **Step 3: 提交**

```bash
git add scripts/e2e_test.py
git commit -m "test(e2e): cover application key rotation and attribution"
```

---

### Task 5: 文档更新与全量验证

**Files:**
- Modify: `docs/api.md`
- Modify: `docs/design.md`
- Modify: `README.md`
- Modify: `docs/integration.md`
- Modify: `docs/operations.md`
- Modify: `web/README.md`
- Modify: `AGENTS.md`

- [ ] **Step 1: 更新接口与架构文档**

- `docs/api.md`：新增「应用」接口章节（对象字段、列表/详情/创建/重命名、错误码、无删除）；更新发送密钥章节（`application_id` 必填、应用内名称唯一、响应 `application_id`/`application_name`、轮换说明、删除密钥不影响历史）；更新鉴权/通知章节（发送密钥通知归属应用、管理员密钥/会话/旧通知无归属、`application_id` 查询参数）；常见状态码补充应用相关 400/404/409 说明。
- `docs/design.md`：组件/数据模型/安全边界补充应用与发送密钥归属、通知 `application_id`、迁移 011；把「已知取舍」中“密钥轮换/多密钥支持后续按需引入”改为已支持应用内多密钥和手动轮换，并说明管理员密钥不归属应用、应用不可删除、幂等键全局唯一。
- `README.md`、`docs/integration.md`、`web/README.md`、`docs/operations.md`：补充先创建应用再创建发送密钥、管理台应用页面、密钥轮换流程（同应用新建 → 切换 → 删除旧密钥）、通知按应用查询、升级保留数据与迁移 011 说明，并写明回滚边界（旧版本可读既有密钥和发送/删除，但无法新建发送密钥；完整回滚需同时恢复升级前数据备份）；更新密钥管理相关描述，删除过期或与实现不符的表述。
- `AGENTS.md`：安全约定补充发送密钥归属应用、提示类名称在应用内唯一、通知记录保存 `application_id`、管理员密钥独立。

- [ ] **Step 2: 全量验证**

Run:
```bash
test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 -shuffle=on ./...
govulncheck ./...
python3 scripts/e2e_test.py --build
node --check web/app.js
git diff --check
```
Expected: 所有命令退出码 0；`go test` 全部包通过；`govulncheck` 输出 `No vulnerabilities found.`；E2E `FAIL=0`；`git diff --check` 无输出。

- [ ] **Step 3: 提交**

```bash
git add README.md AGENTS.md docs/api.md docs/design.md docs/integration.md docs/operations.md web/README.md
git commit -m "docs: document applications and send-key attribution"
```
