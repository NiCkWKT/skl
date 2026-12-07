# skl

Minimalist skill symlink manager for multiple Coding Agents (Claude Code, Codex, Pi, Antigravity, etc.).

`skl` keeps all of your skills in a single Git-friendly local **Vault** and mounts them into each agent's skill directory via clean, 1-hop absolute symlinks — driven by a declarative `manifest.toml`.

## Why skl?

- **Single source of truth**: Archive all skills under `<vault>/<source>/<skill>/` and version-control the whole vault as a plain Git repo.
- **1-hop absolute symlinks**: Every agent directory links directly to the vault — no chained symlinks, no cross-agent clutter.
- **Declarative & reproducible**: `manifest.toml` records which skills belong to each agent. On a new machine, clone your vault and run `skl sync`.
- **Safe by default**: Automatically cleans dangling symlinks, skips agents not installed on the current machine, and never deletes or overwrites real files, directories, or external symlinks.

> Supports macOS and Linux (POSIX symlinks).

## Install

Requires Go (1.27+):

```bash
go install github.com/nickwkt/skl@latest
```

Or build from source:

```bash
go build -o skl .
```

## Quick Start

```bash
# 1. Initialize vault (default: ~/skill-vault) and ~/.config/skl/config.toml
skl init

# 2. Migrate existing skill directories from ~/.agents/skills into the vault
#    and flatten two-hop symlinks across other agents
skl tidy

# 3. Interactively pick skills for a global agent or current project
skl pick
skl pick --target claude
skl pick --local

# 4. Reconcile all global agent symlinks from manifest.toml
skl sync
```

## Commands

| Command | Description |
| --- | --- |
| `skl init [--vault <dir>]` | Create or attach a vault, initialize `manifest.toml`, and write `~/.config/skl/config.toml`. |
| `skl tidy [--from <target\|dir>]` | Move real skill directories into the vault (stripping nested `.git`), infer source from `.skill-lock.json` (fallback: `local`), flatten existing symlinks to 1-hop, update `manifest.toml`, and clean broken symlinks. |
| `skl pick [--target <name>] [--local]` | Open an interactive TUI grouped by source (supports search `/`, group toggle `space`, and conflict rename `r`). With `--local`, mounts into the project's `.agents/skills` or `.claude/skills` and updates `.git/info/exclude` without touching global `manifest.toml`. |
| `skl sync` | Idempotently reconcile all configured global agent targets from `manifest.toml` and clean dangling symlinks. |

Global flag: `--config <path>` overrides `~/.config/skl/config.toml` (also respects `XDG_CONFIG_HOME`).

## Vault & Config Layout

```text
~/skill-vault/
├── manifest.toml          # Git-tracked declarative mounts
├── addyosmani/
│   ├── plan/
│   │   └── SKILL.md
│   └── spec/
│       └── SKILL.md
└── local/
    └── my-skill/
        └── SKILL.md
```

**`~/.config/skl/config.toml`** (machine-local):

```toml
version = 1
vault_path = "~/skill-vault"

[targets]
agents = "~/.agents/skills"
agy = "~/.gemini/config/skills"
claude = "~/.claude/skills"
codex = "~/.codex/skills"
pi = "~/.pi/agent/skills"
```

**`<vault>/manifest.toml`** (Git-synced):

```toml
version = 1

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

## Development

```bash
go test -race ./...
go vet ./...
```
