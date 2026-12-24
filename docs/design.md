# notify-hub 设计说明

## 1. 目标

notify-hub 是一个单进程通知网关：业务系统调用一个 HTTP API，把同一条通知并发投递到多个渠道，并保留可查询的发送记录。

非目标：多租户、跨实例队列、后台自动重试与死信队列（当前仅提供管理员手动同步重试）、模板与订阅。

## 2. 组件

```text
cmd/notify-hub       启动、配置加载、信号处理、优雅停机
internal/config      环境变量解析与启动校验
internal/auth        Web 登录凭据（bcrypt）、首次改密与密码策略
internal/session     浏览器会话与 CSRF token（内存）
internal/httpapi     Gin 路由、鉴权、限流、请求体限制、指标中间件
internal/channel     Webhook / SMTP / IM 推送桥 / 日志渠道、共享发信配置校验与 SSRF 策略
internal/service     应用治理与密钥归属、通知编排、发信配置解析、按作用域幂等、并发投递、手动重试、保留清理
internal/store       SQLite 连接、迁移（含旧内联邮件渠道迁移、应用与 API 密钥、012-014 迁移）、查询、恢复与加密存储
internal/secure      AES-256-GCM 加密（渠道配置密钥）
internal/model       领域模型与状态枚举
internal/metrics     Prometheus 指标定义
web/                 内嵌 Web 管理台（HTML/CSS/JS，编译进二进制）
```

依赖方向：`httpapi -> service -> channel/store -> model`。`cmd` 只做组装。

## 3. 发送流程

1. 校验标题、内容、严重级别、metadata、必填的渠道列表（至少一个）和幂等键。
2. 如果带 `Idempotency-Key`，按应用作用域（发送密钥为所属应用，管理员/Web 会话为空作用域）查已有记录；内容指纹一致则直接返回，不一致返回 `409`。
3. 解析目标渠道：按显式 ID/名称查找并校验启用状态；发送密钥受各自的 `allowed_channels` 限制。`GET /send/channels` 复用同一白名单/启用过滤规则列出当前密钥可用渠道。
4. 解析邮件渠道的共享发信配置：邮件渠道只保存 `sender_id` 和收件人 `to`，投递前加载发信配置并合并为完整 SMTP 运行时配置，再生成脱敏投递快照。其他渠道（含 IM 推送桥）直接使用已保存的加密配置；IM 推送桥发送前再次校验共享出站白名单，并按纯文本 4000 字符上限构造请求，配置了 `alias`/`target`/`bot` 时随请求体发送目标路由（`alias` 推荐，`target`/`bot` 覆盖别名的对应部分）。
5. 在一个事务中写入 `processing` 通知和 `pending` 投递记录；使用发送密钥创建的通知同时写入所属应用的 `application_id`，管理员密钥或 Web 会话创建的通知不归属应用。应用停用时其发送密钥在鉴权阶段即返回 `401`，不进入发送流程。
6. 并发调用各渠道，受 `NOTIFY_MAX_CONCURRENT_DELIVERIES` 限制，整体受 `NOTIFY_DISPATCH_TIMEOUT` 限制。
7. 每个投递结果写回 `success` / `failed`，并在同一事务中向 `delivery_attempts` 追加一次尝试记录；最后汇总通知状态：
   - 全部成功：`success`
   - 部分成功：`partial`
   - 全部失败：`failed`
8. 重新读取通知（含 `deliveries` 与 `attempts`）并返回最终结果。

请求取消不会中断已经开始的落库；投递使用 `context.WithoutCancel` 加独立超时，避免客户端断开导致记录停在中间状态。

## 4. 状态机

通知：

```text
processing -> success
           -> partial
           -> failed
```

投递：

```text
pending -> success
        -> failed -> (管理员手动重试) -> success / failed
```

每次投递结果写入都会追加 `delivery_attempts` 记录（`attempt` 从 1 递增，含状态、错误与起止时间）。进程异常退出后，下次启动的 `RecoverInterrupted` 会把遗留的 `processing` 通知收尾，未完成的 `pending` 投递标记为失败并同步补记/更新失败尝试，不会自动重发。

## 5. 幂等

- 幂等键按 `(COALESCE(application_id, ''), idempotency_key)` 作用域唯一：发送密钥作用域为其所属应用，管理员密钥、Web 会话及升级前无归属通知为空作用域。不同应用可独立使用同一 key；同一作用域内行为保持重放或 `409 idempotency_conflict`。
- 指纹按标题、内容、严重级别、metadata 和目标渠道列表生成 SHA-256；渠道顺序和重复项会先归一化，因此同一组目标换顺序仍可重放。
- 过期清理、删除通知和删除渠道级联删除通知时都会释放对应作用域的幂等键；释放或超期后用同一 key 重试会被视为新请求。
- 两应用并发写入同一 key 时依赖复合唯一索引约束，冲突后按当前作用域重新读取已有通知。

## 5.1 通知检索、导出与删除

- `GET /notifications` 在状态、严重级别、`application_id` 之外支持 `from`/`to`（RFC 3339 闭区间）、`q`（标题/内容 ASCII 大小写不敏感子串，最长 100 字符）、`channel`（渠道 ID 或名称）与 `delivery_status`（`pending`/`success`/`failed`）。
- 所有筛选以 AND 组合，`channel` 与 `delivery_status` 同时提供时在同一个 `EXISTS` 子查询中校验同一条投递记录，避免跨投递记录误匹配。
- `GET /notifications/export` 仅管理员可用，复用全部筛选并忽略分页，`format=csv`（默认）或 `json`，返回 `Content-Disposition` 附件；CSV 使用固定列 `id,application_id,application_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,channels`；JSON 返回 `{"items":[...]}` 含投递与尝试。两种格式均不导出 `channel_config` 快照。导出通过 `StreamExportNotifications` 按 keyset 小批次读取通知，每批关闭行集后再加载该批投递/尝试并流式写出，不在内存中物化整个结果集，也避免并发导出时外层行集占用连接等待内层查询造成连接池死锁；CSV 对公式起始字符（`=`、`+`、`-`、`@`，含前导空白及制表符/回车开头）加单引号 `'` 前缀，JSON 保留原始文本。
- `DELETE /notifications/{id}` 与 `DELETE /channels/{id}` 均仅管理员可用，并与手动重试互斥串行：删除通知在通知 `processing` 或含 `pending` 投递时返回 `409 notification_processing`；删除渠道在任一关联通知仍 `processing` 或存在 `pending` 投递时返回 `409 notification_processing`，避免删除正在进行投递/重试的通知并提前释放幂等键。删除通知在同一事务中级联删除通知、投递与尝试并释放该作用域幂等键；删除渠道在通过检查后级联删除包含该渠道投递的所有通知及其全部投递/尝试并释放对应幂等键。

## 5.2 投递尝试与手动重试

- `delivery_attempts(delivery_id, attempt, status, error, started_at, finished_at)` 以外键级联到 `deliveries`；初始发送、服务端结果持久化重试、启动恢复和手动重试都会追加尝试记录。
- `POST /notifications/{id}/retry` 仅管理员可用，服务内互斥串行执行：重新读取通知，`processing` 或存在 `pending` 投递返回 `409 notification_processing`；无 `failed` 投递返回 `409 no_failed_deliveries`；不存在返回 `404`。
- 只重试 `failed` 投递，使用当前渠道配置与共享发信配置，保留原投递的渠道名称/类型/配置快照，`sent_at` 使用通知原创建时间；渠道已删除、禁用或发信配置不可用时记录失败尝试和明确错误。
- 重试结束按全部投递最新状态重新汇总通知状态并更新 `finished_at`，返回 `200` 和最新通知（含尝试）；重试失败仍返回 `200` 而非 `5xx`。并发重试不会重复追加尝试。
- `notify_hub_deliveries_total{type,status}` 与 `notify_hub_deliveries_in_flight` 计入手动重试；`notify_hub_notification_retries_total{status}` 记录重试完成后的通知状态；`notify_hub_notifications_total` 仅统计初次创建通知的最终状态，重试不重复增加。

## 6. 安全边界

- Web 登录：管理员用户名密码登录，首次访问使用默认密码（`admin` / `notify-hub`）并强制修改；新密码 12-72 字节，bcrypt 哈希保存在 SQLite，环境变量仅作为初始/重置密码，修改后不会被普通重启覆盖。会话使用 HttpOnly + SameSite=Strict Cookie（HTTPS 下 Secure），非安全方法要求 `X-CSRF-Token`；未改密前的会话只能访问会话端点。
- API 鉴权：管理员 API 密钥和发送密钥都保存在数据库中，使用 SHA-256 摘要和恒定时间比较；管理员密钥默认关闭（初始无管理员密钥），需要时由管理员会话在管理台创建。两类密钥都只在创建响应中返回一次完整密钥，数据库只保存 SHA-256 摘要和非敏感提示；发送密钥支持按密钥配置允许渠道；删除或过期立即吊销，审计日志不记录完整密钥或摘要。
- 应用治理与密钥归属：`applications` 作为稳定调用方主体并支持启用/停用（默认启用），一个应用可拥有多个发送密钥，发送密钥名称在应用内唯一、允许不同应用同名；发送密钥必须指定存在且启用的 `application_id`。停用应用的发送密钥鉴权统一返回 `401`，新建密钥返回 `400 invalid_request`，密钥/配置/历史保留，重新启用后未过期密钥恢复可用。发送密钥每次鉴权成功记录 `last_used_at` 与递增 `use_count`（失败仅告警）；管理台轮换预填原密钥允许渠道，不自动删除旧密钥，可在新密钥弹窗确认删除旧密钥。通知记录保存 `application_id`，列表/详情返回通过关联查询得到的当前 `application_name`，并支持按 `application_id` 筛选；删除、过期单个密钥或停用应用只影响鉴权，不删除通知，历史通知仍归属原应用。升级 010→011 时旧发送密钥自动迁移为同名同 ID 应用并保持可用，升级前旧通知没有应用归属。管理员密钥不归属应用；应用不提供删除；应用重命名即时影响历史通知展示，不保存名称快照。
- 限流：鉴权通过后按凭据使用令牌桶（管理员凭据共享一个桶，每个发送密钥独立一个桶）；鉴权失败按客户端 IP 单独计数。
- 请求体：`/api/v1` 限制 1 MiB，并拒绝未知 JSON 字段。
- 发送授权：`POST /notifications` 的 `channels` 必填且必须显式指定至少一个渠道，不会隐式广播；`GET /send/channels` 只返回当前密钥可投递的启用渠道（`id`/`name`/`type`，不含配置），发送密钥受各自的 `allowed_channels` 限制。
- 代理：只有配置 `NOTIFY_TRUSTED_PROXIES` 时才信任 `X-Forwarded-For`。
- SSRF：Webhook 与 IM 推送桥默认只允许公网目标。配置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 后，只允许列表中的主机、域名、IP 或 CIDR，并允许这些目标访问内网。未配置白名单时，DNS 解析和拨号阶段都会拒绝私网、CGNAT、回环、链路本地、文档/基准测试/保留和组播地址，拨号直接使用校验后的 IP，降低 DNS rebinding 风险。IM 推送桥禁止重定向，避免 `x-push-secret` 被转发；发送错误只记录最多 512 字节响应片段并脱敏其中可能出现的密钥。
- 渠道删除：与手动重试互斥串行；任一关联通知处于 `processing` 或存在 `pending` 投递时拒绝删除（`409 notification_processing`）。通过检查后在同一事务中删除所有包含该渠道投递记录的通知，并级联删除这些通知的全部投递/尝试记录；不涉及该渠道的通知保留，相关幂等键随通知记录释放。
- 渠道密钥：API 响应中隐藏发信配置密码、Webhook 头值和 IM 推送桥 `secret`；数据库中的发信配置与渠道配置使用 AES-256-GCM 加密存储，密钥来自 `NOTIFY_SECRET_KEY` / `NOTIFY_SECRET_KEY_FILE`。旧版本遗留的明文渠道配置在启动时自动加密迁移，旧内联 SMTP 邮件渠道自动迁移为共享发信配置（相同 SMTP 配置去重），仍被渠道引用的发信配置禁止删除；启动时还会校验现有密文与当前密钥匹配。通知导出（CSV/JSON）不包含 `channel_config` 快照，尝试记录也不包含密钥或配置密文。
- 迁移清理：SQLite 启用 `secure_delete`；首次加密迁移或清理标记缺失时执行 `VACUUM` 与 `PRAGMA wal_checkpoint(TRUNCATE)`，清除主库、空闲页和 WAL 中的旧明文残留，并在 `storage_meta` 记录一次性清理标记。

## 7. 指标与健康检查

- `/healthz`：进程存活，无需鉴权。
- `/readyz`：SQLite 可 ping，无需鉴权，Compose healthcheck 使用。
- `/metrics`：Prometheus 格式，需要管理员密钥或管理员会话，不经过业务限流。
- 指标前缀 `notify_hub_`，包括 HTTP 请求计数/延迟、通知结果、投递结果、进行中的投递数、手动重试结果（`notify_hub_notification_retries_total{status}`）。手动重试计入投递次数/进行中投递数，但不重复增加 `notify_hub_notifications_total`。路由标签使用 Gin 路由模板，避免原始 URL 造成高基数。

## 8. 持久化与部署

- SQLite 使用 WAL 模式，单实例部署。
- 迁移 `012_application_disable_key_usage.sql` 新增应用启停与发送密钥使用统计列，`013_idempotency_scope.sql` 将幂等唯一索引替换为按应用作用域复合唯一索引，`014_delivery_attempts.sql` 新增投递尝试表并回填既有投递为第 1 次尝试；升级默认保留数据。旧版本程序不感知应用停用、作用域幂等和尝试记录，回滚到旧版本可能绕过应用停用或写入不完整尝试，完整回滚需同时恢复升级前数据备份。
- 生产只运行 GHCR 上发布的固定版本镜像；数据 bind mount 到宿主机目录，禁止命名卷。
- 容器以 UID/GID `10001` 非 root 运行，根文件系统只读，`/data` 可写，`/tmp` 使用 tmpfs。
- 容器加固：`cap_drop: ALL`、`no-new-privileges`、PID/内存/CPU 限制和日志轮转。

## 9. 已知取舍

- 同步发送和同步手动重试：请求等待所有渠道完成；未实现后台自动重试、异步队列或死信队列，失败渠道由管理员在通知详情中手动重试。
- IM 推送桥只发送纯文本（标题 + 正文最多 4000 个 UTF-16 字符），目标聊天和 IM 平台连接由上游 DSH `im-push-bridge` 插件维护，notify-hub 可按渠道配置携带可选 `alias`/`target`/`bot` 请求字段（`alias` 推荐，`target`/`bot` 覆盖别名的对应部分）；未配置时仅在上游唯一会话下自动选择，多会话返回 `409 chat-ambiguous`，未知别名返回 `404 alias-not-found`；超长文本不会截断，该渠道投递会失败。
- 单进程内存限流，多副本需要外部共享限流。
- 渠道配置使用应用层加密落库，加密密钥必须与数据库分开保管；发送密钥通过应用归属支持应用内多密钥和手动轮换；管理员密钥不归属应用；应用不可删除但可停用；`Idempotency-Key` 按应用作用域隔离（管理员/会话为空作用域）；升级前和管理员/会话创建的通知不归属应用；旧版本程序可读取既有密钥并发送/删除，但新建密钥会因缺少 `application_id` 失败，迁移 012-014 后旧版本也不感知应用停用、作用域幂等和尝试记录，完整回滚需同时恢复升级前备份（详见运维文档）。
