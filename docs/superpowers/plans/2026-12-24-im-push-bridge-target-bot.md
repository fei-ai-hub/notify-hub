# IM 推送桥 target/bot 配置实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为 `im_push_bridge` 渠道增加可选 `target` / `bot` 配置，发送时按需携带，并在 Web 管理台支持填写、编辑和摘要展示。

**Architecture:** `internal/channel/im_push_bridge.go` 扩展配置解析校验与请求体；Web `web/app.js` 增加表单字段、读取逻辑与摘要；HTTP/浏览器/单元测试与文档同步更新，不涉及数据库迁移。

**Tech Stack:** Go 1.27.5、原生 JS 管理台、Playwright 浏览器 E2E。

**Spec:** `docs/superpowers/specs/2026-12-24-im-push-bridge-target-bot-design.md`

## Global Constraints

- `target` 和 `bot` 均可选，去除首尾空白后为空视为未设置并从请求体省略。
- 非空值最多 256 个 Unicode 字符，不允许控制字符；未知配置字段仍被拒绝。
- 不改变 `secret` 写-only脱敏/保留语义；不修改数据库迁移。
- 不自动发版、不部署生产；新增 Web 字段后同步 `scripts/ui_test.mjs`。
- 文档中不再保留过时的 `chatKey` / `match` 目标配置描述。

## Review Focus

- `target` / `bot` 为纯空白时必须省略，不能发送空字符串或带空白值。
- 清空已有 `target` / `bot` 并 PATCH 后配置键和渠道摘要应消失，同时省略或回传 `***` 的 secret 继续保留。
- 配置超过 256 字符或含控制字符时 API/渠道校验返回 400 且不发起上游请求。
- 旧配置不含 `target` / `bot` 时请求体仍只有 `text`，行为与 v0.10.0 一致。
- 渠道摘要中的 `target` / `bot` 只显示已保存值，不把空值显示为 `target=` / `bot=`。

---

### Task 1: 后端配置字段与发送请求体

**Files:**
- Modify: `internal/channel/im_push_bridge.go`
- Test: `internal/channel/im_push_bridge_test.go`

**Interfaces:**
- Consumes: 现有 `parseIMPushBridgeConfig`、`IMPushBridgeSender.Send`
- Produces: `imPushBridgeConfig` 增加 `Target string`、`Bot string`；`imPushBridgePayload` 增加 `Target string \`json:"target,omitempty"\``、`Bot string \`json:"bot,omitempty"\``；常量 `maxIMPushBridgeTargetChars = 256`；辅助函数 `validateIMPushBridgeRouteField(field, value string) error`

- [ ] **Step 1: 写失败测试**

在 `internal/channel/im_push_bridge_test.go` 增加：

```go
func TestIMPushBridgeSendIncludesTrimmedTargetAndBot(t *testing.T) {
	// httptest server 捕获 payload；config 写 target: "  example-bot/example-target  "、bot: " example-alias "
	// 断言 payload["target"] == "example-bot/example-target"、payload["bot"] == "example-alias"、payload["text"] 正确
}

func TestIMPushBridgeSendOmitsBlankTargetAndBot(t *testing.T) {
	// config 写 target: "   "、bot: " "，断言 payload == {"text": ...} 且 len(payload) == 1
}

func TestIMPushBridgeTargetBotValidation(t *testing.T) {
	// 表驱动：target 256 runes 合法；target 257 runes 报错包含 "target must be at most 256 characters"；
	// bot 257 runes 报错；target 含 "\n" 报错包含 "target must not contain control characters"；
	// bot 含 "\x00" 报错；仅 target、仅 bot 均合法
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/channel -run 'TestIMPushBridge(SendIncludes|SendOmits|TargetBotValidation)'`
Expected: 编译或断言失败，当前没有 target/bot 字段。

- [ ] **Step 3: 实现最小改动**

- 在 `im_push_bridge.go` 导入 `unicode`、`unicode/utf8`，新增常量 `maxIMPushBridgeTargetChars = 256`。
- 配置结构增加 `Target` / `Bot`；解析时先 `strings.TrimSpace`，再校验长度（`utf8.RuneCountInString`）和控制字符（`strings.IndexFunc(value, unicode.IsControl) >= 0`），错误前缀保持 `im_push_bridge config:`。
- payload 结构增加 omitempty 字段；`Send` 中构造 payload 时填入配置值。

- [ ] **Step 4: 运行测试验证通过**

Run: `go test ./internal/channel -run IMPushBridge -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/channel/im_push_bridge.go internal/channel/im_push_bridge_test.go
git commit -m "feat: support target/bot for im push bridge"
```

### Task 2: HTTP API 创建/更新与脱敏持久化测试

**Files:**
- Test: `internal/httpapi/api_test.go`（扩展现有 `TestChannelSecretsAreRedactedAndPreserved`）

**Interfaces:**
- Consumes: `POST /api/v1/channels`、`PATCH /api/v1/channels/{id}`、`api.st.GetChannel`
- Produces: 对响应与数据库中 `target` / `bot` 行为的回归覆盖（生产代码复用 Task 1 解析及现有 `MergeRedactedConfig`）

- [ ] **Step 1: 扩展失败断言**

在 `TestChannelSecretsAreRedactedAndPreserved` 的 IM push bridge 段：

- 创建 config 带 `"target": "example-bot/example-target-old"`、`"bot": "example-alias"`；断言响应/config 字段等于输入且 `secret == "***"`。
- PATCH config 带 `"target": "example-target-new"`、不传 `bot`、`secret: "***"`、`timeout_seconds: 8`；断言 `storedBridgeConfig.Secret` 仍为原 `bridgeSecret`、`Target == "example-target-new"`、`Bot == ""`（键被清空）且响应中 secret 仍为 `***`。
- PATCH 不带 `secret` 且传 `"target": "example-target-next"`；断言原 secret 仍保留、target 更新。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestChannelSecretsAreRedactedAndPreserved -count=1`
Expected: FAIL（响应/存储中 target/bot 缺失或清空断言失败）。

- [ ] **Step 3: 如测试暴露合并缺陷再修 `MergeRedactedConfig`**

仅当 PATCH 后 target/bot 行为与断言不符时调整 `internal/channel/redact.go`；保持现有 secret/header 合并语义不变，不新增字段特判。

- [ ] **Step 4: 运行测试验证通过**

Run: `go test ./internal/httpapi -run TestChannelSecretsAreRedactedAndPreserved -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/httpapi/api_test.go internal/channel/redact.go
git commit -m "test: cover im push bridge target/bot persistence"
```

### Task 3: Web 表单、摘要与浏览器 E2E

**Files:**
- Modify: `web/app.js`
- Test: `scripts/ui_test.mjs`

**Interfaces:**
- Consumes: 现有 `renderChannelConfigFields`、`readChannelConfig`、`summarizeChannelConfig`
- Produces: `#channel-im-push-target`、`#channel-im-push-bot` 可选输入；提交 config 在非空时写入 `target`/`bot`，摘要显示 `target=` / `bot=`

- [ ] **Step 1: 更新浏览器测试的失败断言**

在 `scripts/ui_test.mjs` 的 IM 推送桥段：

- 创建时填写 target `example-bot/example-target`、bot `example-alias`；断言响应 `config.target`、`config.bot` 和摘要包含 `target=example-bot/example-target`、`bot=example-alias`。
- 编辑时断言两个输入回显原有值；把 target 改为 `example-target-new`、清空 bot、timeout 改 9；断言 PATCH 响应 `target == "example-target-new"`、`bot === undefined`、secret 仍为 `***`，且摘要显示 `target=example-target-new`、不包含 `bot=`。

- [ ] **Step 2: 运行浏览器测试确认失败**

Run: 若本地有 e2e 镜像则 `make test-e2e`；否则先执行 `node --check web/app.js` 并记录当前无浏览器环境限制。
Expected: 表单字段不存在导致浏览器断言失败（或语法检查通过后待后续 CI）。

- [ ] **Step 3: 实现 Web 表单与摘要**

- 在 `renderChannelConfigFields` 的 `im_push_bridge` 分支新增 target/bot 可选文本框（`maxlength="256"`），提示可从 DSH `/api/dsh-im-push/chats` 获取、留空单会话自动选择。
- `readChannelConfig` 读取并 trim 两个字段，仅在非空时写入 config；保留现有 secret 留空保留逻辑。
- `summarizeChannelConfig` 的 `im_push_bridge` 分支拼接非空 `target=` / `bot=`。
- 所有输出继续使用 `esc()`。

- [ ] **Step 4: 验证语法与测试**

Run: `node --check web/app.js`；在可用环境运行 `make test-e2e`。
Expected: 语法检查通过，E2E 断言通过。

- [ ] **Step 5: 提交**

```bash
git add web/app.js scripts/ui_test.mjs
git commit -m "feat: configure im push bridge target/bot in web ui"
```

### Task 4: 文档更新与全量验证

**Files:**
- Modify: `README.md`
- Modify: `docs/api.md`
- Modify: `docs/design.md`
- Modify: `docs/integration.md`
- Modify: `docs/operations.md`

**Interfaces:**
- Consumes: 已实现的 config 字段与请求体行为
- Produces: 与实现一致的配置字段、示例和上游行为说明

- [ ] **Step 1: 更新文档**

- `README.md`：IM 推送桥示例增加可选 `target`/`bot` 字段说明；修正上游“通过插件配置 `chatKey`/`match` 确定目标”的过时描述，说明 target/bot 请求字段与多会话歧义返回 409。
- `docs/api.md`：渠道 config 说明加入 `target`/`bot` 可选字段、值范围及空值省略行为。
- `docs/design.md`：更新 IM 推送桥发送行为描述为按配置携带可选 `target`/`bot`。
- `docs/integration.md`、`docs/operations.md`：更新目标聊天/上游配置说明，删除过时的 `chatKey`/`match` 描述。

- [ ] **Step 2: 格式化与全量检查**

Run: `gofmt -w internal/channel/im_push_bridge.go internal/channel/im_push_bridge_test.go internal/httpapi/api_test.go`（仅涉及改动文件）及 `make check`
Expected: 全部通过；`make scripts-test`、`node --check web/app.js` 通过。

- [ ] **Step 3: 提交**

```bash
git add README.md docs/api.md docs/design.md docs/integration.md docs/operations.md
git commit -m "docs: document im push bridge target/bot configuration"
```
