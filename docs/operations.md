# notify-hub 部署与运维

## 1. 部署前提

- Docker Engine + Docker Compose v2
- 能访问 `ghcr.io/fei-ai-hub/notify-hub`；启用 QQ 机器人时还需能访问 `ghcr.io/fei-ai-hub/bot-bridge`
- 生产数据目录，例如 `/srv/notify-hub/data`
- 32 字节的 `NOTIFY_SECRET_KEY`（用于加密数据库中的渠道配置和 QQ 机器人 `client_secret`，建议用 `openssl rand -hex 32` 生成并单独备份）
- Web 管理台登录后即可管理；管理员 API 密钥默认关闭，需要时在控制台「管理员密钥」页面按需创建

生产节点**只拉取已发布镜像**，不允许 `git clone`、`docker build`、`docker compose build`、`docker compose up --build` 或调用项目构建脚本。镜像拉取失败时停止部署并原样报告错误，不得改用本地构建或其他 registry。

## 2. 首次部署

```bash
# 1. 准备配置
cp .env.example .env
chmod 600 .env
# 编辑 .env：
#   NOTIFY_SECRET_KEY=<openssl rand -hex 32 生成的 64 位十六进制>
#   NOTIFY_DATA_DIR=/srv/notify-hub/data
#   NOTIFY_BIND_ADDR=127.0.0.1

# 2. 准备数据目录（容器内 UID/GID 为 10001:10001）
sudo mkdir -p /srv/notify-hub/data
sudo chown 10001:10001 /srv/notify-hub/data
sudo chmod 700 /srv/notify-hub/data

# 3. 拉取并启动固定版本镜像
docker compose pull
docker compose up -d
docker compose ps
curl http://127.0.0.1:8080/readyz
```

镜像 tag 写在 `compose.yaml` 中，例如：

```yaml
image: ghcr.io/fei-ai-hub/notify-hub:v0.20.0
```

不要使用 `latest`，也不要省略 tag。

## 3. 密钥配置

运行配置中唯一必填的密钥是渠道配置加密密钥 `NOTIFY_SECRET_KEY`（或其文件形式）。Web 管理台登录凭据也可通过环境变量设置；管理员 API 密钥和发送密钥不在环境变量中配置，统一由管理员在 Web 管理台创建，服务端只保存 SHA-256 摘要。

### 渠道配置加密密钥

`NOTIFY_SECRET_KEY` / `NOTIFY_SECRET_KEY_FILE` 必须是 32 字节密钥（64 位十六进制或 base64），用于 AES-256-GCM 加密 SQLite 中的渠道配置和 QQ 机器人账号密钥（包括 SMTP 密码、Webhook 鉴权头、IM 推送桥密钥、Bark 设备密钥、QQ 机器人 `client_secret`）。升级到含迁移 `016_qq_bot_accounts.sql` 的版本前必须停服务备份数据库，并将密钥单独备份。

```dotenv
# 生成：openssl rand -hex 32
NOTIFY_SECRET_KEY=<64 位十六进制密钥>
# NOTIFY_SECRET_KEY_FILE=/run/secrets/notify_secret_key
```

- 密钥丢失或更换会导致已有渠道配置无法解密；升级/恢复时必须使用同一把密钥。
- 旧版本遗留的明文渠道配置会在首次使用新版本启动时自动加密迁移。
- 备份数据库时请将密钥单独保管，不要把密钥和数据库备份放在同一位置。

### 共享发信配置与邮件渠道

邮件渠道的 SMTP 发送端已拆分为共享「发信配置」：

- 多个邮件渠道引用同一个 `sender_id` 共用 SMTP 主机、端口、账号、密码、发件人和 TLS 设置。
- 每个邮件渠道只保存收件人列表 `to`，可单独启停、单独作为发送目标，并分别产生投递记录。
- 升级时旧版本内联 SMTP 的邮件渠道会自动迁移：创建共享发信配置（相同配置去重），原渠道保留 ID/名称并改为引用该发信配置；旧明文和旧配置在迁移清理阶段清除。
- 发信配置密码使用 AES-256-GCM 加密保存，API 响应隐藏为 `***`；修改发信配置立即影响所有引用渠道，仍被引用的发信配置禁止删除。

### Webhook、IM 推送桥与 Bark 出站策略

- Webhook、IM 推送桥与 Bark 共用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 出站白名单（精确主机、`*.example.com`、IP 或 CIDR，逗号分隔）；未配置时只允许公网目标，私网、CGNAT、回环、链路本地和其他保留地址在配置校验及拨号阶段都会被拒绝。
- IM 推送桥 `secret` 与 Bark `device_key` 以 AES-256-GCM 加密落库，API 响应显示为 `***`，PATCH 省略或回传 `***` 保留旧密钥。Bark 渠道支持服务地址、设备密钥、超时、通知分组 `group`（默认 `notify-hub`）和中断级别 `level`（默认 `active`，支持 `active`/`passive`/`timeSensitive`/`critical`），向 `/push` 发送标题、正文、`group` 和 `level`；两者都不跟随重定向，避免鉴权信息泄露。
- 若 IM 推送桥运行在本机或内网，例如 `http://bridge.internal.example/api/dsh-im-push/send`，除把对应主机/IP 加入 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 外，还需确认容器能访问该地址；推荐在渠道配置中填写可选 `alias`（上游 DSH Plugins 中配置的别名，可从 `GET /api/dsh-im-push/chats` 返回的 `aliases` 查看），通常无需填写高级覆盖项 `target` / `bot`，必要时仅对可信内网开启 `allowRemote`。
- 若 Bark 服务运行在公网并配置了受限白名单（例如白名单仅包含部分内网主机），需要把 Bark 主机加入 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`；服务位于内网时还需确认容器网络可达；不要把真实设备密钥写入文档或日志。

### QQ 官方机器人（bot-bridge）

QQ 官方机器人通过独立 `bot-bridge` 容器（Node.js 22.24.0 + `@tencent-connect/qqbot-nodejs` 1.1.0 + `@tencent-connect/qqbot-connector` 1.2.0）连接 QQ 官方 WebSocket 并发送单向文本；notify-hub 保存共享机器人账号（`qq_bot_accounts`，`client_secret` 加密）和 `qq_bot` 渠道配置，通过固定内部地址 `NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080` 调用。bot-bridge 无持久化数据、无独立 Web UI、不写数据库，凭证只保存在内存。机器人账号/渠道在管理台「渠道管理 → 机器人账号」和「渠道」中维护；支持手动填写 AppID/AppSecret，也支持管理员扫码绑定机器人和从机器人最近消息中辅助选择目标 openid。connector 1.2.0 的 npm 元数据为 `UNLICENSED`，用户/维护者已确认随 `bot-bridge` 镜像分发许可；仍须保持精确版本锁定和依赖完整性。

部署前置条件（详见 `docs/qqbot-platform-validation.md`）：真实 QQ 官方机器人 WebSocket 可连接且主动消息可发送；群聊目标需群主在群机器人资料卡打开「机器人主动在群聊内发言」；正文包含 URL 时按 QQ 开放平台要求配置消息 URL 白名单（否则平台可能拒绝）。主动消息受平台额度和策略限制，平台错误会记录为投递失败，不做绕过。

bot-bridge 使用独立 Compose 目录（例如 `/srv/bot-bridge/compose.yaml`，按实际节点手册记录），镜像必须固定为与 notify-hub 相同发布 tag 的 `ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z`（示例中 `vX.Y.Z` 需替换为实际已发布版本，禁止 `latest`/省略 tag），不发布宿主机端口：

```yaml
name: bot-bridge

services:
  bot-bridge:
    image: ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z
    container_name: bot-bridge
    restart: unless-stopped
    init: true
    networks:
      - notify-hub_default
    # 禁止 ports:；不发布任何宿主机/公网端口
    environment:
      NODE_ENV: production
      PORT: "8080"
      HOME: /tmp
      LOG_LEVEL: info
      TZ: Asia/Shanghai
    read_only: true
    tmpfs:
      - /tmp:size=64m,mode=1777
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    user: "10001:10001"
    pids_limit: 256
    mem_limit: "512m"
    cpus: "1.0"
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    healthcheck:
      test: ["CMD", "node", "-e", "fetch('http://127.0.0.1:8080/healthz').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"]
      interval: 30s
      timeout: 3s
      retries: 3
      start_period: 5s

networks:
  notify-hub_default:
    external: true
    name: notify-hub_default
```

部署顺序与约束：

- `notify-hub_default` 由 notify-hub Compose 项目创建/拥有；先确认 `docker network inspect notify-hub_default` 存在，再在 bot-bridge 目录执行 `docker compose pull && docker compose up -d`。bot-bridge 通过 `external: true` + `name: notify-hub_default` 加入，避免项目名前缀差异。
- `notify-hub` 的 `.env` / `compose.yaml` 只使用固定 `NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080`；不要把 `bot-bridge` 加入 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`，也不要在 `qq_bot` 渠道中配置自定义 URL。Caddy/Cloudflare 无需变更，不占用 `172.23.0.1:31790`（既有 Caddy → DSH 入口）或宿主机端口。
- 专用网络 `notify-hub_default` 中只能存在 `notify-hub` 和 `bot-bridge` 两个容器，不得接入 DSH、tickd 或其他服务。无内部 token 鉴权仅依赖该网络边界；发布端口、增加容器、跨主机或接入其他后端前必须先恢复内部 token 鉴权。重建 notify-hub Compose 网络前先确认网络存在并避免在 bot-bridge 运行时删除；如未来迁移到独立共享 external 网络，需同步更新全部 Compose 和节点手册。
- 升级迁移 `016_qq_bot_accounts.sql` 只新增账号表，不修改既有表；升级前必须 `docker compose stop notify-hub`，备份数据目录并单独备份 `NOTIFY_SECRET_KEY`。bot-bridge 缺失或账号同步失败不阻塞 notify-hub `/readyz`，恢复后通过异步触发 + 30 秒周期对账自动重新连接。
- 扫码绑定与目标辅助（P1）：管理台「机器人账号」弹窗点击「扫码绑定机器人」，notify-hub 调 bot-bridge 通过 connector 创建会话（需能出站访问 `q.qq.com`；connector 自身轮询/二维码 URL 不经过 notify-hub 代理）。绑定会话仅在 notify-hub 内存保存，绑定到发起请求的管理员凭据（Web 会话或管理员密钥），默认 TTL 5 分钟、每个管理员凭据最多 3 个待处理会话（超限取消最旧）、bot-bridge 全桥最多 64 个活跃会话；notify-hub 或 bot-bridge 重启/崩溃会使未消费会话失效，需重新扫码。二维码由 notify-hub 同源生成 SVG（`GET /api/v1/qqbot/bind-sessions/{id}/qr`，管理员鉴权、`no-store`），浏览器/日志/错误/响应均不接触 `client_secret`；扫码成功后保存账号时一次性消费临时会话，保存失败也会销毁，不能复用。关闭弹窗/取消会调用 DELETE 清理会话并停止 connector。手机 QQ 连接页在用户选择机器人并点击「连接」后会等待机器人上线（`online_state=1`）；因此通过 `bind_session_id` 创建/更新并保存账号后，notify-hub 会临时激活该账号的默认（`sandbox=false`）bot-bridge 连接 5 分钟（即使尚无 `qq_bot` 渠道引用），到期仍无引用则自动断开，已被渠道引用则保持连接；手动创建或普通编辑不触发临时激活。
- 目标 openid 辅助：bot-bridge 从 QQ 消息事件仅提取 `group_openid`/`c2c` `user_openid`（不保存正文、不做回复，不把群成员 `member_openid` 当单聊目标），每账号每类最多最近 10 个、TTL 10 分钟且仅驻内存；渠道编辑弹窗点击「获取最近目标 ID」调用 `GET /api/v1/channels/{id}/qqbot-targets` 选择候选并填入目标，点击「刷新连接状态」调用 `GET /api/v1/channels/{id}/qqbot-status` 展示脱敏状态/最近错误。先在群内 `@机器人` 或私聊机器人发一条消息再刷新；无候选时接口返回空数组，不视为错误。`scripts/mock_qq_bot_bridge.py` 仅用于浏览器 E2E/CI 假桥，不得部署到生产。
- 宿主 `8080` 可能被其他服务（例如 tickd）使用；不能通过 `ss -ltn | grep 8080` 判断 bot-bridge，应按以下命令验证部署：

```bash
# 确认 bot-bridge 未发布任何宿主机端口（docker port 应为空，PortBindings 为空）
docker port bot-bridge
docker inspect bot-bridge --format '{{json .HostConfig.PortBindings}}'

# 确认网络成员仅为 notify-hub 与 bot-bridge
docker network inspect notify-hub_default --format '{{range .Containers}}{{.Name}} {{end}}'

# 确认 notify-hub 可通过 Docker DNS 访问 bot-bridge
docker exec notify-hub wget -qO- http://bot-bridge:8080/healthz

# 确认既有内部 DSH 通路未受影响
ss -ltn | grep -E ':(31790|3179)\b'

# 确认容器安全属性
docker inspect bot-bridge --format 'readonly={{.HostConfig.ReadonlyRootfs}} capdrop={{.HostConfig.CapDrop}} user={{.Config.User}}'
```

- 功能验收：在管理台创建/测试 QQ 机器人账号（响应/列表只显示 `***`），验证扫码绑定二维码显示、成功保存后账号出现且页面/响应不泄漏 secret、手机 QQ 连接页保存后自动完成连接（不再停留在「连接中」）、过期/冲突提示和关闭弹窗取消清理；创建 `qq_bot` 群聊/单聊渠道并通过「获取最近目标 ID」选择候选、查看连接状态后发送测试通知、查看投递历史/尝试记录、模拟失败后手动重试；验证删除被引用账号返回 `409 qq_bot_account_in_use`，解除引用后可删除；重启 bot-bridge 后确认账号自动重连并恢复发送；验证数据库迁移保留既有全部数据。

### 管理员密钥管理

- 管理员 API 密钥默认关闭，初始不存在任何管理员密钥；需要程序化管理 API 时，在 Web 管理台「管理员密钥」页面或管理员会话调用 `/api/v1/admin-keys` 创建。
- 管理员密钥拥有完整管理权限，可访问渠道、发信配置、发送密钥、管理员密钥、通知记录和指标接口；请仅在确需程序化管理时创建，不要把管理员密钥分发给普通业务系统。
- 完整密钥只在创建响应中返回一次，服务端只保存 SHA-256 摘要和 `key_hint`，创建时可选设置 `expires_at`（RFC 3339，必须晚于当前时间，省略表示永不过期）。
- 删除后立即吊销，到期后自动拒绝鉴权，使用该密钥的请求返回 `401`；过期密钥记录仍保留在列表中，可由管理员手动删除，且不会删除历史通知记录。
- 升级提示：管理员密钥不再从环境变量读取。升级到该版本后需登录 Web 管理台，按需创建管理员密钥和发送密钥；旧环境变量会被忽略，不会继续生效。

### 应用与发送密钥管理

- 应用通过 Web 管理台「应用」或管理员 API `GET/POST /api/v1/applications`、`GET/PATCH /api/v1/applications/{id}` 管理，支持创建、查看、重命名和启用/停用，不提供删除；应用名称全局唯一，最长 100 个字符。应用是通知历史的稳定归属主体，新建应用默认启用。
- 停用应用后，其全部发送密钥的后续请求立即返回 `401`，停用期间新建发送密钥返回 `400 invalid_request`；已有密钥、通知历史和配置保留，仍可在列表查看/删除，重新启用后未过期密钥恢复可用。应用启用/停用与重命名会写入审计日志（不含密钥或配置内容）。
- 任务路由在 Web 管理台「应用」页面展开应用后管理（新建/编辑，不提供删除），或通过管理员 API `GET/POST /api/v1/routes`、`GET/PATCH /api/v1/routes/{id}` 管理。每个路由属于一个应用，名称在应用内唯一；`enabled` 默认为 `true`；`delivery_mode` 默认为 `broadcast`（全部投递），可设为 `failover`（按渠道顺序串行，首个成功即停止）；绑定 1-100 个渠道（不可重复，允许绑定当前禁用渠道，保存顺序即 `failover` 投递顺序）并指定每项 `min_severity`（`info`/`warning`/`critical`，创建省略默认 `info`，PATCH 整体替换绑定列表时每项必须显式提供，同时保留新顺序）。路由/密钥变更写入审计日志，不包含任何渠道配置或密钥。
- 发送密钥在「应用」页面展开应用后管理（查看/新建/轮换/调整路由/删除），或通过管理员 API `GET/POST /api/v1/send-keys`、`PATCH/DELETE /api/v1/send-keys/{id}` 管理。每个发送密钥必须归属一个启用的应用并绑定该应用下的任务路由；`PATCH` 仅接受 `{"route_id":"..."}`（其他字段拒绝为 `400`）。同一应用可创建多个发送密钥，名称在应用内唯一，不同应用可同名。轮换时在同一应用下新建密钥并带原 `route_id`，业务切换后删除旧密钥；旧密钥不会自动删除，可在新密钥弹窗确认删除。删除、过期单个密钥或停用应用只影响鉴权，不删除历史通知。
- 发送密钥列表和创建响应包含 `route_id`/`route_name`、`last_used_at`（从未使用为 `null`）与 `use_count`（初始 0）；每次发送密钥鉴权成功更新最近使用时间并递增次数，统计写入失败仅记录 warning，不阻塞鉴权。
- 发送密钥按绑定路由投递，不再提供 `allowed_channels` 白名单：发送密钥提交 `POST /api/v1/notifications` 时禁止传 `channels`（包括 `null`/空数组/非数组均返回 `400`），`severity` 必填；服务端按绑定渠道逐项判定：`severity < min_severity`（`severity_below_minimum`）、渠道禁用（`channel_disabled`）或不可用（`channel_unavailable`）记录为 `skipped` 投递，不发起外呼、不写尝试记录；全部跳过时通知状态为 `skipped`。`broadcast` 并发投递全部有资格渠道；`failover` 按保存顺序串行尝试，首个成功后剩余渠道记为 `skipped`/`previous_channel_succeeded`，全局超时剩余渠道记为 `skipped`/`dispatch_timeout`，任一成功即通知 `success`。管理员/Web 会话手动发送仍必须显式提供非空 `channels` 且 `severity` 必填。每个发送密钥独立限流。
- `GET /api/v1/send/context` 仅发送密钥可用，返回密钥元数据、所属应用、绑定路由（`route_enabled`、`delivery_mode`）及路由中已启用渠道与 `min_severity`（`failover` 保持投递顺序，`broadcast` 按名称排序）；管理员调用返回 `403 forbidden`；密钥有效但路由未绑定/不可用/禁用时返回 `200`、`route_enabled=false`、`channels=[]`（新发送仍返回对应 `403` 路由错误）；旧 `/api/v1/send/channels` 已移除返回 `404`。
- 完整密钥只在创建响应中返回一次，服务端只保存 SHA-256 摘要和 `key_hint`，创建时可选设置 `expires_at`（RFC 3339，必须晚于当前时间，省略表示永不过期）。
- 删除后立即吊销，到期后自动拒绝鉴权，使用该密钥的请求返回 `401`；过期密钥记录仍保留在列表中，可由管理员手动删除，且不会删除历史通知记录，历史通知仍通过 `application_id`/`route_id` 归属原应用与路由。
- 使用发送密钥创建的通知保存 `application_id`、`route_id` 与 `delivery_mode` 快照，投递保存顺序快照；通知列表/详情返回当前 `application_name`/`route_name` 并支持 `GET /api/v1/notifications?application_id=<id>&route_id=<id>` 筛选；管理员密钥、Web 会话和升级前旧通知不归属应用/路由。应用、路由重命名即时反映在历史通知展示中。
- 幂等键按发送密钥绑定路由作用域 `route:<route_id>` 隔离（升级前旧通知兼容应用作用域，管理员/Web 会话共享空作用域）；不同路由/应用可独立使用同一幂等键，同一路由下密钥轮换共享作用域；相同内容重放、不同内容返回 `409`；路由禁用后已有幂等键仍可重放，新请求返回 `403 route_disabled`。
- 管理员可在通知记录中按时间范围、关键词、应用、任务路由、渠道、通知状态与投递状态（含 `skipped`）筛选（`channel` 与 `delivery_status` 同时提供时必须匹配同一条投递记录）；`GET /api/v1/notifications/export?format=csv|json` 复用筛选条件、忽略分页，按小批次流式导出且不包含 `channel_config` 快照；CSV 固定列含 `route_id`/`route_name`/`skipped_count`，并对公式起始字符加单引号前缀以防表格公式注入。`DELETE /api/v1/notifications/{id}` 与 `DELETE /api/v1/channels/{id}` 均与手动重试串行；删除渠道先检查路由绑定，仍被任一任务路由绑定时返回 `409 channel_in_use`（优先于通知处理中检查），解绑后关联通知 `processing` 或存在 `pending` 投递时返回 `409 notification_processing`；删除成功时级联删除投递与尝试记录并释放对应幂等键。
- 投递记录保存实际投递尝试历史（`attempts`）；管理员可在通知详情中查看并调用 `POST /api/v1/notifications/{id}/retry` 同步手动重试 `failed` 投递，使用当前渠道配置，失败渠道追加尝试并仅按通知 `delivery_mode` 快照重算通知状态；`broadcast` 并发重试全部失败投递，`failover` 在无成功投递时按 `position` 顺序重试并在首个成功后停止，已有成功投递返回 `409 no_failed_deliveries` 以防重复发送；`skipped` 投递不会重试。通知 `processing` 或存在 `pending` 投递时返回 `409 notification_processing`，无失败投递（含全部跳过）返回 `409 no_failed_deliveries`。手动重试增加投递/重试指标，不重复增加通知创建指标。
- 升级提示：发送密钥和管理员密钥不再从环境变量读取。升级到包含迁移 `015_send_routes.sql` 的版本前请停服备份；旧发送密钥升级后 `route_id` 为空，发送/查询可用渠道返回 `403 route_not_configured`，必须在管理台创建任务路由并在「应用 → 调整路由」或通过 `PATCH /api/v1/send-keys/{id}` 补绑后才能继续使用；不会把旧空 `allowed_channels` 自动转换为全渠道广播。

### Web 管理台登录

Web 管理台使用用户名密码登录，不再使用 API Key 登录。默认账号和初始密码：

```text
用户名：admin
初始密码：notify-hub
```

首次登录后必须修改密码，新密码至少 12 个字符。修改后的密码以 bcrypt 哈希保存在 SQLite 的 `users` 表中；普通重启不会覆盖用户修改后的密码。

可通过以下环境变量自定义用户名或重置密码：

```dotenv
NOTIFY_ADMIN_USERNAME=admin
# 设置后作为初始密码或重置密码，至少 12 字符；重置后首次登录仍需修改
# NOTIFY_ADMIN_PASSWORD=another-strong-password
# NOTIFY_ADMIN_PASSWORD_FILE=/run/secrets/notify_admin_password
```

修改环境变量中的 `NOTIFY_ADMIN_PASSWORD` 后重启容器会重置已保存的登录密码并强制下一次登录修改；修改用户名也会同步更新。修改密码后其他已登录会话会全部失效。

## 4. 升级

```bash
# 1. 备份数据目录
sudo tar -C /srv/notify-hub -czf /srv/notify-hub/backup-$(date +%Y%m%d-%H%M%S).tar.gz data

# 2. 修改 compose.yaml 中的固定 tag，例如 v0.9.1 -> v0.9.2
# 3. 拉取并滚动重建
docker compose pull
docker compose up -d

# 4. 验证
docker compose ps
curl http://127.0.0.1:8080/readyz
docker compose logs --tail=100 notify-hub
```

升级只允许修改固定 tag，然后 `pull` + `up -d`，不得在部署节点重新构建。升级默认保留现有数据目录和数据库，不得清空或重建；只有用户明确指示不保留数据时，才可丢弃现有数据。

升级前确认 `.env` 已配置 `NOTIFY_SECRET_KEY` / `NOTIFY_SECRET_KEY_FILE`。从早期版本首次升级到包含加密存储的版本时，服务启动会自动把遗留的明文渠道配置加密迁移，并通过 SQLite `secure_delete`、`VACUUM` 和 WAL 截断清理旧明文页；迁移后请确认备份和密钥分开保存。

升级到包含迁移 `011_applications.sql` 的版本时，现有发送密钥会自动迁移为同名同 ID 应用并继续可用，现有通知保留但升级前旧通知 `application_id` 为空（无法回溯归属）；升级前请按上面流程停服备份。

升级到包含迁移 `012_application_disable_key_usage.sql`、`013_idempotency_scope.sql`、`014_delivery_attempts.sql`、`015_send_routes.sql`、`017_route_delivery_mode.sql` 的版本时：
- 既有应用默认为启用，既有发送密钥 `last_used_at` 为空、`use_count=0`；
- 幂等唯一索引从应用作用域替换为路由/兼容应用/空作用域表达式（迁移前全局唯一，不会产生冲突）；
- 新增 `delivery_attempts` 表并把既有投递回填为第 1 次尝试；
- 新增 `send_routes`、`send_route_channels`、`send_keys.route_id`、`notifications.route_id`、`deliveries.skip_reason`；既有通知和投递记录保留（旧通知 `route_id` 为空、旧投递 `skip_reason` 为空），既有发送密钥 `route_id` 为空；
- **必须先停服备份**：`docker compose stop notify-hub` 后按第 6 节打包数据目录再升级。升级后需在管理台为相关应用创建任务路由，并在「应用 → 调整路由」或通过 `PATCH /api/v1/send-keys/{id}` 为旧发送密钥补绑路由，补绑前旧密钥发送和查询可用渠道返回 `403 route_not_configured`；不会自动把旧空 `allowed_channels` 转成广播。若旧密钥原配置了空 `allowed_channels`，同样必须由管理员显式创建路由并确认渠道绑定，禁止隐式全渠道发送。
- 迁移 `017_route_delivery_mode.sql` 为 `send_routes`/`notifications` 增加 `delivery_mode`（历史数据默认 `broadcast`），为 `send_route_channels`/`deliveries` 增加 `position`（历史数据默认 0），不改变已有路由行为。
- 升级默认保留现有数据库和数据目录内容，升级前仍建议按上面流程备份。

升级到包含迁移 `016_qq_bot_accounts.sql` 的版本时：
- 该迁移只新增 `qq_bot_accounts` 表（`id`、`name UNIQUE`、`app_id UNIQUE`、`client_secret` 密文、`created_at`、`updated_at`），不修改既有表或历史数据；机器人 `client_secret` 使用 `NOTIFY_SECRET_KEY` 加密。
- **必须停服备份**：`docker compose stop notify-hub`，备份数据目录，并单独确认已备份 `NOTIFY_SECRET_KEY`（密钥丢失将无法恢复机器人账号）；随后按第 2 节 bot-bridge 说明确保 `ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z` 固定版本已部署/已存在对应网络，再拉取并启动固定版本 notify-hub。
- 启动后验证 `/readyz`、迁移 `016` 已应用、既有渠道/通知/密钥保留；QQ 渠道账号同步失败不影响启动，待 bot-bridge 可用后自动对账恢复。旧版本程序不识别 `qq_bot_accounts`/`qq_bot` 渠道，完整回滚需恢复升级前备份。

## 5. 回滚

1. 把 `compose.yaml` 中的镜像 tag 改回上一个固定版本。
2. `docker compose pull && docker compose up -d`。
3. 如果数据库迁移不兼容，停止容器并用升级前的备份恢复数据目录，再启动旧版本。
4. 检查 `/readyz`、日志和关键发送链路。

迁移 `011_applications.sql` 的兼容边界：旧版本程序可读取既有发送密钥、继续发送通知和删除密钥，但 `send_keys.application_id` 为 `NOT NULL`，旧版本无法新建发送密钥；旧版本写入的通知也不带 `application_id`。如需完整回滚到旧版本并恢复新建发送密钥能力，必须按第 3 步回滚镜像并同时恢复升级前数据备份。

迁移 `012`-`017` 的兼容边界：旧版本程序不感知任务路由/投递模式/顺序、跳过投递、应用启停、按路由/应用作用域幂等和投递尝试记录；迁移后旧版本可能绕过应用停用或任务路由继续使用发送密钥、按旧语义广播或写入缺少尝试记录的通知/投递（或不按新作用域处理幂等冲突）。迁移 `016_qq_bot_accounts.sql` 只新增机器人账号表，不改既有数据/表；旧版本程序不识别 `qq_bot_accounts` 和 `qq_bot` 渠道，完整回滚仍应停止容器、恢复升级前数据目录和对应旧固定镜像；`NOTIFY_SECRET_KEY` 必须与恢复的备份匹配。回滚 bot-bridge 时同步把独立 Compose 的镜像 tag 改回上一固定版本并执行 `docker compose pull && docker compose up -d`；不要手改 `schema_migrations` 或迁移表。

tag 一旦发布不可移动；不要删除或重打已发布 tag。

## 6. 备份与恢复

数据目录是纯 bind mount，直接对宿主机目录操作，不需要 `docker volume` 导出。

```bash
# 备份（建议先停止写入）
docker compose stop notify-hub
sudo tar -C /srv/notify-hub -czf /srv/notify-hub/backup-$(date +%Y%m%d-%H%M%S).tar.gz data
docker compose start notify-hub

# 恢复
docker compose stop notify-hub
sudo tar -C /srv/notify-hub -xzf /srv/notify-hub/backup-YYYYmmdd-HHMMSS.tar.gz
sudo chown -R 10001:10001 /srv/notify-hub/data
docker compose start notify-hub
```

SQLite 使用 WAL 模式，运行中复制文件可能丢失未检查点的数据；优先停容器后打包整个目录。恢复后必须验证 `/readyz` 和一次测试通知。恢复时必须使用与加密数据相同的 `NOTIFY_SECRET_KEY`，请将密钥与数据库备份分开保管。

## 7. 日志、健康检查与指标

```bash
docker compose logs -f --tail=100 notify-hub
curl http://127.0.0.1:8080/healthz
curl http://127.0.0.1:8080/readyz
curl -H "X-API-Key: <管理员密钥>" http://127.0.0.1:8080/metrics
```

浏览器访问 `http://127.0.0.1:8080/` 可使用内置 Web 管理台，使用用户名密码登录（默认 `admin` / `notify-hub`，首次登录强制改密）。

- `/healthz`、`/readyz` 不需要鉴权。
- `/metrics` 需要管理员密钥或管理员会话，Prometheus 指标前缀为 `notify_hub_`；除请求、通知（含 `skipped`）与投递指标外，`notify_hub_deliveries_skipped_total{type,reason}` 统计路由跳过的投递（`reason` 为 `severity_below_minimum`/`channel_disabled`/`channel_unavailable`），跳过的投递不发起外呼、不计入 `notify_hub_deliveries_total`/`notify_hub_deliveries_in_flight`；`notify_hub_notification_retries_total{status}` 统计管理员手动重试完成后的状态，手动重试计入投递次数/进行中投递数但不重复增加 `notify_hub_notifications_total`。
- 日志驱动已配置轮转（`10m` x `3`），长期审计请另接日志系统。

## 8. 发布流程

> **禁止自动发布 Release**：Agent 未收到用户/维护者明确发布指令前，不得触发 `bump-version` workflow、不得创建或合并发布 PR、不得创建或推送 `vX.Y.Z` tag，不得创建或发布 GitHub Release，也不得自动执行发布版本号升级提交；完成开发/修复后停在 PR/默认分支并等待指令。

### 8.1 版本策略与发布自动化

使用语义化版本 `vMAJOR.MINOR.PATCH`，tag 使用 annotated tag；`1.0.0` 之前把 MINOR 当作大版本：

| 变更类型 | 0.x 阶段 | 1.0+ |
| --- | --- | --- |
| Bug 修复、安全修复、依赖小升级 | PATCH | PATCH |
| 新功能、新 API 字段、新配置项 | MINOR | MINOR |
| 行为变化、DB migration、配置/API 不兼容 | MINOR | MAJOR |
| 纯文档、测试、CI、注释、无行为变化的内部重构 | 不发版 | 不发版 |

- 默认分支 `main` 受保护：禁止直接 push、force push 和删除，所有改动通过 PR 合入；PR 必需检查为 `test`、`e2e`、`browser-e2e`，需 1 次人工 Approve 后由维护者或授权 bot 使用 Rebase and merge 合并，Agent 不得自行批准或合并 PR。
- 预发布使用 `vX.Y.Z-rc.N`，GitHub Release 标记 prerelease；不更新 `latest`，生产不部署预发布。当前自动化 `release` workflow 只接受稳定版 `vX.Y.Z`，不接受预发布 tag。
- tag 一旦发布视为不可变，不要移动、删除或重打已发布 tag；发布有误时发下一个 PATCH 版本修正。
- 版本号变更必须通过特殊发布 PR 合入默认分支：PR 分支为 `release/vX.Y.Z`、标题为 `chore(release): vX.Y.Z`、带 `release` 标签。收到用户/维护者明确发布指令后手动触发 `.github/workflows/bump-version.yml`：

  ```bash
  gh workflow run bump-version.yml --ref main -f version=vX.Y.Z
  ```

  workflow 调用 `scripts/bump_version.py` 原子更新所有当前版本声明并通过 `scripts/check_release_version.py` 校验，再通过组织级最小权限发布 Bot `fei-ai-hub-release-bot` 创建 `release/vX.Y.Z` 分支和发布 PR，并由 workflow 的 `GITHUB_TOKEN` 添加 `release` 标签；它不会自动 Approve、合并或创建 tag。组织 Actions 需配置 Variable `RELEASE_BOT_APP_ID`、Secret `RELEASE_BOT_PRIVATE_KEY`（App 具备 contents、pull_requests 写权限与 metadata 只读权限；私钥仅保存在组织级 Actions Secret 并授权给发布仓库，不写入仓库、日志或对话）。
- 只有特殊发布 PR 合并后修改 `compose.dev.yaml` 的 `main` push 才触发 `.github/workflows/auto-tag.yml`；普通 PR 合并不修改该文件，不会产生 auto-tag 运行。`auto-tag` 通过 GitHub API 解析该提交对应的已合并 PR，校验 `release` 标签、`release/vX.Y.Z` 分支、`chore(release): vX.Y.Z` 标题、同仓库、已合并、版本声明一致，并等待该提交 `ci.yml` push 运行中 `test`/`e2e`/`browser-e2e` 全部成功（最长 30 分钟），随后创建 annotated tag `vX.Y.Z` 并显式触发 `release` workflow（`workflow_dispatch --ref vX.Y.Z`）。普通 PR/普通 push 不满足发布 PR 元数据校验时失败且不创建 tag。
- `release` workflow 校验 tag 存在且为稳定版 annotated tag、指向 `main` 提交、仓库版本声明与 tag 一致、该提交 `ci.yml` push 运行中 `test`/`e2e`/`browser-e2e` 全部成功（未完成时最多等待 30 分钟），通过后才允许创建 Release 和发布镜像；仅校验 tag 存在不够，手动创建 Release 不构成发布依据。修改发布 workflow 时，先合并且确认默认分支 CI 通过，再发布下一个版本。
- 版本号必须与 `README.md`、`AGENTS.md`、`Dockerfile`、`Makefile`、`compose*.yaml`、`docs/operations.md`、镜像 tag 和 Release notes 保持一致，并由 `scripts/check_release_version.py` 在发布前复核；不要只改部分声明或改写历史版本记录。

### 8.2 版本发布步骤

1. 确认已收到用户/维护者明确的发布指令，并按 8.1 判断应发版本号；纯文档、测试、CI 或无行为变化的内部重构不发版。
2. 手动触发版本 PR workflow，输入稳定版本号：
   ```bash
   gh workflow run bump-version.yml --ref main -f version=vX.Y.Z
   ```
   等待 workflow 完成。它会调用 `scripts/bump_version.py` 同步更新 `README.md`、`AGENTS.md`、`Dockerfile`、`Makefile`、`compose.yaml`、`compose.dev.yaml`、`compose.e2e.yaml`、`docs/operations.md` 的版本声明并运行 `scripts/check_release_version.py`，然后创建 `release/vX.Y.Z` 分支和带 `release` 标签、标题为 `chore(release): vX.Y.Z` 的发布 PR；不会自动 Approve、合并或打 tag。
3. 等待发布 PR CI（`test`、`e2e`、`browser-e2e` 以及带 `release` 标签时的发布 PR 元数据/版本校验）通过，由维护者审查、Approve 并使用 Rebase and merge 合并；合并前不得自行合并或打 tag。
4. 发布 PR 合并后，等待合并提交的 `main` CI 通过；`.github/workflows/auto-tag.yml` 会自动校验发布 PR 元数据、版本声明和 CI，创建 annotated tag `vX.Y.Z` 并触发 `release` workflow。普通 PR 合并、普通 push 或未满足发布 PR 校验的提交不会创建 tag。
   如自动流程失败或需要重跑，必须在发布 PR 已合并且该合并提交 `main` CI 通过后由维护者按组织发布规约人工处理：
   ```bash
   git fetch origin
   git tag -a vX.Y.Z -m "notify-hub vX.Y.Z" <merged-commit-sha>
   git push origin vX.Y.Z
   gh workflow run release.yml --ref vX.Y.Z
   ```
   tag 必须指向已通过 CI 的 `main` 提交，不能使用 GitHub Release 页面自动创建的轻量 tag。
5. `release` workflow 的 `verify` job 会校验：
   - 运行 ref 是稳定版 `vX.Y.Z` tag，tag 在远端存在且是 annotated tag，目标提交与 `GITHUB_SHA` 一致；
   - tag 提交属于 `main`；
   - `scripts/check_release_version.py` 确认仓库版本声明全部匹配 tag；
   - `scripts/verify_release_ci.py` 找到该提交的 `ci.yml` push 运行并等待其完成（最长 30 分钟），且 `test`、`e2e`、`browser-e2e` 全部成功。
   任一条件失败都不会创建 Release 或发布镜像；若只是 CI 尚未跑完或偶发失败，修复/重跑 CI 后可对同一 tag 重跑：
   ```bash
   gh workflow run release.yml --ref vX.Y.Z
   ```
   若希望使用人工润色稿且 GitHub Release 尚未创建，可传入 `release_notes`（首行必须为 `## notify-hub vX.Y.Z`）：
   ```bash
   gh workflow run release.yml --ref vX.Y.Z -f release_notes="$(cat release-notes.md)"
   ```
6. `verify` 通过后，`release` job（使用 `release` GitHub Environment，管理员可配置 required reviewers）幂等确保非 draft、非 prerelease 的 GitHub Release `vX.Y.Z` 存在：不存在时创建并默认使用 `scripts/generate_release_notes.py` 自动生成 notes（从上一个 Release/tag 到当前 tag 的全部 commit，含 7 位短 SHA、完整 compare 链接和镜像地址；或使用传入的 `release_notes`）；已存在时保留原 notes 和元数据。随后 `publish` job 直接以 tag ref 调用组织 reusable workflow `fei-ai-hub/.github/.github/workflows/ghcr-publish.yml@main` 发布 `ghcr.io/fei-ai-hub/notify-hub:vX.Y.Z` 和 `latest` 多架构镜像并校验 package 可公共访问；`publish_bot_bridge` job 在 `publish` 成功后串行调用同一 reusable workflow（`context: bot-bridge`、`dockerfile: bot-bridge/Dockerfile`、`image_name: bot-bridge`、`version_build_arg: ""`），发布 `ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z` 和 `latest` 多架构镜像并校验 package Public。必须串行以避免复用 workflow 固定 concurrency 组互相取消。
7. 确认 `release` workflow 成功。在未登录 GHCR 的环境验证匿名拉取：

   ```bash
   DOCKER_CONFIG=$(mktemp -d) docker pull ghcr.io/fei-ai-hub/notify-hub:vX.Y.Z
   docker buildx imagetools inspect ghcr.io/fei-ai-hub/notify-hub:vX.Y.Z
   DOCKER_CONFIG=$(mktemp -d) docker pull ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z
   docker buildx imagetools inspect ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z
   ```

   确认两个镜像的 `linux/amd64`、`linux/arm64` 均存在。
8. 生产部署只引用固定版本 tag（`ghcr.io/fei-ai-hub/notify-hub:vX.Y.Z` 与启用 QQ 时的 `ghcr.io/fei-ai-hub/bot-bridge:vX.Y.Z`），不部署 `latest`；部署节点只执行 `docker compose pull && docker compose up -d`，禁止本地构建。
9. 升级默认保留现有数据库和数据目录；只有用户明确指示不保留数据时才可重建或清空。部署完成后更新节点部署手册的记录。

> **仓库管理员可选的额外加固**：
> - 在 Settings → Branches 配置 `main` 分支保护：禁止直接 push、force push 和删除；要求 PR 通过 `test`、`e2e`、`browser-e2e` 检查并获得至少 1 次人工 Approve，只允许 Rebase and merge。
> - 在组织 Settings → Secrets and variables → Actions 配置 Variable `RELEASE_BOT_APP_ID`、Secret `RELEASE_BOT_PRIVATE_KEY` 并授权发布仓库，供 `bump-version` workflow 使用最小权限发布 Bot `fei-ai-hub-release-bot` 创建发布分支和 PR。
> - 在 Settings → Environments 配置 `release` 环境的 Required reviewers；workflow 首次运行若环境不存在会自动创建同名无保护规则环境。配置后 `release` job 需人工批准才会创建 Release 和发布镜像。
> - 在 Settings → Rules 配置 `v*` tag 规则限制创建/更新/删除、禁止绕过；GitHub 原生规则集不能强制 tag 创建前运行 CI，发布门禁由 tag 驱动的 `release` workflow 完成。

## 9. 常见故障

| 现象 | 排查 |
| --- | --- |
| `docker compose pull` 返回 401/403 | 检查 GHCR 包可见性和部署节点登录凭据；不要改为本地构建 |
| `bump-version` workflow 失败 | 确认从 `main` 触发、版本为稳定 `vX.Y.Z` 且大于当前 `Makefile` 版本、tag/Release/`release/vX.Y.Z` 分支与同名开放 PR 均不存在；确认组织 Actions Variable `RELEASE_BOT_APP_ID`、Secret `RELEASE_BOT_PRIVATE_KEY` 已配置并授权当前仓库，且 `fei-ai-hub-release-bot` 具有所需最小写权限 |
| 发布 PR 校验失败 | 发布 PR 必须同仓库、目标 `main`、分支 `release/vX.Y.Z`、标题 `chore(release): vX.Y.Z`、带 `release` 标签，且 `scripts/check_release_version.py --version vX.Y.Z` 通过；在 PR 上补充/修正 `release` 标签后重新触发 CI |
| `auto-tag` 失败或没有触发 | 确认特殊发布 PR 已合并且修改了 `compose.dev.yaml`（`auto-tag` 仅在该路径 `main` push 时触发），查看日志中发布 PR 元数据、版本声明和 `main` CI 门禁结果；普通 PR 合并不修改该文件不会触发，触发但不满足发布 PR 校验时必须失败且不创建 tag。确认合并提交 `main` CI 的 `test`/`e2e`/`browser-e2e` 已成功 |
| tag 不存在或发布未触发 | 正常由 `auto-tag` 在发布 PR 合并和 `main` CI 通过后创建 annotated tag `vX.Y.Z` 并触发 `release` workflow；自动流程失败时，在发布 PR 已合并且该合并提交 `main` CI 通过后由维护者执行 `git tag -a vX.Y.Z -m "notify-hub vX.Y.Z" <merged-commit-sha> && git push origin vX.Y.Z` 并运行 `gh workflow run release.yml --ref vX.Y.Z`。GitHub Release 页面自动创建的轻量 tag 会被 `release` workflow 拒绝 |
| `release` workflow 报 version check 失败 | 运行 `python3 scripts/check_release_version.py --version vX.Y.Z` 查看不匹配的文件；版本声明应由 `scripts/bump_version.py` 在发布 PR 中统一更新 `README.md`、`AGENTS.md`、`Dockerfile`、`Makefile`、`compose*.yaml`、`docs/operations.md`，修正后需按发布 PR 流程重新合并，不能直接改写已发布 tag |
| `release` workflow 报 CI gate 失败 | 确认 tag 提交属于 `main`，且该提交的 `ci.yml` push 运行中 `test`、`e2e`、`browser-e2e` 全部成功；workflow 会等待最多 30 分钟，若 CI 失败需修复/重跑 CI 后再执行 `gh workflow run release.yml --ref vX.Y.Z` |
| 手动创建 Release 后镜像没有更新 | 新流程仅由 tag 驱动的 `release` workflow 校验通过后发布；手动创建 Release 不会发布镜像，也不会覆盖 tag 驱动的校验 |
| 容器启动即退出 | 查看日志；通常是 `NOTIFY_SECRET_KEY` 缺失或格式错误，或密钥文件不可读 |
| 管理 API 返回 401 | 确认已在 Web 管理台「管理员密钥」创建管理员密钥且未删除、未过期；默认不存在管理员密钥 |
| 发送密钥请求返回 401 | 检查密钥是否错误、过期、已删除，或所属应用已被停用（管理员在「应用」页面重新启用后未过期密钥恢复可用）；停用期间无法新建密钥，返回 400 |
| 发送密钥请求返回 403 `route_not_configured` | 密钥未绑定任务路由（常见于升级前旧密钥）；管理员在「应用」下创建任务路由并通过「调整路由」或 `PATCH /api/v1/send-keys/{id}` 补绑 |
| 发送密钥请求返回 403 `route_unavailable` | 绑定路由不存在或不属于密钥所属应用（数据异常）；检查并重新绑定到该应用的有效路由 |
| 发送密钥请求返回 403 `route_disabled` | 绑定任务路由被禁用；管理员在管理台或 `PATCH /api/v1/routes/{id}` 启用路由后再发送（已有幂等键重放仍返回原结果） |
| 发送密钥请求返回 400 提示 channels | 发送密钥路径不能传 `channels`（任何形式都返回 400）；移除该字段，由绑定任务路由决定渠道，并确保 `severity` 为 `info`/`warning`/`critical` |
| 通知状态为 `skipped` | 路由所有绑定渠道被策略跳过：检查通知 `severity` 与路由 `min_severity`、渠道是否启用/存在及路由绑定；该状态合法且不发起外呼，不会自动重试 |
| 删除渠道返回 409 `channel_in_use` | 渠道仍被某个任务路由绑定；先在对应应用的「任务路由」编辑中移除该渠道或替换绑定后再删除 |
| 创建/轮换发送密钥返回 400 路由错误 | 必须选择该应用下的任务路由；应用下没有路由时先创建路由；路由需属于同一应用 |
| 无法修改路由渠道绑定 | `PATCH /routes/{id}` 提供 `channels` 时每项必须显式提供 `min_severity`（`info`/`warning`/`critical`），且渠道不能重复；应用无任务路由时先创建 |
| 通知重试返回 409 `notification_processing` | 通知仍处于 `processing` 或存在 `pending` 投递，等待初次发送完成后再试 |
| 通知重试返回 409 `no_failed_deliveries` | 当前没有 `failed` 投递可重试；已成功渠道不会被重复投递 |
| 删除通知返回 409 `notification_processing` | 通知仍处于 `processing` 或存在 `pending` 投递（包括初次发送或手动重试进行中），等待完成后再删除 |
| 删除渠道返回 409 `notification_processing` | 渠道已无路由绑定，但仍有包含该渠道投递记录的通知处于 `processing` 或存在 `pending` 投递（包括初次发送或手动重试进行中），等待完成后再删除；若同时仍被路由绑定则优先返回 `channel_in_use` |
| 通知导出缺少配置信息 | 导出 CSV/JSON 按设计不包含 `channel_config` 配置快照；需要配置详情请查看通知详情（管理员会话/管理员密钥） |
| `/readyz` 返回 503 | 检查数据目录权限是否为 `10001:10001` 且可写 |
| 容器无法写数据库 | bind mount 目录属主/权限错误；不要改成命名卷绕过 |
| 渠道查询报解密失败 | `NOTIFY_SECRET_KEY` 与数据库加密时使用的密钥不一致；恢复原密钥，不要覆盖数据库 |
| 升级后启动提示 `decrypt existing channel config` | 使用了错误的 `NOTIFY_SECRET_KEY`；恢复原密钥后再启动 |
| Webhook / IM 推送桥 / Bark 返回私网地址被拒绝或 `host ... is not allowed` | 如确需访问内网、本机桥或指定公网主机，把目标主机/IP/CIDR 加入 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`（例如本机桥使用 `127.0.0.1`），并确认容器到目标网络可达 |
| IM 推送桥投递报 `exceeds bridge limit 4000` | 「标题 + 换行 + 正文」超过上游 4000 个 UTF-16 字符上限，缩短通知内容；该渠道失败不会截断或影响其他渠道 |
| IM 推送桥返回 `not-configured` / `403 forbidden` | 检查上游桥配置：`secret` 至少 16 字符；跨容器/非回环来源按上游插件说明确认 `allowRemote` 与网络隔离 |
| IM 推送桥返回 `404 alias-not-found` | 上游未找到渠道配置的 `alias`；在 DSH Plugins 的 `im-push-bridge` 中确认或添加别名，或改用高级覆盖 `target`/`bot`；可从上游 `GET /api/dsh-im-push/chats` 查看 `aliases` |
| IM 推送桥返回 `409 chat-ambiguous` | 上游存在多个会话，优先给渠道配置 `alias`（或 `target`，必要时同时配置 `bot`）；可从上游 `GET /api/dsh-im-push/chats` 获取 `aliases`/会话标识 |
| Bark 返回 HTTP 400 `failed to get device token` / `device key is empty` | 检查渠道 `device_key` 是否填写正确且未被截断/替换；必要时在 Bark App 中重新复制设备密钥并更新渠道（PATCH 留空或 `***` 会保留旧值） |
| Bark 投递超时或返回非 2xx | 检查 Bark 服务地址、网络可达性和 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 白名单；错误信息最多保留 512 字节且不会输出设备密钥，可在渠道配置中调大 `timeout_seconds`（1-120） |
| QQ 渠道投递失败且错误含群聊主动消息权限 | 群主需在 QQ 群机器人资料卡开启「机器人主动在群聊内发言」；若正文含 URL，检查 QQ 开放平台消息 URL 白名单；平台频控/主动消息策略限制需在平台侧确认 |
| QQ 渠道 `skipped/channel_unavailable` | 引用的机器人账号不存在、配置无法解密或账号记录不可读；检查账号引用和 `NOTIFY_SECRET_KEY` 是否与数据库匹配 |
| QQ 桥接失败/账号连接未建立 | 检查 bot-bridge 容器运行与日志、`docker exec notify-hub wget -qO- http://bot-bridge:8080/healthz`、`notify-hub_default` 网络成员和 `NOTIFY_BOT_BRIDGE_URL`；验证 `docker port bot-bridge` 与 PortBindings 为空；账号同步失败不阻塞 `/readyz`，恢复后等待周期对账或重新保存账号/渠道触发同步 |
| 删除 QQ 机器人账号返回 409 `qq_bot_account_in_use` | 账号仍被 `qq_bot` 渠道引用；先删除或改绑相关渠道后再删除账号 |
| QQ 机器人账号/渠道 API 返回 400 | 检查 `app_id` 为 1-64 位数字且不可在 PATCH 中提交、`target_id` 1-256 字符且无控制字符、`timeout_seconds` 1-120、`account_id` 存在；响应中 `client_secret` 应为 `***` |
| Bark 渠道 `level`/`group` 配置无效 | `level` 只能是 `active`/`passive`/`timeSensitive`/`critical`（区分大小写）；`group` 最多 256 个字符且不能包含控制字符，留空使用默认 `notify-hub`；`critical` 需要 iOS 重要警告权限 |
| 指标 401 | `/metrics` 只接受管理员密钥或管理员会话，发送密钥无效 |
| Web 登录提示需要修改密码 | 首次登录或通过环境变量重置了密码，先修改密码再进入管理台 |
| 忘记 Web 登录密码 | 在 `.env` 设置新的 `NOTIFY_ADMIN_PASSWORD`（至少 12 字符）并重启容器，登录后按提示修改 |
| 登录后 CSRF 校验失败 | 重新登录获取新会话；确认请求使用同源 Cookie 并携带 `X-CSRF-Token` |
