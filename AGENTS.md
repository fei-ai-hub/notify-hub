# notify-hub 项目 AI 协作约定

本文件补充组织规约，优先级低于 `fei-ai-hub/ai-develop` 中的组织级约定。

## 会话启动

- 每次新会话或新任务开始时执行 `~/.config/opencode/sync-skills.sh`，同步组织技能和文档；同步失败必须报告，不得静默跳过。
- 修改共享技能仓库 `fei-ai-hub/ai-develop` 前必须取得用户明确确认。

## 项目概览

- 统一通知网关：HTTP API 接收通知，投递到 Webhook、SMTP 邮件、IM 推送桥、Bark、QQ 官方机器人或本地日志渠道，SQLite 记录通知与投递结果；应用作为稳定调用方主体，拥有多个任务路由（发送策略）、发送密钥和通知历史；发送密钥绑定应用下的任务路由。
- 入口：`cmd/notify-hub`；业务代码：`internal/`；QQ 机器人 Node 服务：`bot-bridge/`；API 文档：`docs/api.md`；设计说明：`docs/design.md`；部署运维：`docs/operations.md`；QQ 平台验证：`docs/qqbot-platform-validation.md`。
- 版本：`v0.16.0`。版本号由 `Makefile` / Compose build arg `VERSION` 注入。

## 开发命令

```bash
make check          # gofmt + go vet + go test + 发布脚本测试
make test-race      # 竞态检测
make scripts-test   # 发布脚本单元测试（bump_version/check_release_pr）
make release-check  # 校验仓库版本声明与 VERSION 一致
make vulncheck      # govulncheck
make test-e2e       # 使用现有 notify-hub:e2e 镜像运行 E2E
make test-e2e-build # 从当前源码构建后运行 E2E
```

- Go 版本固定为 `go.mod` 中的 `1.27.5`；bot-bridge Node 版本固定为 `bot-bridge/Dockerfile` 中的 `node:22.24.0-alpine3.24`，依赖使用 `package-lock.json` 精确锁定（`@tencent-connect/qqbot-nodejs` 1.1.0；connector 1.2.0 为 UNLICENSED 且 P1 未启用，未加入依赖）。
- CI 按职责并行：`lint`、`unit`、`security`、`bot-bridge`（Node 22.24.0 `npm ci && npm test`）、`docker-build`（同时构建 notify-hub 与 bot-bridge 镜像）聚合为 `test`，另有 `e2e`（notify-hub + bot-bridge 双容器与 mock QQ HTTP/WebSocket）、`browser-e2e`；PR 可取消旧运行，`main` push CI 不可被后续合并取消。
- 浏览器端到端测试：`scripts/ui_test.mjs`（Playwright，CI `browser-e2e` job）在全新数据库实例上运行，覆盖登录/强制改密、渠道（含 Bark 与 QQ 机器人账号/qq_bot 渠道）、应用启停、任务路由、路由绑定密钥与轮换/调整路由、skipped 投递展示、通知筛选/导出/重试/删除等关键 UI 路径；修改 `web/app.js` 后应同步维护并验证。
- 修复 bug 时先补能复现问题的测试。
- 不提交 `.env`、`data/`、`bin/`、SQLite 文件或测试生成的 `__pycache__`。

## 分支与合并约定

- 默认分支 `main` 受保护：禁止直接 push、force push 和删除；所有改动通过 PR 合入。
- PR 必须通过必需检查 `test`、`e2e`、`browser-e2e`，基于最新 `main` 并取得 1 次人工 Approve；仓库只允许 Rebase and merge。
- `fei-ai-hub-coding-bot` 提交的受控 PR（同仓库、非 draft、非发布 PR、未修改敏感路径、无 `needs-human-approval`）由本仓库薄入口 `.github/workflows/bot-automerge.yml` 调用组织 reusable workflow `fei-ai-hub/.github/.github/workflows/bot-automerge.yml@main`，在门禁全部通过后自动加上 `automerge` 标签并由 `fei-ai-hub-review-bot` 以 Rebase and merge 免人工 Approve 自动合并，必须同时满足：PR 自身 `ci.yml` 全部通过（`test`、`e2e`、`browser-e2e`）、`main` 最新提交的 `ci.yml` 同样通过且 PR 分支不落后；否则添加 `needs-human-approval` 标签并评论转人工 Approve。发布 PR 需由 `fei-ai-hub-release-bot` 创建且同时带 `release` 标签、分支 `release/vX.Y.Z`、标题 `chore(release): vX.Y.Z`（版本一致）才可由薄入口配置 `allowed_release_pr_authors: fei-ai-hub-release-bot[bot]` 自动合并；格式不完整/版本不一致的发布 PR、其他作者的发布 PR 不自动合并。修改 `.github/workflows/**`、`.github/actions/**` 或发布/CI 脚本（如 `scripts/verify_release_ci.py` 等）的 PR 不自动合并；人类 PR 和其他未列入白名单的 PR 也不自动合并。`automerge` 是门禁通过后的审计标记而非前置条件，存在 `needs-human-approval` 标签时禁止自动合并。自动合并还要求 PR 内所有 commit 的 author/committer 与 PR 作者一致（coding-bot PR 须归属 coding-bot[bot]，release-bot 发布 PR 须归属 release-bot[bot]），缺失或不一致时转人工。修改 `.github/workflows/**` 等敏感路径的 PR 不自动合并，必须人工审批；按组织规约该敏感路径允许由有 `Workflows` 权限的维护者提交/推送、coding-bot 创建 PR，但属于 commit/PR 身份一致性例外。
- Bot 不执行 Approve，不能绕过必需 CI、线性历史、禁止 force push 或删除限制；自动合并只调用 API 以 Rebase and merge 合并。组织 Actions 需配置并授权当前仓库 Variable `REVIEW_BOT_APP_ID`、Secret `REVIEW_BOT_PRIVATE_KEY`（`fei-ai-hub-review-bot` 的 App ID 与私钥，私钥不得写入仓库或日志）；薄入口通过 `allowed_pr_authors: fei-ai-hub-coding-bot[bot]` 允许 coding-bot PR，并通过 `allowed_release_pr_authors: fei-ai-hub-release-bot[bot]` 允许 release-bot 合法发布 PR，合并身份仍为 `fei-ai-hub-review-bot`，自动合并脚本与测试由组织 `.github` 仓库统一维护。
- Agent 不得自行批准或合并 PR，除非用户明确授权并符合分支保护规则；普通 PR 合并且 CI 通过只运行 `main` CI，不创建 tag、GitHub Release 或镜像。
- 只有特殊发布 PR 被合并且合并提交的 `main` CI 成功后，才允许进入自动打 tag 和发布流程。发布 PR 必须同时满足：带 `release` 标签、分支为 `release/vX.Y.Z`、标题为 `chore(release): vX.Y.Z`，且更新全部版本声明（至少包括 `compose.dev.yaml`）。
- 版本号修改统一由手动触发的 `.github/workflows/bump-version.yml` 完成：`gh workflow run bump-version.yml --ref main -f version=vX.Y.Z`。workflow 调用 `scripts/bump_version.py` 更新全部当前版本声明并通过 `scripts/check_release_version.py` 校验，使用组织级发布 Bot `fei-ai-hub-release-bot` 创建 `release/vX.Y.Z` 分支和带 `release` 标签、标题为 `chore(release): vX.Y.Z` 的发布 PR；workflow 本身不会自动 Approve、合并或打 tag，合法发布 PR 由自动合并流程在门禁通过后由 `fei-ai-hub-review-bot` 合并。组织 Actions 需配置 Variable `RELEASE_BOT_APP_ID` 与 Secret `RELEASE_BOT_PRIVATE_KEY`（私钥不得写入仓库或日志），并授权给使用发布流程的仓库。
- `.github/workflows/auto-tag.yml` 只在 `main` push 修改 `compose.dev.yaml`（版本声明文件）时触发；普通 PR 合并不修改该文件，因此不会产生 auto-tag run/skipped run。发布 PR 仅在收到用户/维护者明确发布指令后创建和合并；普通 PR/普通 push 不满足发布 PR 元数据校验时必须失败且不创建 tag。

## 部署红线

- 生产部署只使用 `compose.yaml`，notify-hub 镜像必须是 `ghcr.io/fei-ai-hub/notify-hub:vX.Y.Z`；QQ 机器人另以独立目录/Compose 部署 `ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z`（与 notify-hub 同一发布 tag，固定版本，禁止 `latest`/省略 tag）。
- 部署节点只执行 `docker compose pull && docker compose up -d`。禁止 `git clone`、`docker build`、`docker compose build`、`--build` 或项目构建脚本。
- 本地开发使用 `compose.dev.yaml` 覆盖文件或 `make up`，不得把 `build:` 加回生产 `compose.yaml`。
- 持久化数据必须 bind mount 到宿主机目录，默认 `/srv/notify-hub/data`，通过 `NOTIFY_DATA_DIR` 覆盖。禁止命名卷和匿名卷。bot-bridge 无持久化数据，不创建数据卷。
- 数据目录属主为容器用户 `10001:10001`；bot-bridge 以 `user: "10001:10001"`、`HOME=/tmp`、只读根文件系统、`/tmp` tmpfs 运行，禁止配置 `ports:` 发布宿主机/公网端口。
- bot-bridge 仅通过外部网络 `notify-hub_default` 与 notify-hub 通信，该网络只能包含 notify-hub 与 bot-bridge 两个成员；notify-hub 只使用固定 `NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080`，不把 bot-bridge 加入 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`；无内部 token 仅因该网络隔离成立，网络边界扩大前必须恢复鉴权。`notify-hub_default` 由 notify-hub Compose 项目拥有，重建网络后需重新接入 bot-bridge。
- 升级默认必须保留现有数据库和数据目录内容；只有用户明确指示“不保留数据”时，才可重建、清空或丢弃现有数据。升级到包含迁移 `015_send_routes.sql` 的版本前先停服备份；旧发送密钥升级后 `route_id` 为空，发送/查询可用渠道返回 `403 route_not_configured`，需创建应用下任务路由并通过 `PATCH /send-keys/{id}` 补绑后才能继续使用，禁止把旧空 `allowed_channels` 自动转换为全渠道广播。升级到包含迁移 `016_qq_bot_accounts.sql` 的版本前，必须先停 notify-hub 并备份数据目录，同时单独备份 `NOTIFY_SECRET_KEY`；bot-bridge 缺失/同步失败不阻塞 `/readyz`，恢复后通过账号对账重新连接。
- 发布使用组织 reusable workflow `fei-ai-hub/.github/.github/workflows/ghcr-publish.yml@main`。默认分支 push/PR 只运行 CI 测试（`lint`/`unit`/`security`/`bot-bridge`/`docker-build` 聚合为 `test`，另有 `e2e`/`browser-e2e`；本项目未启用 `:main` 开发镜像，不发布镜像）；稳定版发布由特殊发布 PR + tag 驱动：先手动触发 `bump-version` workflow 自动更新版本声明并创建发布 PR（`release` 标签、`release/vX.Y.Z`、`chore(release): vX.Y.Z`），PR 经自动合并流程在门禁通过后由 `fei-ai-hub-review-bot` 合并（未满足自动合并条件时人工审查、Approve 并合并）且该合并提交 `main` CI 成功后，`auto-tag` workflow 校验发布 PR 元数据、版本声明和 `test`/`e2e`/`browser-e2e` 并创建 annotated tag `vX.Y.Z`，再显式触发 `release` workflow（`workflow_dispatch --ref vX.Y.Z`，tag push 仍兼容）；`release` workflow 校验 tag 存在且为稳定版 annotated tag、指向 `main` 提交、仓库版本声明与 tag 一致、该提交 `ci.yml` push 运行中 `test`/`e2e`/`browser-e2e` 全部成功（未完成时最多等待 30 分钟）后，幂等确保非 draft、非 prerelease 的 GitHub Release 存在，并直接以 tag ref 调用组织 reusable workflow 发布 `notify-hub:vX.Y.Z` + `latest` 多架构镜像；随后串行调用同一 reusable workflow 发布 `bot-bridge:vX.Y.Z` + `latest` 多架构镜像（串行避免复用 workflow 固定 concurrency 组互相取消）并校验 package Public；仅校验 tag 存在不够。
- **禁止自动发布 Release**：未收到用户/维护者明确发布指令前，不得触发 `bump-version` workflow、不得创建或合并发布 PR、不得创建或推送 `vX.Y.Z` tag、不得创建或发布 GitHub Release，也不得自动执行版本号升级提交；完成开发/修复后应停在 PR/默认分支并等待指令。收到明确指令后，发布 PR 合并 + `main` CI 成功触发的自动 tag 与 Release/镜像是授权的发布流程；普通 PR 合并、普通 push 或 `auto-tag` 条件不满足时不得创建 tag。
- 版本号和发布节奏遵循组织发布规约：使用语义化版本 `vMAJOR.MINOR.PATCH`（0.x 阶段 bug/安全/依赖修复为 PATCH，新功能/API/配置为 MINOR，行为变化、DB migration 或配置/API 不兼容为 MINOR）；纯文档、测试、CI 或无行为变化的内部重构不发版。预发布使用 `vX.Y.Z-rc.N` 并标记 prerelease，不更新 `latest`、不部署生产；已发布 tag 不可移动、删除或重打，发错版本用下一个 PATCH 修正。
- 版本号变更必须由 `scripts/bump_version.py` 同步更新 `README.md`、`AGENTS.md`、`Dockerfile`、`Makefile`、`compose.yaml`、`compose.dev.yaml`、`compose.e2e.yaml`、`docs/operations.md` 并通过 `python3 scripts/check_release_version.py --version vX.Y.Z` 校验，不得只改部分声明或改写历史版本记录；不得直接向 `main` 推送版本提交。
- tag 由 `auto-tag` 在发布 PR 合并且 `main` CI 通过后自动创建；自动流程失败或需要重跑时，必须在发布 PR 已合并且该合并提交 `main` CI 通过后由维护者按组织发布规约用 annotated tag 创建并推送 `vX.Y.Z`（不得用 GitHub Release 页面轻量建 tag；已发布 tag 不可移动/删除/重打），再对同一 tag 运行 `gh workflow run release.yml --ref vX.Y.Z`。Release notes 按 `docs/release-notes-template.md` 编写：标题 `<repo> vX.Y.Z`、分类小节、上一个 Release/tag 到当前 tag 的全部 commit（7 位短 SHA）、完整对比链接和镜像地址；tag push 或自动打 tag 后由 `scripts/generate_release_notes.py` 自动生成，已有 Release 不会被覆盖；可在 Release 尚未创建时用 `workflow_dispatch --ref vX.Y.Z` 传入自定义 `release_notes`。`release` job 使用 `release` GitHub Environment 便于管理员配置 required reviewers。

## 安全约定

- 任务路由：路由属于应用，提供 `GET/POST /api/v1/routes`、`GET/PATCH /api/v1/routes/{id}`，不提供删除；`name` trim 后 1-100 个 Unicode 字符、应用内唯一，`enabled` 创建默认 true，`channels` 1-100 项且 `channel_id` 去重并须存在（允许绑定已禁用渠道）；`min_severity` 为 `info`/`warning`/`critical`，创建省略按 `info`、PATCH 替换 `channels` 时每项必须显式提供；未知字段返回 `400`，名称冲突返回 `409`，不存在返回 `404 route_not_found`。`PATCH` 至少提供一个字段。
- API Key：管理员 API 密钥和发送密钥只能通过管理台或管理员 API（`/api/v1/admin-keys`、`/api/v1/send-keys`）创建，不从环境变量读取；管理员密钥默认关闭，仅在需要程序化管理时由管理员会话创建。发送密钥必须归属已存在且启用的应用（`/api/v1/applications`）并绑定该应用下的任务路由（`route_id` 必填，路由可禁用）；同一应用可多密钥轮换、名称在应用内唯一，不同应用可同名；应用、路由均不提供删除，但都支持启用/停用；管理员密钥不归属应用。发送密钥接口不再读取/返回 `allowed_channels`；旧密钥 `route_id` 为空时发送/查询可用渠道返回 `403 route_not_configured`，需管理员通过 `PATCH /send-keys/{id}` 补绑路由，禁止把旧空 `allowed_channels` 自动转换为全渠道广播。`PATCH /send-keys/{id}` 仅接受 `{route_id}`（必填、属于密钥所属应用，其他字段拒绝为 `400`），轮换预填原密钥 `route_id` 且不自动删除旧密钥，删除旧密钥需确认。
- 应用停用与密钥统计：`PATCH /api/v1/applications/{id}` 部分更新 `name`/`enabled`（至少提供一个）；停用应用的发送密钥鉴权统一返回 `401`，停用期间新建发送密钥返回 `400 invalid_request`，密钥/历史/配置保留，重新启用后未过期密钥恢复可用，停用应用密钥仍可在 `/send-keys` 查看、删除和调整路由。发送密钥每次鉴权成功更新 `last_used_at` 并递增 `use_count`（统计失败仅 warning 不阻塞鉴权）。
- 通知归属：使用发送密钥创建的通知保存 `application_id` 与 `route_id`，列表/详情返回 `application_id`/`application_name`/`route_id`/`route_name` 并支持按 `application_id`、`route_id` 筛选；删除、过期密钥或停用应用只吊销鉴权，不删除通知、不影响历史归属；管理员密钥、Web 会话与升级前旧通知应用/路由为空；应用、路由重命名即时反映当前名称。历史通知路由归属随 `route_id` 关联查询，不保存名称快照。
- 幂等作用域：发送密钥提交使用绑定路由作用域 `route:<route_id>`；无路由时兼容旧应用作用域 `application:<application_id>`（迁移前旧通知），管理员/Web 会话共享空作用域；同一应用不同路由可复用同一幂等键且互不重放/冲突，同一路由下密钥轮换共享作用域；相同内容重放、不同内容返回 `409`。路由禁用后重放仍返回原通知，新请求返回 `403 route_disabled`。删除通知或渠道级联删除通知、过期清理时释放对应幂等键。
- 发送路径与路由过滤：发送密钥 `POST /api/v1/notifications` 禁止请求体出现 `channels` 字段（包括 `null`、空数组、非数组均返回 `400 invalid_request`），目标完全由绑定路由决定；`severity` 对所有通知提交均必填（`info`/`warning`/`critical`）。路由按绑定逐渠道判定：渠道缺失/不可读/配置不可用 → `skipped`/`channel_unavailable`；渠道禁用 → `skipped`/`channel_disabled`；`severity < min_severity` → `skipped`/`severity_below_minimum`；否则实际投递。`skipped` 投递保留脱敏 `channel_config`、`skip_reason`、无 `attempts`、`error` 为空、`finished_at` 等于通知创建时间，不发起外呼且不增加 `notify_hub_deliveries_total`/`in_flight`；计入 `notify_hub_deliveries_skipped_total{type,reason}`。全部跳过返回 `201` 且通知状态 `skipped`（计入 `notify_hub_notifications_total{status="skipped"}`）；混合结果仅按实际投递汇总 `success`/`partial`/`failed`。管理员/Web 会话手动发送仍必须显式提供非空 `channels` 且 `severity` 必填，通知不归属应用/路由。`GET /send/context` 仅发送密钥可用，返回 `key_id`/`key_name`/`key_hint`/`expires_at`、`application_id`/`application_name`、`route_id`/`route_name`/`route_enabled` 和绑定路由中已启用渠道 `channels`（`id`/`name`/`type`/`min_severity`，不含配置）；管理员调用返回 `403 forbidden`；路由未绑定/不可用/禁用时仍返回 `200` 且 `route_enabled=false`、`channels=[]`；旧 `/send/channels` 已移除返回 `404`。
- 通知检索/导出/删除：列表筛选 `from`/`to`（RFC3339 闭区间，`from` 不晚于 `to`）、`q`（标题/内容 ASCII 大小写不敏感子串，最长 100 字符）、`route_id`、`channel` 与 `delivery_status` 以 AND 组合；同时提供 `channel` 与 `delivery_status` 时必须匹配同一条投递记录；`status`/`delivery_status` 支持 `skipped`。`GET /notifications/export` 仅管理员可用，`format=csv|json`（默认 csv），复用全部筛选、忽略分页，响应带附件头；CSV 列固定为 `id,application_id,application_name,route_id,route_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,skipped_count,channels`，JSON 为 `{"items":[...]}`（含 deliveries/attempts/skip_reason）；两种格式均不得导出 `channel_config`。`DELETE /notifications/{id}` 与 `DELETE /channels/{id}` 均仅管理员可用，与手动重试串行；渠道仍被任一任务路由绑定时 `DELETE /channels/{id}` 优先返回 `409 channel_in_use`，解除绑定后关联通知 `processing` 或含 `pending` 投递返回 `409 notification_processing`；删除成功时事务级联删除投递/尝试并释放幂等键。导出按小批次流式读取/写出，避免整批驻留内存和并发连接池死锁；CSV 对公式起始字符（`=+-@` 含前导空白及制表符/回车）加单引号前缀防止表格公式注入，JSON 保留原值。
- 投递尝试与手动重试：投递结果通过 `RecordDeliveryAttempt` 更新并追加 `delivery_attempts`（启动恢复同步处理待处理尝试；迁移 `014` 回填既有投递）。`POST /notifications/{id}/retry` 仅管理员可用，同步串行重试全部 `failed` 投递并使用当前渠道配置（渠道删除/禁用或发信配置不可用时记录失败尝试）；`skipped` 不参与重试，全部跳过无失败返回 `409 no_failed_deliveries`；通知 `processing` 或含 `pending` 投递返回 `409 notification_processing`，不存在返回 `404`；返回 200 最新通知并仅按实际投递状态重算状态。重试不增加 `notify_hub_notifications_total`，增加 `notify_hub_deliveries_total`/`notify_hub_deliveries_in_flight` 与 `notify_hub_notification_retries_total{status}`；尝试记录与重试日志不得输出完整密钥、摘要、邮件密码、Webhook 鉴权头、IM 推送桥密钥、Bark 设备密钥或 QQ 机器人 `client_secret`/token。
- 管理员密钥和发送密钥完整密钥只在创建响应中返回一次，数据库只保存 SHA-256 摘要；禁止在列表、日志、错误响应和审计日志中输出完整密钥或摘要；删除密钥后立即失效。
- Web 管理台使用用户名密码登录（默认 `admin` / `notify-hub`，首次登录强制改密，新密码至少 12 字符），会话 Cookie 使用 HttpOnly + SameSite=Strict，非安全方法校验 `X-CSRF-Token`；API Key 继续用于 API 客户端。管理台支持应用下任务路由配置、发送密钥选择/调整路由、展示并筛选 skipped 状态与跳过原因；手动发送表单仍需显式勾选渠道且 severity 必填默认 `info`。
- 不在日志、错误响应、测试输出中打印密钥、邮件密码、Webhook 鉴权头、IM 推送桥密钥、Bark 设备密钥或 QQ 机器人 `client_secret`/token。
- 渠道配置、共享发信配置与 QQ 机器人账号（含 SMTP 密码、Webhook 鉴权头、IM 推送桥密钥、Bark `device_key`、QQ 机器人 `client_secret`）必须使用 `NOTIFY_SECRET_KEY` / `NOTIFY_SECRET_KEY_FILE` 提供的 32 字节密钥以 AES-256-GCM 加密后存入 SQLite；禁止回退到明文存储。密钥丢失后无法解密，需单独备份。
- IM 推送桥渠道类型 `im_push_bridge`：配置 `url` 为上游 DSH `im-push-bridge` 的完整 `/send` 端点（http/https，禁止 userinfo）、只写敏感字段 `secret`（至少 16 字符，经 `x-push-secret` 发送，API 响应为 `***`，PATCH 省略或回传 `***` 保留原密钥）、可选 `timeout_seconds`（1-120，默认 10）、可选 `alias`（推荐，上游 DSH `im-push-bridge` 配置的别名）以及高级覆盖项 `target`/`bot`。`alias`/`target`/`bot` 均去除首尾空白后为空省略，非空最多 256 个 Unicode 字符且禁止控制字符；Web 渠道表单默认只展示 `alias`，`target`/`bot` 位于默认折叠的高级覆盖区且新渠道默认留空。请求体为 `{"text":"<title>\n<content>"}`，按 UTF-16 最多 4000 字符，非空 `alias`/`target`/`bot` 随请求体发送（上游优先使用 `target`/`bot`，缺失部分从 `alias` 补齐），超限失败不截断；禁止重定向，仅 2xx 视为成功（显式 `sent=false` 或非 `confirmed` 状态失败），错误响应最多记录 512 字节且必须脱敏密钥；与 Webhook 共用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 白名单策略。
- 邮件 SMTP 发送端必须保存在共享发信配置中，邮件渠道只允许保存 `sender_id` 和收件人 `to`；禁止在邮件渠道内联 SMTP 字段，禁止删除仍被渠道引用的发信配置。
- Bark 渠道类型 `bark`：配置 `url`（Bark 服务地址，http/https、禁止 userinfo/query/fragment，路径仅允许空、`/` 或 `/push`）、只写敏感字段 `device_key`（去除首尾空白后 1-256 个 Unicode 字符、禁止控制字符，API/快照脱敏为 `***`，PATCH 省略或回传 `***` 保留旧值）、可选 `group`（通知分组，去除首尾空白后为空默认 `notify-hub`，最多 256 个 Unicode 字符且禁止控制字符）、可选 `level`（通知中断级别，去除首尾空白后为空默认 `active`，仅允许 `active`/`passive`/`timeSensitive`/`critical`）、可选 `timeout_seconds`（1-120，默认 10）。发送时 `POST <url>/push` JSON 仅含 `device_key`/`title`/`body`/`group`/`level`，不附加严重级别、metadata 或页脚；禁止重定向；仅 2xx 且无显式非 200 `code` 视为成功，错误片段最多 512 字节且脱敏 `device_key`；复用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 白名单与 SSRF 策略。
- QQ 官方机器人：共享账号表 `qq_bot_accounts`（迁移 `016_qq_bot_accounts.sql`，`client_secret` 必须 AES-256-GCM 加密，API/快照/日志只显示 `***`；`app_id` 1-64 位数字且创建后不可修改；`name` 1-100 Unicode 全局唯一）；账号 API 为 `GET/POST /api/v1/qqbot-accounts`、`GET/PATCH/DELETE /api/v1/qqbot-accounts/{id}`（仅管理员，PATCH 含 `app_id` 返回 `400`，被 `qq_bot` 渠道引用删除返回 `409 qq_bot_account_in_use`）。`qq_bot` 渠道配置仅含 `account_id`（必须引用存在账号）、`target_type`（`group`/`c2c`）、`target_id`（去空白后 1-256 Unicode 且禁控制字符）、`sandbox`（默认 false）、`timeout_seconds`（1-120 默认 10），快照不含 secret/AppID/token。投递文本为 `<title>\n<content>`，最多 5000 个 UTF-16 码元，超限失败不截断；只做单向文本，不做被动回复/命令/对话/富媒体。notify-hub 仅通过固定 `NOTIFY_BOT_BRIDGE_URL` 调用 bot-bridge 专用内部客户端（禁止重定向、限制响应体、不经 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`），渠道禁用直接 skipped 不调用桥，账号缺失/无法解密为 `skipped/channel_unavailable`，实际桥调用失败为 `failed` 并支持手动重试；账号同步仅覆盖被 `qq_bot` 渠道引用（含禁用渠道）的账号，变更异步触发 + 30 秒对账，发送遇 `account_unavailable` 最多重同步并重试一次，同步失败不阻塞 `/readyz`。bot-bridge 只保存内存凭证，不持久化、不提供独立 Web UI，错误统一 `{error:{code,message}}`（最多 512 字节脱敏），每账号默认并发 4（环境 `BOT_BRIDGE_MAX_CONCURRENT_SENDS_PER_ACCOUNT` 1-32），不在桥内自动重试平台请求。P1 扫码绑定/目标辅助因 connector `@tencent-connect/qqbot-connector` UNLICENSED 许可未确认而不启用，禁止擅自加入该依赖。
- 管理员/Web 会话发送通知必须显式提供非空 `channels`；发送密钥不得传入 `channels`，由绑定路由决定目标渠道，禁止隐式广播。`GET /send/context` 仅允许发送密钥查询自身密钥/应用/路由信息及绑定路由中已启用的渠道（不含配置）；管理员密钥/会话访问返回 `403`。
- Webhook、IM 推送桥与 Bark 默认拒绝私网、回环和链路本地目标；确需访问内网时显式配置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`。
- 修改鉴权、限流、请求体限制、SSRF 策略时必须同步更新测试和文档。
