# web

notify-hub 内置的零依赖单页管理台，由 Go 通过 `embed` 打包进二进制，无需 Node 构建步骤。

## 入口

服务启动后访问：

```text
http://127.0.0.1:8080/
```

使用用户名和密码登录：

- 默认账号：`admin`
- 默认密码：`notify-hub`
- 首次登录后强制修改密码，新密码至少 12 个字符
- 可通过 `NOTIFY_ADMIN_USERNAME`、`NOTIFY_ADMIN_PASSWORD` / `NOTIFY_ADMIN_PASSWORD_FILE` 配置用户名、初始密码或重置密码

登录使用服务端会话 Cookie（`notify_hub_session`，`HttpOnly`、`SameSite=Strict`，HTTPS 下带 `Secure`）；非 GET/HEAD/OPTIONS 请求自动携带 `X-CSRF-Token`。API Key 仍可用于程序化 API 客户端，但 Web 管理台不再保存或发送 API Key。

## 页面

- **发送通知**：标题、内容、严重级别、metadata、目标渠道、`Idempotency-Key`，提交后展示各渠道投递结果；必须至少勾选一个目标渠道。
- **通知记录**：按状态、严重级别和应用筛选和分页；列表展示所属应用（无归属显示 `—`），详情展示应用名称/ID、通知内容、metadata 与每个渠道的投递结果/错误/配置快照。
- **渠道管理**：分为「渠道」和「发信配置」两个二级标签。发信配置维护可复用 SMTP 发送端（账号、密码、发件人），密码回显为 `***`，保存时留空或回传 `***` 保留原值；邮件渠道选择共享发信配置并填写一个或多个收件人，多个收件目标可拆成多个独立邮件渠道；Webhook / 本地日志渠道及启停、删除操作保持在同一页面。被渠道引用的发信配置禁止删除。
- **应用**：新增或重命名业务应用，查看应用 ID、密钥数、创建/更新时间；应用创建后不可删除。点击应用行的「查看密钥（N）」展开/收起该应用的发送密钥列表，在应用下查看名称、密钥提示、允许渠道、有效期和创建时间，并通过「新建密钥」创建、在展开区删除密钥；创建时必须归属当前应用（同一应用内名称唯一），可勾选允许渠道并可选设置过期时间（留空永不过期），完整密钥只在创建后弹窗显示一次并提供复制。新建成功后自动展开所属应用；删除或过期后立即失效，历史通知仍归属该应用。发送密钥全部在应用下管理，不再提供独立页面或通过环境变量配置。
- **管理员密钥**：管理员 API 密钥默认关闭且不归属应用；仅在需要程序化管理时，由管理员在此页面新增或删除管理员密钥，同样支持可选过期时间并展示有效/已过期状态。完整密钥只在创建后弹窗显示一次并提供复制，服务端只保存 SHA-256 摘要。

管理台使用 hash 路由（`#/send`、`#/notifications`、`#/channels`、`#/applications`、`#/admin-keys`），因此不需要额外的 SPA fallback 路由；旧 `#/send-keys` 链接会自动跳转到 `#/applications`。登录后会展示强制修改密码页面，修改成功才进入管理台。

## 文件

```text
web/
├── embed.go       # Go embed 与静态文件 Handler（含 CSP、X-Frame-Options）
├── index.html     # 页面骨架
├── app.js         # 原生 JS 单页应用
├── styles.css     # 响应式样式
└── favicon.svg
```

## 安全与约束

- 静态资源无需登录即可加载，数据接口由服务端会话 Cookie（含 CSRF 校验）或 API Key 鉴权保护。
- 首次登录使用默认密码时必须先完成改密，改密前业务接口返回 `403 password_change_required`。
- 响应设置 `Content-Security-Policy: default-src 'self'`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`。
- 不使用内联脚本、内联事件处理器或外部 CDN；动态内容统一转义后渲染。
- 修改 API 字段或错误格式时同步更新 `web/app.js` 和 `docs/api.md`。
