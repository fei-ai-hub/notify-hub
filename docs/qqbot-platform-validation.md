# QQ 官方机器人平台 Go/No-Go 验证

> 日期：2026-12-31
> 结论：**Go（P0 + P1 扫码绑定/目标辅助）**；connector 随镜像分发许可已由用户/维护者确认，P1 已实现并通过自动化验证；真实手机扫码/目标捕获需在部署环境中按本章冒烟步骤复核。

## 验证环境

- Node.js：`22.24.0`（Docker 镜像固定为 `node:22.24.0-alpine3.24`）
- SDK：`@tencent-connect/qqbot-nodejs@1.1.0`（MIT，`node >= 20`）
- 连接方式：WebSocket Gateway，仅订阅 `GROUP_AND_C2C`（`1 << 25`）
- API / token 基础地址：SDK 1.1.0 实际默认值为 `https://api.sgroup.qq.com`（API/网关）和 `https://bots.qq.com`（token）；验证使用这些默认值（`baseUrl` / `tokenBaseUrl` 未覆盖）

## 验证结果

| 项目 | 结果 | 说明 |
| --- | --- | --- |
| WebSocket 连接 | 通过 | 完成 token 获取、HELLO、IDENTIFY、READY 并保持连接 |
| 单聊主动发送 | 通过 | `c2c` 目标、不带 `msg_id`，返回成功 |
| 群聊主动发送 | 通过 | `group` 目标、不带 `msg_id`；群主开启群机器人资料卡中的「机器人主动在群聊内发言」后成功 |
| 群聊主动发送前置权限 | 已确认 | 未开启该开关时平台拒绝群聊主动消息，需群主开启 |
| 目标 ID 获取 | 通过 | 群聊 `@机器人` 消息事件得到 `group_openid`；私聊消息事件得到 `user_openid`；不使用群成员 `member_openid` 作为单聊目标 |
| AppID 格式 | 已复核 | 本次机器人 AppID 为 10 位数字；校验仍按 1-64 位数字字符串实现 |
| 单条文本长度 | 已确认 | SDK 常量 `TEXT_CHUNK_LIMIT = 5000` 字符；超过限制按失败处理，不自动拆分/截断 |
| URL 白名单 | 需运维配置 | 本次为节省主动消息额度未发送含 URL 文本；平台要求正文中的 URL 在开放平台后台配置消息 URL 白名单，否则可能被拒绝 |

## 环境与地址映射

- 本次验证使用 SDK 1.1.0 默认地址：API/网关 `https://api.sgroup.qq.com`、token `https://bots.qq.com`。
- 未验证到独立的旧版沙箱域名；bot-bridge 默认使用上述地址，支持通过测试/部署环境覆盖 base URL；`sandbox` 仍作为显式配置字段传入并通过 `accountKey = account_id + ":" + sandbox` 隔离连接、令牌和目标 ID。
- 若 QQ 官方后续为沙箱提供独立 API/网关地址，仅需调整 bot-bridge adapter 的地址映射或环境配置并更新本文档。

## P1 connector 许可结论

- `@tencent-connect/qqbot-connector@1.2.0` 的 npm 许可标记为 `UNLICENSED`。
- 2026-12-31 用户/维护者确认已取得许可，允许将该依赖随 `bot-bridge` 镜像分发；因此按计划实施 P1：官方 connector 扫码绑定、最近目标 openid 捕获辅助、连接状态展示，同时保留手动填写 AppID/AppSecret 主路径。
- P1 自动化验证：Node 单元/集成测试使用假 connector 和 mock QQ 平台覆盖绑定会话、目标捕获与状态；Go 单元/HTTP 测试覆盖内存绑定会话、principal 隔离、二维码 SVG、目标/状态接口；浏览器 E2E 使用 `scripts/mock_qq_bot_bridge.py` 覆盖扫码、过期/冲突提示、取消清理与最近目标填写。
- 真实 QQ 平台扫码绑定与手机发消息捕获目标 ID 属于部署环境冒烟项；本仓库文档和测试不包含真实 AppID/AppSecret/openid。
- 手机 QQ 连接页流程：用户扫码选择机器人并点击「连接」后，页面会轮询机器人 `online_state=1`，否则一直显示「连接中....」；notify-hub 对通过 `bind_session_id` 保存的账号临时激活默认（`sandbox=false`）bot-bridge 连接 5 分钟以完成该流程（到期无渠道引用则断开）。部署后需实测：扫码 → 手机点击连接 → 电脑保存账号 → 机器人在数秒内上线且手机进入「已连接服务」。

## 安全记录

- 本文档不包含真实 AppID、AppSecret、access token、`group_openid` 或 `user_openid`。
- 验证使用临时目录中的一次性环境文件，验证完成后不提交且不保留凭据。
