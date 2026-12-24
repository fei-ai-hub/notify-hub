# IM 推送桥 alias 配置设计

## 背景与目标

上游 `feilewu/useful-tools` 的 `im-push-bridge` 新接口（提交 `c211245`）将 `alias` 作为推荐发送字段：

- 插件配置维护 `aliases`（`name`/`bot`/`target`）
- `POST /send` 支持 `{"text":"...","alias":"example-alias"}`
- `target` / `bot` 仍保留为可选覆盖项；未提供时从 `alias` 补齐
- `GET /chats` 返回 `aliases`

notify-hub 当前仅发送可选 `target` / `bot`，未支持新的推荐字段 `alias`。

目标：

- `im_push_bridge` 渠道配置新增可选 `alias`
- 发送请求体在字段非空时携带 `alias`，并继续兼容携带 `target` / `bot`
- Web 表单默认只展示并填写 `alias`；`target` / `bot` 放入默认折叠的「高级覆盖」区域，新渠道默认留空
- 保持旧配置兼容（已有 `target` / `bot` 渠道无需迁移）
- 同步更新测试与全部相关文档（包括上一轮遗留的 `AGENTS.md`、`web/README.md`）

## 非目标

- 不实现从上游 `/chats` 拉取 `aliases` 的动态下拉
- 不删除 `target` / `bot` 配置或发送能力
- 不修改数据库迁移、不自动发版

## 方案

在现有配置结构上增加 `alias` 可选字段，`target` / `bot` 保留为高级覆盖项：

```json
{
  "url": "https://bridge.example.com/api/dsh-im-push/send",
  "secret": "at-least-16-characters",
  "timeout_seconds": 10,
  "alias": "example-alias"
}
```

- `alias`、`target`、`bot` 均先去除首尾空白，空值视为未设置并从请求体省略。
- 非空值最多 256 个 Unicode 字符，不允许控制字符；未知字段继续由严格 JSON 解码拒绝。
- 请求体按非空配置字段组装：
  ```json
  {
    "text": "标题\n正文",
    "alias": "example-alias",
    "target": "可选覆盖",
    "bot": "可选覆盖"
  }
  ```
- 上游按自身规则优先使用请求中的 `target`/`bot`，缺失部分由 `alias` 补齐；`alias` 不存在返回 `404 alias-not-found`，notify-hub 继续将上游非 2xx 作为该渠道投递失败并记录脱敏错误片段。
- `secret` 继续写-only脱敏；配置与快照存储机制不变。

### Web UI

`im_push_bridge` 渠道表单在 URL 下增加：

- `目标别名 alias（推荐，可选）` 文本框：placeholder `example-alias`，提示在 DSH Plugins 的 `im-push-bridge` 中配置别名，通常只填此项即可

其下使用默认折叠的 `<details>`「高级覆盖：target / bot（通常无需填写）」：

- 新渠道 `target` / `bot` 默认留空且折叠，不要求用户填写
- 编辑已有 `target` / `bot` 的渠道时自动展开，避免隐藏已有配置
- 摘要按 `url · alias=... · target=... · bot=...` 顺序仅显示非空已保存值

### 校验与兼容

- 校验规则复用现有路由字段校验（trim、256 Unicode 字符、禁止控制字符）。
- 旧配置缺少 `alias` 时视为未设置，按原逻辑发送 `target`/`bot` 或依赖上游唯一会话。
- 省略 `alias` 的 PATCH 按现有整体替换语义移除该键；`secret` 省略或 `***` 仍保留旧密钥。

## 测试与文档

- channel 测试：`alias` trim、空白省略、与 `target`/`bot` 同时发送、256 字符/控制字符校验；现有 `target`/`bot` 测试保持通过。
- HTTP API 测试：创建/PATCH 包含 `alias`、清空 `alias`、secret 保留且脱敏。
- browser-e2e：新建渠道默认折叠高级字段且 `target`/`bot` 为空；填写 `alias` 创建、摘要显示 `alias=`、编辑回显和修改 `alias`；清空/移除不显示空值字段。
- 文档：README、AGENTS.md、web/README.md、docs/api.md、docs/design.md、docs/integration.md、docs/operations.md 全部对齐新 `alias` 优先、`target`/`bot` 覆盖模型；增加 `alias-not-found` 排查说明。
