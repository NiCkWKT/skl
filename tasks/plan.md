# Implementation Plan: skl

Source idea: [docs/ideas/skl.md](../docs/ideas/skl.md)

## Overview

构建一个用 Go（1.27+）+ Cobra + Bubble Tea 编写的单二进制 CLI 工具 `skl`，把分散在多个 Coding Agent 目录中的 Skill 统一归档到一个可 Git 同步的本地 Vault 中，并通过声明式 `manifest.toml` 与一跳绝对路径软链按 Agent 或按项目干净挂载。

## Schema Design

### 1. `~/.config/skl/config.toml`（本机指针与 Target 路径映射）

本机私有，不入 Vault Git 仓库。支持 `~` 自动展开。

```toml
version = 1
vault_path = "~/skill-vault"

[targets]
agents = "~/.agents/skills"
claude = "~/.claude/skills"
pi     = "~/.pi/agent/skills"
codex  = "~/.codex/skills"
gemini = "~/.gemini/skills"
```

字段约束：
- `version`: 整数，当前固定为 `1`。
- `vault_path`: 字符串，必填；加载时展开 `~` 并规范化为绝对路径。
- `targets`: `map[string]string`，key 为逻辑 target 名（小写字母/数字/连字符），value 为该 Agent 的 skills 目录路径。
- 跨机器跳过规则：执行 `sync` 时，检查 `filepath.Dir(targetPath)`（例如 `~/.pi/agent`、`~/.claude`）是否存在；存在则确保 `targetPath` 目录存在并同步，不存在则跳过并打印提示。

### 2. `<vault>/manifest.toml`（Git 同步的声明式挂载清单）

位于 Vault 根目录，随 Vault 一起 Git 版本控制。

```toml
version = 1

[targets.agents]
skills = [
  "ponytail/ponytail",
]

[targets.claude]
skills = [
  "addyosmani/plan",
  "addyosmani/spec",
  "sourceA/review",
  "sourceB/review",
]

[targets.claude.aliases]
"sourceB/review" = "sourceB-review"
```

字段约束：
- `version`: 整数，当前固定为 `1`。
- `targets.<name>.skills`: 字符串数组，每项为严格两层的 `<source>/<skill>` 逻辑引用。
- `targets.<name>.aliases`: 可选 `map[string]string`，仅在需要重命名目标软链（如同名冲突）时出现；key 为 `<source>/<skill>`，value 为目标目录中的软链文件名（不得包含 `/` 或 `..`）。
- 确定性序列化：写入时按 target 名字典序、每个 target 内 `skills` 字典序排列，空 `aliases` 省略，保证 `git diff` 干净。
- 冲突校验：同一 target 下，所有 skill 解析后的最终软链名（有 alias 取 alias，否则取 `<skill>`）必须唯一，否则返回明确错误。

## Architecture Decisions

- **扁平领域包布局（遵循 Idiomatic Go）**：不建 `internal/`，不建分层目录（`service/`、`repository/`、`utils/`）。根包 `main` 负责 CLI 入口与各子命令组装，顶层领域包各自拥有单一职责且不横向互导：
  ```text
  skl/
  ├── main.go              # Cobra root 命令与子命令注册
  ├── cmd_init.go          # skl init
  ├── cmd_sync.go          # skl sync
  ├── cmd_tidy.go          # skl tidy
  ├── cmd_pick.go          # skl pick [--target] [--local]
  ├── config/              # config.toml 读写、默认 Agent 预设、路径展开
  ├── manifest/            # manifest.toml 读写、确定性排序、冲突校验
  ├── vault/               # Vault 领域对象：两层 Skill 发现、.skill-lock.json 解析、实体迁移
  ├── linker/              # 软链对账（reconcile）、二跳拉平（flatten）、.git/info/exclude 维护
  └── tui/                 # Bubble Tea 交互式选择器（target 选择、分组树、搜索、冲突改名）
  ```
- **依赖选型（最小化）**：
  - CLI：`github.com/spf13/cobra`
  - TOML：`github.com/BurntSushi/toml`
  - TUI：`github.com/charmbracelet/bubbletea` + `github.com/charmbracelet/lipgloss`
  - 测试比对：`github.com/google/go-cmp/cmp`（其余全部用 Go 标准库 `slices`/`maps`/`cmp`/`errors.Join`）
- **测试策略**：由于核心逻辑高度依赖真实 POSIX symlink（`os.Lstat`、`os.Readlink`、悬空断链检测），统一使用 `t.TempDir()` 在真实临时目录运行表驱动单元测试与集成测试，不引入无法准确模拟软链的内存文件系统。
- **所有权与安全边界**：
  - 软链统一使用**绝对路径**。
  - `reconcile` 只删除两类条目：1）指向当前 Vault 路径但已不在期望清单中的软链；2）任何悬空断链（`os.Lstat` 是 symlink 但 `os.Stat` 返回 `os.ErrNotExist`）。
  - 遇到目标位置已有同名**非软链实体**（目录或文件），绝不删除或覆盖，跳过并记录警告。

## Dependency Graph

```text
Task 1 (go.mod + cobra + config/)
  │
  ├── Task 2 (manifest/)
  │
  └── Task 3 (vault/ discovery + .skill-lock.json)
        │
        ├── Task 4 (linker/ reconcile)
        │     │
        │     ├── Task 5 (skl init + skl sync)
        │     │     │
        │     │     └── Task 6 (vault/ migrate + linker/ flatten + skl tidy)
        │     │
        │     └── Task 7 (linker/ .git/info/exclude)
        │           │
        │           └── Task 8 (tui/ Bubble Tea picker)
        │                 │
        │                 └── Task 9 (skl pick + E2E tests)
```

## Task List

详细验收标准与验证命令见 [tasks/todo.md](todo.md)。

### Phase 1: Foundation
- [ ] Task 1: 初始化 Go 模块、Cobra 骨架与 `config` 包
- [ ] Task 2: 实现 `manifest` 包（TOML 读写、确定性排序与冲突校验）
- [ ] Task 3: 实现 `vault` 发现与 `.skill-lock.json` 来源推断

### Checkpoint: Foundation
- [ ] `go test ./...` 全部通过，`go build .` 成功

### Phase 2: Core Commands (`init`, `sync`, `tidy`)
- [ ] Task 4: 实现 `linker` 软链对账核心（创建绝对软链、清理断链、保护实体）
- [ ] Task 5: 实现 `skl init` 与 `skl sync` 子命令
- [ ] Checkpoint: Init & Sync E2E
- [ ] Task 6: 实现 `skl tidy`（实体迁入、`.git` 处理、同名覆盖确认、一跳拉平）
- [ ] Checkpoint: Tidy & Sync E2E

### Phase 3: Interactive Picker (`pick` + `--local`) & Polish
- [ ] Task 7: 实现 `--local` Git 根目录定位与 `.git/info/exclude` 维护
- [ ] Task 8: 实现 `tui` 包（Bubble Tea 分组树选择器、搜索与冲突改名）
- [ ] Task 9: 接入 `skl pick` 子命令并补齐端到端集成测试

### Checkpoint: MVP Complete
- [ ] `go test -race ./...` 与 `go vet ./...` 全部通过
- [ ] 本机实测 Claude / Agents / Codex / Pi / Gemini 目录一跳软链

## Risks and Mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| `~/.agents/.skill-lock.json` 实际格式存在版本差异或缺失字段 | Med | `vault/lock.go` 采用宽松 JSON 解析，按已知字段提取 `source`；解析失败或缺失时安全降级为 `local/` 并打印提示，绝不中断 `tidy` |
| `tidy` 跨文件系统移动目录时 `os.Rename` 报 `EXDEV` | Med | `vault/migrate.go` 在 `os.Rename` 失败且为跨设备错误时自动回退为递归复制 + 删除源目录 |
| `tidy` 拉平旧软链时，其他 Agent 目录中的软链可能是相对路径 | High | `linker/flatten.go` 统一用 `filepath.EvalSymlinks`（或相对 symlink 所在目录解析 `os.Readlink`）比对规范化后的目标路径，确保准确命中被迁移实体 |
| Bubble Tea TUI 在非 TTY 管道或窄终端下异常 | Low | `cmd_pick.go` 启动前检查 TTY；`tui/view.go` 处理 `tea.WindowSizeMsg` 并限制列表可视高度 |

## Open Questions

- 无阻塞性未决问题；`manifest.toml` 与 `config.toml` schema 确认后即可按 [tasks/todo.md](todo.md) 逐项推进。
