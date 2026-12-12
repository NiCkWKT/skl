# Spec: Remote Skill Lifecycle (`add`, `update`, `rm`) — V1

Status: implemented

## Objective

Extend `skl` from a purely local Vault & symlink manager into a self-contained skill lifecycle tool by adding remote Git installation (`skl add`), fast upstream updates (`skl update`), and clean uninstallation (`skl rm`), backed by a Git-friendly `<vault>/lock.toml` metadata file.

**Target user:** Developers using multiple Coding Agents (Claude Code, Codex, Pi, Antigravity, etc.) who currently rely on `npx skills` or manual `git clone` + `skl tidy` and want a zero-Node, single-binary workflow to install, update, and remove skills without polluting global agent directories or introducing nested `.git` repositories into their Vault.

---

## Tech Stack

- **Language:** Go `1.27.4` (`module github.com/nickwkt/skl`)
- **CLI:** `github.com/spf13/cobra` `v1.10.2`
- **TOML:** `github.com/BurntSushi/toml` `v1.6.0`
- **TUI:** `github.com/charmbracelet/bubbletea` `v1.3.11` + `github.com/charmbracelet/lipgloss` `v1.1.1`
- **Test Assertions:** `github.com/google/go-cmp` `v0.7.0`
- **Git Transport:** System `git` binary invoked via `os/exec` (`exec.CommandContext`) — **no** new Go module dependencies (e.g., no `go-git`).

## Commands

```bash
Build:  go build -o skl .
Test:   go test -race ./...
Vet:    go vet ./...
Run:    go run . --help
```

## Project Structure

Preserves the existing flat, domain-oriented Go package layout (no `internal/` or layered `service/` packages):

```text
skl/
├── main.go                  # Registers init, tidy, pick, sync, add, update, rm
├── cmd_init.go              # Existing: skl init
├── cmd_tidy.go              # Updated:  skl tidy (adds lock.toml backfill from .skill-lock.json)
├── cmd_pick.go              # Existing: skl pick
├── cmd_sync.go              # Existing: skl sync
├── cmd_add.go               # New:      skl add
├── cmd_update.go            # New:      skl update
├── cmd_rm.go                # New:      skl rm
├── config/                  # Machine-local ~/.config/skl/config.toml
├── manifest/                # Declarative mount list <vault>/manifest.toml
├── vault/                   # Vault discovery, migration, .skill-lock.json import, and <vault>/lock.toml
│   ├── vault.go
│   ├── migrate.go
│   ├── lock.go              # Existing ~/.agents/.skill-lock.json reader
│   └── lockfile.go          # New: <vault>/lock.toml schema, deterministic TOML I/O, dir hashing
├── remote/                  # New: Git URL parsing, ls-remote, shallow clone, SKILL.md discovery
│   ├── source.go
│   ├── git.go
│   └── discover.go
├── linker/                  # Symlink reconcile, 2-hop flatten, .git/info/exclude
└── tui/                     # Bubble Tea UIs
    ├── model.go             # Existing target/skill mount picker (skl pick)
    ├── view.go
    └── multiselect.go       # New: multi-skill selection list for Monorepo skl add
```

---

## Data Schema & Core Specifications

### 1. `<vault>/lock.toml` (Git-Synced Upstream Metadata)

Stored at `<vault>/lock.toml`. Only remote-backed skills appear in this file; handwritten `local/*` skills are omitted and automatically ignored during `skl update`.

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

**Field rules:**
- `version`: integer, currently `1`.
- Key under `[skills]`: strict two-level `<source>/<skill>` matching `manifest.ParseSkillRef`. Keys are written sorted lexicographically for clean `git diff` output.
- `repo` (required): cloneable Git URL (`https://...`, `git@...`, or `file://...`).
- `subpath` (optional): slash-separated relative path inside `repo` (`"."` for single-skill root repository, e.g. `"skills/spec"` for monorepo subdirectory; empty `""` only for legacy entries backfilled by `skl tidy` prior to their first `skl update`).
- `ref` (optional, omitted if empty): tracked branch or tag name. Empty means remote default branch (`HEAD`).
- `commit` (optional, omitted if empty): 40-character upstream Git commit SHA installed. Empty only for newly backfilled legacy entries.
- `content_hash` (required once installed): deterministic `sha256:<hex>` digest of `<vault>/<source>/<skill>` contents.
  - Computed by walking the skill directory in lexical order, skipping `.git`, hashing each entry's relative slash path, entry kind (`dir`, `symlink:<target>`, `file:exec` when `mode&0o111 != 0` else `file:reg`), and file bytes. Ignoring non-executable permission bits avoids false-positive dirty checks across machines with different `umask` settings.
- `pinned` (optional, omitted when `false`): when `true`, `skl update` skips this skill unless `--force` is passed.

---

### 2. `skl add <source-spec>`

**Supported `<source-spec>` formats:**
1. **GitHub shorthand:** `<owner>/<repo>` or `<owner>/<repo>@<ref>` → `https://github.com/<owner>/<repo>.git`
2. **GitHub browser tree URL:** `https://github.com/<owner>/<repo>/tree/<ref>/<subpath>` → extracts `repo`, `ref` (single-segment branch/tag; overridable via `--ref`), and `subpath`
3. **Git URLs / local test repos:** `https://...`, `git@<host>:<owner>/<repo>.git`, `file:///...`, or an existing local Git repository path

**Flags:**
- `--skill <name>` (repeatable / comma-separated): install only specific skill name(s) from the repository
- `--all`: install all discovered skills without opening the interactive selector
- `--ref <branch|tag>`: explicit Git branch or tag to clone and track (overrides `@ref`)
- `--pin`: mark installed skill(s) with `pinned = true` in `lock.toml` (automatically implied if `--ref` / `@ref` resolves to a Git tag rather than a branch)
- `--source <name>`: override inferred `<source>` directory name in Vault
- `--target <name>` (repeatable / comma-separated): after archiving into Vault, mount the installed skill(s) into the specified global target(s) and update `manifest.toml`
- `--force`: overwrite existing Vault skill(s) without interactive confirmation

**Execution flow:**
1. Parse `<source-spec>` + flags; shallow-clone (`git clone --depth 1 [--branch <ref>] <repo> <tmpDir>`) and read `HEAD` commit SHA (`git -C <tmpDir> rev-parse HEAD`).
2. **Discover skills:**
   - If `subpath` came from a GitHub `/tree/` URL, verify `<tmpDir>/<subpath>/SKILL.md` exists.
   - Else if `<tmpDir>/SKILL.md` exists at root, treat as single-skill repo (`subpath = "."`, skill name = sanitized repo name).
   - Else walk `<tmpDir>` in lexical order (skipping `.git`, `.github`, `node_modules`, `vendor`, and dot-directories other than `.claude` and `.agents`); whenever a directory contains `SKILL.md`, record it (`name = filepath.Base(dir)`, `subpath = relSlash`) and return `filepath.SkipDir` so nested reference folders inside a skill are never misidentified as separate skills.
3. **Select skills:**
   - If `--skill` is set: filter discovered skills by name (error if any requested skill name is not found).
   - Else if 1 skill discovered or `--all` is set: select all discovered skills.
   - Else (>1 skills, no `--skill`/`--all`): require TTY and launch Bubble Tea multi-select (`space` toggle, `a` toggle all, `/` filter, `enter` confirm, `q`/`esc` cancel; skills already in Vault display an `(installed)` badge). In non-TTY mode, return a clear error instructing the user to pass `--skill` or `--all`.
4. **Resolve `<source>` & write to Vault:**
   - Default `<source>` is `--source` if set, else `<owner>` (falling back to `local` for local paths without an owner).
   - If `<vault>/<owner>/<skill>` already exists and belongs to a **different** `repo` (or is an untracked skill not from this `repo`), disambiguate `<source>` to `<owner>--<repo>`.
   - If `<vault>/<source>/<skill>` already exists from the **same** `repo`, prompt `Overwrite <source>/<skill>? [y/N]` unless `--force` is set.
   - Replace/install via atomic `.skl-backup-*` swap (stripping any `.git`), compute `content_hash`, and update `<vault>/lock.toml`.
5. **Optional mount:**
   - Default (no `--target`): do **not** modify `manifest.toml` or any agent directory; print installed skill refs and hint `Run 'skl pick' to mount`.
   - With `--target`: validate target names exist in `config.toml`, add entries to `manifest.toml`, reconcile target symlinks (if target parent dir exists on this machine), and save `manifest.toml`.

---

### 3. `skl update [<source> | <source>/<skill>]`

**Flags:**
- `--check`: check upstream via `git ls-remote` and local `content_hash` without cloning or modifying any files
- `--force`: overwrite skills with local modifications and allow updating `pinned` skills

**Execution flow:**
1. Load `<vault>/lock.toml`. Filter entries by argument:
   - No arg: all entries in `lock.toml`
   - `<source>`: all entries matching `<source>/*`
   - `<source>/<skill>`: exact single entry (error if not found in `lock.toml`)
2. Skip `pinned = true` entries unless `--force` is set (`skip <ref> (pinned)`).
3. Group remaining entries by `(repo, ref)`.
4. For each `(repo, ref)` group:
   - Run `git ls-remote <repo> <ref|HEAD>` to obtain `remoteSHA`.
   - Check each entry's local dirty status (`currentHash := HashDir(skillPath)` vs `entry.ContentHash`).
   - **Fast path (no clone):** If `--check` is set, report `up-to-date` when `entry.Commit == remoteSHA` and `update available` otherwise (annotating `[modified locally]` if dirty), then continue to next group. In normal update mode, if **all** entries in the group already have `entry.Commit != ""` and `entry.Commit == remoteSHA` (and `!force`), report `up-to-date` and skip cloning completely.
   - **Clone & apply:** Shallow-clone `(repo, ref)` once into a temp directory and verify its `HEAD` SHA:
     - For each entry in the group:
       - If locally dirty (`entry.ContentHash != ""` and `currentHash != entry.ContentHash`) and `!force`: report `skip <ref> (modified locally; pass --force to overwrite)` and leave untouched.
       - Resolve upstream skill directory: use `entry.Subpath` if non-empty; if `entry.Subpath == ""` (backfilled entry), discover skills in the clone and match by `<skill>` name (if 0 matches → warn `upstream skill missing, keeping local copy`; if >1 matches → warn `ambiguous upstream subpath` and skip).
       - If `<clone>/<subpath>/SKILL.md` no longer exists upstream: print warning and **never delete** `<vault>/<source>/<skill>`.
       - Compute `upstreamHash`: if `upstreamHash == currentHash`, update `entry.Commit`, `entry.Subpath`, and `entry.ContentHash` in `lock.toml` without rewriting files (`up-to-date <ref>`). Otherwise atomically swap `<vault>/<source>/<skill>` via `.skl-backup-*`, update `lock.toml`, and report `updated <ref> (<oldShort> -> <newShort>)`.
     - **New upstream skills hint:** Discover all skills in the cloned repo; if the repo contains skills whose `subpath` is not tracked in `lock.toml` for `repo`, print one summary hint line: `note: <N> new skill(s) available in <repo>: <names> (run 'skl add <repo>' to install)`.
5. Save `<vault>/lock.toml` deterministically. Because agent symlinks point 1-hop directly to `<vault>/<source>/<skill>`, updated contents take effect immediately without re-linking.

---

### 4. `skl tidy` Backfill for Existing Skills

Extend `skl tidy` so existing skills installed previously via `npx skills` become updatable without reinstalling:
- When `skl tidy` migrates a skill directory, if `~/.agents/.skill-lock.json` provides a valid remote Git repository (`sourceUrl` or GitHub `owner/repo` `source`), record `[skills."<source>/<skill>"]` in `<vault>/lock.toml` with `repo`, `content_hash = HashDir(dstDir)`, and empty `subpath` / `commit` (to be populated on first `skl update`).
- After scanning for new directories to migrate, `skl tidy` also scans existing Vault skills (`v.ListSkills()`): for any non-`local` skill not yet present in `lock.toml`, if `.skill-lock.json` has a matching entry whose inferred owner/source matches `<source>`, backfill its `repo` and current `content_hash` into `lock.toml` and report the count of backfilled lock entries.

---

### 5. `skl rm <source>/<skill> [...]`

**Flags:**
- `--yes` / `-y`: skip interactive confirmation prompt

**Execution flow:**
1. Validate all positional arguments as strict `<source>/<skill>` references and verify each exists in Vault, `lock.toml`, or `manifest.toml` (return error before mutating anything if any ref is invalid or completely unknown).
2. Unless `--yes` is set, require confirmation in interactive mode (`Remove <N> skill(s) from vault and unmount from all targets? [y/N]: `); in non-TTY mode without `--yes`, abort safely with an error.
3. For each `<source>/<skill>`:
   - Remove `<vault>/<source>/<skill>` directory; if `<vault>/<source>` becomes empty, remove the empty `<source>` directory as well.
   - Delete `<source>/<skill>` from `<vault>/lock.toml` (if present).
   - Remove `<source>/<skill>` (and any alias) from all targets in `<vault>/manifest.toml`.
4. Save `manifest.toml` and `lock.toml`, then run symlink reconciliation / broken-symlink cleanup across all configured global targets in `config.toml` whose parent directory exists.

---

## Code Style

Follow idiomatic Go 1.27+ conventions already established in the repo (`cmp.Or`, `slices.Sorted(maps.Keys(...))`, `errors.Join`, deterministic TOML writers, explicit `io.Reader` / `io.Writer` injection on `run<Cmd>` functions for testability):

```go
// runUpdate accepts injected streams and a GitRunner interface/struct so CLI tests
// run deterministically against local temp Git repos without touching real networks.
func runUpdate(out io.Writer, opts *appOptions, filter string, checkOnly, force bool) error {
	_, _, v, err := openWorkspace(opts)
	if err != nil {
		return err
	}
	lf, err := vault.LoadLockFile(v.LockPath())
	if err != nil {
		return err
	}
	// ...
	return vault.SaveLockFile(v.LockPath(), lf)
}
```

---

## Testing Strategy

- **Unit & Integration Tests (`go test -race ./...`):**
  - **Zero external network calls in tests:** All `remote/`, `cmd_add`, `cmd_update`, and `cmd_rm` tests create real local Git repositories inside `t.TempDir()` using `exec.Command("git", "init", ...)` and local commits/tags/branches, verifying real `git ls-remote` and `git clone --depth 1` behavior offline.
  - **`vault/lockfile_test.go`:** Deterministic TOML round-trip, lexical sorting, `HashDir` invariance across non-executable `chmod` differences, and detection of content edits / symlink changes / added or deleted files.
  - **`remote/` tests:** Input parsing (`owner/repo`, `owner/repo@ref`, GitHub `/tree/<ref>/<subpath>` URLs, SSH URLs, local paths), monorepo `SKILL.md` discovery (skipping nested folders inside a skill via `filepath.SkipDir`), `ls-remote`, and shallow clone error handling.
  - **`tui/` tests:** Headless `tea.Model.Update` state-machine table tests for monorepo multi-select (`space`, `a` select-all, `/` filter, cancellation).
  - **CLI end-to-end tests:** Full lifecycle test covering `init` → `add` (single & monorepo) → `pick`/`--target` → local edit dirty-skip on `update` → `update --force` → `tidy` backfill from `.skill-lock.json` → `rm --yes` verifying clean global target directories.

---

## Boundaries

- **Always:**
  - Run `go test -race ./...` and `go vet ./...` before considering any task complete.
  - Strip `.git` directories from every skill placed into `<vault>/<source>/<skill>/`.
  - Use atomic `.skl-backup-*` backup-and-restore swaps when overwriting existing Vault skill directories.
  - Keep `lock.toml` and `manifest.toml` output deterministically sorted.
  - Require system `git` via `exec.LookPath("git")` with a clear user-facing error if `git` is missing.
- **Ask first:**
  - Adding any new third-party dependency to `go.mod`.
  - Changing existing `config.toml` or `manifest.toml` schema versions or breaking backward compatibility.
- **Never:**
  - Automatically mount newly `skl add`-ed skills into global agent directories unless `--target` is explicitly passed.
  - Overwrite a locally modified Vault skill during `skl update` without `--force`.
  - Automatically delete a local Vault skill directory during `skl update` if upstream deleted or renamed its `subpath`.
  - Delete or overwrite non-symlink real files/directories in agent target directories.

---

## Success Criteria

1. `skl add owner/repo` discovers single-skill and monorepo skills, launches Bubble Tea multi-select when >1 skills exist in TTY, archives selected skills into `<vault>/<source>/<skill>/` with `.git` stripped, and records `repo`, `subpath`, `commit`, and `content_hash` in `<vault>/lock.toml`.
2. `skl add` supports GitHub `/tree/<ref>/<subpath>` URLs, `--skill`, `--all`, `--ref`, `--pin`, `--source`, `--target`, and `--force`.
3. `skl update` groups skills by `(repo, ref)`, uses `git ls-remote` to skip unchanged repositories without cloning, updates changed skills atomically in-place, skips locally modified skills (unless `--force`) and `pinned` skills (unless `--force`), preserves local copies if upstream removes a subpath, and prints a one-line hint when upstream monorepos contain new uninstalled skills.
4. `skl update --check` reports update availability and local dirty status via `git ls-remote` without modifying disk.
5. `skl tidy` backfills `<vault>/lock.toml` for existing Vault and newly migrated skills using `~/.agents/.skill-lock.json`, enabling `skl update` on legacy skills without reinstallation.
6. `skl rm <source>/<skill>` (with confirmation or `--yes`) removes the skill from Vault, `lock.toml`, and `manifest.toml`, cleans empty `<source>` folders, and removes unmounted/broken symlinks across configured global agent targets.
7. `go test -race ./...` and `go vet ./...` pass offline using local temp Git repositories.

---

## Out of Scope (Deferred)

- **Central skill registry / search (`skl search`)** — No canonical skill registry exists yet; direct GitHub shorthand and URLs cover current usage without external API dependencies.
- **`--local` flag directly on `skl add`** — Project-level mounting with `.git/info/exclude` remains exclusively owned by `skl pick --local` to keep `skl add` focused on Vault ingestion and global declarative targets.
- **Automatic cleanup of `--local` project symlinks on `skl rm`** — `skl` intentionally avoids maintaining a machine-wide registry of every project directory on disk; projects clean stale links next time `skl pick --local` runs.
- **Commit-SHA pinning resolution via shallow fetch** — V1 `--ref` targets branches and tags (which `git clone --depth 1 --branch <ref>` and `git ls-remote` support natively across all Git hosts); arbitrary historical commit SHAs are deferred to V2.

---

## Open Questions

- None blocking; ready for review before Phase 2 (`tasks/plan.md` & `tasks/todo.md`).
