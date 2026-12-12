# notify-hub

统一通知网关。业务系统只需调用一个 HTTP API，即可把通知发送到 Webhook、邮件或本地日志渠道，并保留完整的发送记录。

当前版本：`0.1.0`，仅提供 API，前端管理界面在 [`web/`](web/) 中预留。

## 特性

- 统一发送接口：一次请求可同时投递多个渠道
- 渠道管理：Webhook、SMTP 邮件、本地日志三种内置渠道
- 发送审计：通知与每个渠道的投递结果落库，可查询、筛选、分页
- SQLite 持久化：纯 Go 驱动，无需额外数据库；WAL 模式
- API Key 鉴权：支持 `X-API-Key` 或 `Authorization: Bearer`
- 内置限流：管理员密钥和发送密钥分别限流，失败鉴权按客户端 IP 限流并记录审计日志
- 崩溃恢复：启动时自动收尾上次进程遗留的 `processing` / `pending` 记录
- 数据保留：按 `NOTIFY_RETENTION_DAYS` 每天清理过期通知
- 结构化日志、请求 ID、优雅停机
- 单容器部署，Docker Compose 固定版本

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

一次发送会先写入 `processing` 状态的通知和 `pending` 状态的投递记录，再并发调用各渠道；全部完成后汇总为 `success` / `partial` / `failed`。

```text
notify-hub/
├── cmd/notify-hub/        # 程序入口
├── internal/
│   ├── channel/           # 渠道实现与配置校验
│   ├── config/            # 环境变量配置
│   ├── httpapi/           # 路由、中间件、处理器
│   ├── model/             # 领域模型
│   ├── service/           # 业务逻辑
│   └── store/             # SQLite 存储与迁移
├── scripts/e2e_test.py    # 端到端测试
├── web/                   # 前端预留
├── .github/workflows/     # CI（gofmt、vet、race、govulncheck、E2E）
├── docs/api.md            # API 文档
├── compose.yaml
├── compose.e2e.yaml       # 端到端测试 Compose 覆盖配置
└── Dockerfile
```

## 快速开始（Docker Compose）

```bash
cp .env.example .env
chmod 600 .env
# 编辑 .env，把 NOTIFY_API_KEY 替换为足够长的随机字符串
docker compose up -d --build
docker compose ps
curl http://127.0.0.1:8080/healthz
curl http://127.0.0.1:8080/readyz
```

> 生产部署：API Key 和通知内容默认通过明文 HTTP 传输。不要把 `8080` 直接暴露到公网；建议把端口绑定改为 `127.0.0.1:${NOTIFY_PORT:-8080}:8080`，并在前面使用 Caddy、Nginx 等终止 TLS。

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
    "content": "notify-hub v0.1.0 已上线",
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

完整接口说明见 [`docs/api.md`](docs/api.md)。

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
- 设置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 后，只允许向白名单主机投递；支持精确主机名、`*.example.com`、IP 和 CIDR

Webhook 可以访问内网地址，请按实际安全边界控制 API Key 的持有者。若服务可能面向公网，建议设置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`，或在容器/网络层增加出站 allowlist。渠道配置中的 `headers` 在 API 响应中会被替换为 `***`，更新时原样回传 `***` 即可保留旧值。

### 邮件（SMTP）

```json
{
  "name": "ops-mail",
  "type": "email",
  "config": {
    "host": "smtp.example.com",
    "port": 587,
    "username": "notify@example.com",
    "password": "smtp-password",
    "from": "notify@example.com",
    "to": ["ops@example.com"],
    "tls_mode": "starttls"
  }
}
```

- `tls_mode`：`starttls`（默认）、`implicit`（通常配 465 端口）、`none`
- `username` 为空时不进行 SMTP 认证
- 邮件正文为纯文本，附带严重级别、通知 ID 和 metadata
- `password` 是只写字段：API 响应中显示为 `***`，PATCH 时省略或回传 `***` 表示保留旧密码

### 日志

```json
{"name": "local-log", "type": "log", "config": {"level": "info"}}
```

`level` 支持 `debug`、`info`、`warn`、`error`。如果渠道级别低于应用日志级别（例如渠道 `debug`、应用 `info`），该次投递会返回失败，避免出现“日志被过滤但仍标记成功”的情况。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `NOTIFY_HTTP_ADDR` | `:8080` | HTTP 监听地址 |
| `NOTIFY_DB_PATH` | `./data/notify-hub.db` | SQLite 文件路径 |
| `NOTIFY_API_KEY` | 空 | 管理员 API 密钥；为空时关闭鉴权（不建议） |
| `NOTIFY_ADMIN_API_KEY` | 空 | 管理员密钥别名，优先级高于 `NOTIFY_API_KEY`；Compose 部署请使用 `NOTIFY_API_KEY` |
| `NOTIFY_SEND_API_KEY` | 空 | 可选发送密钥，仅允许 `POST /notifications`；必须与管理员密钥不同 |
| `NOTIFY_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `NOTIFY_LOG_FORMAT` | `text` | `text` / `json` |
| `NOTIFY_SHUTDOWN_TIMEOUT` | `30s` | 优雅停机超时，必须大于 `NOTIFY_DISPATCH_TIMEOUT` |
| `NOTIFY_DISPATCH_TIMEOUT` | `15s` | 单次通知全部渠道投递的总超时 |
| `NOTIFY_RATE_LIMIT_RPS` | `20` | 管理员密钥与发送密钥分别计数的令牌补充速率；`0` 关闭限流 |
| `NOTIFY_RATE_LIMIT_BURST` | `40` | 每个令牌桶的容量；限流开启时必须大于 0 |
| `NOTIFY_TRUSTED_PROXIES` | 空 | 可信反向代理 IP/CIDR，逗号分隔；留空时不信任 `X-Forwarded-For` |
| `NOTIFY_MAX_CONCURRENT_DELIVERIES` | `64` | 所有通知共用的最大并发出站投递数，范围 1-4096 |
| `NOTIFY_RETENTION_DAYS` | `30` | 通知与投递记录保留天数，每天清理一次；`0` 关闭清理 |
| `NOTIFY_AUTH_FAILURE_LIMIT` | `10` | 同一客户端 IP 每分钟允许的鉴权失败次数，超过后返回 `429`；`0` 关闭 |
| `NOTIFY_SEND_ALLOWED_CHANNELS` | 空 | 发送密钥可用的渠道 ID 或名称，逗号分隔；留空表示全部启用渠道 |
| `NOTIFY_WEBHOOK_ALLOWED_HOSTS` | 空 | Webhook 出站主机白名单，支持精确主机、`*.example.com`、IP、CIDR；留空表示不限制 |

Compose 会读取 `.env`。容器内数据库固定为 `/data/notify-hub.db`，使用命名卷 `notify-hub-data` 持久化。`compose.yaml` 的 `stop_grace_period` 固定为 `40s`；若调大 `NOTIFY_SHUTDOWN_TIMEOUT`，必须同步调大该值，否则容器会在优雅停机完成前被强制终止。

> 升级提示：历史版本没有保留策略。本版本默认保留 30 天，首次启动会删除 30 天前的通知和投递记录。如需保留全部历史数据，请在升级前设置 `NOTIFY_RETENTION_DAYS=0`。

> 安全提示：只设置 `NOTIFY_API_KEY` 时，该密钥同时拥有渠道管理权限，可以创建任意 Webhook/Email 目标并访问内网。若要把密钥分发给多个业务系统，请同时设置 `NOTIFY_SEND_API_KEY`，业务系统只使用发送密钥；发送密钥必须与管理员密钥不同。发送密钥只能发送通知，不能查询通知列表、通知详情或管理渠道；发送接口会直接返回最终投递结果，重试时配合 `Idempotency-Key` 获取首次结果。需要查询历史记录时请使用管理员密钥。可以用 `NOTIFY_SEND_ALLOWED_CHANNELS` 把发送密钥限制在指定渠道，未列出的渠道会返回 `403`。

限流按管理员密钥和发送密钥分别计数；未通过鉴权的请求直接返回 `401`，不进入限流桶，因此无法通过伪造 API Key 消耗或撑大限流状态。同一 IP 持续失败会触发独立的鉴权失败限流（`NOTIFY_AUTH_FAILURE_LIMIT`），返回 `429`；有效密钥不会被该限制误伤。鉴权失败和渠道变更会写入审计日志（不含密钥和渠道配置）。只有配置了 `NOTIFY_TRUSTED_PROXIES`，服务才会采信反向代理传入的 `X-Forwarded-For`，否则访问日志使用直连地址。

## 本地开发

要求 Go 1.27.5 或更高版本：

```bash
export NOTIFY_API_KEY=dev-key
export NOTIFY_DB_PATH=./data/notify-hub.db
make run
```

常用命令：

```bash
make test          # 运行单元测试和 API 测试
make test-race     # 开启 race detector（需要 gcc/CGO）
make check         # gofmt + go vet + go test
make vulncheck     # 使用 govulncheck 检查依赖漏洞
make test-e2e      # 使用现有镜像运行端到端测试
make test-e2e-build # 重新构建镜像后运行端到端测试
make build         # 输出 bin/notify-hub
make docker-build  # 构建镜像
```

CI 配置位于 `.github/workflows/ci.yml`：push 和 PR 会运行 `gofmt`、`go vet`、`go test -race`、`govulncheck`，并单独运行 Docker Compose 端到端测试。

### 端到端测试

`make test-e2e` 需要 Docker Compose v2 和 Python 3.8+。脚本会：

- 使用独立项目名 `notify-hub-e2e` 和随机宿主机端口，不影响正在运行的 `notify-hub`
- 启动隔离的容器、Mock Webhook 和 Mock SMTP 服务
- 验证鉴权、发送密钥权限、幂等键、渠道 CRUD、多渠道投递、Webhook/邮件实际投递、查询筛选、分页和请求限制
- 结束后自动删除测试容器和数据卷

```bash
make test-e2e                      # 复用当前 notify-hub:0.1.0 镜像
make test-e2e-build                # 先构建最新代码，再执行测试
python3 scripts/e2e_test.py        # 没有 make 时直接运行
```

镜像不存在时脚本会自动构建。`--build` 会把当前 shell 的 `http_proxy`、`https_proxy`、`no_proxy` 作为 build args 传给 BuildKit，需要代理时先在当前 shell 设置好。排查问题时可以保留测试环境：

```bash
python3 scripts/e2e_test.py --keep
```

该命令会保留容器、数据卷和 Mock 请求日志，并打印清理命令。当前邮件测试使用本地 Mock SMTP 的 `tls_mode=none` 模式；真实 SMTP 的 STARTTLS、implicit TLS 和认证仍需单独验证。

## 部署与版本

当前固定版本：

| 组件 | 版本 |
| --- | --- |
| Go | 1.27.5 |
| Gin | v1.12.0 |
| SQLite 驱动（modernc.org/sqlite） | v1.64.0 |
| google/uuid | v1.6.0 |
| 构建镜像 | golang:1.27.5-alpine3.25 |
| 运行镜像 | alpine:3.25.0 |
| 应用镜像 | notify-hub:0.1.0 |

升级时必须显式修改 `go.mod`、`Dockerfile` 和 `compose.yaml` 中的版本号，不允许使用 `latest`。

### 数据备份

```bash
docker compose stop notify-hub
docker compose cp notify-hub:/data/notify-hub.db ./notify-hub-backup.db
docker compose start notify-hub
```

SQLite 使用 WAL 模式，运行中直接复制文件可能丢失未检查点的数据，建议先停止容器。

## 当前限制与路线图

- 发送为同步执行：请求会等待所有渠道返回，受 `NOTIFY_DISPATCH_TIMEOUT` 限制
- 进程在投递过程中崩溃时，下次启动会把遗留的 `processing` 通知收尾为 `success` / `partial` / `failed`，未完成的投递标记为失败；不会自动重新投递
- 通知和投递记录默认保留 30 天，由 `NOTIFY_RETENTION_DAYS` 控制；清理会同时删除对应的幂等键，超期后用同一 key 重试会被视为新请求
- 暂无自动重试、模板、订阅和路由规则
- 渠道配置（含邮件密码）以明文存储在 SQLite 中，请保护数据库和 API Key；API 响应会隐藏密码和 Webhook 鉴权头
- 支持 `Idempotency-Key` 请求头：相同 key 且请求内容相同时返回已有通知；内容不同返回 `409`，避免误用旧结果
- 限流和鉴权失败计数都是单进程内存实现；多副本部署需要外部共享限流（当前 SQLite 设计也面向单实例）

后续计划：

1. `web/` 前端管理界面
2. 异步队列、失败重试和死信记录
3. 通知模板与变量渲染
4. 订阅偏好、路由规则和更细粒度限流
5. Prometheus 指标与多租户

## 文档

- [API 文档](docs/api.md)
