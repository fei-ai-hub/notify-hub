# notify-hub 设计说明

## 1. 目标

notify-hub 是一个单进程通知网关：业务系统调用一个 HTTP API，把同一条通知并发投递到多个渠道，并保留可查询的发送记录。

非目标：多租户、跨实例队列、后台自动重试与死信队列（当前仅提供管理员手动同步重试）、模板与订阅。

## 2. 组件

```text
cmd/notify-hub       启动、配置加载、信号处理、优雅停机
internal/config      环境变量解析与启动校验（含 NOTIFY_BOT_BRIDGE_URL）
internal/auth        Web 登录凭据（bcrypt）、首次改密与密码策略
internal/session     浏览器会话与 CSRF token（内存）
internal/httpapi     Gin 路由、鉴权、限流、请求体限制、指标中间件
internal/channel     Webhook / SMTP / IM 推送桥 / Bark / QQ 机器人 / 日志渠道、共享发信配置校验与 SSRF 策略
internal/qqbot       QQ 机器人内部桥客户端、发送器、账号同步/对账与账号服务
internal/service     应用治理、任务路由与密钥归属、通知编排、发信配置解析、按路由/应用作用域幂等、跳过判定、并发投递、手动重试、保留清理
internal/store       SQLite 连接、迁移（含旧内联邮件渠道迁移、应用与 API 密钥、任务路由、012-017 迁移）、查询、恢复与加密存储
internal/secure      AES-256-GCM 加密（渠道配置与 QQ 机器人密钥）
internal/model       领域模型与状态枚举
internal/metrics     Prometheus 指标定义
web/                 内嵌 Web 管理台（HTML/CSS/JS，编译进二进制）
bot-bridge/          Node.js 22.24.0 + @tencent-connect/qqbot-nodejs 1.1.0 内部发送服务（内存凭证，无端口发布）
```

依赖方向：`httpapi -> service -> channel/store -> model`。`cmd` 只做组装。

## 3. 发送流程

1. 鉴权后按凭据区分路径。发送密钥先解析所属应用与绑定任务路由：`route_id` 为空返回 `403 route_not_configured`，路由不存在或不属于所属应用返回 `403 route_unavailable`。管理员/Web 会话手动发送不经过路由。
2. 校验标题、内容、必填的 `severity`（`info`/`warning`/`critical`）、metadata 和幂等键；发送密钥请求体不得出现 `channels`（任何形式均返回 `400 invalid_request`），管理员/Web 会话手动发送要求显式非空 `channels`（至少一个渠道 ID 或名称，避免隐式广播）。
3. 如果带 `Idempotency-Key`，按路由作用域（发送密钥为 `route:<route_id>`；迁移前旧通知兼容 `application:<application_id>`；管理员/Web 会话为空作用域）查已有记录；内容指纹一致则直接返回（即使路由当前已禁用），不一致返回 `409`。新请求要求路由启用，否则返回 `403 route_disabled`。
4. 发送密钥按路由绑定逐渠道判定：渠道记录缺失/不可读/配置不可用 → `skipped`/`channel_unavailable`；渠道禁用 → `skipped`/`channel_disabled`；`severity < min_severity` → `skipped`/`severity_below_minimum`；其余为实际投递。路由 `delivery_mode` 为 `broadcast` 时并发投递全部有资格渠道；为 `failover` 时按保存顺序串行投递，首个成功即停止，后续未尝试渠道更新为 `skipped`/`previous_channel_succeeded`（全局超时剩余为 `dispatch_timeout`）。`skipped` 不发起外呼、不创建尝试记录，保存脱敏配置快照；初始跳过 `finished_at` 等于通知创建时间，failover 运行中跳过（`previous_channel_succeeded`/`dispatch_timeout`）为判定时间。管理员/Web 会话按显式渠道解析并校验启用状态（禁用或不存在返回 `400`）。
5. 解析邮件渠道的共享发信配置：邮件渠道只保存 `sender_id` 和收件人 `to`，投递前加载发信配置并合并为完整 SMTP 运行时配置，再生成脱敏投递快照。其他渠道（含 IM 推送桥、Bark、QQ 机器人）直接使用已保存的配置；IM 推送桥发送前再次校验共享出站白名单，并按纯文本 4000 字符上限构造请求，配置了 `alias`/`target`/`bot` 时随请求体发送目标路由（`alias` 推荐，`target`/`bot` 覆盖别名的对应部分）。Bark 渠道向配置服务的 `/push` 发送仅含 `device_key`、`title`、`body`、`group`、`level` 的 JSON，禁止重定向，2xx 且无显式非 200 `code` 视为成功，错误片段脱敏 `device_key`。QQ 机器人渠道在投递前验证共享账号存在且可解密（失败按 `channel_unavailable` 跳过），再通过固定 `NOTIFY_BOT_BRIDGE_URL` 调用内部 bot-bridge 发送 `title + "\n" + content`（最多 5000 UTF-16 码元，超限失败不截断）；bot-bridge 只将凭证保存在内存，经 QQ 官方 Node SDK 单向发送群聊/单聊消息。
6. 在一个事务中写入通知与全部投递记录；使用发送密钥创建的通知写入所属应用 `application_id` 与 `route_id`，管理员密钥或 Web 会话创建的通知不归属应用/路由。应用停用时其发送密钥在鉴权阶段即返回 `401`，不进入发送流程。全部跳过时通知直接完成并标记 `skipped`。
7. 仅对实际投递渠道调用：`broadcast` 并发调用全部有资格渠道，`failover` 按 `position` 顺序串行调用直到首个成功（剩余未尝试渠道标记为 `skipped`）；整体受 `NOTIFY_DISPATCH_TIMEOUT` 和 `NOTIFY_MAX_CONCURRENT_DELIVERIES` 限制。每次实际渠道发送尝试由 channel Registry 在正文末尾追加 `\n发送时间：YYYY-MM-DD HH:mm:ss`（Asia/Shanghai UTC+8，按该次尝试时刻；通知存储/响应/导出中的原始 `content` 不变，长度校验包含该行）。
8. 每个实际投递结果写回 `success` / `failed`，并在同一事务中向 `delivery_attempts` 追加一次尝试记录；仅按实际投递汇总通知状态：
   - 至少一个实际投递且全部成功：`success`
   - 实际投递中成功与失败并存：`partial`
   - 实际投递全部失败：`failed`
   - 全部渠道被跳过（无实际投递）：`skipped`
   - `failover`：任一渠道成功即 `success`（即使前序渠道失败），无成功且有失败为 `failed`，全部跳过为 `skipped`
9. 重新读取通知（含 `deliveries` 与 `attempts`）并返回最终结果；发送密钥响应隐藏 `channel_config` 快照。

请求取消不会中断已经开始的落库；投递使用 `context.WithoutCancel` 加独立超时，避免客户端断开导致记录停在中间状态。跳过投递计入 `notify_hub_deliveries_skipped_total{type,reason}`，不增加 `notify_hub_deliveries_total`/`in_flight`；全部跳过通知计入 `notify_hub_notifications_total{status="skipped"}`。

## 4. 状态机

通知：

```text
processing -> success
           -> partial
           -> failed
           -> skipped
```

投递：

```text
pending -> success
        -> failed -> (管理员手动重试) -> success / failed

(路由判定跳过，无尝试记录)
        -> skipped
```

每次实际投递结果写入都会追加 `delivery_attempts` 记录（`attempt` 从 1 递增，含状态、错误与起止时间）；`skipped` 投递没有 `pending` 阶段、没有尝试记录，携带 `skip_reason`（`channel_unavailable`/`channel_disabled`/`severity_below_minimum`/`previous_channel_succeeded`/`dispatch_timeout`；初始跳过 `finished_at` 为通知创建时间，failover 运行中跳过为判定时间）。进程异常退出后，下次启动的 `RecoverInterrupted` 会把遗留的 `processing` 通知收尾：failover 通知已有成功投递时剩余 pending 标为 `skipped`/`previous_channel_succeeded`，其余 pending 投递标记为失败并同步补记/更新失败尝试，按通知 `delivery_mode` 快照与跳过状态重新汇总通知状态，不会自动重发。

## 5. 幂等

- 幂等键作用域：发送密钥提交按绑定路由隔离（`route:<route_id>`）；升级前旧通知保留 `application:<application_id>` 作用域避免迁移冲突；管理员密钥、Web 会话为空作用域。不同路由/应用可独立使用同一 key；同一路由下密钥轮换共享作用域；路由规则/投递模式调整或禁用不改变作用域，已创建通知仍可重放。
- 指纹：发送密钥路径按标题、内容、严重级别、metadata 生成 SHA-256（渠道/路由由服务端配置，不进入指纹）；管理员/Web 会话路径还包含归一化后的显式渠道列表（顺序与重复项归一化）。
- 过期清理、删除通知和删除渠道级联删除通知时都会释放对应幂等键；释放或超期后用同一 key 重试会被视为新请求。
- 并发写入同一作用域同一 key 时依赖复合唯一索引约束，冲突后按当前作用域重新读取已有通知；新请求必须先确认路由启用，重放检查在其之前进行。

## 5.1 通知检索、导出与删除

- `GET /notifications` 在状态、严重级别、`application_id` 之外支持 `route_id`、`from`/`to`（RFC 3339 闭区间）、`q`（标题/内容 ASCII 大小写不敏感子串，最长 100 字符）、`channel`（渠道 ID 或名称）与 `delivery_status`（`pending`/`success`/`failed`/`skipped`）；`status` 同样支持 `skipped`。通知对象返回 `route_id`/`route_name`（通过当前路由名称关联查询）。
- 所有筛选以 AND 组合，`channel` 与 `delivery_status` 同时提供时在同一个 `EXISTS` 子查询中校验同一条投递记录，避免跨投递记录误匹配。
- `GET /notifications/export` 仅管理员可用，复用全部筛选并忽略分页，`format=csv`（默认）或 `json`，返回 `Content-Disposition` 附件；CSV 使用固定列 `id,application_id,application_name,route_id,route_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,skipped_count,channels`；JSON 返回 `{"items":[...]}` 含投递、`skip_reason` 与尝试。两种格式均不导出 `channel_config` 快照。导出通过 `StreamExportNotifications` 按 keyset 小批次读取通知，每批关闭行集后再加载该批投递/尝试并流式写出，不在内存中物化整个结果集，也避免并发导出时外层行集占用连接等待内层查询造成连接池死锁；CSV 对公式起始字符（`=`、`+`、`-`、`@`，含前导空白及制表符/回车开头）加单引号 `'` 前缀，JSON 保留原始文本。
- `DELETE /notifications/{id}` 与 `DELETE /channels/{id}` 均仅管理员可用，并与手动重试互斥串行：删除通知在通知 `processing` 或含 `pending` 投递时返回 `409 notification_processing`；删除渠道先检查任务路由绑定引用，任一路由仍绑定该渠道返回 `409 channel_in_use`（优先于通知处理中检查），解除绑定后若任一关联通知仍 `processing` 或存在 `pending` 投递返回 `409 notification_processing`，避免删除正在进行投递/重试的通知并提前释放幂等键。删除通知在同一事务中级联删除通知、投递与尝试并释放该作用域幂等键；删除渠道在通过检查后级联删除包含该渠道投递的所有通知及其全部投递/尝试并释放对应幂等键。

## 5.2 投递尝试与手动重试

- `delivery_attempts(delivery_id, attempt, status, error, started_at, finished_at)` 以外键级联到 `deliveries`；初始发送、服务端结果持久化重试、启动恢复和手动重试都会追加尝试记录。
- `POST /notifications/{id}/retry` 仅管理员可用，服务内互斥串行执行：重新读取通知，`processing` 或存在 `pending` 投递返回 `409 notification_processing`；无 `failed` 投递返回 `409 no_failed_deliveries`；不存在返回 `404`。
- 只重试 `failed` 投递（`skipped` 既不自动也不手动重试；全部跳过时按无失败投递返回 `409 no_failed_deliveries`）；`broadcast` 重试全部失败投递，`failover` 在已有成功投递时返回 `409 no_failed_deliveries`，否则按 `position` 顺序串行重试并在首个成功后停止；使用当前渠道配置与共享发信配置，保留原投递的渠道名称/类型/配置快照，`sent_at` 使用通知原创建时间；渠道已删除、禁用或发信配置不可用时记录失败尝试和明确错误。
- 重试结束按通知 `delivery_mode` 快照汇总通知状态（`broadcast` 按实际投递，`failover` 任一成功即 `success`）并更新 `finished_at`，返回 `200` 和最新通知（含尝试）；重试失败仍返回 `200` 而非 `5xx`。并发重试不会重复追加尝试。
- `notify_hub_deliveries_total{type,status}` 与 `notify_hub_deliveries_in_flight` 计入手动重试；`notify_hub_notification_retries_total{status}` 记录重试完成后的通知状态；`notify_hub_notifications_total` 仅统计初次创建通知的最终状态，重试不重复增加。

## 6. 安全边界

- Web 登录：管理员用户名密码登录，首次访问使用默认密码（`admin` / `notify-hub`）并强制修改；新密码 12-72 字节，bcrypt 哈希保存在 SQLite，环境变量仅作为初始/重置密码，修改后不会被普通重启覆盖。会话使用 HttpOnly + SameSite=Strict Cookie（HTTPS 下 Secure），非安全方法要求 `X-CSRF-Token`；未改密前的会话只能访问会话端点。
- API 鉴权：管理员 API 密钥和发送密钥都保存在数据库中，使用 SHA-256 摘要和恒定时间比较；管理员密钥默认关闭（初始无管理员密钥），需要时由管理员会话在管理台创建。两类密钥都只在创建响应中返回一次完整密钥，数据库只保存 SHA-256 摘要和非敏感提示；发送密钥必须绑定应用下任务路由，不再按密钥配置 `allowed_channels`，删除或过期立即吊销，审计日志不记录完整密钥或摘要。
- 应用/任务路由治理与密钥归属：`applications` 作为稳定调用方主体并支持启用/停用（默认启用），一个应用可拥有多个任务路由（`send_routes` + `send_route_channels`）与多个发送密钥；发送密钥名称在应用内唯一、允许不同应用同名，必须指定存在且启用的 `application_id` 与属于该应用的 `route_id`。路由名称应用内唯一，`delivery_mode` 为 `broadcast`（默认）或 `failover`（按渠道顺序首个成功即停止），渠道绑定 1-100 项并按保存顺序保存 `position`，`min_severity` 为 `info`/`warning`/`critical`，不提供删除；路由禁用后新发送 `403 route_disabled`，重放仍可用；路由变更与密钥绑定变更写审计日志（不含渠道配置/密钥）。旧发送密钥迁移后 `route_id` 为空，发送/查询可用渠道返回 `403 route_not_configured`，需 `PATCH /send-keys/{id}`（仅接受 `{route_id}`）补绑；禁止把旧空 `allowed_channels` 自动转换为全渠道广播。停用应用的发送密钥鉴权统一返回 `401`，新建密钥返回 `400 invalid_request`，密钥/配置/历史保留，重新启用后未过期密钥恢复可用。发送密钥每次鉴权成功记录 `last_used_at` 与递增 `use_count`（失败仅告警）；管理台轮换预填原密钥任务路由，不自动删除旧密钥，可在新密钥弹窗确认删除旧密钥。通知记录保存 `application_id`、`route_id` 及 `delivery_mode` 快照，投递保存 `position` 顺序快照，列表/详情返回通过关联查询得到的当前 `application_name`/`route_name`，并支持按 `application_id`/`route_id` 筛选；删除、过期单个密钥或停用应用只影响鉴权，不删除通知，历史通知仍归属原应用与路由。管理员密钥不归属应用；应用与路由均不提供删除；应用/路由重命名即时影响历史通知展示，不保存名称快照。
- 限流：鉴权通过后按凭据使用令牌桶（管理员凭据共享一个桶，每个发送密钥独立一个桶）；鉴权失败按客户端 IP 单独计数。
- 请求体：`/api/v1` 限制 1 MiB，并拒绝未知 JSON 字段。
- 发送授权：发送密钥调用 `POST /notifications` 时禁止请求体包含 `channels`（含 `null`/空数组/非数组均 `400 invalid_request`），目标由绑定路由决定并按 `severity >= min_severity`、渠道启用与可用状态逐项判定，跳过项不发起外呼；管理员/Web 会话手动发送仍必须显式提供非空 `channels` 且 `severity` 对所有路径必填。`GET /send/context` 仅发送密钥可用，返回密钥元数据、所属应用、绑定路由（`route_enabled` 表示启停状态、`delivery_mode` 为投递模式）及路由绑定中已启用渠道（`id`/`name`/`type`/`min_severity`，不含配置；`failover` 保持投递顺序）；管理员调用返回 `403`，路由未绑定/不可用/禁用时仍返回 `200` 且 `route_enabled=false`、`channels=[]`；旧 `/send/channels` 已移除。
- 代理：只有配置 `NOTIFY_TRUSTED_PROXIES` 时才信任 `X-Forwarded-For`。
- SSRF：Webhook、IM 推送桥与 Bark 默认只允许公网目标。配置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 后，只允许列表中的主机、域名、IP 或 CIDR，并允许这些目标访问内网。未配置白名单时，DNS 解析和拨号阶段都会拒绝私网、CGNAT、回环、链路本地、文档/基准测试/保留和组播地址，拨号直接使用校验后的 IP，降低 DNS rebinding 风险。IM 推送桥与 Bark 禁止重定向；发送错误只记录最多 512 字节响应片段并脱敏其中可能出现的密钥。
- 渠道删除：与手动重试互斥串行；先检查路由绑定引用，任一任务路由仍绑定该渠道时返回 `409 channel_in_use`（优先于通知处理中检查）。解除绑定后，任一关联通知处于 `processing` 或存在 `pending` 投递时拒绝删除（`409 notification_processing`）。通过检查后在同一事务中删除所有包含该渠道投递记录的通知，并级联删除这些通知的全部投递/尝试记录；不涉及该渠道的通知保留，相关幂等键随通知记录释放。
- 渠道密钥：API 响应中隐藏发信配置密码、Webhook 头值、IM 推送桥 `secret` 和 Bark `device_key`；数据库中的发信配置与渠道配置使用 AES-256-GCM 加密存储，密钥来自 `NOTIFY_SECRET_KEY` / `NOTIFY_SECRET_KEY_FILE`。旧版本遗留的明文渠道配置在启动时自动加密迁移，旧内联 SMTP 邮件渠道自动迁移为共享发信配置（相同 SMTP 配置去重），仍被渠道引用的发信配置禁止删除；启动时还会校验现有密文与当前密钥匹配。通知导出（CSV/JSON）不包含 `channel_config` 快照，尝试记录也不包含密钥或配置密文。
- QQ 官方机器人：共享账号存于 `qq_bot_accounts`（`client_secret` 使用同一 AES-256-GCM 加密，`app_id` 1-64 位数字且不可变）；`qq_bot` 渠道只保存账号引用、目标类型/openid、沙箱标记与 1-120 秒超时，快照/日志/错误不包含 secret、AppID、token 或消息正文。notify-hub 通过固定 `NOTIFY_BOT_BRIDGE_URL`（默认 `http://bot-bridge:8080`）使用专用内部客户端访问 bot-bridge，禁止重定向、限制响应体、不经过 `NOTIFY_WEBHOOK_ALLOWED_HOSTS`；bot-bridge 不发布宿主机端口，与 notify-hub 组成仅含两成员的 `notify-hub_default` 网络，凭证仅驻内存。账号同步默认针对被 `qq_bot` 渠道引用（含禁用渠道）的账号；通过 `bind_session_id` 扫码创建/更新的账号保存后额外临时激活默认非沙箱连接 5 分钟（无须渠道引用），以便手机 QQ 连接页观察机器人上线并完成连接，到期仍无引用则断开；变更异步触发并每 30 秒对账，发送遇 `account_unavailable` 最多重新同步并重试一次，同步失败不阻塞 `/readyz`；bot-bridge 每账号默认并发 4、超时/忙分别返回 `bridge_busy`/`bridge_timeout`，平台错误脱敏后最多保留 512 字节，桥内不自动重试平台请求。P1 已启用（connector 分发许可已确认）：管理台/API 支持管理员凭据绑定的内存扫码会话（TTL 5 分钟、每 principal 最多 3 个、重启失效、二维码同源 SVG 且 secret 不返回浏览器），保存账号时一次性消费并加密入库；bot-bridge 从消息事件仅提取 group/c2c 目标 openid（不保存正文、不把 `member_openid` 当单聊目标，TTL 10 分钟、每类最多 10 个），供渠道编辑时辅助选择目标 ID，并提供脱敏连接状态。
- 迁移清理：SQLite 启用 `secure_delete`；首次加密迁移或清理标记缺失时执行 `VACUUM` 与 `PRAGMA wal_checkpoint(TRUNCATE)`，清除主库、空闲页和 WAL 中的旧明文残留，并在 `storage_meta` 记录一次性清理标记。

## 7. 指标与健康检查

- `/healthz`：进程存活，无需鉴权。
- `/readyz`：SQLite 可 ping，无需鉴权，Compose healthcheck 使用。
- `/metrics`：Prometheus 格式，需要管理员密钥或管理员会话，不经过业务限流。
- 指标前缀 `notify_hub_`，包括 HTTP 请求计数/延迟、通知结果（含 `skipped`）、投递结果、进行中的投递数、跳过投递数（`notify_hub_deliveries_skipped_total{type,reason}`）、手动重试结果（`notify_hub_notification_retries_total{status}`）。跳过投递不发起外呼，不增加投递次数/进行中投递数；手动重试计入投递次数/进行中投递数，但不重复增加 `notify_hub_notifications_total`。路由标签使用 Gin 路由模板，避免原始 URL 造成高基数。

## 8. 持久化与部署

- SQLite 使用 WAL 模式，单实例部署。
- 迁移 `012_application_disable_key_usage.sql` 新增应用启停与发送密钥使用统计列，`013_idempotency_scope.sql` 将幂等唯一索引替换为按应用作用域复合唯一索引，`014_delivery_attempts.sql` 新增投递尝试表并回填既有投递为第 1 次尝试，`015_send_routes.sql` 新增 `send_routes`、`send_route_channels`、`send_keys.route_id`、`notifications.route_id`、`deliveries.skip_reason`，并将幂等唯一索引替换为按路由/应用/空作用域表达式隔离（兼容旧应用作用域）；`016_qq_bot_accounts.sql` 只新增 `qq_bot_accounts` 表保存共享 QQ 机器人账号与加密 `client_secret`；`017_route_delivery_mode.sql` 为 `send_routes`、`notifications` 增加 `delivery_mode`（历史默认 `broadcast`），为 `send_route_channels`、`deliveries` 增加 `position`（历史默认 0）。升级默认保留数据；旧发送密钥 `route_id` 为空，需创建路由并通过 `PATCH /send-keys/{id}` 补绑，不能把旧空 `allowed_channels` 自动转换为广播。升级到迁移 016 前必须停 notify-hub 并备份数据目录与 `NOTIFY_SECRET_KEY`；旧版本程序不感知任务路由、跳过状态、应用停用、作用域幂等、尝试记录和 QQ 机器人账号，完整回滚需同时恢复升级前数据备份。
- 生产只运行 GHCR 上发布的固定版本镜像；数据 bind mount 到宿主机目录，禁止命名卷。
- 容器以 UID/GID `10001` 非 root 运行，根文件系统只读，`/data` 可写，`/tmp` 使用 tmpfs。
- 容器加固：`cap_drop: ALL`、`no-new-privileges`、PID/内存/CPU 限制和日志轮转。

## 9. 已知取舍

- 同步发送和同步手动重试：请求等待所有渠道完成；未实现后台自动重试、异步队列或死信队列，失败渠道由管理员在通知详情中手动重试。
- IM 推送桥只发送纯文本（标题 + 正文最多 4000 个 UTF-16 字符），目标聊天和 IM 平台连接由上游 DSH `im-push-bridge` 插件维护，notify-hub 可按渠道配置携带可选 `alias`/`target`/`bot` 请求字段（`alias` 推荐，`target`/`bot` 覆盖别名的对应部分）；未配置时仅在上游唯一会话下自动选择，多会话返回 `409 chat-ambiguous`，未知别名返回 `404 alias-not-found`；超长文本不会截断，该渠道投递会失败。
- Bark 渠道支持服务地址、只写设备密钥、超时、通知分组 `group`（默认 `notify-hub`）和中断级别 `level`（默认 `active`，支持 `active`/`passive`/`timeSensitive`/`critical`），不暴露 Bark 的 `sound`/`icon`/点击跳转等其它高级参数；请求体只包含 `device_key`/`title`/`body`/`group`/`level`。
- 单进程内存限流，多副本需要外部共享限流。
- 渠道配置使用应用层加密落库，加密密钥必须与数据库分开保管；发送密钥通过任务路由支持应用内多任务共享渠道策略、多密钥和手动轮换/调整路由；管理员密钥不归属应用；应用与路由不可删除但可停用；`Idempotency-Key` 按路由作用域隔离（旧通知兼容应用作用域，管理员/会话为空作用域）；升级前旧密钥无路由绑定且不会自动迁移旧 `allowed_channels`，需管理员补绑；迁移 012-017 后旧版本程序不感知任务路由/投递模式、跳过状态、应用停用、作用域幂等和尝试记录，完整回滚需同时恢复升级前备份（详见运维文档）。
