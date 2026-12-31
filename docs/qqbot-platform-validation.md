# QQ 官方机器人平台 Go/No-Go 验证

> 日期：2026-12-31
> 结论：**Go（P0）**；P1 扫码绑定受 connector 许可约束，默认不实施。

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
- 当前没有允许随容器镜像分发的明确许可结论，因此 P1 扫码绑定默认不实施；仅交付手动填写 AppID/AppSecret 的 P0。若取得明确许可，再按计划 Task 11-12 实施。

## 安全记录

- 本文档不包含真实 AppID、AppSecret、access token、`group_openid` 或 `user_openid`。
- 验证使用临时目录中的一次性环境文件，验证完成后不提交且不保留凭据。
