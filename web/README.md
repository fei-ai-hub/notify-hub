# web

notify-hub 内置的零依赖单页管理台，由 Go 通过 `embed` 打包进二进制，无需 Node 构建步骤。

## 入口

服务启动后访问：

```text
http://127.0.0.1:8080/
```

使用 API Key 登录：

- 管理员密钥：可发送通知、查看通知记录和详情、管理渠道。
- 发送密钥：仅可发送通知；可用渠道由服务端配置决定。

API Key 只保存在浏览器 `sessionStorage` 中，关闭标签页即清除；请求通过 `X-API-Key` 头发送，不写入 URL 或 Cookie。

## 页面

- **发送通知**：标题、内容、严重级别、metadata、目标渠道、`Idempotency-Key`，提交后展示各渠道投递结果。
- **通知记录**：按状态、严重级别筛选和分页；查看通知内容、metadata 与每个渠道的投递结果/错误/配置快照。
- **渠道管理**：创建、编辑、启用/禁用、删除 Webhook / SMTP 邮件 / 本地日志渠道；敏感字段回显为 `***`，保存时保留原值。

管理台使用 hash 路由（`#/send`、`#/notifications`、`#/channels`），因此不需要额外的 SPA fallback 路由。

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

- 静态资源无需 API Key 即可加载，数据接口仍由 `/api/v1` 鉴权保护。
- 响应设置 `Content-Security-Policy: default-src 'self'`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`。
- 不使用内联脚本、内联事件处理器或外部 CDN；动态内容统一转义后渲染。
- 修改 API 字段或错误格式时同步更新 `web/app.js` 和 `docs/api.md`。
