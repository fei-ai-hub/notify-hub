# notify-hub 项目 AI 协作约定

本文件补充组织规约，优先级低于 `fei-ai-hub/ai-develop` 中的组织级约定。

## 会话启动

- 每次新会话或新任务开始时执行 `/home/xpf/.config/opencode/sync-skills.sh`，同步组织技能和文档；同步失败必须报告，不得静默跳过。
- 修改共享技能仓库 `fei-ai-hub/ai-develop` 前必须取得用户明确确认。

## 项目概览

- 统一通知网关：HTTP API 接收通知，投递到 Webhook、SMTP 邮件或本地日志渠道，SQLite 记录通知与投递结果；应用作为稳定调用方主体归属发送密钥和通知历史。
- 入口：`cmd/notify-hub`；业务代码：`internal/`；API 文档：`docs/api.md`；设计说明：`docs/design.md`；部署运维：`docs/operations.md`。
- 版本：`v0.6.0`。版本号由 `Makefile` / Compose build arg `VERSION` 注入。

## 开发命令

```bash
make check          # gofmt + go vet + go test
make test-race      # 竞态检测
make vulncheck      # govulncheck
make test-e2e       # 使用现有 notify-hub:e2e 镜像运行 E2E
make test-e2e-build # 从当前源码构建后运行 E2E
```

- Go 版本固定为 `go.mod` 中的 `1.27.5`。
- 修复 bug 时先补能复现问题的测试。
- 不提交 `.env`、`data/`、`bin/`、SQLite 文件或测试生成的 `__pycache__`。

## 部署红线

- 生产部署只使用 `compose.yaml`，镜像必须是 `ghcr.io/fei-ai-hub/notify-hub:vX.Y.Z`。
- 部署节点只执行 `docker compose pull && docker compose up -d`。禁止 `git clone`、`docker build`、`docker compose build`、`--build` 或项目构建脚本。
- 本地开发使用 `compose.dev.yaml` 覆盖文件或 `make up`，不得把 `build:` 加回生产 `compose.yaml`。
- 持久化数据必须 bind mount 到宿主机目录，默认 `/srv/notify-hub/data`，通过 `NOTIFY_DATA_DIR` 覆盖。禁止命名卷和匿名卷。
- 数据目录属主为容器用户 `10001:10001`。
- 升级默认必须保留现有数据库和数据目录内容；只有用户明确指示“不保留数据”时，才可重建、清空或丢弃现有数据。
- 发布使用组织 reusable workflow `fei-ai-hub/.github/.github/workflows/ghcr-publish.yml@main`。默认分支 push 只运行 CI 测试（本项目未启用 `:main` 开发镜像，不发布镜像）；发布非 draft、非 prerelease 的 GitHub Release（tag `vX.Y.Z`）后才发布 `vX.Y.Z` + `latest` 多架构镜像并校验 package Public；单纯推送 `v*` tag 不发布镜像。
- **禁止自动发布 Release**：未收到用户/维护者明确发布指令前，不得创建或推送 `vX.Y.Z` tag，不得创建或发布 GitHub Release，也不得自动执行发布版本号升级提交；完成开发/修复后应停在默认分支并等待指令。
- 版本号和发布节奏遵循组织发布规约：使用语义化版本 `vMAJOR.MINOR.PATCH`（0.x 阶段 bug/安全/依赖修复为 PATCH，新功能/API/配置为 MINOR，行为变化、DB migration 或配置/API 不兼容为 MINOR）；纯文档、测试、CI 或无行为变化的内部重构不发版。预发布使用 `vX.Y.Z-rc.N` 并标记 prerelease，不更新 `latest`、不部署生产；已发布 tag 不可移动、删除或重打，发错版本用下一个 PATCH 修正。
- tag 必须打在通过 CI 的默认分支提交上，且必须经过用户明确发布指令后再打 annotated tag 并创建 Release。Release notes 按 `docs/release-notes-template.md` 编写：标题 `<repo> vX.Y.Z`、分类小节、上一个 Release/tag 到当前 tag 的全部 commit（7 位短 SHA）、完整对比链接和镜像地址。

## 安全约定

- API Key：管理员 API 密钥和发送密钥只能通过管理台或管理员 API（`/api/v1/admin-keys`、`/api/v1/send-keys`）创建，不从环境变量读取；管理员密钥默认关闭，仅在需要程序化管理时由管理员会话创建。发送密钥必须归属已存在的应用（`/api/v1/applications`），同一应用可多密钥轮换、名称在应用内唯一，不同应用可同名；应用不提供删除；管理员密钥不归属应用。
- 通知归属：使用发送密钥创建的通知保存 `application_id`，列表/详情返回 `application_id`/`application_name` 并支持按 `application_id` 筛选；删除或过期密钥只吊销鉴权，不删除通知、不影响应用历史；管理员密钥、Web 会话与升级前旧通知不归属应用；应用重命名即时反映当前名称。
- 管理员密钥和发送密钥完整密钥只在创建响应中返回一次，数据库只保存 SHA-256 摘要；禁止在列表、日志、错误响应和审计日志中输出完整密钥或摘要；删除密钥后立即失效。
- Web 管理台使用用户名密码登录（默认 `admin` / `notify-hub`，首次登录强制改密，新密码至少 12 字符），会话 Cookie 使用 HttpOnly + SameSite=Strict，非安全方法校验 `X-CSRF-Token`；API Key 继续用于 API 客户端。
- 不在日志、错误响应、测试输出中打印密钥、邮件密码或 Webhook 鉴权头。
- 渠道配置与共享发信配置（含 SMTP 密码、Webhook 鉴权头）必须使用 `NOTIFY_SECRET_KEY` / `NOTIFY_SECRET_KEY_FILE` 提供的 32 字节密钥以 AES-256-GCM 加密后存入 SQLite；禁止回退到明文存储。密钥丢失后无法解密，需单独备份。
- 邮件 SMTP 发送端必须保存在共享发信配置中，邮件渠道只允许保存 `sender_id` 和收件人 `to`；禁止在邮件渠道内联 SMTP 字段，禁止删除仍被渠道引用的发信配置。
- 发送通知必须显式提供非空 `channels`（至少一个渠道，禁止隐式广播）；`GET /send/channels` 仅返回当前密钥可投递的启用渠道（`id`/`name`/`type`，不含配置）。
- Webhook 默认拒绝私网、回环和链路本地目标；确需访问内网时显式配置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`。
- 修改鉴权、限流、请求体限制、SSRF 策略时必须同步更新测试和文档。
