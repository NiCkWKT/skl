# Task List: skl MVP

Plan document: [tasks/plan.md](plan.md)

---

## Phase 1: Foundation

### Task 1: 初始化 Go 模块、Cobra 骨架与 `config` 包

**Description:** 初始化 `go.mod`（Go 1.27+），搭建根包 Cobra CLI 骨架（注册 `init`、`tidy`、`pick`、`sync` 占位子命令），并实现 `config` 包用于读写 `~/.config/skl/config.toml`、提供默认 Agent target 预设、展开 `~` 路径以及检测 target 父目录是否存在。

**Acceptance criteria:**
- [ ] `config.DefaultTargets()` 包含 `agents`、`claude`、`pi`、`codex`、`gemini` 五个预设映射
- [ ] `config.Load(path)` 与 `config.Save(path, cfg)` 可完整 round-trip `config.toml`，并自动展开 `vault_path` 和 target 路径中的 `~`
- [ ] `skl --help` 正确展示四个子命令说明

**Verification:**
- [ ] Tests pass: `go test ./config/...`
- [ ] Build succeeds: `go build -o /tmp/skl .`
- [ ] Manual check: `/tmp/skl --help` 输出干净

**Dependencies:** None

**Files likely touched:**
- `go.mod`
- `main.go`
- `config/config.go`
- `config/config_test.go`

**Estimated scope:** Small (4 files)

---

### Task 2: 实现 `manifest` 包（TOML 读写、确定性排序与冲突校验）

**Description:** 实现 `<vault>/manifest.toml` 的数据结构、加载与保存逻辑，支持可选 `aliases` 映射、最终软链名解析与同 target 下的同名冲突校验，写入时保证 target 键与 `skills` 列表按字典序确定性输出。

**Acceptance criteria:**
- [ ] `manifest.Load(path)` 正确解析带/不带 `aliases` 的 `manifest.toml`
- [ ] `manifest.Save(path, m)` 输出稳定有序的 TOML（空 `aliases` 不输出）
- [ ] `Target.ResolvedEntries()` 能返回每个 skill 的 `(SkillRef, LinkName)`，并在同一 target 出现重复 `LinkName` 或非法 alias（含 `/`、`..`）时返回明确错误

**Verification:**
- [ ] Tests pass: `go test ./manifest/...`
- [ ] Build succeeds: `go build ./...`

**Dependencies:** Task 1

**Files likely touched:**
- `manifest/manifest.go`
- `manifest/manifest_test.go`

**Estimated scope:** Small (2 files)

---

### Task 3: 实现 `vault` 发现与 `.skill-lock.json` 来源推断

**Description:** 实现 `vault.Vault` 领域对象，按严格两层 `<source>/<skill>/` 规则扫描 Vault 中所有包含 `SKILL.md` 的 Skill 目录（忽略 `.git` 等隐藏目录）；同时实现 `.skill-lock.json` 解析器，根据 Skill 名称推断 `source`（默认取 `owner`，同一 `owner` 下不同 repo 冲突时回退为 `owner--repo`，未知则归 `local`）。

**Acceptance criteria:**
- [ ] `v.ListSkills()` 严格返回两层结构中含 `SKILL.md` 的有效 Skill，忽略非 Skill 目录与嵌套更深的目录
- [ ] `vault.InferSource(lockPath, skillName, existingVault)` 正确处理命中 `owner`、同 `owner` 不同 repo 冲突升级为 `owner--repo`、锁文件缺失/未命中降级为 `local` 三种场景

**Verification:**
- [ ] Tests pass: `go test ./vault/...`
- [ ] Build succeeds: `go build ./...`

**Dependencies:** Task 1

**Files likely touched:**
- `vault/vault.go`
- `vault/lock.go`
- `vault/vault_test.go`

**Estimated scope:** Medium (3 files)

---

### Checkpoint: After Tasks 1-3 (Foundation)
- [ ] `go test ./...` 全部通过
- [ ] `go build ./...` 无错误
- [ ] `config.toml` 与 `manifest.toml` schema round-trip 验证通过

---

## Phase 2: Core Commands (`init`, `sync`, `tidy`)

### Task 4: 实现 `linker` 软链对账核心

**Description:** 实现 `linker.Reconcile(targetDir, vaultDir, desired)`，将目标目录幂等对账为期望的绝对路径软链集合：新增缺失软链、更新指向变更的 Vault 软链、移除已取消勾选的 Vault 软链、清理目标目录中所有悬空断链，并在目标位置存在同名非软链实体时跳过并记录警告。

**Acceptance criteria:**
- [ ] 新增、保留、更新、移除 Vault 软链均幂等，重复执行无多余变更
- [ ] 目标目录中任意悬空断链（含非 Vault 指向）均被清理并记录到返回的 `Report`
- [ ] 目标目录中已有同名实体目录/文件或非 Vault 有效软链绝不被删除或覆盖，且在 `Report.Warnings` 中明确报告

**Verification:**
- [ ] Tests pass: `go test ./linker/...`
- [ ] Build succeeds: `go build ./...`

**Dependencies:** Task 2, Task 3

**Files likely touched:**
- `linker/reconcile.go`
- `linker/reconcile_test.go`

**Estimated scope:** Small (2 files)

---

### Task 5: 实现 `skl init` 与 `skl sync` 子命令

**Description:** 实现 `skl init`（交互式输入/确认 Vault 路径、自动探测本机存在的 Agent 目录、生成 `config.toml` 与初始 `manifest.toml`）和 `skl sync`（按 `manifest.toml` 与本机 `config.toml` 对账所有全局 target，父目录不存在的 Agent 自动跳过并提示，打印汇总报告）。

**Acceptance criteria:**
- [ ] `skl init` 可初始化全新 Vault 或接入已 `git clone` 的现有 Vault（保留已有 `manifest.toml`）
- [ ] `skl sync` 对本机存在的 Agent 目录幂等重建绝对软链并清理断链
- [ ] `skl sync` 遇到本机未安装的 Agent（父目录不存在）时跳过并打印清晰提示，不创建多余目录

**Verification:**
- [ ] Tests pass: `go test ./...`
- [ ] Build succeeds: `go build ./...`
- [ ] Manual check: 在临时目录模拟新机器 `sync` 全流程

**Dependencies:** Task 1, Task 2, Task 4

**Files likely touched:**
- `cmd_init.go`
- `cmd_sync.go`
- `cmd_init_sync_test.go`

**Estimated scope:** Medium (3 files)

---

### Checkpoint: After Tasks 4-5 (Init & Sync E2E)
- [ ] `go test ./...` 全部通过
- [ ] `skl init` + `skl sync` 在真实临时目录端到端跑通

---

### Task 6: 实现 `skl tidy`（实体迁入、同名覆盖确认与一跳拉平）

**Description:** 实现实体目录迁入 Vault（检测并剥离嵌套 `.git`、Vault 已存在同名 `<source>/<skill>` 时回调提示确认覆盖或跳过、支持跨设备移动回退）、扫描所有已知 Agent 目录将指向被迁移实体的旧软链拉平为直连 Vault 的一跳软链，并串联为 `skl tidy` 子命令（同时更新 `manifest.toml` 并清理全部悬空断链）。

**Acceptance criteria:**
- [ ] `skl tidy` 自动识别扫描目录中的非软链实体 Skill（含 `SKILL.md`）并按推断的 `source` 迁入 Vault
- [ ] 迁入目录内自带 `.git` 时自动剥离（或按提示处理），不产生嵌套 Git 仓库；Vault 已存在同名 Skill 时提示确认覆盖/跳过
- [ ] 原地实体替换为指向 Vault 的绝对软链，且其他已知 Agent 目录中指向该旧实体的软链（无论相对或绝对）全部自动拉平为直连 Vault 的一跳软链，并同步写入 `manifest.toml`
- [ ] 同步清理各已知 Target 目录中的全部悬空断链并打印摘要

**Verification:**
- [ ] Tests pass: `go test ./...`
- [ ] Build succeeds: `go build ./...`

**Dependencies:** Task 3, Task 4, Task 5

**Files likely touched:**
- `vault/migrate.go`
- `linker/flatten.go`
- `cmd_tidy.go`
- `cmd_tidy_test.go`

**Estimated scope:** Medium (4 files)

---

### Checkpoint: After Task 6 (Tidy & Sync E2E)
- [ ] `go test ./...` 全部通过
- [ ] 模拟 `npx skills` 二跳结构执行 `skl tidy`，验证全部转为一跳直连 Vault 且 `manifest.toml` 准确更新

---

## Phase 3: Interactive Picker (`pick` + `--local`) & Polish

### Task 7: 实现 `--local` Git 根目录定位与 `.git/info/exclude` 维护

**Description:** 在 `linker` 包中实现从当前工作目录向上查找 Git 根目录，以及在 `.git/info/exclude` 中以标记块（如 `# skl:local`）幂等追加/移除 `--local` 挂载的软链路径（非 Git 目录时安全跳过并返回提示）。

**Acceptance criteria:**
- [ ] 在 Git 仓库子目录中也能准确定位仓库根目录与 `.git/info/exclude`（支持 `.git` 文件/worktree 场景）
- [ ] 新增 `--local` 软链时写入对应相对路径，取消勾选时精确移除对应行，不破坏用户原有的 exclude 内容
- [ ] 非 Git 目录时返回可读提示而不报错中断软链创建

**Verification:**
- [ ] Tests pass: `go test ./linker/...`
- [ ] Build succeeds: `go build ./...`

**Dependencies:** Task 4

**Files likely touched:**
- `linker/exclude.go`
- `linker/exclude_test.go`

**Estimated scope:** Small (2 files)

---

### Task 8: 实现 `tui` 包（Bubble Tea 交互式选择器）

**Description:** 使用 Bubble Tea + Lipgloss 实现 `skl pick` 的交互界面：支持目标选择（全局 Agent 列表或 `--local` 项目目录 `.agents/skills` / `.claude/skills`）、按 `source` 分组的树形 Skill 列表、实时搜索过滤、分组全选/反选，以及勾选出现同名冲突时的内联重命名输入。

**Acceptance criteria:**
- [ ] 支持键盘上下移动、空格勾选单个 Skill、分组一键全选/取消、`/` 触发实时搜索过滤
- [ ] 勾选两个不同 `source` 下的同名 Skill 时，弹出/内联提示自定义目标软链名（默认预填 `<source>-<skill>`）
- [ ] 通过无 TTY 的 `tea.Model.Update` 状态机表驱动单元测试覆盖勾选、分组全选、过滤与冲突改名逻辑

**Verification:**
- [ ] Tests pass: `go test ./tui/...`
- [ ] Build succeeds: `go build ./...`

**Dependencies:** Task 2, Task 3

**Files likely touched:**
- `tui/model.go`
- `tui/view.go`
- `tui/model_test.go`

**Estimated scope:** Medium (3 files)

---

### Task 9: 接入 `skl pick` 子命令与端到端集成测试

**Description:** 实现 `skl pick [--target <name>] [--local]` 子命令，把 `tui` 选择结果接入 `linker.Reconcile`、全局 `manifest.toml` 更新或 `--local` 的 `.git/info/exclude` 维护，并补充覆盖 `init -> tidy -> pick -> sync` 完整闭环的集成测试。

**Acceptance criteria:**
- [ ] `skl pick` 选定全局 target 并确认后，同步目标目录软链并写回 `manifest.toml`
- [ ] `skl pick --target claude` 直接跳过目标选择进入 Skill 列表
- [ ] `skl pick --local` 挂载到项目 `.agents/skills` 或 `.claude/skills`，不修改全局 `manifest.toml`，并同步更新 `.git/info/exclude`
- [ ] 端到端集成测试通过 `go test -race ./...`

**Verification:**
- [ ] Tests pass: `go test -race ./...`
- [ ] Lint/Vet pass: `go vet ./...`
- [ ] Build succeeds: `go build -o skl .`

**Dependencies:** Task 5, Task 6, Task 7, Task 8

**Files likely touched:**
- `cmd_pick.go`
- `integration_test.go`

**Estimated scope:** Small (2 files)

---

### Checkpoint: MVP Complete
- [ ] `go test -race ./...` 与 `go vet ./...` 全部通过
- [ ] `go build .` 生成单二进制无警告
- [ ] 在本机实际目录验证 Claude / Agents / Codex / Pi / Gemini 一跳软链加载正常
