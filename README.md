# notify-hub

统一通知网关。业务系统只需调用一个 HTTP API，即可把通知并发投递到 Webhook、SMTP 邮件、IM 推送桥、Bark、QQ 官方机器人或本地日志渠道，并保留完整的发送审计记录。

当前版本：`v0.19.0`。提供 HTTP API 和内置 Web 管理台（访问服务根路径 `/`），静态资源已编译进二进制，无需额外前端服务。

- 外部程序接入：[外部程序接入指南](docs/integration.md)
- 接口参考：[API 文档](docs/api.md)
- 部署运维：[部署与运维](docs/operations.md)

## 特性

- **任务路由免渠道发送**：应用下可创建多个任务路由，每个路由独立绑定渠道与最低告警级别；支持 `broadcast`（默认，按级别筛选后全部投递）和 `failover`（按渠道顺序串行，首个成功即停止）两种投递模式；发送密钥绑定一个任务路由，调用方提交 `severity` 即可由服务端按路由策略投递，无需也不能传 `channels`
- **应用、路由与密钥归属**：应用作为稳定调用方主体，支持启停；一个应用可配置多个任务路由、创建和轮换多个发送密钥，记录最近使用时间与使用次数；通知保存 `application_id`/`route_id` 并支持按应用或路由查询历史，删除/过期密钥或停用应用不影响历史归属
- **显式跳过与手动发送**：低于路由最低级别、渠道禁用或不可用的投递记录为 `skipped`（带跳过原因、不发起外呼）；`failover` 中首个成功后其余渠道记录为 `skipped`（前序渠道已成功）；全部跳过时通知状态为 `skipped`，`broadcast` 混合结果按实际投递汇总，`failover` 任一成功即成功；管理员/Web 会话手动发送仍显式选择渠道
- **密钥由管理员在控制台创建**：管理员 API 密钥默认关闭且不归属应用；发送密钥归属应用并绑定任务路由，可在管理台按有效期天数设置过期时间（留空永不过期）；完整密钥只在创建时显示一次，服务端只保存 SHA-256 摘要
- **发送密钥上下文查询**：`GET /api/v1/send/context` 仅发送密钥可用，返回密钥元数据、所属应用、绑定路由（含启用状态和 `delivery_mode`）及路由绑定中已启用的渠道与 `min_severity`（`failover` 保持投递顺序）；管理员调用返回 `403`
- **共享发信配置**：多个邮件渠道可复用同一 SMTP 发送端（主机、端口、账号、密码、发件人只保存一份），每个收件目标作为独立邮件渠道管理
- **内置渠道**：Webhook、SMTP 邮件、IM 推送桥（DSH `im-push-bridge`）、Bark（自建服务）、QQ 官方机器人（单向文本，独立 `bot-bridge` 容器）、本地日志六种
- **QQ 官方机器人**：共享机器人账号保存 AppID/加密 AppSecret，支持手动填写凭证或使用官方 connector 扫码绑定；qq_bot 渠道只保存账号引用、目标类型（群聊/单聊）、目标 openid、沙箱开关与超时，通过专用内部网络的 `bot-bridge` 容器使用 QQ 官方 Node.js SDK 发送；管理台可从机器人最近消息中辅助选择目标 openid 并查看脱敏连接状态；AppSecret 仅在 notify-hub 加密存储和 bot-bridge 内存，不进入投递快照、日志或浏览器
- **发送审计与检索**：通知与每个渠道的投递结果落库，支持时间范围、关键词、应用、路由、渠道、通知状态与投递状态（含 `skipped`）筛选与分页；支持 CSV/JSON 导出和单条删除；每次投递尝试保留历史记录，管理员可手动重试失败渠道（不重试跳过渠道；`failover` 已有成功投递时禁止重试以防重复）
- **加密存储**：共享发信配置密码、Webhook 鉴权头、IM 推送桥密钥、Bark 设备密钥、QQ 机器人 `client_secret` 等敏感配置使用 AES-256-GCM 加密后写入 SQLite
- **Web 管理台**：用户名密码登录、首次登录强制改密、发送通知、查看投递详情/尝试历史、手动重试失败渠道、筛选/导出/删除通知、管理应用/任务路由/发送密钥绑定与轮换/渠道/发信配置/管理员密钥
- **安全防护**：API Key 鉴权、按凭据限流、登录与鉴权失败限流、Webhook / IM 推送桥 / Bark SSRF 防护（默认限制公网目标，可配置主机白名单）
- **可靠性与可观测性**：SQLite WAL + 崩溃恢复、结构化日志、请求 ID、Prometheus 指标、优雅停机
- **部署友好**：固定版本 GHCR 多架构镜像，Docker Compose 部署，SQLite 数据目录 bind mount 到宿主机

## 快速开始（Docker Compose + GHCR）

生产部署只拉取已发布镜像，不在部署节点构建源码。默认仅监听 `127.0.0.1:8080`；公网访问必须前置 Caddy、Nginx 等 TLS 反向代理。

### 1. 准备配置与数据目录

```bash
cp .env.example .env
chmod 600 .env
# 编辑 .env：
#   NOTIFY_SECRET_KEY=<openssl rand -hex 32 生成的 64 位十六进制>
#   NOTIFY_DATA_DIR=/srv/notify-hub/data

sudo mkdir -p /srv/notify-hub/data
sudo chown 10001:10001 /srv/notify-hub/data
sudo chmod 700 /srv/notify-hub/data
```

### 2. 启动服务

```bash
docker compose pull
docker compose up -d
docker compose ps
curl http://127.0.0.1:8080/healthz
curl http://127.0.0.1:8080/readyz
```

镜像在 `compose.yaml` 中固定为 `ghcr.io/fei-ai-hub/notify-hub:v0.19.0`，不要使用 `latest` 或省略 tag。升级时只修改 tag，然后执行 `docker compose pull && docker compose up -d`。

### 3. 登录管理台并创建密钥

浏览器打开 `http://127.0.0.1:8080/`：

1. 首次登录使用默认账号 `admin` / 默认密码 `notify-hub`，登录后必须立即修改密码。
2. 在「渠道管理」创建渠道；邮件渠道需先创建「发信配置」，再创建引用它的邮件渠道。
3. 在「应用」页面创建业务应用（例如支付系统）；应用名称全局唯一，创建后不可删除，可重命名、启用或停用；停用会立即阻止其发送密钥并禁止新建密钥，重新启用后未过期密钥恢复可用。
4. 展开应用创建任务路由（例如 `payment-alerts`）：填写路由名称、启用状态、投递模式（全部投递 `broadcast` / 顺序故障转移 `failover`）、渠道绑定列表及每个渠道的最低接收级别（`info`/`warning`/`critical`）；`failover` 下用上移/下移调整渠道顺序；同一路由不能重复绑定同一渠道，应用下路由名称唯一，路由可编辑、启用/停用但不可删除。
5. 外部业务系统使用发送密钥：在「应用」页面展开对应应用后点击「新建密钥」创建，必须选择所属任务路由（应用下没有路由时需先创建路由），可选设置过期时间；完整密钥只在创建时显示一次。同一应用内可保留多个密钥用于轮换：点击密钥行「轮换」会带入原密钥的任务路由，新建新密钥 → 切换调用方 → 在新密钥弹窗确认删除旧密钥（不会自动删除），历史通知仍归属该应用和路由。密钥行「调整路由」可补绑旧密钥或切换任务路由；停用应用会立即阻止其全部发送密钥（返回 `401`）并禁止新建密钥（返回 `400`），历史与密钥保留，可随时重新启用。
6. 如需通过 API 管理渠道、路由、密钥或查询历史记录，在「管理员密钥」页面按需创建管理员 API 密钥（默认关闭），同样支持按天数设置有效期或永不过期；管理员密钥不归属应用。

### 4. 调用 API

```bash
export API_KEY='<在 Web 管理台「管理员密钥」中创建的管理员密钥>'

# 创建日志渠道
curl -s -X POST http://127.0.0.1:8080/api/v1/channels \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"name":"local-log","type":"log","config":{"level":"info"}}'

# 管理员手动发送通知：channels 必填，severity 必填
curl -s -X POST http://127.0.0.1:8080/api/v1/notifications \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "title": "部署完成",
    "content": "notify-hub v0.11.0 已上线",
    "severity": "info",
    "metadata": {"env": "prod"},
    "channels": ["local-log"]
  }'

# 查询发送记录
curl -s "http://127.0.0.1:8080/api/v1/notifications?limit=10" \
  -H "X-API-Key: $API_KEY"
```

业务程序应使用发送密钥，而不是管理员密钥：

```bash
export SEND_API_KEY='<在 Web 管理台「应用」下创建的发送密钥>'

# 查询当前发送密钥对应应用、路由及可用渠道（含 min_severity）
curl -s http://127.0.0.1:8080/api/v1/send/context \
  -H "X-API-Key: $SEND_API_KEY"

# 使用发送密钥发送：不传 channels，由绑定路由决定渠道与级别过滤
curl -s -X POST http://127.0.0.1:8080/api/v1/notifications \
  -H "X-API-Key: $SEND_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "title": "支付回调失败",
    "content": "订单 12345 连续重试 3 次仍失败",
    "severity": "warning",
    "metadata": {"order_id": "12345"}
  }'
```

所有实际外发渠道消息（Webhook `content`、邮件正文、IM 推送桥 `text`、Bark `body`、QQ 机器人文本及本地日志 `content`）都会在**每次实际投递尝试**的正文末尾自动追加一行 `发送时间：YYYY-MM-DD HH:mm:ss`（北京时间 Asia/Shanghai，UTC+8）；通知保存/API 返回/导出中的 `content` 仍保持调用方原始内容，手动重试和 `failover` 各渠道每次尝试分别记录当时的发送时间。渠道长度上限按追加时间后的最终文本计算，超限仍失败不截断。

管理员/Web 会话手动发送必须显式填写 `channels`（至少一个渠道 ID 或名称），省略、`null` 或传入空数组会返回 `400`，不会隐式广播。发送密钥发送时禁止在请求体出现 `channels` 字段（包括空数组、`null` 或非数组，均返回 `400 invalid_request`），目标渠道与最低级别完全由绑定路由决定；低于路由最低级别、渠道禁用或不可用会记录为 `skipped` 投递且不发起外呼，全部跳过时返回 `201` 且通知状态为 `skipped`；`failover` 路由按顺序发送，首个成功后停止并将后续渠道记为 `skipped`/`previous_channel_succeeded`。所有发送请求的 `severity` 均必填（`info`/`warning`/`critical`）。发送密钥只能调用 `POST /api/v1/notifications` 和 `GET /api/v1/send/context`，支持每个发送密钥独立限流；旧 `/api/v1/send/channels` 已移除。

> 生产部署注意：未经 TLS 代理时，API Key 和通知内容通过明文 HTTP 传输；请仅在本机或可信内网访问，公网必须使用 HTTPS。

## 架构与发送流程

```text
HTTP API (Gin)
    │
    ▼
Notification Service ──────► Channel Registry
    │                         ├── webhook
    │                         ├── email (SMTP)
    │                         ├── im_push_bridge
    │                         ├── bark
    │                         ├── qq_bot ──► bot-bridge (Node.js, internal Docker network)
    │                         └── log
    ▼
SQLite
  ├── applications
  ├── channels / senders / qq_bot_accounts
  ├── notifications / deliveries
  └── send_keys / admin_keys
```

一次发送的流程：

1. 鉴权并解析发送密钥绑定的任务路由：旧密钥未绑定路由返回 `403 route_not_configured`，路由不存在或不属于密钥所属应用返回 `403 route_unavailable`。
2. 校验标题、内容、必填的 `severity`、metadata 和幂等键；发送密钥请求禁止出现 `channels`，管理员/Web 会话手动发送要求非空 `channels`。
3. 带 `Idempotency-Key` 时按路由作用域检查已有通知（发送密钥为所属路由，管理员/Web 会话为空作用域；升级前旧通知兼容应用作用域）：同一作用域内容指纹一致返回已有结果（即使路由已禁用也可重放），不一致返回 `409`；不同路由/应用互不影响。新发送请求要求路由启用，否则返回 `403 route_disabled`。
4. 解析目标渠道：邮件渠道加载共享发信配置并合并为完整的 SMTP 运行时配置；IM 推送桥在投递前校验共享出站白名单并构造不超过 4000 UTF-16 字符的纯文本请求；Bark 向配置服务的 `/push` 发送标题、正文及渠道配置的 `group`/`level`；QQ 机器人渠道校验引用的机器人账号存在且可解密，再通过固定内部地址 `NOTIFY_BOT_BRIDGE_URL` 调用 `bot-bridge`（文本为 `<title>\n<content>`，最多 5000 个 UTF-16 码元）。发送密钥按路由绑定的每个渠道判定：渠道缺失/不可用、渠道禁用、`severity < min_severity` 分别记录对应 `skip_reason` 的 `skipped` 投递，不发起外呼、不写尝试记录；其余为待投递记录。
5. 在一个事务中写入通知与全部投递记录（含 `skipped`）；发送密钥请求同时记录所属 `application_id` 与 `route_id`，管理员密钥或 Web 会话请求不归属应用/路由。全部跳过时直接完成并返回 `skipped`。
6. 仅对实际投递渠道并发调用，受 `NOTIFY_MAX_CONCURRENT_DELIVERIES` 和 `NOTIFY_DISPATCH_TIMEOUT` 限制。
7. 写回实际投递结果并追加投递尝试记录，仅按实际投递汇总通知状态为 `success` / `partial` / `failed`；全部跳过为 `skipped`。
8. 管理员可在通知详情中手动重试失败渠道：同步使用当前渠道配置执行，只重试 `failed` 投递（`skipped` 不参与），保留尝试历史并仅按实际投递重算通知状态；不自动重试。

请求取消不会中断已开始的落库；投递使用独立超时上下文。详细设计见 [`docs/design.md`](docs/design.md)。

### 目录结构

```text
notify-hub/
├── cmd/notify-hub/        # 程序入口
├── internal/
│   ├── auth/              # Web 登录凭据（bcrypt）与密码策略
│   ├── channel/           # 渠道实现、配置校验与 SSRF 策略
│   ├── config/            # 环境变量配置与密钥文件
│   ├── httpapi/           # 路由、鉴权、中间件、处理器、指标
│   ├── metrics/           # Prometheus 指标定义
│   ├── model/             # 领域模型
│   ├── qqbot/             # QQ 机器人内部桥客户端、发送器、账号同步、扫码绑定会话/二维码与目标状态支持
│   ├── secure/            # AES-256-GCM 加密
│   ├── service/           # 通知编排、密钥、发信配置、幂等与并发投递
│   ├── session/           # Web 会话与 CSRF token（内存）
│   └── store/             # SQLite 连接、迁移、查询与加密存储
├── bot-bridge/            # Node.js QQ 官方机器人 WebSocket/内部发送、扫码绑定与目标捕获服务与镜像
├── scripts/e2e_test.py    # HTTP/API 与容器端到端测试（含 mock QQ 平台/WebSocket）
├── scripts/ui_test.mjs    # Playwright 浏览器端到端测试
├── scripts/mock_qq_bot_bridge.py # 仅浏览器 E2E 使用的假 bot-bridge（禁止部署）
├── scripts/check_release_pr.py # 发布 PR 元数据校验
├── scripts/bump_version.py # 统一更新全部版本声明并校验
├── scripts/check_release_version.py # tag 与仓库版本声明一致性校验
├── scripts/verify_release_ci.py   # 发布前 CI 门禁校验
├── scripts/generate_release_notes.py # 默认 Release notes 生成
├── web/                   # 内嵌 Web 管理台（原生 HTML/CSS/JS）
├── .github/workflows/     # CI + 发布 PR/自动打 tag + GHCR 发布
├── docs/                  # API、外部接入、设计、运维文档与发布模板
├── compose.yaml           # 生产部署（只拉 GHCR 镜像）
├── compose.dev.yaml       # 本地开发覆盖（允许源码构建）
├── compose.e2e.yaml       # 端到端测试覆盖
└── Dockerfile
```

## 鉴权与密钥

### 管理员密钥与发送密钥

- **管理员 API 密钥默认关闭**：初始不存在任何管理员密钥，也不会从环境变量读取。需要在「管理员密钥」页面或由管理员会话调用 `POST /api/v1/admin-keys` 创建，可访问全部管理接口。
- **应用**：在「应用」页面或通过 `/api/v1/applications` 创建和管理（可查看、创建、重命名、启用/停用，不可删除）；每个发送密钥必须归属一个启用的应用，同一应用可创建多个密钥用于轮换。停用应用后其发送密钥鉴权返回 `401`，新建发送密钥返回 `400 invalid_request`，已有密钥与历史保留，重新启用后未过期密钥恢复可用。
- **任务路由**：属于应用，通过 `/api/v1/routes` 创建、查看、编辑（名称、启用状态、渠道绑定整体替换），不提供删除。`channels` 至少 1 项、最多 100 项且 `channel_id` 不能重复（可绑定已禁用渠道）；每项 `min_severity` 为 `info`/`warning`/`critical`，创建省略默认 `info`，PATCH 替换时每项必须显式提供。路由名称在应用内唯一，不存在返回 `404 route_not_found`。路由被禁用后新发送返回 `403 route_disabled`，但同路由幂等重放仍返回首次结果。
- **发送密钥**：在「应用」页面展开应用后创建/删除/轮换/调整路由，或通过 `POST /api/v1/send-keys` 创建时必须提供 `application_id` 与属于该应用的任务路由 `route_id`，名称在应用内唯一；列表和创建响应包含 `route_id`/`route_name`、`last_used_at` 与 `use_count`，不再返回 `allowed_channels`。`PATCH /api/v1/send-keys/{id}` 只接受 `{"route_id":"..."}`，用于旧密钥补绑或调整路由。仅供业务程序调用 `POST /api/v1/notifications` 和 `GET /api/v1/send/context`；访问应用、路由、渠道、发信配置、密钥管理、通知历史/导出/删除/重试或 `/metrics` 返回 `403`。创建/轮换路由被禁用的密钥允许，但新发送会返回 `403 route_disabled`。
- 两类密钥的完整内容都只在创建响应中返回一次，数据库仅保存 SHA-256 摘要和 `key_hint`；删除后立即吊销。
- 两类密钥创建时都可选填写 `expires_at`（RFC 3339 时间，必须晚于当前时间）；省略或 `null` 表示永不过期。到期、删除或所属应用停用后密钥请求返回 `401`，密钥记录仍保留在列表中供管理员查看或删除，不会删除历史通知记录。
- 管理台「轮换」会预填原发送密钥的任务路由，名称留空由管理员填写；旧密钥不会自动删除，创建成功后可确认删除旧密钥。发送密钥每次鉴权成功更新 `last_used_at` 并递增 `use_count`。旧密钥 `route_id` 为空时，发送返回 `403 route_not_configured`，`GET /api/v1/send/context` 仍返回 `200` 且 `route_enabled=false`、`channels=[]`，可通过 `PATCH /api/v1/send-keys/{id}` 补绑路由；不会把旧空 `allowed_channels` 自动转换为全渠道广播。
- 使用发送密钥创建的通知记录保存该密钥所属应用的 `application_id` 与 `route_id`，通知列表/详情返回 `application_id`、`application_name`、`route_id`、`route_name`，并支持 `GET /api/v1/notifications?application_id=<id>&route_id=<id>` 筛选；管理员密钥、Web 会话和升级前旧通知不归属应用/路由。应用/路由重命名后历史通知展示当前名称。幂等键按发送密钥绑定路由作用域隔离（`route:<route_id>`），升级前旧通知保留应用作用域；管理员/Web 会话共享空作用域；不同路由/应用可独立使用同一幂等键。
- 发送密钥提交通知时不传 `channels`（传入任何 `channels` 字段返回 `400 invalid_request`），`severity` 必填；按路由绑定逐渠道判定，低级别/禁用/不可用渠道为 `skipped`，全部跳过时通知状态为 `skipped` 并返回 `201`。`GET /api/v1/send/context` 仅发送密钥可用，返回密钥元数据、应用、路由（含 `route_enabled`）和绑定路由中已启用的渠道（含 `min_severity`）；路由禁用/未绑定/不可用时仍返回 `200`，其中 `route_enabled=false` 且 `channels=[]`。
- 通知查询支持 `from`/`to`、`q`、`application_id`、`route_id`、`channel`、`delivery_status`、`status`（`status`/`delivery_status` 含 `skipped`；`channel` 与 `delivery_status` 同时提供时须匹配同一条投递记录）；`GET /api/v1/notifications/export` 导出 CSV/JSON（忽略分页、不含 `channel_config`，CSV 新增 `route_id`、`route_name`、`skipped_count` 列）；`DELETE /api/v1/notifications/{id}` 与 `DELETE /api/v1/channels/{id}` 仅管理员可用并与手动重试串行，删除通知释放幂等键；渠道仍被任务路由绑定时删除返回 `409 channel_in_use`（优先于 `notification_processing`）；`POST /api/v1/notifications/{id}/retry` 仅管理员可同步重试失败投递，跳过投递不重试。
- API Key 支持两种请求头：`X-API-Key: <key>` 或 `Authorization: Bearer <key>`。

### Web 管理台会话

- 使用用户名密码登录，默认账号 `admin` / 默认密码 `notify-hub`，首次登录强制改密；新密码长度 12-72 字节，bcrypt 哈希保存在 SQLite。
- 会话 Cookie 名为 `notify_hub_session`，带 `HttpOnly`、`SameSite=Strict`，HTTPS 或可信代理转发 `X-Forwarded-Proto: https` 时带 `Secure`。
- 非 GET/HEAD/OPTIONS 请求必须携带 `X-CSRF-Token`；改密后旧会话全部失效。
- 未改密前的会话只能访问会话相关端点，业务接口返回 `403 password_change_required`。
- 可通过 `NOTIFY_ADMIN_USERNAME`、`NOTIFY_ADMIN_PASSWORD` / `NOTIFY_ADMIN_PASSWORD_FILE` 设置或重置登录凭据；重置后下次登录仍需改密。

### 限流与审计

- 管理员凭据共享管理员限流桶，每个发送密钥使用独立限流桶；超过限制返回 `429` 并带 `Retry-After`。
- 未鉴权请求返回 `401`，不进入业务限流桶；同一 IP 连续鉴权失败会触发独立限流（默认每分钟 10 次，超限返回 `429 too_many_auth_failures`）。
- 鉴权失败、密钥和渠道变更写入审计日志，不包含完整密钥、密码或渠道配置。
- 只有配置 `NOTIFY_TRUSTED_PROXIES` 后，服务才信任反向代理传入的 `X-Forwarded-For`，否则访问日志使用直连地址。

## 渠道配置

渠道对象包含 `id`、`name`、`type`、`enabled`、`config`、`created_at`、`updated_at`。`type` 支持 `webhook`、`email`、`im_push_bridge`、`bark`、`qq_bot`、`log`，创建后不可修改类型。

### Webhook

```json
{
  "name": "ops-webhook",
  "type": "webhook",
  "config": {
    "url": "https://example.com/hooks/notify",
    "method": "POST",
    "headers": {"Authorization": "Bearer token"},
    "timeout_seconds": 10
  }
}
```

- `method` 支持 `POST`、`PUT`、`PATCH`，默认 `POST`
- `follow_redirects` 默认 `false`；开启后只允许跟随同一主机（含端口）、同一 scheme 的 3xx 重定向，避免自定义鉴权头被转发到其他主机或从 HTTPS 降级到 HTTP
- 请求体为 JSON：`notification_id`、`title`、`content`、`severity`、`metadata`、`sent_at`
- HTTP 2xx 视为成功；其他状态码记录响应片段作为错误
- 自定义 `headers` 在创建/更新时即校验名称和值，禁止覆盖 `Host`、`Content-Length` 等由 HTTP 客户端管理的头
- 默认拒绝私网、CGNAT、回环、链路本地、文档/基准测试/保留和组播地址。需要访问内网 Webhook 时，把目标主机、IP 或 CIDR 加入 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`；配置后只允许列表内主机

未配置白名单时，DNS 解析和拨号阶段都会检查目标 IP，并直接拨号到校验后的公网地址，降低 DNS rebinding 风险。渠道配置中的 `headers` 在 API 响应中会被替换为 `***`，更新时省略或原样回传 `***` 即可保留旧值。

### IM 推送桥（im_push_bridge）

用于对接 [`feilewu/useful-tools` 的 DSH `im-push-bridge` 插件](https://github.com/feilewu/useful-tools/tree/main/dsh/plugins/im-push-bridge)，把通知以纯文本推送到已接入 DSH-IM 的聊天（例如微信）。上游插件负责管理机器人、别名和 IM 平台连接；发送目标推荐由渠道配置的可选 `alias` 指定，也可用可选 `target` / `bot` 覆盖或指定目标；未配置时仅在上游恰好有一个可用会话时自动选择，多个会话会返回 `409 chat-ambiguous`。notify-hub 只调用其发送接口。

```json
{
  "name": "ops-im",
  "type": "im_push_bridge",
  "config": {
    "url": "http://bridge.internal.example/api/dsh-im-push/send",
    "secret": "at-least-16-characters",
    "timeout_seconds": 10,
    "alias": "example-alias"
  }
}
```

- `url` 必填，填写上游桥的**完整发送端点**（默认 `http://bridge.internal.example/api/dsh-im-push/send`，上游 `path` 可配置）；仅支持 `http`/`https`，禁止在 URL 中携带用户信息
- `secret` 必填，至少 16 个字符，通过 `x-push-secret` 请求头发送；API 响应中显示为 `***`，更新时省略或原样回传 `***` 保留旧密钥；数据库使用 `NOTIFY_SECRET_KEY` 加密存储
- `timeout_seconds` 可选，默认 `10`，范围 1-120
- `alias` 可选，推荐；填写上游 DSH Plugins 中 `im-push-bridge` 配置的别名（可从 `GET /api/dsh-im-push/chats` 返回的 `aliases` 查看）。去除首尾空白后为空视为未设置并从请求体省略，非空最多 256 个 Unicode 字符且不允许控制字符
- `target` 可选，高级覆盖项：目标会话 ID（`targetId` 或 `botId/targetId`），用于覆盖 `alias` 中的 target 或在未配置别名时指定目标；校验规则同 `alias`
- `bot` 可选，高级覆盖项：机器人/账号 ID（`botId`），用于覆盖 `alias` 中的 botId 或同名 target 去歧义；校验规则同 `alias`。Web 表单默认只展示 `alias`，`target`/`bot` 位于默认折叠的高级覆盖区且新渠道默认留空
- 请求体为 `{"text":"<标题>\n<正文>"}`，其中正文末尾自动追加发送时间行；配置了非空 `alias`/`target`/`bot` 时分别携带同名 JSON 字段；上游优先使用请求中的 `target`/`bot`，缺失部分从 `alias` 补齐，`alias` 不存在会返回 `404 alias-not-found` 并使该渠道投递失败。仅发送纯文本，按 JS UTF-16 长度最多 4000 字符（含追加时间行），超出时该渠道投递失败而不会截断
- 上游返回 HTTP 2xx 视为成功；显式 `sent=false` 或非 `confirmed` 的 `status` 视为失败，非 2xx 会记录最多 512 字节响应片段作为错误（不输出密钥）
- 禁止跟随重定向，避免 `x-push-secret` 被转发到其他地址
- 与 Webhook 共用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 出站白名单策略：默认拒绝回环/私网地址，若桥接服务运行在本机或内网，需要把对应主机或 IP（如 `127.0.0.1`、`host.docker.internal`）加入白名单；同时确认容器网络能够访问该地址且上游桥允许来源（默认仅回环，容器跨主机访问时可能需要在上游配置 `allowRemote` 并做好网络隔离）

### Bark（bark）

用于对接自建 Bark 推送服务，将通知标题和正文推送到 iOS 设备。支持通知分组（`group`）和中断级别（`level`）配置，不暴露 `sound`、`icon`、点击跳转等其它 Bark 高级参数：

```json
{
  "name": "ops-bark",
  "type": "bark",
  "config": {
    "url": "https://bark.example.com",
    "device_key": "example-device-key",
    "group": "notify-hub",
    "level": "active",
    "timeout_seconds": 10
  }
}
```

- `url` 必填：Bark 服务地址，仅允许 `http`/`https`，禁止 userinfo、query、fragment；路径只允许为空、`/` 或 `/push`，发送时统一调用 `/push`
- `device_key` 必填：Bark App 中的设备推送密钥（不是 64 位十六进制的 APNs device token）；作为只写敏感字段，API 响应和投递快照中显示为 `***`，PATCH 省略或回传 `***` 保留旧值，新值替换旧值；数据库使用 `NOTIFY_SECRET_KEY` 加密存储
- `group` 可选：通知分组，去除首尾空白后为空默认 `notify-hub`，最多 256 个 Unicode 字符且禁止控制字符
- `level` 可选：通知中断级别，去除首尾空白后为空默认 `active`，可选 `active`（正常提醒）、`passive`（静默通知）、`timeSensitive`（时效性通知）、`critical`（重要警告，需要 iOS 重要警告权限）
- `timeout_seconds` 可选：默认 `10`，范围 `1-120`
- 请求体只包含 `device_key`、`title`、`body`、`group`、`level`；`body` 为正文加末尾自动发送时间行，不附加严重级别或 metadata；禁止跟随重定向
- HTTP 2xx 视为成功；若响应 JSON 中存在 `code` 且不等于 `200` 则视为失败；错误响应最多记录 512 字节并脱敏 `device_key`
- 已有 Bark 渠道未配置 `group`/`level` 时继续可用，发送时使用默认值
- 与 Webhook/IM 推送桥共用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 出站白名单策略：默认只允许公网目标；自建服务位于内网或配置了受限白名单时，需要把对应主机加入白名单

### QQ 官方机器人（qq_bot）

用于向 QQ 群聊（`group_openid`）或单聊（`user_openid`）单向发送纯文本通知。机器人凭证作为共享「机器人账号」单独管理，一个账号可被多个 `qq_bot` 渠道复用；QQ 官方 WebSocket/发送由独立 `bot-bridge` 容器（Node.js 22.24.0、官方 `@tencent-connect/qqbot-nodejs` 1.1.0 与 `@tencent-connect/qqbot-connector` 1.2.0）执行。支持手动填写 AppID/AppSecret，也支持管理台扫码绑定（同源二维码、管理员凭据绑定、内存会话 TTL 5 分钟、每管理员凭据最多 3 个、重启失效、secret 永不返回浏览器）；渠道编辑时可按账号/沙箱获取最近捕获的群聊/单聊目标 openid 并查看脱敏连接状态（目标仅内存保留 10 分钟、每类最多 10 个，不保存消息正文）。**部署前需满足**：真实 QQ 官方机器人已验证 WebSocket 可连接且可主动发送，群聊目标需群主在群机器人资料卡开启「机器人主动在群聊内发言」；含 URL 的正文可能需要配置 QQ 开放平台消息 URL 白名单，主动消息受平台额度与策略限制（详见 `docs/qqbot-platform-validation.md` 和 `docs/operations.md`）。

机器人账号管理 API（仅管理员）：

```json
POST /api/v1/qqbot-accounts
{"name":"ops-bot","app_id":"1000000001","client_secret":"qq-app-secret-example"}
```

- `GET /api/v1/qqbot-accounts`、`GET/PATCH/DELETE /api/v1/qqbot-accounts/{id}`；列表/详情/创建/更新响应中的 `client_secret` 恒为 `***`，日志、错误、投递快照不包含明文或摘要。
- `name` 去掉首尾空白后 1-100 个 Unicode 字符且全局唯一；`app_id` 1-64 位数字且全局唯一，创建后不可修改（`PATCH` 出现 `app_id` 字段返回 `400`）；`client_secret` 加密保存，`PATCH` 省略或传 `***` 保留旧值，创建时 `***` 无效。
- 创建/更新支持顶层 `bind_session_id` 消费扫码凭证；会话属于当前管理员凭据且只能消费一次（保存失败也销毁，需重新扫码）；不能与显式 `client_secret` 同时提交；更新已有账号时扫码 AppID 与原账号不一致返回 `409 qq_bot_account_app_id_mismatch`。
- 通过 `bind_session_id` 创建/更新保存后，机器人会临时上线最多 5 分钟（即使尚未创建 `qq_bot` 渠道），以便手机 QQ 连接页从「连接中」自动完成连接；之后若仍无渠道引用会自动断开，有渠道引用则保持连接。
- 被任一 `qq_bot` 渠道引用时删除账号返回 `409 qq_bot_account_in_use`；先删除或改绑相关渠道。

`qq_bot` 渠道配置：

```json
{
  "name": "ops-qq-group",
  "type": "qq_bot",
  "config": {
    "account_id": "<QQ_BOT_ACCOUNT_ID>",
    "target_type": "group",
    "target_id": "<GROUP_OPENID>",
    "sandbox": false,
    "timeout_seconds": 10
  }
}
```

- `account_id` 必填且必须引用已存在的机器人账号（不存在返回 `400`）；`target_type` 为 `group` 或 `c2c`；`target_id` 去除首尾空白后 1-256 个 Unicode 字符且禁止控制字符；`sandbox` 默认 `false`，并参与账号连接/目标隔离（同一账号的正式与沙箱环境按 `account_id:sandbox` 分别连接）；`timeout_seconds` 为 1-120 的整数，默认 10。
- 渠道配置和投递快照只包含上述非敏感字段，不包含 `client_secret`/AppID/token；`target_id` 与 AppID 及环境绑定，切换账号或沙箱后需要重新获取目标 ID。Web 管理台「渠道管理 → 机器人账号」维护账号（支持手动凭证与扫码绑定），渠道编辑弹窗可获取最近目标 ID 辅助填写（需先在群内 `@机器人` 或私聊机器人发送消息）并刷新连接状态；扫码绑定依赖 `@tencent-connect/qqbot-connector` 1.2.0（分发许可已确认，禁止移除固定版本约束）。
- 投递文本为「`title` + 换行 + `content`」，其中 `content` 末尾自动追加发送时间行；最多 5000 个 UTF-16 码元（含追加时间行），超限该渠道失败且不截断；不附加严重级别、metadata 或通知 ID。
- notify-hub 使用固定内部地址 `NOTIFY_BOT_BRIDGE_URL`（默认 `http://bot-bridge:8080`）连接专用 Docker 网络中的 bot-bridge，不经过 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`，也不允许在渠道配置自定义桥地址；bot-bridge 不发布宿主机端口。
- 账号同步只覆盖至少被一个 `qq_bot` 渠道引用（含禁用渠道）的账号，创建/更新/删除渠道或账号后异步触发，并每 30 秒对账；bot-bridge 不可达时账号同步失败不阻塞 `/readyz`，发送前发现账号未加载会重新同步并最多重试一次。渠道禁用直接 `skipped/channel_disabled` 不调用桥；账号缺失/无法解密记录 `skipped/channel_unavailable`；实际调用桥后的失败记录 `failed` 及尝试历史，可手动重试。
- 机器人密钥支持 `NOTIFY_SECRET_KEY` 加密存储；升级到含迁移 `016_qq_bot_accounts.sql` 的版本前必须停 notify-hub 并备份数据目录和 `NOTIFY_SECRET_KEY`。bot-bridge Compose、网络隔离约束、发布与回滚步骤见 [`docs/operations.md`](docs/operations.md)。

### 发信配置（共享 SMTP）

多个邮件渠道可以共享同一个 SMTP 发信配置；发信配置保存发送端账号、密码和发件人，邮件渠道只保存引用和收件人列表。

先创建发信配置（`POST /api/v1/senders`）：

```json
{
  "name": "示例发件配置",
  "config": {
    "host": "smtp.example.com",
    "port": 465,
    "username": "notify@example.com",
    "password": "smtp-auth-code",
    "from": "notify@example.com",
    "tls_mode": "implicit"
  }
}
```

- `tls_mode`：`starttls`（默认）、`implicit`（通常配 465 端口）、`none`
- `username` 和 `password` 必须同时设置或同时为空；为空时不进行 SMTP 认证
- `tls_mode=none` 且配置认证时，仅允许 localhost/回环地址，避免凭据明文发送到远程服务器
- `password` 是只写字段：API 响应中显示为 `***`，PATCH 时省略或回传 `***` 表示保留旧密码；密码使用 AES-256-GCM 加密落库
- 修改发信配置会影响所有引用它的邮件渠道；仍被渠道引用的发信配置禁止删除（返回 `409 sender_in_use`）
- Web 管理台「渠道管理 → 发信配置」可管理共享发送端

### 邮件渠道（SMTP）

邮件渠道通过 `sender_id` 引用发信配置，并填写自己的收件人列表：

```json
{
  "name": "ops-mail",
  "type": "email",
  "config": {
    "sender_id": "sender-id-from-api",
    "to": ["ops@example.com"]
  }
}
```

- 一个邮件渠道允许填写一个或多个收件人；多个收件人仍属于同一渠道、同一条投递记录
- 多个收件目标需要分别统计时，创建多个邮件渠道并引用同一 `sender_id` 即可
- 每个邮件渠道可单独启用/禁用、修改收件人，并可作为不同任务路由的渠道绑定（按路由最低级别控制）
- `sender_id` 不存在时创建/更新渠道返回 `400`
- 邮件正文为纯文本，主题为通知标题，附带严重级别、通知 ID 和 metadata
- 投递快照记录解析后的脱敏配置（含 SMTP 主机、发件人、收件人和 `"password":"***"`）
- 升级时旧版本的内联 SMTP 邮件渠道会自动迁移为共享发信配置 + 原邮件渠道，保留渠道 ID 和名称
- 渠道仍被任一任务路由绑定时禁止删除（`DELETE /api/v1/channels/{id}` 返回 `409 channel_in_use`），需先从所有路由移除绑定；解绑后删除时会级联删除所有包含该渠道投递记录的通知（及这些通知的全部投递记录）；不涉及该渠道的通知保留

### 日志渠道

```json
{"name": "local-log", "type": "log", "config": {"level": "info"}}
```

`level` 支持 `debug`、`info`、`warn`、`error`。如果渠道级别低于应用日志级别（例如渠道 `debug`、应用 `info`），该次投递会返回失败，避免出现“日志被过滤但仍标记成功”的情况。

## 配置参考

### Compose 部署变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `NOTIFY_BIND_ADDR` | `127.0.0.1` | Compose 宿主机监听地址 |
| `NOTIFY_PORT` | `8080` | Compose 宿主机端口 |
| `NOTIFY_DATA_DIR` | `./data` | Compose 宿主机数据目录；生产建议 `/srv/notify-hub/data` |

容器内数据库路径固定为 `/data/notify-hub.db`，数据目录 bind mount 到 `/data`，不使用命名卷。`compose.yaml` 的 `stop_grace_period` 固定为 `40s`；若调大 `NOTIFY_SHUTDOWN_TIMEOUT`，必须同步调大该值，否则容器会在优雅停机完成前被强制终止。

### 应用与安全变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `NOTIFY_HTTP_ADDR` | `:8080` | 容器内 HTTP 监听地址 |
| `NOTIFY_DB_PATH` | `./data/notify-hub.db` | SQLite 文件路径；容器内为 `/data/notify-hub.db` |
| `NOTIFY_SECRET_KEY` | 无 | 配置加密密钥，必填，32 字节（64 位十六进制或 base64）；丢失后已有渠道/发信配置无法解密 |
| `NOTIFY_SECRET_KEY_FILE` | 无 | 从文件读取配置加密密钥；与 `NOTIFY_SECRET_KEY` 不能同时设置 |
| `NOTIFY_ADMIN_USERNAME` | `admin` | Web 管理台登录用户名 |
| `NOTIFY_ADMIN_PASSWORD` | 内置默认 `notify-hub` | 首次密码或重置密码，至少 12 字符；未设置时使用内置默认密码，首次登录强制修改；设置后同样强制首次修改 |
| `NOTIFY_ADMIN_PASSWORD_FILE` | 空 | 从文件读取初始/重置密码；与 `NOTIFY_ADMIN_PASSWORD` 不能同时设置 |
| `NOTIFY_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `NOTIFY_LOG_FORMAT` | `text` | `text` / `json` |
| `NOTIFY_SHUTDOWN_TIMEOUT` | `30s` | 优雅停机超时，必须大于 `NOTIFY_DISPATCH_TIMEOUT` |
| `NOTIFY_DISPATCH_TIMEOUT` | `15s` | 单次通知全部渠道投递的总超时 |
| `NOTIFY_RATE_LIMIT_RPS` | `20` | 管理员凭据与每个发送密钥分别计数的令牌补充速率；`0` 关闭限流 |
| `NOTIFY_RATE_LIMIT_BURST` | `40` | 每个令牌桶的容量；限流开启时必须大于 0 |
| `NOTIFY_TRUSTED_PROXIES` | 空 | 可信反向代理 IP/CIDR，逗号分隔；留空时不信任 `X-Forwarded-For` |
| `NOTIFY_MAX_CONCURRENT_DELIVERIES` | `64` | 所有通知共用的最大并发出站投递数，范围 1-4096 |
| `NOTIFY_RETENTION_DAYS` | `30` | 通知与投递记录保留天数，每天清理一次；`0` 关闭清理 |
| `NOTIFY_AUTH_FAILURE_LIMIT` | `10` | 同一客户端 IP 每分钟允许的鉴权失败次数，超过后返回 `429`；`0` 关闭 |
| `NOTIFY_WEBHOOK_ALLOWED_HOSTS` | 空 | Webhook / IM 推送桥 / Bark 出站白名单，支持精确主机、`*.example.com`、IP、CIDR；留空时允许公网目标并拒绝私网、CGNAT、回环、链路本地及其他保留地址 |
| `NOTIFY_BOT_BRIDGE_URL` | `http://bot-bridge:8080` | QQ 机器人内部 bot-bridge 固定地址（http/https、无 userinfo/query/fragment），仅由 QQ 渠道专用客户端使用；不要把 bot-bridge 加入 Webhook 白名单 |

> **升级提示**：默认保留 30 天通知和投递记录。首次升级到启用保留策略的版本时，30 天前的记录会被清理；如需保留全部历史数据，请在升级前设置 `NOTIFY_RETENTION_DAYS=0`。

> **安全提示**：Web 管理台首次登录必须修改默认密码；管理员 API 密钥默认关闭，需要时在「管理员密钥」页面创建。两类密钥完整内容都只在创建时显示一次，服务端只保存 SHA-256 摘要，可选设置过期时间，到期或删除后立即无法鉴权；请勿在日志、页面或仓库中保存密钥明文。

## 本地开发

要求 Go `1.27.5`（以 `go.mod` 为准）：

```bash
export NOTIFY_SECRET_KEY="$(openssl rand -hex 32)"
export NOTIFY_DB_PATH=./data/notify-hub.db
make run
```

本地启动后打开 `http://127.0.0.1:8080/`，使用默认账号 `admin` / 默认密码 `notify-hub` 登录，首次登录强制修改密码；管理员密钥和发送密钥可在登录后的管理台页面创建。

### 本地 Docker 开发

本地开发使用开发覆盖文件，允许从源码构建；生产 `compose.yaml` 不包含 `build:`，禁止在部署节点构建：

```bash
make up          # 构建并以当前用户身份启动，自动创建可写的 ./data
make down
make logs
```

`make up` 使用 `compose.dev.yaml` 覆盖生产配置，并传入当前 UID/GID；生产部署仍以镜像内的 `10001:10001` 运行，数据目录需要 `chown 10001:10001`。

### 常用命令

```bash
make test           # 运行单元测试和 API 测试
make test-race      # 开启 race detector（需要 gcc/CGO）
make scripts-test   # 运行发布脚本单元测试（bump_version/check_release_pr）
make check          # gofmt + go vet + go test + 发布脚本测试
make release-check  # 校验仓库版本声明与当前 VERSION 一致
make vulncheck      # 使用 govulncheck 检查依赖漏洞
make test-e2e       # 使用现有 notify-hub:e2e 镜像运行端到端测试
make test-e2e-build # 重新构建镜像后运行端到端测试
make build          # 输出 bin/notify-hub
make docker-build   # 本地构建镜像（开发覆盖文件）
make deploy         # 生产：docker compose pull && up -d
```

CI 配置位于 `.github/workflows/ci.yml`：push 和 PR 并行运行 `lint`（`gofmt`、`go vet`、发布脚本测试、发布 PR 元数据校验）、`unit`（`go test -race`）、`security`（带缓存 `govulncheck`）、`bot-bridge`（Node.js 22.24.0 `npm ci && npm test`）和 `docker-build`（同时构建 notify-hub 与 bot-bridge Buildx 镜像并使用 GHA 缓存），并由聚合 job `test` 汇总必需结果；同时运行 Docker Compose 端到端测试（`e2e`，包含 notify-hub + bot-bridge 双容器与 mock QQ HTTP/WebSocket）与 Playwright 真实浏览器端到端测试（`browser-e2e`，缓存 npm 与 Playwright 浏览器）。PR 的新推送会取消旧运行，默认分支 `main` 的 push CI 不会被后续合并取消，以保证发布提交的 CI 门禁可完成。默认分支 push/PR 只运行测试；本项目未启用 `:main` 开发镜像，不发布镜像。

`main` 为受保护默认分支：所有改动通过 PR 合入，需通过必需检查 `test`、`e2e`、`browser-e2e` 并由维护者或授权 bot 审查、Approve 后使用 Rebase and merge 合并。`fei-ai-hub-coding-bot` 提交的受控 PR（同仓库、非 draft、非发布 PR、未修改敏感路径、无 `needs-human-approval`），在 PR 自身 `ci.yml` 全部通过（`test`、`e2e`、`browser-e2e`）且 `main` 最新提交 `ci.yml` 同时通过时，由本仓库薄入口 `.github/workflows/bot-automerge.yml` 调用组织 reusable workflow `fei-ai-hub/.github/.github/workflows/bot-automerge.yml@main` 自动加上 `automerge` 标签并由 `fei-ai-hub-review-bot` 使用 Rebase and merge 自动合并（免人工 Approve）；`main` 最新 CI 未通过/缺失时自动加 `needs-human-approval` 标签并评论转人工 Approve。自动合并还要求 PR 内所有 commit 的 author/committer 与 PR 作者一致（coding-bot PR 须归属 coding-bot[bot]，release-bot 发布 PR 须归属 release-bot[bot]），缺失或不一致时转人工。修改 `.github/workflows/**` 等敏感路径的 PR 不自动合并，必须人工审批；按组织规约该敏感路径允许由有 `Workflows` 权限的维护者提交/推送、coding-bot 创建 PR，但属于 commit/PR 身份一致性例外。发布 PR 需由 `fei-ai-hub-release-bot` 创建且同时带 `release` 标签、分支 `release/vX.Y.Z`、标题 `chore(release): vX.Y.Z`（版本一致）才可由薄入口配置 `allowed_release_pr_authors: fei-ai-hub-release-bot[bot]` 自动合并；格式不完整/版本不一致的发布 PR、其他作者的发布 PR 不自动合并。修改 `.github/workflows/**`/`.github/actions/**` 或发布/CI 脚本的 PR 不自动合并；人类 PR 和其他未列入白名单的 PR 也不自动合并；bot 不 Approve，不能绕过 CI/线性历史/force push/删除限制。自动合并需要组织 Actions Variable `REVIEW_BOT_APP_ID` 与 Secret `REVIEW_BOT_PRIVATE_KEY`（`fei-ai-hub-review-bot` 凭据）并授权给当前仓库；薄入口通过 `allowed_pr_authors: fei-ai-hub-coding-bot[bot]` 允许 coding-bot PR，并通过 `allowed_release_pr_authors: fei-ai-hub-release-bot[bot]` 允许 release-bot 合法发布 PR，合并身份仍为 `fei-ai-hub-review-bot`。收到用户/维护者明确发布指令后，使用 `.github/workflows/bump-version.yml` 手动输入稳定版本号 `vX.Y.Z` 自动更新全部版本声明并创建特殊发布 PR（`release` 标签、`release/vX.Y.Z` 分支、标题 `chore(release): vX.Y.Z`）；workflow 本身不会自动 Approve、合并或创建 tag，合法发布 PR 由自动合并流程在门禁通过后由 `fei-ai-hub-review-bot` 合并。组织 Actions 需配置最小权限发布 Bot `fei-ai-hub-release-bot` 的 Variable `RELEASE_BOT_APP_ID`、Secret `RELEASE_BOT_PRIVATE_KEY` 并授权给当前仓库（私钥不得写入仓库或日志）。特殊发布 PR 合并且修改 `compose.dev.yaml` 后，`main` push 触发 `.github/workflows/auto-tag.yml`：它通过 GitHub API 校验该提交对应的已合并发布 PR 元数据、版本声明，并等待该提交 `ci.yml` push 运行中 `test`/`e2e`/`browser-e2e` 全部成功（最长 30 分钟），随后创建 annotated tag `vX.Y.Z` 并显式触发 `.github/workflows/release.yml`（tag ref）；普通 PR/推送不满足发布 PR 校验时失败且不创建 tag。`release` workflow 校验 tag 存在且为稳定版 annotated tag、tag 提交属于 `main`、仓库版本号声明与 tag 一致以及 CI 必需 job 成功，通过后幂等确保非 draft、非 prerelease 的 GitHub Release 存在，并直接以 tag ref 调用组织 reusable workflow 发布 `ghcr.io/fei-ai-hub/notify-hub:vX.Y.Z` 与 `latest` 多架构镜像并校验 Public 可见性；仅校验 tag 存在不足以发布，手动创建 Release 不会触发镜像发布。自动流程失败时，在发布 PR 已合并且默认分支 CI 通过后由维护者按组织规约对同一 tag 运行 `gh workflow run release.yml --ref vX.Y.Z` 重跑。

### 端到端测试

`make test-e2e` 需要 Docker Compose v2 和 Python 3.8+。脚本会：

- 使用独立项目名 `notify-hub-e2e`、随机宿主机端口和临时数据目录，不影响正在运行的 `notify-hub`
- 启动隔离的容器、Mock Webhook 和 Mock SMTP 服务
- 验证鉴权、应用管理（创建/重命名/启停）、任务路由 CRUD/投递模式与顺序绑定、发送密钥路由绑定/使用统计/轮换/调整路由/旧密钥未绑定错误、可用渠道查询、按路由作用域幂等、发送密钥禁止 `channels` 与 `severity` 必填、路由跳过/全部跳过状态、渠道删除引用冲突、渠道 CRUD、多渠道投递、Webhook/邮件/IM 推送桥/Bark 实际投递、通知筛选（含 `skipped`/路由）/导出/删除、投递尝试历史与失败渠道手动重试、分页和请求限制
- 结束后自动删除测试容器和临时目录

```bash
make test-e2e                      # 复用当前 notify-hub:e2e 镜像
make test-e2e-build                # 先构建最新代码，再执行测试
python3 scripts/e2e_test.py        # 没有 make 时直接运行
python3 scripts/e2e_test.py --keep # 排查问题时保留容器、数据目录和 Mock 日志
```

镜像不存在时脚本会自动构建。`--build` 会把当前 shell 的 `http_proxy`、`https_proxy`、`no_proxy` 作为 build args 传给 BuildKit，需要代理时先在当前 shell 设置好。当前邮件测试使用本地 Mock SMTP 的 `tls_mode=none` 模式；真实 SMTP 的 STARTTLS、implicit TLS 和认证仍需单独验证。

### 浏览器端到端测试

`scripts/ui_test.mjs` 使用 Playwright 驱动真实 Chromium，CI 的 `browser-e2e` job 会在干净的临时数据库上启动服务和仅测试用 mock bot-bridge（`scripts/mock_qq_bot_bridge.py`，提供扫码绑定/目标/状态假响应）并执行，验证登录/强制改密与会话 Cookie、渠道创建与编辑、QQ 账号扫码绑定/冲突/过期/取消清理、最近目标选择、应用启停、任务路由创建/编辑、发送密钥绑定路由/轮换/调整路由、`skipped` 投递与跳过原因展示、通知筛选/导出下载/尝试历史/失败重试/删除、手动发送必填级别、退出与重新登录等关键 UI 路径。

本地运行需要 Node.js 20+，并启动仅测试用 mock bot-bridge（绑定临时端口/127.0.0.1，禁止暴露公网）：

```bash
(cd scripts && npm ci && npx playwright install chromium)
python3 scripts/mock_qq_bot_bridge.py --port 18082 &
# 另开终端启动一个使用全新数据库的 notify-hub（默认初始账号 admin / notify-hub）
NOTIFY_UI_URL=http://127.0.0.1:8080 \
NOTIFY_BOT_BRIDGE_URL=http://127.0.0.1:18082 \
NOTIFY_UI_MOCK_BRIDGE_URL=http://127.0.0.1:18082 \
NOTIFY_ADMIN_USERNAME=admin \
NOTIFY_ADMIN_PASSWORD=notify-hub \
node scripts/ui_test.mjs
```

脚本会修改初始密码并在数据库中创建测试数据，请使用全新数据库或重启前重置密码；不要在生产实例上运行。CI 在失败时会上传 `browser-e2e-artifacts`（失败截图、错误文本与服务日志）。

## 部署、监控与备份

### 指标

`GET /metrics` 输出 Prometheus 文本格式，需要管理员密钥或管理员会话，不经过业务限流：

```bash
curl -H "X-API-Key: $API_KEY" http://127.0.0.1:8080/metrics
```

指标包括 `notify_hub_http_requests_total`、`notify_hub_http_request_duration_seconds`、`notify_hub_notifications_total{status}`（含 `skipped`）、`notify_hub_deliveries_total`、`notify_hub_deliveries_in_flight`、`notify_hub_deliveries_skipped_total{type,reason}` 和 `notify_hub_notification_retries_total{status}`。被跳过的投递不发起外呼，不计入投递次数/进行中投递数，仅计入跳过指标；手动重试计入投递次数/进行中投递数和重试指标，不重复增加 `notify_hub_notifications_total`。

### 版本

| 组件 | 版本 |
| --- | --- |
| Go | 1.27.5 |
| Gin | v1.12.0 |
| SQLite 驱动（modernc.org/sqlite） | v1.64.0 |
| google/uuid | v1.6.0 |
| Prometheus client_golang | v1.25.0 |
| 构建镜像 | golang:1.27.5-alpine3.25 |
| 运行镜像 | alpine:3.25.0 |
| 应用镜像 | ghcr.io/fei-ai-hub/notify-hub:v0.19.0 |
| bot-bridge 运行时 | node:22.24.0-alpine3.24；`@tencent-connect/qqbot-nodejs` 1.1.0；`@tencent-connect/qqbot-connector` 1.2.0（分发许可已确认） |
| 二维码生成（Go） | `rsc.io/qr` v0.2.0 |
| bot-bridge 镜像 | ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z（与 notify-hub 发布 tag 一致） |

发布新版本前需按组织发布规约判断版本号（纯文档、测试、CI 或无行为变化的内部重构不发版），并在收到明确发布指令后通过 `.github/workflows/bump-version.yml` / `scripts/bump_version.py` 统一更新 `README.md`、`AGENTS.md`、`Dockerfile`、`Makefile`、`compose*.yaml`、`docs/operations.md` 等文件中的版本声明，不允许使用 `latest`；Dockerfile 基础镜像版本按需单独升级。部署节点只修改固定镜像 tag，然后 `docker compose pull && docker compose up -d`，禁止 `git clone`、`docker build` 或 `docker compose up --build`。

升级默认保留现有数据库和数据目录内容；只有用户明确指示不保留数据时，才可重建或清空数据。升级到包含迁移 `012_application_disable_key_usage.sql`、`013_idempotency_scope.sql`、`014_delivery_attempts.sql`、`015_send_routes.sql`、`017_route_delivery_mode.sql` 的版本会新增应用启停/密钥使用字段、任务路由与路由渠道绑定表、发送密钥与通知 `route_id`、投递 `skip_reason`，并替换幂等唯一索引和新增投递尝试表（既有投递回填为第 1 次尝试）；迁移 `017` 为路由/通知/投递增加 `delivery_mode` 与顺序字段，历史数据默认 `broadcast`/位置 0。迁移 `015` 后旧发送密钥 `route_id` 为空，发送/查询可用渠道返回 `403 route_not_configured`，需先在管理台创建任务路由并通过「调整路由」或 `PATCH /api/v1/send-keys/{id}` 补绑；不会把旧空 `allowed_channels` 自动迁移为全渠道广播。升级到包含迁移 `016_qq_bot_accounts.sql` 的版本只新增 `qq_bot_accounts` 表（共享机器人账号，`client_secret` 加密保存），不改既有表；升级前必须停 notify-hub 备份数据目录并单独保管 `NOTIFY_SECRET_KEY`，再按 `docs/operations.md` 先部署/校验 bot-bridge 并启动固定版本 notify-hub。旧版本程序不感知任务路由、跳过状态、应用停用、作用域幂等、尝试记录和 QQ 机器人账号，完整回滚需同时恢复升级前数据备份和旧固定镜像。

### 数据备份

```bash
docker compose stop notify-hub
sudo tar -C /srv/notify-hub -czf /srv/notify-hub/backup-$(date +%Y%m%d-%H%M%S).tar.gz data
docker compose start notify-hub
```

SQLite 使用 WAL 模式，运行中直接复制文件可能丢失未检查点的数据，建议先停止容器。恢复时解压到同一目录，并执行 `chown -R 10001:10001 /srv/notify-hub/data`。

数据库中的渠道配置和共享发信配置使用 `NOTIFY_SECRET_KEY` 加密。备份数据库时不要把加密密钥放在同一个归档或可被数据备份访问的位置；恢复时必须使用同一把密钥，密钥丢失将无法解密已保存的配置。

## 限制与路线图

### 当前限制与取舍

- 发送为同步执行：请求会等待所有实际投递渠道返回，受 `NOTIFY_DISPATCH_TIMEOUT` 限制；`skipped` 投递不发起外呼
- 进程在投递过程中崩溃时，下次启动会收尾遗留的 `processing` 通知并按通知 `delivery_mode` 重算状态（`broadcast` 为 `success`/`partial`/`failed`，`failover` 任一成功即 `success`）；`failover` 中已有成功后的 `pending` 投递改为 `skipped`/`previous_channel_succeeded`，其余未完成投递标记为失败；不会自动重新投递
- 通知和投递记录默认保留 30 天，由 `NOTIFY_RETENTION_DAYS` 控制；清理会同时删除对应的幂等键和投递尝试，超期后用同一 key 重试会被视为新请求
- 暂无自动重试/异步队列、模板和订阅；任务路由支持 `broadcast`（按 `min_severity` 过滤后全部投递）与 `failover`（按顺序首个成功即停止）两种模式，失败渠道需管理员在通知详情中手动重试（同步执行，使用当前渠道配置；跳过投递不会重试；`failover` 已有成功投递时禁止重试）
- 支持 `Idempotency-Key` 请求头：发送密钥按绑定路由作用域隔离（升级前旧通知兼容应用作用域），管理员/Web 会话共享空作用域；相同作用域内 key 且内容相同返回已有通知（路由禁用后仍可重放），内容不同返回 `409`；不同路由/应用可复用同一 key；首次投递失败后用同一 key 重试会返回首次失败结果，不会重新投递
- 通知历史支持时间范围、关键词、应用、路由、渠道、通知状态和投递状态（含 `skipped`）筛选；导出 CSV/JSON 不包含 `channel_config` 快照；删除通知会级联删除投递/尝试并释放对应幂等键；路由绑定中的渠道禁止删除
- 限流和鉴权失败计数都是单进程内存实现；多副本部署需要外部共享限流（当前 SQLite 设计也面向单实例）
- 渠道配置与发信配置加密密钥丢失后无法恢复，需单独备份；加密密钥轮换需后续版本支持

### 后续计划

1. 异步队列、失败重试和死信记录
2. 通知模板与变量渲染
3. 订阅偏好、更复杂的路由策略和更细粒度限流
4. 多租户与权限角色（只读/分权）
5. 渠道加密密钥轮换与多密钥解密支持

## 文档

- [外部程序接入指南](docs/integration.md)
- [API 文档](docs/api.md)
- [设计说明](docs/design.md)
- [部署与运维](docs/operations.md)
- [Web 管理台说明](web/README.md)
- [Release notes 模板](docs/release-notes-template.md)
