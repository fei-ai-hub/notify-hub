# notify-hub 设计说明

## 1. 目标

notify-hub 是一个单进程通知网关：业务系统调用一个 HTTP API，把同一条通知并发投递到多个渠道，并保留可查询的发送记录。

非目标：多租户、跨实例队列、自动重试、可视化前端（当前均未实现）。

## 2. 组件

```text
cmd/notify-hub       启动、配置加载、信号处理、优雅停机
internal/config      环境变量解析与启动校验
internal/auth        Web 登录凭据（bcrypt）、首次改密与密码策略
internal/session     浏览器会话与 CSRF token（内存）
internal/httpapi     Gin 路由、鉴权、限流、请求体限制、指标中间件
internal/channel     Webhook / SMTP / 日志渠道、共享发信配置校验与 SSRF 策略
internal/service     应用与密钥归属、通知编排、发信配置解析、幂等、并发投递、保留清理
internal/store       SQLite 连接、迁移（含旧内联邮件渠道迁移、应用与 API 密钥）、查询、恢复与加密存储
internal/secure      AES-256-GCM 加密（渠道配置密钥）
internal/model       领域模型与状态枚举
internal/metrics     Prometheus 指标定义
web/                 内嵌 Web 管理台（HTML/CSS/JS，编译进二进制）
```

依赖方向：`httpapi -> service -> channel/store -> model`。`cmd` 只做组装。

## 3. 发送流程

1. 校验标题、内容、严重级别、metadata、必填的渠道列表（至少一个）和幂等键。
2. 如果带 `Idempotency-Key`，先查已有记录；内容指纹一致则直接返回，不一致返回 `409`。
3. 解析目标渠道：按显式 ID/名称查找并校验启用状态；发送密钥受各自的 `allowed_channels` 限制。`GET /send/channels` 复用同一白名单/启用过滤规则列出当前密钥可用渠道。
4. 解析邮件渠道的共享发信配置：邮件渠道只保存 `sender_id` 和收件人 `to`，投递前加载发信配置并合并为完整 SMTP 运行时配置，再生成脱敏投递快照。
5. 在一个事务中写入 `processing` 通知和 `pending` 投递记录；使用发送密钥创建的通知同时写入所属应用的 `application_id`，管理员密钥或 Web 会话创建的通知不归属应用。
6. 并发调用各渠道，受 `NOTIFY_MAX_CONCURRENT_DELIVERIES` 限制，整体受 `NOTIFY_DISPATCH_TIMEOUT` 限制。
7. 每个投递结果写回 `success` / `failed`，最后汇总通知状态：
   - 全部成功：`success`
   - 部分成功：`partial`
   - 全部失败：`failed`
8. 重新读取通知并返回最终结果。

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
        -> failed
```

进程异常退出后，下次启动的 `RecoverInterrupted` 会把遗留的 `processing` 通知收尾，未完成的 `pending` 投递标记为失败，不会自动重发。

## 5. 幂等

- 幂等键唯一，按标题、内容、严重级别、metadata 和目标渠道列表生成 SHA-256 指纹。
- 渠道顺序和重复项会先归一化，因此同一组目标换顺序仍可重放。
- 过期清理会删除对应幂等键；超期后用同一 key 重试会被视为新请求。

## 6. 安全边界

- Web 登录：管理员用户名密码登录，首次访问使用默认密码（`admin` / `notify-hub`）并强制修改；新密码 12-72 字节，bcrypt 哈希保存在 SQLite，环境变量仅作为初始/重置密码，修改后不会被普通重启覆盖。会话使用 HttpOnly + SameSite=Strict Cookie（HTTPS 下 Secure），非安全方法要求 `X-CSRF-Token`；未改密前的会话只能访问会话端点。
- API 鉴权：管理员 API 密钥和发送密钥都保存在数据库中，使用 SHA-256 摘要和恒定时间比较；管理员密钥默认关闭（初始无管理员密钥），需要时由管理员会话在管理台创建。两类密钥都只在创建响应中返回一次完整密钥，数据库只保存 SHA-256 摘要和非敏感提示；发送密钥支持按密钥配置允许渠道；删除或过期立即吊销，审计日志不记录完整密钥或摘要。
- 应用与密钥归属：`applications` 作为稳定调用方主体，一个应用可拥有多个发送密钥，发送密钥名称在应用内唯一、允许不同应用同名；发送密钥必须指定存在且有效的 `application_id`。通知记录保存 `application_id`，列表/详情返回通过关联查询得到的当前 `application_name`，并支持按 `application_id` 筛选；删除或过期单个密钥只影响鉴权，不删除通知，历史通知仍归属原应用。升级 010→011 时旧发送密钥自动迁移为同名同 ID 应用并保持可用，升级前旧通知没有应用归属。管理员密钥不归属应用；应用不提供删除；不提供自动轮换接口，轮换通过同应用新建密钥后切换并删除旧密钥完成；应用重命名即时影响历史通知展示，不保存名称快照。
- 限流：鉴权通过后按凭据使用令牌桶（管理员凭据共享一个桶，每个发送密钥独立一个桶）；鉴权失败按客户端 IP 单独计数。
- 请求体：`/api/v1` 限制 1 MiB，并拒绝未知 JSON 字段。
- 发送授权：`POST /notifications` 的 `channels` 必填且必须显式指定至少一个渠道，不会隐式广播；`GET /send/channels` 只返回当前密钥可投递的启用渠道（`id`/`name`/`type`，不含配置），发送密钥受各自的 `allowed_channels` 限制。
- 代理：只有配置 `NOTIFY_TRUSTED_PROXIES` 时才信任 `X-Forwarded-For`。
- SSRF：Webhook 默认只允许公网目标。配置 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 后，只允许列表中的主机、域名、IP 或 CIDR，并允许这些目标访问内网。未配置白名单时，DNS 解析和拨号阶段都会拒绝私网、CGNAT、回环、链路本地、文档/基准测试/保留和组播地址，拨号直接使用校验后的 IP，降低 DNS rebinding 风险。
- 渠道删除：删除渠道时在同一事务中删除所有包含该渠道投递记录的通知，并级联删除这些通知的全部投递记录；不涉及该渠道的通知保留，相关幂等键随通知记录释放。
- 渠道密钥：API 响应中隐藏发信配置密码和 Webhook 头值；数据库中的发信配置与渠道配置使用 AES-256-GCM 加密存储，密钥来自 `NOTIFY_SECRET_KEY` / `NOTIFY_SECRET_KEY_FILE`。旧版本遗留的明文渠道配置在启动时自动加密迁移，旧内联 SMTP 邮件渠道自动迁移为共享发信配置（相同 SMTP 配置去重），仍被渠道引用的发信配置禁止删除；启动时还会校验现有密文与当前密钥匹配。
- 迁移清理：SQLite 启用 `secure_delete`；首次加密迁移或清理标记缺失时执行 `VACUUM` 与 `PRAGMA wal_checkpoint(TRUNCATE)`，清除主库、空闲页和 WAL 中的旧明文残留，并在 `storage_meta` 记录一次性清理标记。

## 7. 指标与健康检查

- `/healthz`：进程存活，无需鉴权。
- `/readyz`：SQLite 可 ping，无需鉴权，Compose healthcheck 使用。
- `/metrics`：Prometheus 格式，需要管理员密钥或管理员会话，不经过业务限流。
- 指标前缀 `notify_hub_`，包括 HTTP 请求计数/延迟、通知结果、投递结果和进行中的投递数。路由标签使用 Gin 路由模板，避免原始 URL 造成高基数。

## 8. 持久化与部署

- SQLite 使用 WAL 模式，单实例部署。
- 生产只运行 GHCR 上发布的固定版本镜像；数据 bind mount 到宿主机目录，禁止命名卷。
- 容器以 UID/GID `10001` 非 root 运行，根文件系统只读，`/data` 可写，`/tmp` 使用 tmpfs。
- 容器加固：`cap_drop: ALL`、`no-new-privileges`、PID/内存/CPU 限制和日志轮转。

## 9. 已知取舍

- 同步发送，请求等待所有渠道完成；慢渠道会占用请求和并发槽位。
- 单进程内存限流，多副本需要外部共享限流。
- 不做自动重试，失败记录供人工或上游重试。
- 渠道配置使用应用层加密落库，加密密钥必须与数据库分开保管；发送密钥通过应用归属支持应用内多密钥和手动轮换；管理员密钥不归属应用；应用不可删除；`Idempotency-Key` 保持全局唯一；升级前和管理员/会话创建的通知不归属应用；旧版本程序可读取既有密钥并发送/删除，但新建密钥会因缺少 `application_id` 失败，完整回滚需同时恢复升级前备份（详见迁移 `011_applications.sql` 和运维文档）。
