# Task List: Remote Skill Lifecycle (`add`, `update`, `rm`)

Plan document: [tasks/plan.md](plan.md)
Source spec: [SPEC-package-management.md](../SPEC-package-management.md)

---

## Phase 1: Foundation (Vault Lockfile, Atomic Ops & Remote Git Layer)

### Task 1: Implement vault lockfile persistence and directory hashing

**Description:** Add `<vault>/lock.toml` data structures, deterministic sorted TOML serialization/deserialization (`LoadLockFile`, `SaveLockFile`), `Vault.LockPath()`, and deterministic umask-invariant directory hashing (`HashDir`) in the `vault` package.

**Acceptance criteria:**
- [x] `Vault.LockPath()` returns `<vault>/lock.toml`, and `LoadLockFile` returns an empty version-1 `LockFile` (nil error) when the file does not exist while validating strict two-level `<source>/<skill>` keys (via `manifest.ParseSkillRef`), `version`, and required `repo` field when present.
- [x] `SaveLockFile` writes `[skills."<source>/<skill>"]` blocks sorted lexicographically with deterministic field order, omitting empty `subpath`/`ref`/`commit` and `pinned = false`, and round-trips cleanly through `LoadLockFile`.
- [x] `HashDir` produces a `sha256:<hex>` digest by lexically walking the skill directory, skipping `.git`, hashing relative slash paths, entry kinds (`dir`, `symlink:<target>`, `file:exec` for `mode&0o111 != 0` else `file:reg`), and file bytes — remaining invariant across non-executable `chmod` changes while detecting file edits, exec-bit toggles, symlink target changes, and added/removed entries.

**Verification:**
- [x] Tests pass: `go test -race -v ./vault -run 'TestLockFile|TestHashDir'`
- [x] Full package & vet pass: `go test -race ./vault/... && go vet ./...`
- [x] Build succeeds: `go build ./...`

**Dependencies:** None

**Files likely touched:**
- `vault/vault.go`
- `vault/lockfile.go`
- `vault/lockfile_test.go`

**Estimated scope:** Medium (3 files)

---

### Task 2: Add atomic vault skill install and removal helpers

**Description:** Add non-destructive `Vault.InstallDir` (staging a copy with `.git` stripped and atomically swapping via `.skl-backup-*` with rollback on failure) and `Vault.RemoveSkill` (removing `<vault>/<source>/<skill>` and pruning an emptied `<vault>/<source>` parent) in `vault/migrate.go`.

**Acceptance criteria:**
- [x] `InstallDir` validates `<source>` and `<skill>` segments, copies `srcDir` into `<vault>/<source>/<skill>` while skipping `.git` and leaving `srcDir` unmodified, honors `confirmOverwrite` when destination exists, and atomically swaps via `.skl-backup-*` (restoring the previous skill on error).
- [x] `RemoveSkill` validates segments, removes `<vault>/<source>/<skill>` when present (returning `removed=false, err=nil` if absent), and deletes `<vault>/<source>` only if it becomes empty (never removing `v.Root`).
- [x] Unit tests cover fresh install, `.git` stripping, overwrite decline/confirm, backup rollback on copy/swap failure, non-destructive source preservation, and empty vs non-empty `<source>` pruning on removal.

**Verification:**
- [x] Tests pass: `go test -race -v ./vault -run 'TestInstallDir|TestRemoveSkill'`
- [x] Full package & vet pass: `go test -race ./vault/... && go vet ./...`
- [x] Build succeeds: `go build ./...`

**Dependencies:** None

**Files likely touched:**
- `vault/migrate.go`
- `vault/vault_test.go`

**Estimated scope:** Small (2 files)

---

### Task 3: Implement remote Git source-spec parser

**Description:** Create the `remote` package's source parser (`ParseSource`, `SourceSpec`, `SameRepo`) supporting GitHub shorthands (`owner/repo`, `owner/repo@ref`), GitHub `/tree/<ref>/<subpath>` browser URLs, HTTPS/SSH/`file://` Git URLs, and existing local Git repository paths, with `--ref` override and path-traversal / flag-injection validation.

**Acceptance criteria:**
- [x] `ParseSource` correctly parses `<owner>/<repo>`, `<owner>/<repo>@<ref>`, `https://github.com/<owner>/<repo>/tree/<ref>/<subpath>`, `https://...`, `git@<host>:<owner>/<repo>.git`, `file:///...`, and existing local Git repository paths into canonical `RepoURL`, `Owner`, `RepoName`, `Ref`, and `Subpath`.
- [x] Explicit `refOverride` overrides `@ref` or URL `/tree/<ref>` (and rejects refs starting with `-` or subpaths containing `..` traversal).
- [x] `SameRepo` treats equivalent URL forms (e.g., with/without `.git` suffix or trailing `/`) as equal for collision disambiguation.

**Verification:**
- [x] Tests pass: `go test -race -v ./remote -run 'TestParseSource|TestSameRepo'`
- [x] Vet & build pass: `go vet ./... && go build ./...`

**Dependencies:** None

**Files likely touched:**
- `remote/source.go`
- `remote/source_test.go`

**Estimated scope:** Small (2 files)

---

### Checkpoint: After Tasks 1–3 (Vault & Source Parsing Foundation)
- [x] `go test -race ./vault/... ./remote/...` passes with zero failures
- [x] `go vet ./...` and `go build ./...` succeed cleanly
- [x] `lock.toml` schema round-trip, `HashDir` invariance, atomic install/remove, and all `<source-spec>` formats verified

---

### Task 4: Implement remote Git transport runner

**Description:** Implement the `remote.GitRunner` interface and `remote.ExecGit` implementation backed by system `git` via `os/exec` (`exec.CommandContext`), supporting `LSRemote` (default `HEAD`, branches, lightweight tags, and annotated tag `^{}` peeling), shallow `Clone` (`--depth 1`), `RevParseHEAD`, and `IsTag` detection, verified offline against local temp Git repos.

**Acceptance criteria:**
- [x] `ExecGit` checks `exec.LookPath("git")` returning a clear user-facing error if `git` is missing, sets `GIT_TERMINAL_PROMPT=0`, and passes `--` before positional repo arguments.
- [x] `LSRemote` resolves default `HEAD`, branch refs, lightweight tags, and annotated tags (peeling `refs/tags/<ref>^{}` to match `RevParseHEAD`), returning clear errors for missing refs or unreachable repos.
- [x] `Clone` performs `git clone --depth 1 [--branch <ref>]`, `RevParseHEAD` returns the 40-char commit SHA, and `IsTag` accurately distinguishes a Git tag from a branch — all tested offline with real `git init` repos in `t.TempDir()`.

**Verification:**
- [x] Tests pass: `go test -race -v ./remote -run 'TestExecGit|TestLSRemote|TestClone'`
- [x] Vet & build pass: `go vet ./... && go build ./...`

**Dependencies:** Task 3

**Files likely touched:**
- `remote/git.go`
- `remote/git_test.go`

**Estimated scope:** Small (2 files)

---

### Task 5: Implement monorepo `SKILL.md` discovery

**Description:** Implement `remote.DiscoverSkills` to locate skills inside a cloned repository directory, handling explicit `/tree/` subpaths, single-skill root repos (`subpath = "."`), and monorepo lexical traversal that stops descending once a skill directory is found (`filepath.SkipDir`).

**Acceptance criteria:**
- [x] Explicit `subpath` verifies `<repoDir>/<subpath>/SKILL.md` exists (rejecting escaping paths and missing `SKILL.md`), and root `<repoDir>/SKILL.md` yields a single skill with `Subpath = "."` and sanitized `repoName` as `Name`.
- [x] Monorepo discovery walks lexically, skips `.git`, `.github`, `node_modules`, `vendor`, and dot-directories other than `.claude` and `.agents`, and returns `filepath.SkipDir` upon encountering a `SKILL.md` so nested reference folders containing `SKILL.md` are never misidentified as separate skills.
- [x] Returns a clear error when zero skills are found in the repository.

**Verification:**
- [x] Tests pass: `go test -race -v ./remote -run TestDiscoverSkills`
- [x] Full package & vet pass: `go test -race ./remote/... && go vet ./...`
- [x] Build succeeds: `go build ./...`

**Dependencies:** Task 3

**Files likely touched:**
- `remote/discover.go`
- `remote/discover_test.go`

**Estimated scope:** Small (2 files)

---

### Checkpoint: After Tasks 4–5 (Remote Git Layer)
- [x] `go test -race ./...` passes completely offline (no network calls)
- [x] `go vet ./...` and `go build ./...` succeed cleanly
- [x] Real local Git repo clone, `ls-remote`, tag detection, and monorepo `SKILL.md` discovery all verified

---

## Phase 2: Remote Install (`skl add`)

### Task 6: Implement Bubble Tea monorepo skill multi-select UI

**Description:** Build `tui/multiselect.go` (reusing Lipgloss styles from `tui/view.go`) providing an interactive multi-skill selection list for monorepo `skl add` with keyboard navigation, item toggling, select-all toggle, live `/` filtering, viewport scrolling, and `(installed)` badges.

**Acceptance criteria:**
- [x] Supports `up`/`k`, `down`/`j`, `space` (toggle item), `a` (toggle all visible items), `/` (case-insensitive filter over skill name/subpath), `enter` (confirm), and `q`/`esc`/`ctrl+c` (cancel, or clear active filter on first `esc`).
- [x] Displays an `(installed)` badge next to skills already present in Vault and clamps viewport scrolling on `tea.WindowSizeMsg`.
- [x] Headless `tea.Model.Update` table-driven unit tests cover toggling, `a` select-all/deselect-all, `/` filtering, cancellation, viewport clamping, and view rendering.

**Verification:**
- [x] Tests pass: `go test -race -v ./tui -run TestMultiSelect`
- [x] Full package & vet pass: `go test -race ./tui/... && go vet ./...`
- [x] Build succeeds: `go build ./...`

**Dependencies:** None

**Files likely touched:**
- `tui/multiselect.go`
- `tui/multiselect_test.go`

**Estimated scope:** Small (2 files)

---

### Task 7: Implement `skl add` command

**Description:** Implement `cmd_add.go` and register `add` in `main.go`, wiring `remote.ParseSource`, `remote.GitRunner`, `remote.DiscoverSkills`, `tui.RunMultiSelect`, `vault.InstallDir`, `vault.HashDir`, `vault.SaveLockFile`, and optional `--target` mounting via `manifest.AddSkill` + `linker.Reconcile`.

**Acceptance criteria:**
- [x] Supports `<source-spec>` (shorthand, `@ref`, `/tree/<ref>/<subpath>`, Git URLs, local repos) and all flags (`--skill`, `--all`, `--ref`, `--pin`, `--source`, `--target`, `--force`), auto-implying `pinned = true` when `--ref`/`@ref` resolves to a Git tag and erroring cleanly in non-TTY mode when >1 skills exist without `--skill`/`--all`.
- [x] Resolves `<source>` (`--source` > `<owner>` > `local`), disambiguates to `<owner>--<repo>` when `<vault>/<owner>/<skill>` belongs to a different repo or is untracked, prompts `Overwrite <source>/<skill>? [y/N]` for same-repo collisions unless `--force`, strips `.git`, and writes deterministic `<vault>/lock.toml` entries.
- [x] Leaves `manifest.toml` and agent target directories untouched by default (printing `Run 'skl pick' to mount`), and when `--target` is passed validates targets up front, updates `manifest.toml`, and reconciles targets whose parent directory exists.

**Verification:**
- [x] Tests pass: `go test -race -v . -run TestAdd`
- [x] Full test & vet pass: `go test -race ./... && go vet ./...`
- [x] Build & CLI check: `go build -o skl . && ./skl add --help`

**Dependencies:** Task 1, Task 2, Task 3, Task 4, Task 5, Task 6

**Files likely touched:**
- `cmd_add.go`
- `cmd_add_test.go`
- `main.go`

**Estimated scope:** Medium (3 files)

---

### Checkpoint: After Tasks 6–7 (`skl add` End-to-End)
- [x] `go test -race ./...` and `go vet ./...` pass
- [x] `go build -o skl .` succeeds cleanly
- [x] Single-skill, monorepo multi-select, GitHub `/tree/` URL, tag auto-pinning, disambiguation, and `--target` flows verified offline

---

## Phase 3: Upstream Updates & Legacy Backfill (`skl update`, `skl tidy`)

### Task 8: Implement `skl update` command

**Description:** Implement `cmd_update.go` and register `update` in `main.go` with optional `<source>` or `<source>/<skill>` filtering, `--check`, and `--force`, grouping entries by `(repo, ref)` to check upstream via `git ls-remote`, avoiding clones when unchanged, protecting pinned/locally-modified/upstream-deleted skills, updating changed skills atomically in-place, and printing new-skill hints for monorepos.

**Acceptance criteria:**
- [x] Filters entries by none / `<source>` / `<source>/<skill>` (erroring on unknown filter), skips `pinned = true` entries unless `--force`, groups by `(repo, ref)`, and skips cloning completely in `--check` mode and when all entries in a group already match `remoteSHA` (verified via a counting `GitRunner` spy).
- [x] Clones changed `(repo, ref)` groups once, skips locally modified skills (`currentHash != entry.ContentHash`) unless `--force`, resolves empty `subpath` for backfilled entries (warning on 0 or >1 matches), warns without deleting Vault skills if upstream removed a subpath, updates metadata without rewriting when `upstreamHash == currentHash`, and atomically swaps changed skills via `vault.InstallDir`.
- [x] Prints `note: <N> new skill(s) available in <repo>: <names> (run 'skl add <repo>' to install)` once per cloned repo when upstream contains untracked subpaths (checked against all `lock.toml` entries for `repo`), and saves `lock.toml` deterministically.

**Verification:**
- [x] Tests pass: `go test -race -v . -run TestUpdate`
- [x] Full test & vet pass: `go test -race ./... && go vet ./...`
- [x] Build & CLI check: `go build -o skl . && ./skl update --help`

**Dependencies:** Task 1, Task 2, Task 3, Task 4, Task 5

**Files likely touched:**
- `cmd_update.go`
- `cmd_update_test.go`
- `main.go`

**Estimated scope:** Medium (3 files)

---

### Task 9: Extend `skl tidy` with `lock.toml` backfill

**Description:** Add remote repo URL inference and source-matching helpers to `vault/lock.go`, and extend `cmd_tidy.go` so newly migrated skills and existing non-`local` Vault skills with matching entries in `~/.agents/.skill-lock.json` are recorded/backfilled into `<vault>/lock.toml` with `repo` and `content_hash` (empty `subpath`/`commit`).

**Acceptance criteria:**
- [x] `SkillLock.InferRepoURL` returns a canonical cloneable Git URL from `sourceUrl` or GitHub `owner/repo` `source` (ignoring `local` or invalid entries), and `SkillLock.MatchesSource` matches both `<owner>` and disambiguated `<owner>--<repo>`.
- [x] When `skl tidy` migrates a skill with a valid remote `.skill-lock.json` record, it records `repo` and `HashDir(dstDir)` (empty `subpath`/`commit`) in `<vault>/lock.toml`.
- [x] After migration, `skl tidy` scans `v.ListSkills()` and backfills any non-`local` skill absent from `lock.toml` whose `.skill-lock.json` entry matches `<source>`, persisting `lock.toml` and reporting the backfilled count without touching handwritten `local/*` skills.

**Verification:**
- [x] Tests pass: `go test -race -v ./vault -run TestInferRepoURL && go test -race -v . -run TestTidy`
- [x] Full test & vet pass: `go test -race ./... && go vet ./...`
- [x] Build succeeds: `go build ./...`

**Dependencies:** Task 1

**Files likely touched:**
- `vault/lock.go`
- `vault/vault_test.go`
- `cmd_tidy.go`
- `cmd_tidy_test.go`

**Estimated scope:** Medium (4 files)

---

### Checkpoint: After Tasks 8–9 (`skl update` & `skl tidy` Backfill E2E)
- [x] `go test -race ./...` and `go vet ./...` pass
- [x] `skl update --check` and unchanged `skl update` execute 0 clones
- [x] Legacy skills backfilled by `skl tidy` successfully resolve `subpath` and `commit` on their first `skl update`

---

## Phase 4: Clean Removal (`skl rm`) & Full Lifecycle Integration

### Task 10: Implement `skl rm` command

**Description:** Add `HasSkill` and `RemoveSkill` helpers to `manifest.Manifest`, implement `cmd_rm.go`, and register `rm` in `main.go` to validate all `<source>/<skill>` arguments up front, require TTY confirmation or `--yes`/`-y`, remove skills from Vault (pruning empty `<source>` dirs), `lock.toml`, and `manifest.toml`, and reconcile/clean global target symlinks.

**Acceptance criteria:**
- [x] `manifest.Manifest.HasSkill` and `RemoveSkill` accurately detect and remove a skill ref (plus any alias, cleaning empty alias maps) across all targets without corrupting remaining mounts.
- [x] `skl rm` validates all positional `<source>/<skill>` args before mutating anything (erroring if any ref is invalid or absent from Vault, `lock.toml`, and `manifest.toml`), prompts `Remove <N> skill(s) from vault and unmount from all targets? [y/N]: ` in interactive mode unless `--yes`/`-y`, and aborts with an error in non-TTY mode without `--yes`.
- [x] On confirmation, removes `<vault>/<source>/<skill>` (and empty `<vault>/<source>`), deletes the entry from `lock.toml` (only writing `lock.toml` if it existed or changed), updates `manifest.toml`, and reconciles / cleans broken symlinks across configured global targets whose parent directory exists without touching non-symlink real files.

**Verification:**
- [x] Tests pass: `go test -race -v ./manifest -run TestHasAndRemoveSkill && go test -race -v . -run TestRm`
- [x] Full test & vet pass: `go test -race ./... && go vet ./...`
- [x] Build & CLI check: `go build -o skl . && ./skl rm --help`

**Dependencies:** Task 1, Task 2

**Files likely touched:**
- `manifest/manifest.go`
- `manifest/manifest_test.go`
- `cmd_rm.go`
- `cmd_rm_test.go`
- `main.go`

**Estimated scope:** Medium (5 files)

---

### Task 11: Add end-to-end package lifecycle integration tests

**Description:** Expand `integration_test.go` with a full offline lifecycle test using local temp Git repositories covering `init` → `add` (single-skill, monorepo, `--target`, tag auto-pin) → `pick` → local edit dirty-skip on `update` → `update --check` → `update --force` → `tidy` backfill from `.skill-lock.json` + subsequent `update` → `rm --yes` verifying clean global target directories.

**Acceptance criteria:**
- [x] End-to-end test exercises the complete `init` → `add` → `pick`/`--target` → `update --check` → dirty-skip `update` → `update --force` → `tidy` backfill + `update` → `rm --yes` lifecycle strictly offline using local temp Git repositories.
- [x] Verifies zero `.git` directories inside Vault, deterministic `lock.toml`/`manifest.toml` contents, intact 1-hop symlinks after in-place `update`, preserved local skills on upstream deletion, and zero dangling symlinks in global agent target directories after `rm --yes`.

**Verification:**
- [x] Tests pass: `go test -race -v . -run TestFullLifecycle`
- [x] Full suite & vet pass: `go test -race ./... && go vet ./...`
- [x] Final binary builds cleanly: `go build -o skl . && ./skl --help`

**Dependencies:** Task 7, Task 8, Task 9, Task 10

**Files likely touched:**
- `integration_test.go`

**Estimated scope:** Small (1 file)

---

### Checkpoint: Complete (After Tasks 10–11)
- [x] `go test -race ./...` passes offline with zero race warnings
- [x] `go vet ./...` reports zero issues
- [x] `go build -o skl .` produces a single binary and `./skl --help` lists `init`, `tidy`, `pick`, `sync`, `add`, `update`, `rm`
- [x] Zero new third-party dependencies added to `go.mod`
- [x] All 7 Success Criteria from `SPEC-package-management.md` satisfied
