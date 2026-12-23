# notify-hub 项目 AI 协作约定

本文件补充组织规约，优先级低于 `fei-ai-hub/ai-develop` 中的组织级约定。

## 会话启动

- 每次新会话或新任务开始时执行 `/home/xpf/.config/opencode/sync-skills.sh`，同步组织技能和文档；同步失败必须报告，不得静默跳过。
- 修改共享技能仓库 `fei-ai-hub/ai-develop` 前必须取得用户明确确认。

## 项目概览

- 统一通知网关：HTTP API 接收通知，投递到 Webhook、SMTP 邮件、IM 推送桥或本地日志渠道，SQLite 记录通知与投递结果；应用作为稳定调用方主体归属发送密钥和通知历史。
- 入口：`cmd/notify-hub`；业务代码：`internal/`；API 文档：`docs/api.md`；设计说明：`docs/design.md`；部署运维：`docs/operations.md`。
- 版本：`v0.9.1`。版本号由 `Makefile` / Compose build arg `VERSION` 注入。

## 开发命令

```bash
make check          # gofmt + go vet + go test
make test-race      # 竞态检测
make vulncheck      # govulncheck
make test-e2e       # 使用现有 notify-hub:e2e 镜像运行 E2E
make test-e2e-build # 从当前源码构建后运行 E2E
```

- Go 版本固定为 `go.mod` 中的 `1.27.5`。
- 浏览器端到端测试：`scripts/ui_test.mjs`（Playwright，CI `browser-e2e` job）在全新数据库实例上运行，覆盖登录/强制改密、渠道、应用启停与密钥轮换、通知筛选/导出/重试/删除等关键 UI 路径；修改 `web/app.js` 后应同步维护并验证。
- 修复 bug 时先补能复现问题的测试。
- 不提交 `.env`、`data/`、`bin/`、SQLite 文件或测试生成的 `__pycache__`。

## 部署红线

- 生产部署只使用 `compose.yaml`，镜像必须是 `ghcr.io/fei-ai-hub/notify-hub:vX.Y.Z`。
- 部署节点只执行 `docker compose pull && docker compose up -d`。禁止 `git clone`、`docker build`、`docker compose build`、`--build` 或项目构建脚本。
- 本地开发使用 `compose.dev.yaml` 覆盖文件或 `make up`，不得把 `build:` 加回生产 `compose.yaml`。
- 持久化数据必须 bind mount 到宿主机目录，默认 `/srv/notify-hub/data`，通过 `NOTIFY_DATA_DIR` 覆盖。禁止命名卷和匿名卷。
- 数据目录属主为容器用户 `10001:10001`。
- 升级默认必须保留现有数据库和数据目录内容；只有用户明确指示“不保留数据”时，才可重建、清空或丢弃现有数据。
- 发布使用组织 reusable workflow `fei-ai-hub/.github/.github/workflows/ghcr-publish.yml@main`。默认分支 push/PR 只运行 CI 测试（`test`/`e2e`/`browser-e2e`，本项目未启用 `:main` 开发镜像，不发布镜像）；稳定版发布采用 tag 驱动：维护者先提交版本号变更并推送 `main`，等待/通过 CI 后创建 annotated tag `vX.Y.Z` 并推送；tag push（或对已有 tag 手动 `workflow_dispatch --ref vX.Y.Z` 重跑）触发 `release` workflow，校验 tag 存在且为稳定版 annotated tag、指向 `main` 提交、仓库版本声明与 tag 一致、该提交 `ci.yml` push 运行中 `test`/`e2e`/`browser-e2e` 全部成功（未完成时最多等待 30 分钟）后，幂等确保非 draft、非 prerelease 的 GitHub Release 存在，并直接以 tag ref 调用组织 reusable workflow 发布 `vX.Y.Z` + `latest` 多架构镜像并校验 package Public；仅校验 tag 存在不够。
- **禁止自动发布 Release**：未收到用户/维护者明确发布指令前，不得创建或推送 `vX.Y.Z` tag，不得创建或发布 GitHub Release，也不得自动执行发布版本号升级提交；完成开发/修复后应停在默认分支并等待指令。
- 版本号和发布节奏遵循组织发布规约：使用语义化版本 `vMAJOR.MINOR.PATCH`（0.x 阶段 bug/安全/依赖修复为 PATCH，新功能/API/配置为 MINOR，行为变化、DB migration 或配置/API 不兼容为 MINOR）；纯文档、测试、CI 或无行为变化的内部重构不发版。预发布使用 `vX.Y.Z-rc.N` 并标记 prerelease，不更新 `latest`、不部署生产；已发布 tag 不可移动、删除或重打，发错版本用下一个 PATCH 修正。
- tag 必须打在通过 CI 的默认分支提交上，且必须经过用户明确发布指令后再用 annotated tag 创建并推送 `vX.Y.Z` 触发 `release` workflow（不得用 GitHub Release 页面轻量建 tag；已发布 tag 不可移动/删除/重打）。Release notes 按 `docs/release-notes-template.md` 编写：标题 `<repo> vX.Y.Z`、分类小节、上一个 Release/tag 到当前 tag 的全部 commit（7 位短 SHA）、完整对比链接和镜像地址；tag push 触发时由 `scripts/generate_release_notes.py` 自动生成，已有 Release 不会被覆盖；可在 Release 尚未创建时用 `workflow_dispatch --ref vX.Y.Z` 传入自定义 `release_notes`。`release` job 使用 `release` GitHub Environment 便于管理员配置 required reviewers。

## 安全约定

- API Key：管理员 API 密钥和发送密钥只能通过管理台或管理员 API（`/api/v1/admin-keys`、`/api/v1/send-keys`）创建，不从环境变量读取；管理员密钥默认关闭，仅在需要程序化管理时由管理员会话创建。发送密钥必须归属已存在且启用的应用（`/api/v1/applications`），同一应用可多密钥轮换、名称在应用内唯一，不同应用可同名；应用不提供删除，但支持启用/停用；管理员密钥不归属应用。
- 应用停用与密钥统计：`PATCH /api/v1/applications/{id}` 部分更新 `name`/`enabled`（至少提供一个）；停用应用的发送密钥鉴权统一返回 `401`，停用期间新建发送密钥返回 `400 invalid_request`，密钥/历史/配置保留，重新启用后未过期密钥恢复可用，停用应用密钥仍可在 `/send-keys` 查看和删除。发送密钥每次鉴权成功更新 `last_used_at` 并递增 `use_count`（统计失败仅 warning 不阻塞鉴权）；管理台轮换预填原允许渠道且不自动删除旧密钥，删除旧密钥需确认。
- 通知归属：使用发送密钥创建的通知保存 `application_id`，列表/详情返回 `application_id`/`application_name` 并支持按 `application_id` 筛选；删除、过期密钥或停用应用只吊销鉴权，不删除通知、不影响应用历史；管理员密钥、Web 会话与升级前旧通知不归属应用；应用重命名即时反映当前名称。
- 幂等作用域：幂等键按 `(COALESCE(application_id,''), idempotency_key)` 隔离；发送密钥作用域为其应用，管理员/Web 会话共享空作用域；不同应用可复用同一 key 且互不重放/冲突；同一作用域相同内容重放、不同内容返回 `409`。删除通知或渠道级联删除通知、过期清理时释放对应幂等键。
- 通知检索/导出/删除：列表筛选 `from`/`to`（RFC3339 闭区间，`from` 不晚于 `to`）、`q`（标题/内容 ASCII 大小写不敏感子串，最长 100 字符）、`channel` 与 `delivery_status` 以 AND 组合；同时提供 `channel` 与 `delivery_status` 时必须匹配同一条投递记录。`GET /notifications/export` 仅管理员可用，`format=csv|json`（默认 csv），复用全部筛选、忽略分页，响应带附件头；CSV 列固定为 `id,application_id,application_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,channels`，JSON 为 `{"items":[...]}`（含 deliveries/attempts）；两种格式均不得导出 `channel_config`。`DELETE /notifications/{id}` 与 `DELETE /channels/{id}` 均仅管理员可用，与手动重试串行；关联通知 `processing` 或含 `pending` 投递时返回 `409 notification_processing`，成功时事务级联删除投递/尝试并释放幂等键。导出按小批次流式读取/写出，避免整批驻留内存和并发连接池死锁；CSV 对公式起始字符（`=+-@` 含前导空白及制表符/回车）加单引号前缀防止表格公式注入，JSON 保留原值。
- 投递尝试与手动重试：投递结果通过 `RecordDeliveryAttempt` 更新并追加 `delivery_attempts`（启动恢复同步处理待处理尝试；迁移 `014` 回填既有投递）。`POST /notifications/{id}/retry` 仅管理员可用，同步串行重试全部 `failed` 投递并使用当前渠道配置（渠道删除/禁用或发信配置不可用时记录失败尝试）；通知 `processing` 或含 `pending` 投递返回 `409 notification_processing`，无失败返回 `409 no_failed_deliveries`，不存在返回 `404`；返回 200 最新通知并重算状态。重试不增加 `notify_hub_notifications_total`，增加 `notify_hub_deliveries_total`/`notify_hub_deliveries_in_flight` 与 `notify_hub_notification_retries_total{status}`；尝试记录与重试日志不得输出完整密钥、摘要、邮件密码或 Webhook 鉴权头。
- 管理员密钥和发送密钥完整密钥只在创建响应中返回一次，数据库只保存 SHA-256 摘要；禁止在列表、日志、错误响应和审计日志中输出完整密钥或摘要；删除密钥后立即失效。
- Web 管理台使用用户名密码登录（默认 `admin` / `notify-hub`，首次登录强制改密，新密码至少 12 字符），会话 Cookie 使用 HttpOnly + SameSite=Strict，非安全方法校验 `X-CSRF-Token`；API Key 继续用于 API 客户端。
- 不在日志、错误响应、测试输出中打印密钥、邮件密码或 Webhook 鉴权头。
- 渠道配置与共享发信配置（含 SMTP 密码、Webhook 鉴权头、IM 推送桥密钥）必须使用 `NOTIFY_SECRET_KEY` / `NOTIFY_SECRET_KEY_FILE` 提供的 32 字节密钥以 AES-256-GCM 加密后存入 SQLite；禁止回退到明文存储。密钥丢失后无法解密，需单独备份。
- IM 推送桥渠道类型 `im_push_bridge`：配置 `url` 为上游 DSH `im-push-bridge` 的完整 `/send` 端点（http/https，禁止 userinfo）、只写敏感字段 `secret`（至少 16 字符，经 `x-push-secret` 发送，API 响应为 `***`，PATCH 省略或回传 `***` 保留原密钥）、可选 `timeout_seconds`（1-120，默认 10）。请求体为 `{"text":"<title>\n<content>"}`，按 UTF-16 最多 4000 字符，超限失败不截断；禁止重定向，仅 2xx 视为成功（显式 `sent=false` 或非 `confirmed` 状态失败），错误响应最多记录 512 字节且必须脱敏密钥；与 Webhook 共用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 白名单策略。
- 邮件 SMTP 发送端必须保存在共享发信配置中，邮件渠道只允许保存 `sender_id` 和收件人 `to`；禁止在邮件渠道内联 SMTP 字段，禁止删除仍被渠道引用的发信配置。
- 发送通知必须显式提供非空 `channels`（至少一个渠道，禁止隐式广播）；`GET /send/channels` 仅返回当前密钥可投递的启用渠道（`id`/`name`/`type`，不含配置）。
- Webhook 与 IM 推送桥默认拒绝私网、回环和链路本地目标；确需访问内网时显式配置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`。
- 修改鉴权、限流、请求体限制、SSRF 策略时必须同步更新测试和文档。
