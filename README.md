# notify-hub

统一通知网关。业务系统只需调用一个 HTTP API，即可把通知发送到 Webhook、邮件或本地日志渠道，并保留完整的发送记录。

当前版本：`v0.4.0`，提供 HTTP API 和内置 Web 管理台（访问服务根路径 `/`）。

## 特性

- 统一发送接口：一次请求可同时投递多个渠道；`channels` 必填，不会隐式广播
- 发送密钥管理：Web 管理台可新增、删除多个发送密钥并按密钥限制允许渠道；完整密钥只在创建时显示一次，服务端只保存 SHA-256 摘要
- 发送密钥可用渠道查询：`GET /api/v1/send/channels` 按当前密钥的允许渠道（托管密钥的 `allowed_channels` 或环境变量密钥的 `NOTIFY_SEND_ALLOWED_CHANNELS`）返回可投递的启用渠道（不含配置）
- 渠道管理：Webhook、SMTP 邮件、本地日志三种内置渠道
- 共享发信配置：多个邮件渠道可复用同一 SMTP 发送端（账号/密码只保存一份），每个收件目标作为独立邮件渠道管理
- 发送审计：通知与每个渠道的投递结果落库，可查询、筛选、分页
- SQLite 持久化：纯 Go 驱动，无需额外数据库；WAL 模式
- API Key 鉴权：支持 `X-API-Key` 或 `Authorization: Bearer`，用于程序化 API 客户端
- Web 管理台用户名密码登录：首次登录使用默认账号 `admin` / 默认密码 `notify-hub`，强制修改密码；bcrypt 哈希存储在 SQLite
- 内置限流：管理员密钥和每个发送密钥分别限流，登录与鉴权失败按客户端 IP 限流并记录审计日志
- 崩溃恢复：启动时自动收尾上次进程遗留的 `processing` / `pending` 记录
- 数据保留：按 `NOTIFY_RETENTION_DAYS` 每天清理过期通知
- Webhook SSRF 防护：默认拒绝私网、回环和链路本地目标，可按主机白名单放行
- 渠道密钥加密存储：SMTP 密码、Webhook 鉴权头等渠道配置使用 AES-256-GCM 加密后写入 SQLite，密钥由 `NOTIFY_SECRET_KEY` 提供
- Prometheus 指标：`/metrics` 需要管理员密钥
- 结构化日志、请求 ID、优雅停机
- 内置零依赖 Web 管理台：用户名密码登录、首次登录强制改密、发送通知、查看投递详情、管理渠道与发送密钥，静态资源内嵌进二进制
- GHCR 固定版本镜像，Docker Compose 部署；数据 bind mount 到宿主机目录

## 架构

```text
HTTP API (Gin)
    │
    ▼
Notification Service ──────► Channel Registry
    │                         ├── webhook
    │                         ├── email (SMTP)
    │                         └── log
    ▼
SQLite
  ├── channels
  ├── notifications
  └── deliveries
```

一次发送会先写入 `processing` 状态的通知和 `pending` 状态的投递记录，再并发调用各渠道；全部完成后汇总为 `success` / `partial` / `failed`。详细设计见 [`docs/design.md`](docs/design.md)。

```text
notify-hub/
├── cmd/notify-hub/        # 程序入口
├── internal/
│   ├── channel/           # 渠道实现、配置校验与 SSRF 策略
│   ├── config/            # 环境变量配置与密钥文件
│   ├── httpapi/           # 路由、中间件、处理器、指标
│   ├── metrics/           # Prometheus 指标定义
│   ├── model/             # 领域模型
│   ├── service/           # 业务逻辑
│   └── store/             # SQLite 存储与迁移
├── scripts/e2e_test.py    # 端到端测试
├── web/                   # 内嵌 Web 管理台（原生 HTML/CSS/JS）
├── .github/workflows/     # CI + GHCR 发布
├── docs/                  # API、外部接入、设计、运维文档与发布模板
├── compose.yaml           # 生产部署（只拉 GHCR 镜像）
├── compose.dev.yaml       # 本地开发覆盖（允许源码构建）
├── compose.e2e.yaml       # 端到端测试覆盖
└── Dockerfile
```

## 快速开始（GHCR + Docker Compose）

生产部署只拉取已发布镜像，不在部署节点构建源码。

```bash
cp .env.example .env
chmod 600 .env
# 编辑 .env：
#   NOTIFY_API_KEY=<至少 32 字符的随机值>
#   NOTIFY_SECRET_KEY=<openssl rand -hex 32 生成的 64 位十六进制>
#   NOTIFY_DATA_DIR=/srv/notify-hub/data

sudo mkdir -p /srv/notify-hub/data
sudo chown 10001:10001 /srv/notify-hub/data
sudo chmod 700 /srv/notify-hub/data

docker compose pull
docker compose up -d
docker compose ps
curl http://127.0.0.1:8080/healthz
curl http://127.0.0.1:8080/readyz
# 浏览器打开 http://127.0.0.1:8080/
# 首次登录默认账号 admin / 默认密码 notify-hub，登录后强制修改密码
```

镜像在 `compose.yaml` 中固定为 `ghcr.io/fei-ai-hub/notify-hub:v0.4.0`。不要使用 `latest`，也不要省略 tag。升级只修改 tag，然后重新执行 `docker compose pull && docker compose up -d`。

> 生产部署：API Key 和通知内容默认通过明文 HTTP 传输。默认端口只绑定 `127.0.0.1`；公网访问必须前置 Caddy、Nginx 等 TLS 反向代理。

创建日志渠道：

```bash
export API_KEY='替换为 .env 中的 NOTIFY_API_KEY'

curl -s -X POST http://127.0.0.1:8080/api/v1/channels \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"name":"local-log","type":"log","config":{"level":"info"}}'
```

发送一条通知：

```bash
curl -s -X POST http://127.0.0.1:8080/api/v1/notifications \
  -H "X-API-Key: $API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "title": "部署完成",
    "content": "notify-hub v0.4.0 已上线",
    "severity": "info",
    "metadata": {"env": "prod"},
    "channels": ["local-log"]
  }'
```

查询发送记录：

```bash
curl -s "http://127.0.0.1:8080/api/v1/notifications?limit=10" \
  -H "X-API-Key: $API_KEY"
```

发送通知必须显式填写 `channels`（至少一个渠道 ID 或名称）；省略或传入空数组返回 `400`，不会发送。程序化客户端可使用发送密钥先查询当前可用渠道：

```bash
curl -s http://127.0.0.1:8080/api/v1/send/channels \
  -H "X-API-Key: $NOTIFY_SEND_API_KEY"
```

管理员可在 Web 管理台「发送密钥」页面创建或删除供不同业务系统使用的发送密钥；创建时可选择允许的渠道，完整密钥只显示一次。

完整接口说明见 [`docs/api.md`](docs/api.md)，外部程序接入指南见 [`docs/integration.md`](docs/integration.md)，部署、升级、备份和回滚见 [`docs/operations.md`](docs/operations.md)。

## 渠道配置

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
- 默认拒绝私网、回环和链路本地地址。需要访问内网 Webhook 时，把目标主机、IP 或 CIDR 加入 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`；配置后只允许列表内主机

未配置白名单时，DNS 解析和拨号阶段都会检查目标 IP，并直接拨号到校验后的公网地址，避免 DNS rebinding。渠道配置中的 `headers` 在 API 响应中会被替换为 `***`，更新时原样回传 `***` 即可保留旧值。

### 发信配置（共享 SMTP）

多个邮件渠道可以共享同一个 SMTP 发信配置；发信配置保存发送端账号、密码和发件人，邮件渠道只保存引用和收件人列表。

先创建发信配置（`POST /api/v1/senders`）：

```json
{
  "name": "163 发件配置",
  "config": {
    "host": "smtp.163.com",
    "port": 465,
    "username": "notify@163.com",
    "password": "smtp-auth-code",
    "from": "notify@163.com",
    "tls_mode": "implicit"
  }
}
```

- `tls_mode`：`starttls`（默认）、`implicit`（通常配 465 端口）、`none`
- `username` 为空时不进行 SMTP 认证；用户名和密码必须同时设置
- `password` 是只写字段：API 响应中显示为 `***`，PATCH 时省略或回传 `***` 表示保留旧密码；密码使用 AES-256-GCM 加密落库
- 修改发信配置会影响所有引用它的邮件渠道；仍被渠道引用的发信配置禁止删除（返回 `409 sender_in_use`）
- Web 管理台的「渠道管理 → 发信配置」可管理共享发送端

### 邮件（SMTP）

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
- 多个收件目标需要分别统计时，创建多个邮件渠道并引用同一 `sender_id` 即可，例如 `163-运维` 和 `163-开发` 是两个独立渠道
- 每个邮件渠道可单独启用/禁用、修改收件人、被发送密钥白名单单独控制
- 删除任一渠道时，会级联删除所有包含该渠道投递记录的通知（及这些通知的全部投递记录）；其他通知保留
- `sender_id` 不存在时创建/更新渠道返回 `400`
- 邮件正文为纯文本，附带严重级别、通知 ID 和 metadata
- 投递快照记录解析后的脱敏配置（含 SMTP 主机、发件人、收件人和 `"password":"***"`）
- 升级时旧版本的内联 SMTP 邮件渠道会自动迁移为共享发信配置 + 原邮件渠道，保留渠道 ID 和名称

### 日志

```json
{"name": "local-log", "type": "log", "config": {"level": "info"}}
```

`level` 支持 `debug`、`info`、`warn`、`error`。如果渠道级别低于应用日志级别（例如渠道 `debug`、应用 `info`），该次投递会返回失败，避免出现“日志被过滤但仍标记成功”的情况。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `NOTIFY_HTTP_ADDR` | `:8080` | 容器内 HTTP 监听地址 |
| `NOTIFY_DB_PATH` | `./data/notify-hub.db` | SQLite 文件路径；容器内为 `/data/notify-hub.db` |
| `NOTIFY_API_KEY` | 无 | 管理员 API 密钥，必填，至少 32 字符 |
| `NOTIFY_API_KEY_FILE` | 无 | 从文件读取管理员密钥；与 `NOTIFY_API_KEY` 不能同时设置 |
| `NOTIFY_ADMIN_API_KEY` | 无 | 管理员密钥别名，优先级高于 `NOTIFY_API_KEY` |
| `NOTIFY_ADMIN_API_KEY_FILE` | 无 | 从文件读取管理员密钥别名 |
| `NOTIFY_SEND_API_KEY` | 空 | 可选静态发送密钥，至少 32 字符；仅允许 `POST /notifications` 和 `GET /send/channels`，必须与管理员密钥不同；支持与 Web 管理台创建的托管发送密钥同时使用 |
| `NOTIFY_SEND_API_KEY_FILE` | 空 | 从文件读取静态发送密钥 |
| `NOTIFY_SECRET_KEY` | 无 | 渠道配置加密密钥，必填，32 字节（64 位十六进制或 base64）；丢失后已有渠道配置无法解密 |
| `NOTIFY_SECRET_KEY_FILE` | 无 | 从文件读取渠道配置加密密钥；与 `NOTIFY_SECRET_KEY` 不能同时设置 |
| `NOTIFY_ADMIN_USERNAME` | `admin` | Web 管理台登录用户名 |
| `NOTIFY_ADMIN_PASSWORD` | 内置默认 `notify-hub` | 首次密码或重置密码，至少 12 字符；未设置时使用内置默认密码，首次登录强制修改；设置后同样强制首次修改 |
| `NOTIFY_ADMIN_PASSWORD_FILE` | 空 | 从文件读取初始/重置密码；与 `NOTIFY_ADMIN_PASSWORD` 不能同时设置 |
| `NOTIFY_BIND_ADDR` | `127.0.0.1` | Compose 宿主机监听地址 |
| `NOTIFY_PORT` | `8080` | Compose 宿主机端口 |
| `NOTIFY_DATA_DIR` | `./data` | Compose 宿主机数据目录；生产建议 `/srv/notify-hub/data` |
| `NOTIFY_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `NOTIFY_LOG_FORMAT` | `text` | `text` / `json` |
| `NOTIFY_SHUTDOWN_TIMEOUT` | `30s` | 优雅停机超时，必须大于 `NOTIFY_DISPATCH_TIMEOUT` |
| `NOTIFY_DISPATCH_TIMEOUT` | `15s` | 单次通知全部渠道投递的总超时 |
| `NOTIFY_RATE_LIMIT_RPS` | `20` | 管理员密钥与每个发送密钥分别计数的令牌补充速率；`0` 关闭限流 |
| `NOTIFY_RATE_LIMIT_BURST` | `40` | 每个令牌桶的容量；限流开启时必须大于 0 |
| `NOTIFY_TRUSTED_PROXIES` | 空 | 可信反向代理 IP/CIDR，逗号分隔；留空时不信任 `X-Forwarded-For` |
| `NOTIFY_MAX_CONCURRENT_DELIVERIES` | `64` | 所有通知共用的最大并发出站投递数，范围 1-4096 |
| `NOTIFY_RETENTION_DAYS` | `30` | 通知与投递记录保留天数，每天清理一次；`0` 关闭清理 |
| `NOTIFY_AUTH_FAILURE_LIMIT` | `10` | 同一客户端 IP 每分钟允许的鉴权失败次数，超过后返回 `429`；`0` 关闭 |
| `NOTIFY_SEND_ALLOWED_CHANNELS` | 空 | 环境变量静态发送密钥可用的渠道 ID 或名称，逗号分隔；同时限制发送目标和 `GET /send/channels` 返回结果，留空表示全部启用渠道；不影响托管发送密钥 |
| `NOTIFY_WEBHOOK_ALLOWED_HOSTS` | 空 | Webhook 出站白名单，支持精确主机、`*.example.com`、IP、CIDR；留空时允许公网目标并拒绝私网/回环/链路本地目标 |

Compose 会读取 `.env`。容器内数据库固定为 `/data/notify-hub.db`，宿主机目录由 `NOTIFY_DATA_DIR` 指定并 bind mount 到 `/data`，不使用命名卷。`compose.yaml` 的 `stop_grace_period` 固定为 `40s`；若调大 `NOTIFY_SHUTDOWN_TIMEOUT`，必须同步调大该值，否则容器会在优雅停机完成前被强制终止。

> 升级提示：历史版本没有保留策略。本版本默认保留 30 天，首次启动会删除 30 天前的通知和投递记录。如需保留全部历史数据，请在升级前设置 `NOTIFY_RETENTION_DAYS=0`。

> 安全提示：Web 管理台首次登录使用默认账号 `admin` / 默认密码 `notify-hub`，登录后必须立即修改密码（新密码至少 12 个字符）；修改后的 bcrypt 哈希保存在 SQLite。可通过 `NOTIFY_ADMIN_PASSWORD` / `NOTIFY_ADMIN_PASSWORD_FILE` 设置初始密码或重置已忘记的密码，重置后首次登录仍需修改。未修改默认密码前，Web 会话只能访问修改密码接口，不能操作业务接口。

> 安全提示：只设置 `NOTIFY_API_KEY` 时，该密钥同时拥有渠道管理权限，可以创建任意 Webhook/Email 目标。若要把密钥分发给多个业务系统，请在 Web 管理台「发送密钥」中为每个系统创建独立的托管发送密钥（或同时配置 `NOTIFY_SEND_API_KEY`），业务系统只使用发送密钥；管理员密钥与发送密钥必须不同。托管发送密钥完整内容只在创建时显示一次，服务端只保存 SHA-256 摘要；删除后立即吊销。发送密钥只能调用 `POST /notifications` 和 `GET /send/channels`，不能查询通知列表、通知详情或管理渠道；发送接口会直接返回最终投递结果，重试时配合 `Idempotency-Key` 获取首次结果。需要查询历史记录时请使用管理员密钥。托管发送密钥创建时可选择允许渠道；环境变量静态发送密钥可用 `NOTIFY_SEND_ALLOWED_CHANNELS` 限制，未列出的渠道会返回 `403`。

限流按管理员凭据和每个发送密钥分别计数；未通过鉴权的请求直接返回 `401`，不进入限流桶，因此无法通过伪造 API Key 消耗或撑大限流状态。同一 IP 持续失败会触发独立的鉴权失败限流（`NOTIFY_AUTH_FAILURE_LIMIT`），返回 `429`；有效密钥不会被该限制误伤。鉴权失败和发送密钥/渠道变更会写入审计日志（不含密钥和渠道配置）。只有配置了 `NOTIFY_TRUSTED_PROXIES`，服务才会采信反向代理传入的 `X-Forwarded-For`，否则访问日志使用直连地址。

## 本地开发

要求 Go 1.27.5 或更高版本：

```bash
export NOTIFY_API_KEY=dev-key-at-least-32-characters-long
export NOTIFY_DB_PATH=./data/notify-hub.db
make run
```

本地启动后打开 `http://127.0.0.1:8080/`，使用默认账号 `admin` / 默认密码 `notify-hub` 登录，首次登录强制修改密码。

本地 Docker 开发使用开发覆盖文件，允许从源码构建；生产 `compose.yaml` 不包含 `build:`：

```bash
make up          # 构建并以当前用户身份启动，自动创建可写的 ./data
make down
make logs
```

`make up` 使用 `compose.dev.yaml` 覆盖生产配置，并传入当前 UID/GID；生产部署仍以镜像内的 `10001:10001` 运行，数据目录需要 `chown 10001:10001`。

常用命令：

```bash
make test           # 运行单元测试和 API 测试
make test-race      # 开启 race detector（需要 gcc/CGO）
make check          # gofmt + go vet + go test
make vulncheck      # 使用 govulncheck 检查依赖漏洞
make test-e2e       # 使用现有 notify-hub:e2e 镜像运行端到端测试
make test-e2e-build # 重新构建镜像后运行端到端测试
make build          # 输出 bin/notify-hub
make docker-build   # 本地构建镜像（开发覆盖文件）
make deploy         # 生产：docker compose pull && up -d
```

CI 配置位于 `.github/workflows/ci.yml`：push 和 PR 会运行 `gofmt`、`go vet`、`go test -race`、`govulncheck`，并单独运行 Docker Compose 端到端测试。默认分支 push 和 GitHub Release 会调用组织 reusable workflow 发布 GHCR 镜像。

### 端到端测试

`make test-e2e` 需要 Docker Compose v2 和 Python 3.8+。脚本会：

- 使用独立项目名 `notify-hub-e2e`、随机宿主机端口和临时数据目录，不影响正在运行的 `notify-hub`
- 启动隔离的容器、Mock Webhook 和 Mock SMTP 服务
- 验证鉴权、发送密钥管理（创建/列表/权限/吊销）、静态发送密钥兼容、可用渠道查询、幂等键、必填渠道校验、渠道 CRUD、多渠道投递、Webhook/邮件实际投递、查询筛选、分页和请求限制
- 结束后自动删除测试容器和临时目录

```bash
make test-e2e                      # 复用当前 notify-hub:e2e 镜像
make test-e2e-build                # 先构建最新代码，再执行测试
python3 scripts/e2e_test.py        # 没有 make 时直接运行
```

镜像不存在时脚本会自动构建。`--build` 会把当前 shell 的 `http_proxy`、`https_proxy`、`no_proxy` 作为 build args 传给 BuildKit，需要代理时先在当前 shell 设置好。排查问题时可以保留测试环境：

```bash
python3 scripts/e2e_test.py --keep
```

该命令会保留容器、临时数据目录和 Mock 请求日志，并打印清理命令。当前邮件测试使用本地 Mock SMTP 的 `tls_mode=none` 模式；真实 SMTP 的 STARTTLS、implicit TLS 和认证仍需单独验证。

## 指标

`GET /metrics` 输出 Prometheus 文本格式，需要管理员密钥，不经过业务限流：

```bash
curl -H "X-API-Key: $API_KEY" http://127.0.0.1:8080/metrics
```

指标包括 `notify_hub_http_requests_total`、`notify_hub_http_request_duration_seconds`、`notify_hub_notifications_total`、`notify_hub_deliveries_total` 和 `notify_hub_deliveries_in_flight`。

## 部署与版本

当前固定版本：

| 组件 | 版本 |
| --- | --- |
| Go | 1.27.5 |
| Gin | v1.12.0 |
| SQLite 驱动（modernc.org/sqlite） | v1.64.0 |
| google/uuid | v1.6.0 |
| Prometheus client_golang | v1.25.0 |
| 构建镜像 | golang:1.27.5-alpine3.25 |
| 运行镜像 | alpine:3.25.0 |
| 应用镜像 | ghcr.io/fei-ai-hub/notify-hub:v0.4.0 |

升级时必须显式修改 `Dockerfile`、`compose.yaml` 和 `Makefile` 中的版本号，不允许使用 `latest`。Dockerfile 基础镜像版本按需单独升级。

### 数据备份

```bash
docker compose stop notify-hub
sudo tar -C /srv/notify-hub -czf /srv/notify-hub/backup-$(date +%Y%m%d-%H%M%S).tar.gz data
docker compose start notify-hub
```

SQLite 使用 WAL 模式，运行中直接复制文件可能丢失未检查点的数据，建议先停止容器。恢复时解压到同一目录，并执行 `chown -R 10001:10001 /srv/notify-hub/data`。

数据库中的渠道配置使用 `NOTIFY_SECRET_KEY` 加密。备份数据库时不要把加密密钥放在同一个归档或可被数据备份访问的位置；恢复时必须使用同一把密钥，密钥丢失将无法解密已保存的渠道配置。

## 当前限制与路线图

- 发送为同步执行：请求会等待所有渠道返回，受 `NOTIFY_DISPATCH_TIMEOUT` 限制
- 进程在投递过程中崩溃时，下次启动会把遗留的 `processing` 通知收尾为 `success` / `partial` / `failed`，未完成的投递标记为失败；不会自动重新投递
- 通知和投递记录默认保留 30 天，由 `NOTIFY_RETENTION_DAYS` 控制；清理会同时删除对应的幂等键，超期后用同一 key 重试会被视为新请求
- 暂无自动重试、模板、订阅和路由规则
- 渠道配置（共享发信配置中的邮件密码、Webhook 鉴权头）使用 AES-256-GCM 加密后存储在 SQLite 中；API 响应仍会隐藏密码和鉴权头。升级时旧明文配置会自动加密迁移，旧邮件渠道会自动迁移为共享发信配置，并清理数据库/WAL 中的旧明文页。加密密钥 `NOTIFY_SECRET_KEY` 丢失后无法解密恢复，请单独保管密钥并做好备份
- 支持 `Idempotency-Key` 请求头：相同 key 且请求内容相同时返回已有通知；内容不同返回 `409`，避免误用旧结果
- 限流和鉴权失败计数都是单进程内存实现；多副本部署需要外部共享限流（当前 SQLite 设计也面向单实例）

后续计划：

1. 异步队列、失败重试和死信记录
2. 通知模板与变量渲染
3. 订阅偏好、路由规则和更细粒度限流
4. 多租户与渠道密钥加密存储

## 文档

- [API 文档](docs/api.md)
- [设计说明](docs/design.md)
- [部署与运维](docs/operations.md)
- [Web 管理台](web/README.md)
- [Release notes 模板](docs/release-notes-template.md)
