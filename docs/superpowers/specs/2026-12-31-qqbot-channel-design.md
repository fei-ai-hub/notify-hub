# QQ 官方机器人渠道设计

> 日期：2026-12-31
> 状态：待实现
> 参考：QQ 官方机器人 API v2、`@tencent-connect/qqbot-nodejs`、`@tencent-connect/qqbot-connector`

## 1. 背景与目标

为 notify-hub 增加 QQ 官方机器人通知渠道，采用 QQ 开放平台官方 API 与 WebSocket 事件网关，实现：

- notify-hub 向 QQ 群聊（`group_openid`）或单聊（`user_openid`）单向发送通知文本；
- QQ 官方 Node.js SDK 运行在独立的 `bot-bridge` 容器中，notify-hub 通过内部 Docker 网络调用；
- 渠道配置、路由绑定、投递历史、失败重试、加密存储和 Web 管理界面继续集中在 notify-hub；
- 可选提供 Web 管理台扫码绑定机器人，以及通过手机向机器人发消息捕获目标 `openid` 的辅助能力。

为降低耦合，第一版严格限定为**单向发送**：

- 不做用户消息回复、机器人对话、命令路由或多后端事件转发；
- 不提供 bot-bridge 独立 Web 管理界面；
- 不改动现有 `im_push_bridge` 渠道（DSH `im-push-bridge` 专用）及其协议；
- 不迁移现有 Webhook、SMTP、Bark、IM 推送桥、日志渠道配置。

## 2. 非目标与边界

以下内容明确不在本期范围：

- Telegram 等其他 IM 平台实现（bot-bridge 内部保留 adapter 扩展边界，但本期不实现）；
- 被动回复、消息接收业务处理、AI/Agent 对话接入；
- 扫码登录个人 QQ 号、OneBot/NapCat/Lagrange 等非官方协议；
- 将全部渠道配置迁移到 bot-bridge；
- 多实例 notify-hub 下的分布式连接归属/选举；
- 文件、图片、语音、卡片、按钮等富媒体消息；本期仅文本。

## 3. 总体架构

```text
管理员浏览器
   │ HTTPS（管理台登录会话 + CSRF）
   ▼
Caddy（notify.pfei.online → 127.0.0.1:8081）
   ▼
┌─────────────────────────────────────────────────────────────┐
│ notify-hub 容器 (Go)                                        │
│                                                             │
│  Web 管理台 / REST API / 鉴权 / 限流 / 审计                  │
│  应用 / 任务路由 / 发送密钥 / 通知历史                       │
│  渠道配置（加密 SQLite）                                     │
│   ├─ webhook / email / im_push_bridge / bark / log（保持现状）│
│   └─ qq_bot（新增）                                          │
│         │ 固定内部地址 http://bot-bridge:8080                │
│         │ 专用内部接口，无 token（依赖专用 Docker 网络）     │
└─────────┼───────────────────────────────────────────────────┘
          │
          ▼
┌─────────────────────────────────────────────────────────────┐
│ bot-bridge 容器 (Node.js)                                    │
│                                                             │
│  - 官方 SDK：@tencent-connect/qqbot-nodejs                   │
│  - 机器人账号运行时：token 刷新、WebSocket、重连/resume      │
│  - 单向发送执行                                              │
│  - 扫码绑定 connector：@tencent-connect/qqbot-connector      │
│  - 最近目标 openid 内存缓存（用于界面辅助获取）              │
│  - 凭证仅保存在内存，不持久化、不写日志                      │
└─────────┬───────────────────────────────────────────────────┘
          │ HTTPS / WSS（固定 QQ 官方域名）
          ▼
QQ 开放平台（AppID/AppSecret、Gateway WS、发送消息 API）
```

下游业务系统仍只调用 notify-hub 的 `POST /api/v1/notifications`（发送密钥）或管理员手动发送接口；QQ 渠道通过任务路由绑定参与现有的 `severity`/`min_severity`、`skipped`、并发投递和历史记录逻辑。

## 4. 渠道配置：`qq_bot`

### 4.1 配置结构

```json
{
  "name": "ops-qq-group",
  "type": "qq_bot",
  "config": {
    "app_id": "<APP_ID>",
    "client_secret": "<APP_SECRET>",
    "target_type": "group",
    "target_id": "<GROUP_OPENID>",
    "sandbox": false,
    "timeout_seconds": 10
  }
}
```

字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `app_id` | 是 | QQ 官方机器人 AppID，去除首尾空白后为 1-64 位数字字符串 |
| `client_secret` | 是 | 机器人 AppSecret，只写敏感字段；去除首尾空白后 1-256 个 Unicode 字符且禁止控制字符；API/快照显示为 `***`；数据库使用现有渠道加密机制存储 |
| `target_type` | 是 | 仅支持 `group`（群聊）或 `c2c`（单聊） |
| `target_id` | 是 | `group_openid` 或 `user_openid`；去除首尾空白后 1-256 个 Unicode 字符且禁止控制字符 |
| `sandbox` | 否 | 布尔值，默认 `false`；为 `true` 时使用 QQ 沙箱环境 API/网关 |
| `timeout_seconds` | 否 | 1-120 的整数，默认 `10`；用于本次通知投递超时 |

未知字段按现有渠道校验规则返回 `400 invalid_request`。

### 4.2 脱敏与 PATCH 语义

- `client_secret` 沿用只写字段语义：创建必填；PATCH 省略或传入 `***` 时保留旧值；无旧值且传入 `***` 返回 `400`；传入新值则替换。
- 其他字段按整体替换处理；省略 `sandbox`/`timeout_seconds` 按默认值生效。
- API 响应、`GET /channels`、`GET /channels/{id}` 和投递快照中的 `client_secret` 均为 `***`，日志/错误不得输出真实值。
- 数据库无需迁移：`qq_bot` 继续使用 `channels.config` 加密 JSON 字段；新增渠道类型无需新增表。

### 4.3 发送语义

- 接收 notify-hub 通知的 `title` 作为标题、`content` 作为正文；发送内容为：

  ```text
  <title>
  <content>
  ```

- 不附加严重级别、metadata、通知 ID 或页脚（与现有 IM 推送桥/ Bark 保持一致）。
- 通过 bot-bridge 调用 QQ 官方 API：
  - 群聊使用 `group_openid`，单聊使用 `user_openid`；
  - 文本消息 `msg_type=0`；
  - 回复/重试只做重新发送，不改变消息内容。
- 仅 HTTP 2xx 且无业务错误视为成功；失败时记录脱敏后的错误信息（最多 512 字节），不包含 `client_secret`、`access_token`。
- bot-bridge 不可达、机器人未连接、token 获取失败、QQ 官方返回权限/频控/主动消息错误等，都记录为对应投递 `failed`，不影响其他渠道和通知最终状态汇总。
- 现有通知重试接口可对失败的 QQ 投递重新发送；不新增自动重试/异步队列。

## 5. bot-bridge 服务设计（Node.js）

### 5.1 技术选型

- 运行时：Node.js 22 LTS 固定精确版本（写入 Dockerfile；使用 `package-lock.json` + `npm ci` 构建）。
- 官方 SDK：`@tencent-connect/qqbot-nodejs`（固定精确版本），使用其 WebSocket Gateway/Token/HTTP 发送能力；不使用旧 `bot-node-sdk`。
- 扫码绑定：`@tencent-connect/qqbot-connector`（固定精确版本，集成前需确认其 `UNLICENSED` 许可与随镜像分发合规性；若不允许，则第一版退回手动填写 AppID/AppSecret，扫码绑定作为可选增强）。
- 服务仅监听容器内 `0.0.0.0:8080`，不发布宿主机端口；只接受内部网络请求。

### 5.2 账号与连接管理

- 按 `(app_id, sandbox)` 维护账号运行时（token、WebSocket 连接、最近事件缓存）；同一机器人的多个 notify-hub 渠道共享一条连接，避免重复连接。
- 账号凭证由 notify-hub 通过内部接口同步，bot-bridge **只保存在内存**，不写入文件/数据库；notify-hub 重启或渠道变更时重新同步。
- WebSocket 链路：
  - 启动后获取 token、连接官方网关、按官方 SDK 处理心跳/断线重连/resume；
  - 忽略不用于业务回复的消息内容，仅提取目标 openid 和连接健康信息；
  - 记录连接状态和最近错误，不记录 token/secret/消息正文；
  - 进程优雅退出时关闭连接；异常退出由容器 `restart` 拉起后由 notify-hub 重新同步账号。
- 账号同步失败/连接失败不阻塞 bot-bridge 进程启动；失败状态通过状态查询接口供 notify-hub 展示，发送时再次校验并返回错误。

### 5.3 单向发送

- 校验目标 `target_type`/`target_id` 与账号配置；
- 调用官方 SDK 发送文本消息；按渠道 `timeout_seconds` 控制单次发送超时；
- 发送失败返回结构化错误，不泄漏 secret/token；
- 仅接受 `alias`/目标来自内存账号配置或 notify-hub 已同步的 `target_id`，不接受任意 API 地址或代理配置。

### 5.4 目标 openid 捕获辅助

- 机器人已加入群聊时，用户在群里 `@机器人` 发一条消息；单聊时用户直接给机器人发消息。
- bot-bridge 从收到的官方事件中提取：
  - 群聊：`group_openid`（记录群目标）；
  - 单聊：`user_openid`（记录私聊目标）。
- 仅在内存保存最近若干目标及时间戳（TTL 例如 10 分钟），不保存消息正文，不用于回复逻辑；接口返回候选目标供 notify-hub 管理台填入 `target_id`。
- 群事件中的成员标识不混用为 `user_openid`；需要单聊目标时必须来自 `C2C_MESSAGE_CREATE` 事件。

### 5.5 扫码绑定流程（可选功能）

```text
管理台点击「扫码绑定机器人」
  → notify-hub 调用 bot-bridge 创建 bind session
  → bot-bridge 通过官方 connector 生成二维码 URL
  → notify-hub 生成同源二维码图片/页面展示
  → 管理员手机 QQ 扫码并选择机器人确认授权
  → bot-bridge 轮询官方 connector 获取 app_id + client_secret
  → notify-hub 后端接收凭证并保存在服务端临时绑定会话（内存，TTL）中
  → 浏览器轮询只看到状态和 app_id，永不收到 client_secret
  → 保存渠道时消费临时会话，将凭证加密写入 channels.config，并删除临时会话
```

- 二维码过期自动刷新或提示重新生成；关闭弹窗/超时清理绑定会话；绑定会话不可跨管理员复用。
- 如果 connector 许可或平台流程不稳定，保留手动填写 `app_id`/`client_secret` 的主路径。

### 5.6 未来多 IM 扩展边界

bot-bridge 内部按平台 adapter 组织，公共层只提供内部 RPC 路由、健康检查、请求限制和错误格式；本期只实现 `qq` adapter。未来新增 Telegram 等平台时，notify-hub 增加对应渠道类型，bot-bridge 增加 adapter，不改变 `im_push_bridge`/DSH 链路。

## 6. notify-hub 集成设计

### 6.1 内部调用配置

notify-hub 使用固定的部署环境变量连接 bot-bridge，不通过渠道配置暴露任意内部 URL：

```ini
NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080
```

- 仅允许配置的固定 `NOTIFY_BOT_BRIDGE_URL`；不提供 per-channel bridge URL 配置。
- 内部 HTTP 客户端禁止重定向，限制响应体大小，超时跟随 `timeout_seconds`（并设置内部调用安全上限）。
- **不经过** `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 的普通渠道白名单，避免把其他 Webhook/Bark/IM 渠道的可配置目标放宽到内部 `bot-bridge` 主机；`qq_bot` 使用专用内部客户端。
- 由于 bot-bridge 仅在专用内部 Docker 网络且无端口发布，本期不设置内部 token 鉴权；该决定依赖第 8 节的网络约束，未来网络边界扩大时必须恢复 token 鉴权。

### 6.2 内部接口契约（bot-bridge 提供）

所有接口仅内部网络可达、JSON、无公网端口：

| 方法与路径 | 作用 |
| --- | --- |
| `PUT /internal/qqbot/accounts/{accountKey}` | 同步账号凭证 `{app_id, client_secret, sandbox}`，确保 token 和 WS 连接 |
| `DELETE /internal/qqbot/accounts/{accountKey}` | 移除账号并关闭连接 |
| `POST /internal/qqbot/send` | 单向发送：`{account_key, target_type, target_id, text, timeout_seconds}` |
| `GET /internal/qqbot/accounts/{accountKey}/status` | 返回连接状态、最近错误（不含敏感信息） |
| `GET /internal/qqbot/accounts/{accountKey}/observed-targets` | 返回最近捕获的 `group_openid`/`user_openid` 候选 |
| `POST /internal/qqbot/bind-sessions` | 创建扫码绑定会话，返回会话 ID、二维码 URL、过期时间 |
| `GET /internal/qqbot/bind-sessions/{id}` | 查询绑定状态；成功时只在内部响应返回 `app_id` + `client_secret` |
| `DELETE /internal/qqbot/bind-sessions/{id}` | 取消绑定会话 |
| `GET /healthz` | 进程存活检查（不要求 QQ 账号必须已连接） |

`accountKey` 由 `(app_id, sandbox)` 稳定派生；同一 `accountKey` 的多渠道必须使用相同凭证，不同凭证同步时返回冲突错误，避免同一机器人被不同密钥反复重连。

### 6.3 账号同步与恢复

- notify-hub 启动时从加密存储加载所有 `qq_bot` 渠道，对唯一账号调用 `PUT /internal/qqbot/accounts/...` 同步；不在启动主路径阻塞过久，失败记录日志并后台退避重试。
- 渠道创建/更新/删除/启停后触发账号同步或清理；发送前如 bot-bridge 表示账号未知，自动重新同步后重试一次发送（不改变通知幂等语义）。
- bot-bridge 重启后，notify-hub 通过周期同步（例如 30 秒）或下一次发送前 ensure 恢复连接。
- 不存在新的持久化表；notify-hub SQLite 仍是渠道配置唯一事实源。

### 6.4 管理端接口

新增管理员接口（沿用管理员会话/管理员密钥权限、限流和审计规范）：

- `POST /api/v1/qqbot/bind-sessions`：创建扫码绑定会话，返回 `{id, qr_svg_url, expires_at}`；服务端从 bot-bridge 获取 QR URL 并生成同源二维码图片；浏览器不接触 bot-bridge。
- `GET /api/v1/qqbot/bind-sessions/{id}`：轮询返回 `{status, app_id?, error?}`，永不返回 `client_secret`。
- `GET /api/v1/qqbot/bind-sessions/{id}/qr`：返回本次会话的二维码 SVG/PNG（同源，需管理员鉴权）。
- `DELETE /api/v1/qqbot/bind-sessions/{id}`：取消并清理会话。
- 创建/更新 `qq_bot` 渠道时，`config` 支持：
  - 手动：传 `app_id` + `client_secret`；
  - 扫码：传 `app_id`（可选校验）+ `bind_session_id`。服务端取临时会话中的 `client_secret`，校验会话未过期/未消费，写入加密配置后立刻销毁临时会话；响应仍只显示 `client_secret: "***"`。
- `GET /api/v1/channels/{id}/qqbot-targets`：管理员查询该 QQ 渠道账号最近捕获的候选目标（`groups`/`c2c`），用于前端填入 `target_id`。
- `GET /api/v1/channels/{id}/qqbot-status`（可选）：返回 bot-bridge 对该账号的连接状态/错误摘要，用于管理台展示；不得泄露凭证。

### 6.5 投递行为

- 路由/发送密钥/手动发送的选择、`min_severity` 过滤、`skipped` 判定和投递快照全部沿用现有逻辑；`qq_bot` 渠道被禁用时由 notify-hub 直接记录 `skipped`/`channel_disabled`，不调用 bot-bridge。
- 实际投递时由 notify-hub 调用 bot-bridge；成功/失败及尝试记录、手动重试、通知状态汇总完全复用现有流程。
- `channel_config` 快照包含 `app_id`/`target_type`/`target_id`/`sandbox`/`timeout_seconds` 和脱敏 `client_secret: "***"`。

## 7. Web 管理台设计

- 渠道类型新增「QQ 机器人」（`qq_bot`），类型徽章沿用各渠道配色机制。
- 新建/编辑弹窗字段：
  - AppID 文本输入；
  - Client Secret 密码输入（编辑时留空保留，提示只写加密）；
  - 「扫码绑定机器人」按钮 + 状态提示（等待扫码/已绑定/已过期/失败/重新生成）；绑定成功后仅显示 AppID；
  - 目标类型（群聊/单聊）；
  - 目标 ID 输入 + 「获取最近目标 ID」辅助（提示先在群内 @机器人或私聊机器人发一条消息，然后拉取候选 ID）；
  - 沙箱开关；
  - 超时秒数。
- 渠道列表摘要显示 AppID、目标类型、目标 ID、沙箱标记、`client_secret=***`；可显示 WS/账号状态徽标（连接/未连接/错误）。
- 浏览器不直接请求 bot-bridge；所有请求经 notify-hub 管理 API，沿用登录会话、CSRF、权限与审计。

## 8. 网络部署方案

### 8.1 部署拓扑

采用两个容器部署在同一台 oci-jp 上，共用现有 notify-hub 网络，**不发布 bot-bridge 宿主机端口**：

```text
公网
  │ 仅 Caddy 80/443
  ▼
Caddy ──> notify-hub 容器 (127.0.0.1:8081)
              │
              │ Docker 内置 DNS：http://bot-bridge:8080
              │ 无 token；依赖专用网络隔离
              ▼
          bot-bridge 容器
              │ 仅出站 HTTPS/WSS 到 QQ 官方域名
              ▼
          QQ 开放平台
```

当前节点网络（已核实）：

- 网络名：`notify-hub_default`（由 notify-hub Compose 项目创建）
- 网段：`172.23.0.0/16`，网关 `172.23.0.1`
- notify-hub 容器已连接该网络
- `172.23.0.1:31790` 为既有 Caddy → DSH 内部入口，不使用该端口
- 本方案不占用宿主机端口，不需要 Caddy/Cloudflare 变更

### 8.2 bot-bridge Compose 要求

独立服务目录 `/home/xpf/services/bot-bridge/`（部署时按节点手册记录），Compose 使用固定 GHCR 镜像 tag，不在部署节点构建：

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
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:8080/healthz"]
      interval: 30s
      timeout: 3s
      retries: 3
      start_period: 5s

networks:
  notify-hub_default:
    external: true
```

说明：

- bot-bridge 无持久化数据，不需要数据卷（不创建命名卷或数据目录）；渠道配置/凭证在 notify-hub SQLite，bot-bridge 仅内存缓存。
- 容器只连接 `notify-hub_default`；该网络必须保持只有 notify-hub 与 bot-bridge 两个成员（见 8.4 安全约束）。
- bot-bridge 需要出站访问 QQ 官方域名；`notify-hub_default` 默认 bridge 网络允许 NAT 出站，无需绑定宿主端口。
- 镜像发布走组织 GHCR reusable workflow 和固定版本 tag；部署只执行 `docker compose pull && docker compose up -d`。

### 8.3 notify-hub 配置调整

notify-hub `compose.yaml` 仅需透传固定内部地址：

```yaml
environment:
  NOTIFY_BOT_BRIDGE_URL: "${NOTIFY_BOT_BRIDGE_URL:-http://bot-bridge:8080}"
```

notify-hub `.env`（权限 600）新增：

```ini
NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080
```

- 不新增 `NOTIFY_BOT_BRIDGE_TOKEN`（网络隔离信任边界，见 8.4）。
- `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 保持原值，不加入 `bot-bridge`；`qq_bot` 内部客户端使用专用固定 URL，不受普通渠道出站白名单影响。
- 现有 `im_push_bridge` 渠道、DSH 内部入口和 `172.23.0.1:31790` 不受影响。

### 8.4 内部鉴权与网络隔离约束

本方案不设置内部 token 鉴权，适用的前提必须写入部署和运维检查：

1. bot-bridge **不配置 `ports:`**，宿主机不监听 bot-bridge 端口；
2. `notify-hub_default` 中只能有 `notify-hub` 和 `bot-bridge` 两个容器，不接入 DSH、tickd 等其他服务；
3. notify-hub 只使用固定 `NOTIFY_BOT_BRIDGE_URL=http://bot-bridge:8080`，渠道配置不接受自定义 bridge URL；
4. bot-bridge 只接受内部 API 请求，限制请求体大小、超时、并发和允许的目标类型/ID；
5. 任何未来网络边界变化（增加容器、跨主机、发布端口、让其他后端访问 bot-bridge）都必须先恢复内部 token 鉴权（可在请求头增加 Bearer token，并更新文档/测试）。

### 8.5 网络生命周期注意

- `notify-hub_default` 当前由 notify-hub Compose 项目拥有；bot-bridge 通过 `external: true` 加入。
- 升级/重建 notify-hub 网络前先确认已有网络存在（`docker network inspect notify-hub_default`）；不要在 bot-bridge 仍在运行时删除该网络。
- 如果未来接入更多服务或希望解耦网络所有权，迁移到独立的外部共享网络（例如 `notify-internal`），两个 Compose 均声明 external，并同步更新本设计与节点部署手册。

### 8.6 部署验证

部署后至少验证：

```bash
# 确认 bot-bridge 未发布宿主机端口且网络成员正确
docker network inspect notify-hub_default --format '{{range .Containers}}{{.Name}} {{end}}'
ss -ltn | grep 8080 || true

# 确认 notify-hub 可通过 Docker DNS 访问 bot-bridge
docker exec notify-hub wget -qO- http://bot-bridge:8080/healthz

# 确认现有内部 DSH 通路未受影响
ss -ltn | grep -E ':(31790|3179)\b'

# 容器安全属性保持
docker inspect bot-bridge --format 'readonly={{.HostConfig.ReadonlyRootfs}} capdrop={{.HostConfig.CapDrop}} user={{.Config.User}}'
```

功能验证：在管理台创建/编辑 `qq_bot` 渠道（手动凭证及可选扫码绑定），保存后验证路由绑定、测试通知、错误脱敏、投递历史和失败重试；确认 bot-bridge 重启后 notify-hub 能重新同步账号并恢复发送。

## 9. 风险与平台限制

- **官方 WebSocket 链路**：QQ 官方已公告 WebSocket 事件链路逐步下线/不再维护；需要实现前在沙箱和目标机器人确认当前是否仍允许 WebSocket 连接，否则功能不可用时应回退 Webhook 方案或重新评估。
- **主动消息策略**：官方自 2025-04-21 起收紧/停止部分主动消息推送能力；无用户触发上下文的主动通知可能返回权限/频控/策略错误。必须以真实机器人实测“无 `msg_id` 主动发送到目标群/单聊”是否成功；若平台拒绝，短信道记录失败，不做绕过。
- **Node connector 许可**：`@tencent-connect/qqbot-connector` 标记 `UNLICENSED`，随镜像分发前需确认许可；不允许时第一版仅支持手动 AppID/AppSecret，扫码绑定作为后续增强。
- **单实例限制**：bot-bridge 连接状态在内存，notify-hub 当前单实例 SQLite；多副本部署需要额外协调连接归属和账号同步。
- **bot-bridge 无鉴权**：依赖第 8 节网络隔离；网络边界扩大时必须加鉴权。
- **SDK 版本漂移**：Node SDK、connector、Node 运行时均固定精确版本并提交 lockfile；升级需单独验证。

## 10. 测试与验收方向

实现阶段需覆盖：

- Go 单元/HTTP 测试：`qq_bot` 配置校验、URL/字段约束、`client_secret` 脱敏与 PATCH 保留、`skipped`/失败/重试、内部客户端错误映射、管理端绑定会话/目标查询权限；
- Node 单元/集成测试：`qq` adapter 发送载荷、账号共享连接、token/WS 重连、错误脱敏、扫码绑定会话生命周期、目标 openid 提取（禁止群成员 ID 当 `user_openid`）；
- Docker E2E：mock QQ 官方 API/WS 服务验证完整通知投递、失败记录和重试，验证 `im_push_bridge` 既有渠道不受影响；
- 浏览器 E2E：QQ 渠道表单创建/编辑、`client_secret` 不回显/留空保留、摘要脱敏、扫码绑定占位流程（可用 mock 二维码会话）和旧日期/无关字段不回归；
- 真实沙箱冒烟：WS 连接、扫码绑定、手机发消息捕获目标 ID、真实群/单聊发送（能否成功以 QQ 平台权限为准）；
- 部署验收：第 8.6 节网络/安全命令及节点部署手册更新。

## 11. 分期建议

- **P0（必做）**：`qq_bot` 渠道 + bot-bridge 两容器 + 内部网络固定 URL 无鉴权 + 手动 AppID/AppSecret + 单向文本发送 + 投递历史/重试 + 测试与文档。
- **P1（可选）**：界面扫码绑定（取决于 connector 许可与协议稳定性）和最近目标 openid 捕获辅助。
- **P2（后续）**：bot-bridge 内部 adapter 抽象接入 Telegram 等其他平台；按需增加内部 token 鉴权或独立共享网络。
