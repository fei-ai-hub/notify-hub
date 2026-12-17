# Release notes 模板

参考 `tickd` 的 Release 页面格式，并遵循组织版本发布规约。发布前先确认已收到用户/维护者明确发布指令；纯文档、测试、CI 或没有行为变化的内部重构不发版。

把占位内容替换为实际内容；首次发布使用初始提交到当前 tag 的 compare。tag push 触发的 `release` workflow 默认用 `scripts/generate_release_notes.py` 按 conventional commit 自动生成基础稿；已有 GitHub Release 不会被覆盖。如需自定义稿，可在 Release 尚未创建时运行 `gh workflow run release.yml --ref vX.Y.Z -f release_notes="$(cat release-notes.md)"`，自定义稿首行必须为 `## notify-hub vX.Y.Z`。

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
- 按变更类型使用 `### 新增`、`### 修复与安全加固`、`### 工程与部署`；无内容的小节不写。
- 提交记录必须包含上一个 Release/tag 到当前 tag 的全部 commit，使用 7 位短 SHA 并以行内代码包裹。
- 必须附完整 compare 链接和镜像地址。
- 预发布使用 `vX.Y.Z-rc.N` 并标记 prerelease，不更新 `latest`，生产不部署预发布。
- 已发布 tag 不可移动、删除或重打；发布有误时发布下一个 PATCH 版本。
