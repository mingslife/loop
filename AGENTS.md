# AGENTS.md

本文件记录本仓库的协作约定。

## 行为边界

- 如果用户没有明确指示，不要替用户做决定，不要做超出用户要求以外的事情。
- 提交代码到本地（`git commit`）或推送代码到远端（`git push`），都需要用户明确指示才能执行。

## Commit Log 规范

提交信息使用 `type: 描述` 的形式，`type` 取下列值之一：

- **func**：function，小功能。**注意**：feat 改成 func 了，避免大家按 feature 这个大粒度来提交，期望是按小功能点分批提交，另外避免跟 feature 分支规范混淆。
- **fix**：bug 修复，包括编码过程中的逻辑修复，不特指线上 bug 修复。
- **refactor**：重构代码，非 bug 修复和性能优化，包括编码过程中的代码结构调整，不特指重构项目。
- **impr**：improvement，小的代码设计改进。
- **perf**：性能优化。
- **apm**：仅监控打点、异常日志处理相关。
- **chore**：无关紧要的改动，例如删除用不到的注释、调整日志内容等。
- **mod**：仅 `go.mod` / `go.sum` 依赖与版本变化。
- **conf**：仅配置变化，如 `.env`、`.yaml`、`.toml` 等配置文件。
- **docs**：仅文档变更。
- **style**：代码格式调整，如 import 清理、`gofmt` 格式化。
- **test**：单测和自动化 case 相关。
- **typo**：修复小的拼写错误。
- **wip**：work in progress，少用，用于开发中的不完整提交，新工程开始时偶尔使用。

## 分支管理规范

采用 **Git Flow**：

| 分支 | 用途 |
|---|---|
| `master` | 生产分支，只接受来自 `release/*` 与 `hotfix/*` 的合并，每个提交对应一个发布版本（打 tag）。 |
| `develop` | 集成分支，日常开发的目标分支，始终反映下一个版本的开发状态。 |
| `feature/*` | 功能分支，从 `develop` 拉出；完成后合并回 `develop`，随后删除。 |
| `release/*` | 发布分支，从 `develop` 拉出（如 `release/1.2.0`）；只做版本号、文档与缺陷修复，完成后同时合并到 `master` 与 `develop`。 |
| `hotfix/*` | 紧急修复分支，从 `master` 拉出；完成后同时合并到 `master` 与 `develop`。 |

要点：

- 不允许直接向 `master` 提交；`develop` 仅通过合并进入。
- 分支命名使用小写与连字符，语义清晰，如 `feature/tool-timeout`、`release/0.3.0`、`hotfix/tool-panic-recover`。
- 合并 `feature/*` 回 `develop` 前先同步 `develop` 最新提交，避免遗留冲突。
- 发布时在 `master` 上打语义化版本 tag（如 `v0.3.0`），并同步更新 `CHANGELOG`（如有）。
