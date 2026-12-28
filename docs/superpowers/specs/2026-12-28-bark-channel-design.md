# Bark 渠道接入设计

## 背景与目标

接入自建 [Bark](https://github.com/Finb/Bark) 推送服务，为 notify-hub 增加 `bark` 渠道类型。管理员在渠道配置中填写 Bark 服务地址和设备的 `device_key`，通知投递时由 notify-hub 调用 Bark 服务端 `POST /push` JSON 接口推送到 iOS 设备。

目标：

- 新增 `bark` 渠道类型与发送端；
- 首版只支持基础配置：`url`、`device_key`、`timeout_seconds`；
- 将 `device_key` 作为只写敏感字段处理，响应脱敏、存储加密、审计日志不泄露；
- 复用现有 outbound host 白名单策略，防止 SSRF；
- 同步更新管理台、API/设计/集成/运维文档、E2E 和单元测试；
- 不修改数据库结构，不自动发版或部署。

非目标：

- 不支持 Bark 高级参数（`group`、`level`、`sound`、`icon`、点按跳转 `url`、批量 `device_keys`、加密推送等）；
- 不支持一个渠道配置多个 `device_key`；
- 不代理或管理 Bark 服务端注册/设备管理。

## 方案选择

采用独立的 `bark` 渠道类型：

1. **独立 Bark 渠道（采用）**：配置结构固定、可做写-only 脱敏和 PATCH 保留，UI 可提供专用表单与摘要，后续扩展高级参数兼容。
2. 复用 Webhook 渠道自定义 JSON：当前 Webhook 只发送固定通知载荷，无法安全表达 Bark 的 `device_key`，会把密钥混入通用配置且无法做语义化校验，不采用。
3. 通用 HTTP 模板 sender：范围过大，且需要额外模板安全边界，不采用。

## 配置与校验

渠道类型：`bark`。

配置对象：

```json
{
  "url": "https://bark.example.com",
  "device_key": "example-device-key",
  "timeout_seconds": 10
}
```

| 字段 | 必填 | 规则 |
| --- | --- | --- |
| `url` | 是 | Bark 服务地址，去除首尾空白；仅允许 `http`/`https`；禁止 URL userinfo、query、fragment；路径只允许空、`/` 或 `/push`；发送时统一构造为 `<scheme>://<host>/push` |
| `device_key` | 是 | 去除首尾空白后非空，最多 256 个 Unicode 字符，禁止控制字符；作为只写敏感字段，不原样返回 |
| `timeout_seconds` | 否 | 整数，默认 `10`，范围 `1-120` |

校验错误前缀使用 `bark config:`；未知字段继续由严格 JSON 解码拒绝。

`device_key` 处理：

- 数据库整段渠道配置继续使用现有 `NOTIFY_SECRET_KEY` 加密存储；
- API 响应（渠道对象、渠道列表、投递快照）中 `device_key` 显示为 `***`；
- PATCH 配置省略 `device_key` 或回传 `***` 时保留旧值；无旧值时返回 `400`；
- 新值替换旧值；错误信息、审计日志、测试输出均不得包含完整 `device_key`；
- 若 Bark 错误响应体中出现 `device_key`，错误片段必须将其替换为 `***`。

## 发送行为

- 请求：`POST <normalized-url>/push`，`Content-Type: application/json; charset=utf-8`，`Accept: application/json`，`User-Agent: notify-hub`。
- JSON 请求体只包含：

```json
{
  "device_key": "<渠道配置中的设备密钥>",
  "title": "<通知标题>",
  "body": "<通知正文>"
}
```

不追加严重级别、metadata、通知 ID 或额外页脚；不传 `channels`/路由等平台字段。

- 响应判定：
  - HTTP 非 2xx：返回失败，读取最多 512 字节响应体并脱敏 `device_key` 作为错误信息；
  - HTTP 2xx：读取最多 4096 字节响应体；若 JSON 中存在数值 `code` 且不等于 `200`，视为失败；空响应或非 JSON 响应按 2xx 视为成功（兼容最小反向代理/自建实现）；
  - 禁止跟随重定向；
  - 超过 `timeout_seconds` 或网络错误视为失败。
- SSRF/出站策略：复用 `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 白名单和拨号阶段 IP 校验，与 Webhook/IM 推送桥一致；配置校验和发送前都检查目标主机。
- 投递快照使用统一 `RedactConfig`，因此 Bark 快照中 `device_key` 为 `***`；使用发送密钥调用 API 时仍按现有规则隐藏整个 `channel_config`。
- 不改变现有通知状态、路由、重试和幂等逻辑；Bark 投递失败按普通渠道失败处理，可由管理员手动重试。

## Web 管理台

- 渠道类型下拉新增 `Bark`。
- 新建/编辑 Bark 渠道表单：
  - 服务地址 `url`：占位 `https://bark.example.com`，必填；
  - 设备密钥 `device_key`：密码输入框，新建必填；编辑留空或回传 `***` 保留原值；
  - 超时秒数 `timeout_seconds`：默认 10，范围 1-120。
- 渠道列表摘要显示服务地址和 `device_key=***`，不显示明文密钥。
- 编辑时服务地址、超时回显；密钥不回显（留空保留）。

## 兼容性与文档

- 无需数据库迁移；旧渠道配置不受影响。
- 更新 `README.md`、`AGENTS.md`、`web/README.md`、`docs/api.md`、`docs/design.md`、`docs/integration.md`、`docs/operations.md`。
- 示例统一使用 `https://bark.example.com`、`example-device-key` 等占位值，不写入真实服务器域名或设备密钥。
- `NOTIFY_WEBHOOK_ALLOWED_HOSTS` 配置说明补充 Bark 同样受该白名单约束；使用自建公网 Bark 域名且已配置受限白名单时，需要将该域名加入白名单（具体环境值只写入部署机，不写入仓库文档）。

## 测试范围

- channel 单元测试：配置解析/校验、URL 归一化、写-only 合并/脱敏、成功请求体（只含 `device_key`/`title`/`body`）、非 2xx/非 200 code/重定向/错误脱敏、SSRF 白名单与私网拒绝。
- HTTP API 测试：创建/列表/获取 Bark 渠道响应脱敏、PATCH 保留密钥、清除/替换密钥、非法配置 400。
- Docker E2E：Mock Bark `/push` 接收真实请求，验证标题/正文/device_key、响应脱敏、PATCH 留空保留旧密钥。
- 浏览器 E2E：通过管理台创建/编辑 Bark 渠道并检查摘要不泄露密钥。
- 运行 `make check`、`make test-race`、`make test-e2e-build` 及相关浏览器测试；不修改版本号。
