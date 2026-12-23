# Release notes 模板

参考 `tickd` 的 Release 页面格式。发布前把占位内容替换为实际内容；首次发布使用初始提交到当前 tag 的 compare。格式要求见组织 [`release-conventions.md`](https://github.com/fei-ai-hub/ai-develop/blob/main/docs/release-conventions.md) 第 3 节。

stable tag push 触发的 `release` workflow 默认从上一个 Release/tag 到当前 tag 的 commit 自动生成基础稿（例如项目脚本 `scripts/generate_release_notes.py`）；已有 GitHub Release 不会被重跑覆盖。需要自定义稿时，应在 Release 尚未创建前通过 `workflow_dispatch --ref vX.Y.Z` 传入，首行必须为 `## <repo> vX.Y.Z`。

```markdown
## <repo> vX.Y.Z

### 新增

- 新功能、新 API、新配置项。

### 修复与安全加固

- Bug 修复、依赖升级、安全加固、行为变更。

### 工程与部署

- CI/CD、镜像、Compose、文档和运维变更。

### 提交记录（vX.Y.Z-1 → vX.Y.Z）

- `abc1234` feat: ...
- `def5678` fix: ...
- `0123abc` chore(release): vX.Y.Z

**完整对比**：https://github.com/fei-ai-hub/<repo>/compare/vX.Y.Z-1...vX.Y.Z

**镜像**：`ghcr.io/fei-ai-hub/<repo>:vX.Y.Z`
```

首次发布没有上一个 tag 时：

- 小节标题写 `### 提交记录（首次发布）`
- compare 使用初始提交到当前 tag：`https://github.com/fei-ai-hub/<repo>/compare/<initial-sha>...vX.Y.Z`

要求：

- Release 标题使用 `<repo> vX.Y.Z`，正文以同名二级标题开头。
- 提交记录必须包含上一个 Release/tag 到当前 tag 的全部 commit，使用 7 位短 SHA。
- 必须附完整 compare 链接和镜像地址。
- 预发布标记 prerelease，不更新 `latest`。
