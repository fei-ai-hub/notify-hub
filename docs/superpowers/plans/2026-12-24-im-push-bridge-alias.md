# IM 推送桥 alias 适配实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为 `im_push_bridge` 渠道增加可选 `alias` 字段并按上游新规范发送，同时将 Web 表单默认只展示 `alias`，把 `target`/`bot` 作为默认留空且折叠的高级覆盖项保留。

**Architecture:** `internal/channel/im_push_bridge.go` 复用路由字段校验扩展 `alias` 和发送 payload；`web/app.js` 增加 alias 输入、折叠的 target/bot 高级区及摘要；更新 API/浏览器测试和所有相关文档，不涉及数据库迁移。

**Tech Stack:** Go 1.27.5、原生 JS 管理台、Playwright 浏览器 E2E。

**Spec:** `docs/superpowers/specs/2026-12-24-im-push-bridge-alias-design.md`

## Global Constraints

- `alias`、`target`、`bot` 均可选；trim 后空值省略；非空最多 256 个 Unicode 字符且不允许控制字符。
- `alias` 为推荐字段；`target`/`bot` 保持兼容并作为高级覆盖项。
- 新渠道表单中 `target`/`bot` 默认留空且所在高级区域默认折叠；已有 target/bot 时编辑自动展开。
- `secret` 写-only脱敏/保留语义、数据库存储和 SSRF 策略不变；不自动发版。
- 同步修正上一轮遗留的 `AGENTS.md` 与 `web/README.md` 文档滞后。

## Review Focus

- `alias` 纯空白必须省略，不发送空字符串或带空白值；同时配置 alias/target/bot 时请求体按字段全部携带。
- Web 新渠道默认不填写 target/bot 且高级区折叠；旧渠道已有 target/bot 编辑时仍可见并保留。
- 清空 alias 并 PATCH 后配置键与摘要消失，省略/`***` secret 保持原密钥。
- 旧配置仅含 target/bot 或不含路由字段时行为与合并前一致。
- alias-not-found 与文档/摘要中的非空显示一致，空值不渲染 `alias=`/`target=`/`bot=`。

---

### Task 1: 后端 alias 配置与请求体

**Files:**
- Modify: `internal/channel/im_push_bridge.go`
- Modify: `internal/channel/im_push_bridge_test.go`

**Interfaces:**
- Consumes: `parseIMPushBridgeConfig`、`validateIMPushBridgeRouteField`、`IMPushBridgeSender.Send`
- Produces: `imPushBridgeConfig.Alias`（JSON `alias`）、`imPushBridgePayload.Alias`（JSON `alias,omitempty`）

- [ ] **Step 1: 写失败测试**

在 `internal/channel/im_push_bridge_test.go` 增加：

```go
func TestIMPushBridgeSendIncludesTrimmedAlias(t *testing.T) {
  // config target/bot 留空，alias: "  example-alias  "
  // 断言 payload["alias"] == "example-alias"、payload["text"] 正确、len(payload) == 2
}

func TestIMPushBridgeSendIncludesAliasWithTargetAndBot(t *testing.T) {
  // config alias: "example-alias", target: "example-target", bot: "example-bot"
  // 断言三个字段都原样发送，证明发送层不做优先级裁剪
}
```

并扩展 `TestIMPushBridgeTargetBotValidation`（或新增表测）：alias 空/纯空白合法、256 rune 合法、257 rune 报错包含 `alias must be at most 256 characters`、含 `\x00`/`\n` 报错包含 `alias must not contain control characters`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/channel -run 'TestIMPushBridge(SendIncludesTrimmedAlias|SendIncludesAliasWithTargetAndBot|TargetBotValidation)' -count=1`
Expected: 失败，当前配置/payload 没有 alias 字段。

- [ ] **Step 3: 实现最小改动**

- `imPushBridgeConfig` 增加 `Alias string \`json:"alias"\``，解析后 `strings.TrimSpace` 并调用现有 `validateIMPushBridgeRouteField("alias", cfg.Alias)`。
- `imPushBridgePayload` 增加 `Alias string \`json:"alias,omitempty"\``，`Send` 中填入 `cfg.Alias`。
- `target`/`bot` 现有字段与校验保持不变。

- [ ] **Step 4: 运行测试验证通过**

Run: `go test ./internal/channel -run IMPushBridge -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/channel/im_push_bridge.go internal/channel/im_push_bridge_test.go
git commit -m "feat: support alias for im push bridge"
```

### Task 2: HTTP API alias 持久化、清空与脱敏测试

**Files:**
- Modify: `internal/httpapi/api_test.go`（扩展 `TestChannelSecretsAreRedactedAndPreserved`）

**Interfaces:**
- Consumes: `POST/PATCH /api/v1/channels`、`api.st.GetChannel`
- Produces: alias 配置响应/数据库持久化/清空/secret 保留回归覆盖

- [ ] **Step 1: 更新测试断言**

在 IM 推送桥测试段：

- 创建 config 增加 `"alias": "example-alias"`，响应结构增加 `Alias string` 并断言等于 `example-alias`。
- PATCH 更新 `"alias": "example-alias-updated"`、保留或省略 secret 路径分开验证；断言响应/存储中 alias 更新、secret 正确。
- 再 PATCH 省略 `alias`，断言存储配置中 alias 键不存在（用 `map[string]json.RawMessage` 或等价方式判断键缺失，而不仅是空字符串），secret 仍保留原值。
- 现有 target/bot 创建/PATCH/清空断言继续保留。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestChannelSecretsAreRedactedAndPreserved -count=1`
Expected: 失败（alias 字段未在断言/实现中）。

- [ ] **Step 3: 如暴露合并缺陷仅修必要代码**

复用 `MergeRedactedConfig` 的整体替换与 secret 保留语义；仅在行为不符合断言时做最小修改，不改变其他渠道类型。

- [ ] **Step 4: 运行测试验证通过**

Run: `go test ./internal/httpapi -run TestChannelSecretsAreRedactedAndPreserved -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/httpapi/api_test.go
git commit -m "test: cover im push bridge alias persistence"
```

### Task 3: Web 表单、默认折叠高级覆盖与 E2E

**Files:**
- Modify: `web/app.js`
- Modify: `scripts/ui_test.mjs`

**Interfaces:**
- Consumes: `renderChannelConfigFields`、`readChannelConfig`、`summarizeChannelConfig`
- Produces: `#channel-im-push-alias`、折叠高级区内的 `#channel-im-push-target`/`#channel-im-push-bot`，摘要支持 `alias=` 优先

- [ ] **Step 1: 更新浏览器测试（先写失败断言）**

将 `scripts/ui_test.mjs` IM 推送桥段更新为：

- 新渠道创建：只填写 `#channel-im-push-alias` = `example-alias`，不填 target/bot；断言高级 `<details>` 属性无 `open`，target/bot 输入为空；响应 config 有 `alias == "example-alias"` 且无 target/bot；摘要包含 `alias=example-alias`、不包含 `target=`/`bot=`。
- 编辑：断言 alias 回显 `example-alias`；将 alias 改为 `example-alias-updated`；保存后断言响应 alias 更新、summary 显示 `alias=example-alias-updated`。
- 额外覆盖高级区：打开 `<details>` 填入 target/bot 并保存，断言响应/摘要包含对应字段；随后再次编辑清空 target/bot，断言键和摘要移除。并验证已有 target/bot 的渠道编辑时高级区带 `open`。

- [ ] **Step 2: 运行浏览器测试确认失败**

Run: `NOTIFY_UI_URL=... node scripts/ui_test.mjs`（使用临时数据库启动服务；无浏览器环境时至少 `node --check scripts/ui_test.mjs`）
Expected: 因缺少 alias/高级区控件失败。

- [ ] **Step 3: 实现 Web UI**

- 在 `im_push_bridge` 表单 URL 后增加 `#channel-im-push-alias` 可选输入（maxlength 256），提示在 DSH Plugins 的 `im-push-bridge` 配置别名，通常只填 alias。
- 用 `<details>`（默认无 `open`；仅当 `cfg.target || cfg.bot` 时添加 `open`）包裹现有 target/bot 两个可选输入，summary 文案为「高级覆盖：target / bot（通常无需填写）」。
- `readChannelConfig` trim 读取 alias/target/bot，非空才写入 config；保留 secret 逻辑。
- `summarizeChannelConfig` 顺序拼接 `alias=`、`target=`、`bot=`，全部非空才显示，并继续通过 `esc()` 渲染。

- [ ] **Step 4: 验证语法与浏览器 E2E**

Run: `node --check web/app.js`，并启动临时实例运行 `node scripts/ui_test.mjs`。
Expected: 语法检查通过，Browser E2E passed。

- [ ] **Step 5: 提交**

```bash
git add web/app.js scripts/ui_test.mjs
git commit -m "feat: use alias in im push bridge web form"
```

### Task 4: 文档对齐与全量验证

**Files:**
- Modify: `README.md`
- Modify: `AGENTS.md`
- Modify: `web/README.md`
- Modify: `docs/api.md`
- Modify: `docs/design.md`
- Modify: `docs/integration.md`
- Modify: `docs/operations.md`

**Interfaces:**
- Consumes: 已实现的 alias/target/bot 配置与发送行为
- Produces: 与上游新规范一致的用户/运维/项目文档

- [ ] **Step 1: 更新文档**

- `README.md`：im_push_bridge 示例以 `alias` 为主；说明 `alias` 推荐、`target`/`bot` 为可选覆盖，均 trim/256/禁控制字符，请求体按非空字段发送。
- `AGENTS.md`：更新 im_push_bridge 配置/请求体约定（alias 首选，target/bot 高级覆盖，默认不要求填写 target/bot）。
- `web/README.md`：渠道管理说明补充 alias 输入和折叠的 target/bot 高级覆盖。
- `docs/api.md`：config 形状加入 `alias`，PATCH 说明省略 alias 移除键；发送行为说明 alias 优先、target/bot 覆盖。
- `docs/design.md`、`docs/integration.md`、`docs/operations.md`：更新目标选择说明为 alias 优先/覆盖模型；运维排查增加上游 `404 alias-not-found` 的说明；删除 `target/bot 是唯一目标方式` 的旧描述。
- 修正 `AGENTS.md` 和 `web/README.md` 上一轮 stale 缺失字段。

- [ ] **Step 2: 校验输出与全量检查**

Run:
```bash
gofmt -w internal/channel/im_push_bridge.go internal/channel/im_push_bridge_test.go internal/httpapi/api_test.go
make check
make test-race
make scripts-test
node --check web/app.js
```
Expected: 全部通过；无 `alias-not-found`/旧 `target`/`bot` 描述遗漏。

- [ ] **Step 3: 提交**

```bash
git add README.md AGENTS.md web/README.md docs/api.md docs/design.md docs/integration.md docs/operations.md
git commit -m "docs: align im push bridge alias interface"
```
