# IM 推送桥 target/bot 可选配置设计

## 背景与目标

上游 `im-push-bridge` 的 `/send` 接口支持请求体中的可选字段 `target` 与 `bot`，用于在存在多个会话时指定目标聊天；不传时仅当上游恰好只有一个目标才能自动发送，多目标会返回 `409 chat-ambiguous`。

notify-hub 当前 `im_push_bridge` 渠道仅支持 `url`、`secret`、`timeout_seconds`，请求体仅发送 `{"text": ...}`，无法区分多个会话。

目标：

- `im_push_bridge` 渠道配置增加可选的 `target` 和 `bot`
- 发送请求在字段非空时携带 `target`/`bot`
- Web 管理台渠道表单支持填写这两个可选字段，配置摘要展示目标信息
- API、README、设计/集成文档与测试同步更新
- 现有未配置 `target`/`bot` 的渠道保持原有行为

## 非目标

- 不做从上游 `/chats` 动态拉取会话列表的下拉选择（后续可选增强）
- 不支持单个渠道配置多个 `target`；需要多目标时创建多个渠道
- 不改变上游插件、不自动发版或部署

## 方案

采用方案 A：表单填写可选文本框，后端原样校验并发送。

方案 B（新增后端代理调用 `/chats` 并在前端提供下拉列表）交互更好，但需要处理密钥写-only字段、白名单校验和新增接口，超出本次最小范围，暂不采用。

### 配置与校验

`im_push_bridge` 配置新增：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `target` | string | 否 | 上游 `targetId`，或 `botId/targetId` |
| `bot` | string | 否 | 上游 `botId`，用于同名 target 去歧义 |

- 字段值去除首尾空白后使用；空字符串视为未设置并从发送请求体省略。
- 非空值限制为最多 256 个 Unicode 字符，且不允许控制字符。
- 未知字段继续由现有严格 JSON 解码拒绝。
- 响应中 `target`/`bot` 原样返回；`secret` 继续脱敏为 `***`，更新时省略或回传 `***` 保留原密钥。
- UI 编辑时清除字段则不发送该字段，更新后配置中该键被移除。

### 发送行为

请求体结构：

```json
{
  "text": "标题\n正文",
  "target": "example-target",
  "bot": "example-alias"
}
```

- 只设置 `target`、只设置 `bot`、同时设置两者均合法，由上游按自身规则消歧。
- 均未设置时不包含这两个键，保持与当前 v0.10.0 相同请求体。
- 仍禁止重定向；上游 2xx 及 `confirmed`/`sent` 校验逻辑不变。

### Web UI

IM 推送桥渠道表单新增两个可选输入：

- `target`：placeholder `example-target 或 example-bot-id/example-target`，提示可从 DSH `/api/dsh-im-push/chats` 获取，留空时由上游在唯一会话下自动选择
- `bot`：placeholder `example-alias`，提示用于同名 target 去歧义

配置摘要格式示例：`<url> · target=example-target · bot=example-alias`，未设置时只显示 URL。

### 兼容性与文档

- 现有数据库渠道配置无需迁移；旧配置缺少两个字段视为未设置。
- 更新 README 的 IM 推送桥配置说明（修正上游现在按请求指定 target/bot 的描述）、`docs/api.md`、`docs/design.md` 及相关文档。
- 安全边界不变：继续使用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 白名单和 AES-256-GCM 加密存储；target/bot 非敏感字段不加密。

## 测试

- channel 单元测试：无 target/bot 时请求体只有 text；配置 target/bot 时请求体包含 trim 后的字段；target-only/bot-only；非法长度/控制字符校验失败。
- HTTP API 测试：创建和 PATCH `im_push_bridge` 渠道包含 target/bot，响应与存储值正确，secret 仍脱敏且省略时保留；清空 target/bot 生效。
- browser-e2e：创建渠道填写 target/bot，编辑时回显并可修改/清空，摘要包含目标信息。
- 运行 `make check`、`make scripts-test`、相关浏览器测试（如环境允许）并确认版本声明不变。
