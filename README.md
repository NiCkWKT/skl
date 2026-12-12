# skl

Minimalist skill lifecycle and symlink manager for multiple Coding Agents (Claude Code, Codex, Pi, Antigravity, etc.).

`skl` keeps all of your skills in a single Git-friendly local **Vault**, installs/updates/removes remote Git skills via `<vault>/lock.toml`, and mounts them into each agent's skill directory via clean, 1-hop absolute symlinks — driven by a declarative `manifest.toml`.

## Why skl?

- **Single source of truth**: Archive all skills under `<vault>/<source>/<skill>/` (with nested `.git` stripped) and version-control the whole vault as a plain Git repo.
- **Zero-Node remote lifecycle**: Install from GitHub shorthands, `/tree/` URLs, or any Git repo (`skl add`), check & apply fast `git ls-remote` updates (`skl update`), and uninstall cleanly (`skl rm`) using only the system `git` binary.
- **1-hop absolute symlinks**: Every agent directory links directly to the vault — no chained symlinks, no cross-agent clutter. In-place `skl update` changes take effect immediately across mounted agents.
- **Declarative & reproducible**: `manifest.toml` records which skills belong to each agent and `lock.toml` tracks upstream repos, commits, and content hashes. On a new machine, clone your vault and run `skl sync`.
- **Safe by default**: Skips locally modified or pinned skills on `skl update` (unless `--force`), preserves local copies if upstream removes a subpath, cleans dangling symlinks, skips agents not installed on the current machine, and never deletes or overwrites real files, directories, or external symlinks.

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

# 2. Install skills from GitHub, a /tree/ URL, or any Git repository
skl add addyosmani/agent-skills                # interactive multi-select for monorepos
skl add addyosmani/agent-skills --skill plan,spec --target claude
skl add https://github.com/addyosmani/agent-skills/tree/main/skills/spec
skl add owner/repo@v1.0.0                      # tags are auto-pinned in lock.toml

# 3. Migrate existing skill directories from ~/.agents/skills into the vault,
#    flatten two-hop symlinks, and backfill lock.toml from .skill-lock.json
skl tidy

# 4. Interactively pick skills for a global agent or current project
skl pick
skl pick --target claude
skl pick --local

# 5. Check for and apply upstream updates
skl update --check
skl update
skl update addyosmani/plan --force

# 6. Remove a skill cleanly from vault, lock.toml, manifest.toml, and global targets
skl rm addyosmani/plan --yes

# 7. Reconcile all global agent symlinks from manifest.toml
skl sync
```

## Commands

| Command | Description |
| --- | --- |
| `skl init [--vault <dir>]` | Create or attach a vault, initialize `manifest.toml`, and write `~/.config/skl/config.toml`. |
| `skl add <source-spec>` | Shallow-clone a Git repo (`owner/repo[@ref]`, GitHub `/tree/<ref>/<subpath>`, HTTPS/SSH/`file://` URL, or local repo), discover `SKILL.md` skills (launching a multi-select TUI for monorepos), strip `.git`, archive into Vault, and record metadata in `<vault>/lock.toml`. Flags: `--skill`, `--all`, `--ref`, `--pin`, `--source`, `--target`, `--force`. Does not mount into targets unless `--target` is passed. |
| `skl update [<source> \| <source>/<skill>]` | Group tracked skills in `lock.toml` by `(repo, ref)`, check upstream via `git ls-remote` (skipping clones when unchanged), atomically update changed skills in-place, protect locally modified and `pinned` skills unless `--force`, preserve local copies if upstream removes a subpath, and hint when upstream monorepos add new skills. Flags: `--check`, `--force`. |
| `skl rm <source>/<skill> [...]` | Remove skill(s) from Vault (pruning emptied `<source>` folders), `lock.toml`, and `manifest.toml`, then reconcile/clean symlinks across configured global targets. Requires TTY confirmation unless `--yes` / `-y` is passed. |
| `skl tidy [--from <target\|dir>]` | Move real skill directories into the vault (stripping nested `.git`), infer source from `.skill-lock.json` (fallback: `local`), flatten existing symlinks to 1-hop, backfill `<vault>/lock.toml` for both newly migrated and existing non-`local` Vault skills, update `manifest.toml`, and clean broken symlinks. |
| `skl pick [--target <name>] [--local]` | Open an interactive TUI grouped by source (supports search `/`, group toggle `space`, and conflict rename `r`). With `--local`, mounts into the project's `.agents/skills` or `.claude/skills` and updates `.git/info/exclude` without touching global `manifest.toml`. |
| `skl sync` | Idempotently reconcile all configured global agent targets from `manifest.toml` and clean dangling symlinks. |

Global flag: `--config <path>` overrides `~/.config/skl/config.toml` (also respects `XDG_CONFIG_HOME`).

## Vault & Config Layout

```text
~/skill-vault/
├── manifest.toml          # Git-tracked declarative mounts
├── lock.toml              # Git-tracked upstream metadata for remote skills
├── addyosmani/
│   ├── plan/
│   │   └── SKILL.md
│   └── spec/
│       └── SKILL.md
└── local/
    └── my-skill/          # Handwritten local skills (omitted from lock.toml)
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

**`<vault>/lock.toml`** (Git-synced, remote skills only):

```toml
version = 1

[skills."addyosmani/plan"]
repo = "https://github.com/addyosmani/agent-skills.git"
subpath = "skills/plan"
commit = "9f8e7d6c5b4a32109f8e7d6c5b4a32109f8e7d6c"
content_hash = "sha256:4a8b..."

[skills."addyosmani/spec"]
repo = "https://github.com/addyosmani/agent-skills.git"
subpath = "skills/spec"
ref = "main"
commit = "9f8e7d6c5b4a32109f8e7d6c5b4a32109f8e7d6c"
content_hash = "sha256:9c1d..."
pinned = true
```

## Development

```bash
go test -race ./...
go vet ./...
```
