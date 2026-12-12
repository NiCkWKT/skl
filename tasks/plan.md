# Implementation Plan: Remote Skill Lifecycle (`add`, `update`, `rm`)

Source spec: SPEC-package-management.md

## Overview

Extend `skl` from a local Vault and symlink manager into a self-contained, zero-Node skill lifecycle CLI by adding remote Git installation (`skl add`), fast `ls-remote`-backed updates (`skl update`), legacy `.skill-lock.json` backfill in `skl tidy`, and clean uninstallation (`skl rm`), all coordinated through a deterministic, Git-synced `<vault>/lock.toml` metadata file.

## Architecture Decisions

- **Preserve flat domain-oriented package layout (no new `go.mod` dependencies):** Keep the existing top-level package structure (`config/`, `manifest/`, `vault/`, `linker/`, `tui/`, plus new `remote/`) with CLI commands wired in root `package main` (`main.go`, `cmd_add.go`, `cmd_update.go`, `cmd_rm.go`, `cmd_tidy.go`). Invoke the system `git` binary via `os/exec` (`exec.CommandContext`) rather than adding Go Git libraries.
- **`vault/lockfile.go` contract & backward compatibility:** Store upstream metadata in `<vault>/lock.toml` (`Vault.LockPath()`). Validate `[skills]` keys as strict two-level `<source>/<skill>` matching `manifest.ParseSkillRef` (no circular import: `manifest` is a leaf package). `vault.LoadLockFile` returns an empty version-1 `LockFile` with `nil` error when `lock.toml` does not exist yet, keeping existing Vaults seamless without manual migration. Write TOML manually with `slices.Sorted(maps.Keys(...))` (matching `manifest.Save` and `config.Save`), omitting empty `subpath`/`ref`/`commit` and `pinned = false`.
- **Deterministic, umask-invariant `vault.HashDir`:** Walk `<vault>/<source>/<skill>` in lexical order (`filepath.WalkDir`), skipping any `.git` directory or file. Hash each entry's slash-normalized relative path, entry kind (`dir`, `symlink:<target>`, `file:exec` when `mode&0o111 != 0` else `file:reg`), and length-framed file bytes via streaming `sha256`. Non-executable permission bits are ignored so dirty checks do not false-positive across machines with different `umask` settings, and skipping `.git` guarantees `HashDir(cloneSubpath)` equals `HashDir(vaultSkillDir)` even for root single-skill repos (`subpath = "."`).
- **Same-filesystem atomic swap via `vault.InstallDir`:** Unlike `vault.Migrate` (which moves a source directory), `skl add` and `skl update` copy from a temporary clone directory that may live on a different filesystem (`/tmp`) and must remain intact for monorepo multi-skill installs and new-skill discovery. `vault.InstallDir` copies `srcDir` into a sibling staging dir `<vault>/<source>/.skl-stage-*` (skipping `.git`), backs up any existing `<vault>/<source>/<skill>` to `.skl-backup-*`, renames stage into place atomically, restores backup on failure, and removes the backup on success.
- **Injectable `remote.GitRunner` interface with real offline Git tests:** Define a `GitRunner` interface (`LSRemote`, `Clone`, `RevParseHEAD`, `IsTag`) backed by `ExecGit` (which enforces `exec.LookPath("git")`, sets `GIT_TERMINAL_PROMPT=0`, passes `--` before positional arguments, and rejects leading-`-` refs). For `LSRemote`, query `HEAD` when `ref == ""` or `refs/heads/<ref>`, `refs/tags/<ref>`, and `refs/tags/<ref>^{}` when `ref != ""`, preferring peeled `^{}` commit SHAs over annotated tag object SHAs so `remoteSHA` always matches `git rev-parse HEAD`. Unit/integration tests run real `git` against `t.TempDir()` repositories, and `cmd_update` tests wrap `ExecGit` in a counting spy to assert zero clones on the fast path and `--check`.
- **Zero-import backfill in `vault/lock.go`:** Extend `vault.SkillLock` with `InferRepoURL(skillName)` and `MatchesSource(skillName, vaultSource)` using its existing `parseOwnerRepo` helper (supporting both `<owner>` and disambiguated `<owner>--<repo>` sources, skipping local entries), so `skl tidy` can backfill `lock.toml` without creating a dependency from `vault/` to `remote/`.
- **DRY target cleanup in `skl rm`:** Add `HasSkill` and `RemoveSkill` to `manifest.Manifest` (removing the skill ref and any alias across all targets) and `RemoveSkill` to `vault.Vault` (deleting `<vault>/<source>/<skill>` and removing `<vault>/<source>` if empty). After persisting `manifest.toml` and `lock.toml`, delegate global target reconciliation and dangling-symlink cleanup to `runSync` (skipping targets whose parent directory does not exist).
- **Injectable streams, TTY flag, and TUI runner for deterministic CLI tests:** Match `cmd_init.go`, `cmd_tidy.go`, and `cmd_pick.go` conventions: keep Cobra `RunE` thin (checking `isTerminal` and passing `os/exec` / `tui.RunMultiSelect`), while `runAdd`, `runUpdate`, and `runRm` accept explicit `io.Reader`, `io.Writer`, `interactive bool`, `remote.GitRunner`, and `multiSelectRunner`.

## Dependency Graph

```text
Task 1 (vault/lockfile.go + HashDir)
  │
  ├── Task 9 (vault/lock.go + cmd_tidy.go backfill)
  │
  ├── Task 10 (manifest.RemoveSkill + cmd_rm.go) ◄── Task 2 (vault InstallDir & RemoveSkill)
  │                                                    │
  └──┐                                                 │
     ▼                                                 ▼
Task 3 (remote/source.go) ──► Task 4 (remote/git.go) ──┬──► Task 8 (cmd_update.go)
                                                       │          │
Task 5 (remote/discover.go) ───────────────────────────┼──────────┘
                                                       │
Task 6 (tui/multiselect.go) ───────────────────────────┴──► Task 7 (cmd_add.go)
                                                                  │
                    Tasks 7, 8, 9, 10 ────────────────────────────┴──► Task 11 (integration_test.go)
```

## Task List

Detailed acceptance criteria, exact verification commands, and touched files live in [tasks/todo.md](todo.md).

### Phase 1: Foundation (Vault Lockfile, Atomic Ops & Remote Git Layer)
- [x] Task 1: Implement vault lockfile persistence and directory hashing
- [x] Task 2: Add atomic vault skill install and removal helpers
- [x] Task 3: Implement remote Git source-spec parser

### Checkpoint: Vault & Source Parsing Foundation (After Tasks 1–3)
- [x] `go test -race ./vault/... ./remote/...` passes and `go vet ./...` is clean

### Phase 1 (cont.): Remote Transport & Skill Discovery
- [x] Task 4: Implement remote Git transport runner
- [x] Task 5: Implement monorepo `SKILL.md` discovery

### Checkpoint: Remote Git Layer (After Tasks 4–5)
- [x] `go test -race ./...` passes offline using local temp Git repos

### Phase 2: Remote Install (`skl add`)
- [x] Task 6: Implement Bubble Tea monorepo skill multi-select UI
- [x] Task 7: Implement `skl add` command

### Checkpoint: `skl add` End-to-End (After Tasks 6–7)
- [x] `go test -race ./...` and `go build -o skl .` succeed; single-skill, monorepo, `/tree/` URL, disambiguation, and `--target` flows verified

### Phase 3: Upstream Updates & Legacy Backfill (`skl update`, `skl tidy`)
- [x] Task 8: Implement `skl update` command
- [x] Task 9: Extend `skl tidy` with `lock.toml` backfill

### Checkpoint: Update & Backfill End-to-End (After Tasks 8–9)
- [x] `go test -race ./...` passes; `ls-remote` fast path verified to skip cloning, dirty/pinned/missing guards verified, and backfilled legacy skills update cleanly

### Phase 4: Clean Removal (`skl rm`) & Full Lifecycle Integration
- [x] Task 10: Implement `skl rm` command
- [x] Task 11: Add end-to-end package lifecycle integration tests

### Checkpoint: Complete (After Tasks 10–11)
- [x] `go test -race ./...`, `go vet ./...`, and `go build -o skl .` pass offline
- [x] All 7 Success Criteria from `SPEC-package-management.md` verified

## Parallelization Opportunities

- **Parallel batch 1 (zero shared files):** Task 1 (`vault/lockfile.go`), Task 2 (`vault/migrate.go`), Task 3 (`remote/source.go`), Task 5 (`remote/discover.go`), and Task 6 (`tui/multiselect.go`) are independent and safe to build in parallel.
- **Parallel batch 2 (after Tasks 1–5):** Task 8 (`cmd_update.go`), Task 9 (`cmd_tidy.go`), and Task 10 (`cmd_rm.go`) are independent command slices (coordinate only the 1-line subcommand registration in `main.go`).
- **Must be sequential:** Task 4 follows Task 3's URL/ref contract; Task 7 follows Tasks 1–6; Task 11 follows Tasks 7–10.

## Risks and Mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| Annotated Git tags return a tag-object SHA from `git ls-remote` while `git rev-parse HEAD` returns the commit SHA, causing perpetual false "update available" | High | In `remote/git.go`, query `refs/tags/<ref>` and `refs/tags/<ref>^{}` and prefer the peeled `^{}` commit SHA; cover both lightweight and annotated tags in `remote/git_test.go`. |
| Cross-filesystem `os.Rename` (`EXDEV`) when installing from `$TMPDIR` into `~/skill-vault`, or leaving `.git` inside Vault on root single-skill repos | High | `vault.InstallDir` copies (skipping `.git`) into a sibling `.skl-stage-*` directory inside `<vault>/<source>`, then atomically swaps with `.skl-backup-*` rollback on the same filesystem. |
| Git argument injection or path traversal via malicious `<source-spec>`, `--ref`, or `/tree/<ref>/<subpath>` | High | Validate all segments and subpaths (reject `..`, absolute paths, dot-prefixed vault segments, and leading `-` refs/URLs), always pass `--` to `git`, and set `GIT_TERMINAL_PROMPT=0`. |
| Same-owner collision or inconsistent URL forms (`.git` suffix, trailing `/`) causing duplicate `<owner>--<repo>` directories on re-add | Med | Normalize GitHub URLs to canonical `https://github.com/<owner>/<repo>.git` in both `remote.ParseSource` and `vault.SkillLock.InferRepoURL`, and compare via `remote.SameRepo`. |
| Partial network failure during multi-repo `skl update` losing progress or silently succeeding | Med | Process `(repo, ref)` groups independently, persist `lock.toml` updates for succeeded groups, and return `errors.Join` of any group failures. |
| False-positive "new upstream skills" hints when running filtered `skl update <source>/<skill>` on a monorepo | Low | Check untracked upstream subpaths against *all* entries in `lock.toml` for that `repo`, not only the filtered subset currently being updated. |
| `skl rm` deleting a `local/*` skill from a Vault with no `lock.toml` creating an unnecessary empty `lock.toml` | Low | Only write `lock.toml` during `skl rm` if the file already exists or an entry was actually removed from it. |

## Open Questions

- None blocking; all requirements and boundaries are specified in `SPEC-package-management.md`.
