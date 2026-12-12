package vault

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func createTestSkill(t *testing.T, root, source, name string) string {
	t.Helper()
	dir := filepath.Join(root, source, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SkillFileName), []byte("# "+name), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestVaultListSkillsStrictTwoLevels(t *testing.T) {
	root := t.TempDir()
	pSpec := createTestSkill(t, root, "addyosmani", "spec")
	pPlan := createTestSkill(t, root, "addyosmani", "plan")
	pPony := createTestSkill(t, root, "ponytail", "ponytail")

	// Non-skill directory (no SKILL.md) — must be ignored.
	if err := os.MkdirAll(filepath.Join(root, "addyosmani", "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Hidden directory (.git/hooks/SKILL.md) — must be ignored.
	if err := os.MkdirAll(filepath.Join(root, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "hooks", SkillFileName), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Too deeply nested (level 3) — must be ignored.
	nested := filepath.Join(root, "deep", "sub", "nested-skill")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, SkillFileName), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}

	v, err := Open(root)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	got, err := v.ListSkills()
	if err != nil {
		t.Fatalf("ListSkills() error = %v", err)
	}

	want := []Skill{
		{Source: "addyosmani", Name: "plan", Ref: "addyosmani/plan", Path: pPlan},
		{Source: "addyosmani", Name: "spec", Ref: "addyosmani/spec", Path: pSpec},
		{Source: "ponytail", Name: "ponytail", Ref: "ponytail/ponytail", Path: pPony},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("ListSkills() mismatch (-want +got):\n%s", diff)
	}
}

func TestInferSource(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), ".skill-lock.json")
	lockJSON := `{
  "version": 3,
  "skills": {
    "spec": { "source": "addyosmani/agent-skills" },
    "ponytail": { "sourceUrl": "https://github.com/acme/ponytail-kit.git" },
    "ssh-skill": { "source": "git@github.com:org/repo.git" },
    "hidden-owner": { "source": ".hidden/repo" },
    "backslash-owner": { "source": "bad\\owner/repo" }
  }
}`
	if err := os.WriteFile(lockPath, []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	lock, err := LoadLock(lockPath)
	if err != nil {
		t.Fatalf("LoadLock() error = %v", err)
	}

	vaultRoot := t.TempDir()
	createTestSkill(t, vaultRoot, "acme--ponytail-kit", "ponytail")
	v, err := Open(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		skill string
		want  string
	}{
		{"owner from owner/repo", "spec", "addyosmani"},
		{"owner--repo when already exists in vault", "ponytail", "acme--ponytail-kit"},
		{"ssh url source", "ssh-skill", "org"},
		{"dot-prefixed owner falls back to local", "hidden-owner", "local"},
		{"backslash sanitized in owner", "backslash-owner", "bad-owner"},
		{"unknown skill defaults to local", "my-custom", "local"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lock.InferSource(tt.skill, v)
			if got != tt.want {
				t.Fatalf("InferSource(%q) = %q, want %q", tt.skill, got, tt.want)
			}
		})
	}
}

func TestLoadLockMissingFile(t *testing.T) {
	lock, err := LoadLock(filepath.Join(t.TempDir(), "does-not-exist.json"))
	if err != nil {
		t.Fatalf("LoadLock(missing) error = %v, want nil", err)
	}
	if got := lock.InferSource("anything", nil); got != DefaultLocalSource {
		t.Fatalf("InferSource() = %q, want %q", got, DefaultLocalSource)
	}
}

func TestMigrateRejectsSourceInsideVault(t *testing.T) {
	vaultRoot := t.TempDir()
	existing := createTestSkill(t, vaultRoot, "local", "dup")
	v, err := Open(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}

	_, err = v.Migrate(existing, "local", "dup", func(string) (bool, error) {
		return true, nil
	})
	if err == nil {
		t.Fatalf("expected Migrate to reject source inside vault")
	}
	if _, statErr := os.Stat(filepath.Join(existing, SkillFileName)); statErr != nil {
		t.Fatalf("existing vault skill must not be deleted: %v", statErr)
	}
}

func TestMigrateRollsBackBackupOnMoveFailure(t *testing.T) {
	vaultRoot := t.TempDir()
	existing := createTestSkill(t, vaultRoot, "local", "keep")
	v, err := Open(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}

	// Passing a non-existent srcDir forces moveDir to fail after backing up dstDir.
	missingSrc := filepath.Join(t.TempDir(), "does-not-exist")
	_, err = v.Migrate(missingSrc, "local", "keep", func(string) (bool, error) {
		return true, nil
	})
	if err == nil {
		t.Fatalf("expected error when srcDir does not exist")
	}

	data, readErr := os.ReadFile(filepath.Join(existing, SkillFileName))
	if readErr != nil || string(data) != "# keep" {
		t.Fatalf("existing vault skill should be restored on failure, got %q (err=%v)", string(data), readErr)
	}
}

func TestCopyDirPreservesFilesSubdirsAndSymlinks(t *testing.T) {
	src := t.TempDir()
	sub := filepath.Join(src, "scripts")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, SkillFileName), []byte("# copied"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", filepath.Join(sub, "alias.sh")); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "copied-skill")
	if err := copyDir(src, dst); err != nil {
		t.Fatalf("copyDir() error = %v", err)
	}

	gotLink, err := os.Readlink(filepath.Join(dst, "scripts", "alias.sh"))
	if err != nil || gotLink != "run.sh" {
		t.Fatalf("copied symlink = %q (err=%v), want %q", gotLink, err, "run.sh")
	}
	data, err := os.ReadFile(filepath.Join(dst, SkillFileName))
	if err != nil || string(data) != "# copied" {
		t.Fatalf("copied SKILL.md = %q (err=%v)", string(data), err)
	}
}

func TestInstallDirFreshStripsGitAndPreservesSource(t *testing.T) {
	vaultRoot := t.TempDir()
	v, err := Init(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}

	srcDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(srcDir, ".git", "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, SkillFileName), []byte("# hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sub", "tool.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := v.InstallDir(srcDir, "acme", "demo", nil)
	if err != nil {
		t.Fatalf("InstallDir() error = %v", err)
	}
	if res.Skipped || res.Overwritten || !res.StrippedGit {
		t.Fatalf("unexpected InstallDir result: %+v", res)
	}
	if res.Skill.Ref != "acme/demo" {
		t.Fatalf("Skill.Ref = %q, want %q", res.Skill.Ref, "acme/demo")
	}

	// Destination has SKILL.md and executable bit, but NO .git.
	gotContent, err := os.ReadFile(filepath.Join(res.Skill.Path, SkillFileName))
	if err != nil || string(gotContent) != "# hello" {
		t.Fatalf("installed SKILL.md = %q (err=%v)", string(gotContent), err)
	}
	if _, err := os.Lstat(filepath.Join(res.Skill.Path, ".git")); !os.IsNotExist(err) {
		t.Fatalf("expected .git stripped from installed skill")
	}
	info, err := os.Stat(filepath.Join(res.Skill.Path, "sub", "tool.sh"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable bit preserved on sub/tool.sh, err=%v mode=%v", err, info.Mode())
	}

	// Source directory (including its .git) must remain completely untouched.
	if _, err := os.Stat(filepath.Join(srcDir, ".git", "HEAD")); err != nil {
		t.Fatalf("expected srcDir .git preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, SkillFileName)); err != nil {
		t.Fatalf("expected srcDir SKILL.md preserved: %v", err)
	}
}

func TestInstallDirOverwriteDeclineConfirmAndRollback(t *testing.T) {
	vaultRoot := t.TempDir()
	existing := createTestSkill(t, vaultRoot, "acme", "demo")
	v, err := Open(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}

	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, SkillFileName), []byte("# updated"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Decline overwrite -> Skipped=true, existing preserved.
	res, err := v.InstallDir(srcDir, "acme", "demo", func(ref string) (bool, error) {
		if ref != "acme/demo" {
			t.Fatalf("confirmOverwrite ref = %q, want acme/demo", ref)
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("InstallDir(decline) error = %v", err)
	}
	if !res.Skipped || res.Overwritten {
		t.Fatalf("expected Skipped=true Overwritten=false, got %+v", res)
	}
	data, _ := os.ReadFile(filepath.Join(existing, SkillFileName))
	if string(data) != "# demo" {
		t.Fatalf("existing skill modified on decline: %q", string(data))
	}

	// 2. Copy failure (missing srcDir) -> returns error and existing skill untouched.
	_, err = v.InstallDir(filepath.Join(t.TempDir(), "missing"), "acme", "demo", func(string) (bool, error) {
		return true, nil
	})
	if err == nil {
		t.Fatalf("expected error for missing srcDir")
	}
	data, _ = os.ReadFile(filepath.Join(existing, SkillFileName))
	if string(data) != "# demo" {
		t.Fatalf("existing skill damaged after copy failure: %q", string(data))
	}

	// 3. Swap failure during atomic rename -> restores backup cleanly.
	origRename := osRename
	t.Cleanup(func() { osRename = origRename })
	calls := 0
	osRename = func(oldpath, newpath string) error {
		calls++
		if calls == 2 { // 1st rename is dst -> backup, 2nd is stage -> dst
			return os.ErrPermission
		}
		return origRename(oldpath, newpath)
	}
	_, err = v.InstallDir(srcDir, "acme", "demo", func(string) (bool, error) {
		return true, nil
	})
	osRename = origRename
	if err == nil {
		t.Fatalf("expected error when swap rename fails")
	}
	data, err = os.ReadFile(filepath.Join(existing, SkillFileName))
	if err != nil || string(data) != "# demo" {
		t.Fatalf("expected backup restored on swap failure, got %q (err=%v)", string(data), err)
	}

	// 4. Confirm overwrite -> succeeds and replaces content.
	res, err = v.InstallDir(srcDir, "acme", "demo", func(string) (bool, error) {
		return true, nil
	})
	if err != nil {
		t.Fatalf("InstallDir(confirm) error = %v", err)
	}
	if res.Skipped || !res.Overwritten {
		t.Fatalf("expected Skipped=false Overwritten=true, got %+v", res)
	}
	data, _ = os.ReadFile(filepath.Join(existing, SkillFileName))
	if string(data) != "# updated" {
		t.Fatalf("installed SKILL.md = %q, want # updated", string(data))
	}
}

func TestInstallDirRejectsInvalidSegmentsAndInsideVault(t *testing.T) {
	vaultRoot := t.TempDir()
	existing := createTestSkill(t, vaultRoot, "acme", "demo")
	v, err := Open(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.InstallDir(existing, "acme", "other", nil); err == nil {
		t.Fatalf("expected error when srcDir is inside vault")
	}
	if _, err := v.InstallDir(t.TempDir(), "../bad", "demo", nil); err == nil {
		t.Fatalf("expected error for invalid source segment")
	}
	if _, err := v.InstallDir(t.TempDir(), "acme", ".hidden", nil); err == nil {
		t.Fatalf("expected error for dot-prefixed skill name")
	}
	if _, err := v.InstallDir(t.TempDir(), "acme", "demo\x1b", nil); err == nil {
		t.Fatalf("expected error for control-char skill name")
	}
}

func TestInstallDirRejectsSymlinkRootEscapingSymlinksAndNonRegularFiles(t *testing.T) {
	vaultRoot := t.TempDir()
	v, err := Init(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}

	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Symlinked skill root -> rejected.
	realSrc := t.TempDir()
	if err := os.WriteFile(filepath.Join(realSrc, SkillFileName), []byte("# real\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkSrc := filepath.Join(t.TempDir(), "link-root")
	if err := os.Symlink(realSrc, linkSrc); err != nil {
		t.Fatal(err)
	}
	if _, err := v.InstallDir(linkSrc, "acme", "symroot", nil); err == nil {
		t.Fatalf("expected InstallDir to reject symlink root")
	}

	// 2. Intra-skill relative symlink -> succeeds.
	safeSrc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(safeSrc, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(safeSrc, SkillFileName), []byte("# safe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(safeSrc, "scripts", "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", filepath.Join(safeSrc, "scripts", "alias.sh")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.InstallDir(safeSrc, "acme", "safe", nil); err != nil {
		t.Fatalf("expected intra-skill relative symlink to succeed, got %v", err)
	}

	// 3. Absolute symlink inside skill -> rejected.
	absSrc := t.TempDir()
	if err := os.WriteFile(filepath.Join(absSrc, SkillFileName), []byte("# abs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(absSrc, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.InstallDir(absSrc, "acme", "abs-evil", nil); err == nil {
		t.Fatalf("expected InstallDir to reject absolute symlink")
	}

	// 4. Relative ../ escaping symlink -> rejected.
	relSrc := t.TempDir()
	if err := os.WriteFile(filepath.Join(relSrc, SkillFileName), []byte("# rel\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside.txt", filepath.Join(relSrc, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.InstallDir(relSrc, "acme", "rel-evil", nil); err == nil {
		t.Fatalf("expected InstallDir to reject ../ escaping symlink")
	}

	// 5. Chained relative symlink escaping skill root (both existing and non-existing targets) -> rejected.
	for _, tc := range []struct {
		name   string
		target string
	}{
		{"chained existing parent", "sub/.."},
		{"chained non-existing outside", "sub/../nonexistent-outside"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chainSrc := t.TempDir()
			if err := os.MkdirAll(filepath.Join(chainSrc, "a"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(chainSrc, SkillFileName), []byte("# chain\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("..", filepath.Join(chainSrc, "a", "sub")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.target, filepath.Join(chainSrc, "a", "escape")); err != nil {
				t.Fatal(err)
			}
			if _, err := v.InstallDir(chainSrc, "acme", "chain-evil", nil); err == nil {
				t.Fatalf("expected InstallDir to reject chained escaping symlink (%s)", tc.name)
			}
		})
	}

	// 6. Non-regular file (FIFO named pipe) -> rejected cleanly without hanging.
	fifoSrc := t.TempDir()
	if err := os.WriteFile(filepath.Join(fifoSrc, SkillFileName), []byte("# fifo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fifoPath := filepath.Join(fifoSrc, "pipe")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo failed: %v", err)
	}
	if _, err := v.InstallDir(fifoSrc, "acme", "fifo-evil", nil); err == nil {
		t.Fatalf("expected InstallDir to reject FIFO non-regular file")
	}
}

func TestInstallDirRestoreBackupPreservesOnRollbackFailureAndCleansEmptySource(t *testing.T) {
	vaultRoot := t.TempDir()
	v, err := Init(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}
	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, SkillFileName), []byte("# new\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Fresh install into new source where final rename fails -> empty <source> dir cleaned up.
	origRename := osRename
	t.Cleanup(func() { osRename = origRename })
	osRename = func(oldpath, newpath string) error {
		return os.ErrPermission
	}
	if _, err := v.InstallDir(srcDir, "brandnew", "demo", nil); err == nil {
		t.Fatalf("expected error when final rename fails")
	}
	if _, err := os.Stat(filepath.Join(vaultRoot, "brandnew")); !os.IsNotExist(err) {
		t.Fatalf("expected empty sourceDir brandnew cleaned up on install failure, err=%v", err)
	}

	// 2. Overwrite where BOTH swap rename AND restoreBackup rename fail -> backup preserved & error names backup path.
	osRename = origRename
	createTestSkill(t, vaultRoot, "acme", "precious")

	calls := 0
	osRename = func(oldpath, newpath string) error {
		calls++
		if calls == 1 { // dst -> backup succeeds
			return origRename(oldpath, newpath)
		}
		// Both stage -> dst (call 2) and backup -> dst (call 3) fail.
		return os.ErrPermission
	}
	_, err = v.InstallDir(srcDir, "acme", "precious", func(string) (bool, error) {
		return true, nil
	})
	osRename = origRename
	if err == nil || !strings.Contains(err.Error(), "backup preserved at") {
		t.Fatalf("expected error mentioning preserved backup path, got %v", err)
	}

	// Verify backup directory still exists on disk with original SKILL.md intact.
	matches, globErr := filepath.Glob(filepath.Join(vaultRoot, "acme", ".skl-backup-*", "precious", SkillFileName))
	if globErr != nil || len(matches) != 1 {
		t.Fatalf("expected preserved backup SKILL.md on rollback failure, matches=%v err=%v", matches, globErr)
	}
	data, readErr := os.ReadFile(matches[0])
	if readErr != nil || string(data) != "# precious" {
		t.Fatalf("preserved backup content = %q (err=%v), want '# precious'", string(data), readErr)
	}
}

func TestRemoveSkillPrunesEmptySourceOnly(t *testing.T) {
	vaultRoot := t.TempDir()
	createTestSkill(t, vaultRoot, "acme", "one")
	createTestSkill(t, vaultRoot, "acme", "two")
	v, err := Open(vaultRoot)
	if err != nil {
		t.Fatal(err)
	}

	// Removing absent skill returns removed=false, err=nil.
	removed, err := v.RemoveSkill("acme", "missing")
	if err != nil || removed {
		t.Fatalf("RemoveSkill(missing) = (%v, %v), want (false, nil)", removed, err)
	}

	// Invalid segments return error.
	if _, err := v.RemoveSkill("..", "one"); err == nil {
		t.Fatalf("expected error for invalid source segment")
	}

	// Remove first skill: acme/ still has "two", so acme/ must remain.
	removed, err = v.RemoveSkill("acme", "one")
	if err != nil || !removed {
		t.Fatalf("RemoveSkill(acme/one) = (%v, %v), want (true, nil)", removed, err)
	}
	if _, err := os.Stat(filepath.Join(vaultRoot, "acme", "one")); !os.IsNotExist(err) {
		t.Fatalf("expected acme/one removed")
	}
	if _, err := os.Stat(filepath.Join(vaultRoot, "acme")); err != nil {
		t.Fatalf("expected non-empty acme dir to remain: %v", err)
	}

	// Remove second skill: acme/ becomes empty and must be pruned, while v.Root remains.
	removed, err = v.RemoveSkill("acme", "two")
	if err != nil || !removed {
		t.Fatalf("RemoveSkill(acme/two) = (%v, %v), want (true, nil)", removed, err)
	}
	if _, err := os.Stat(filepath.Join(vaultRoot, "acme")); !os.IsNotExist(err) {
		t.Fatalf("expected empty acme dir pruned")
	}
	if _, err := os.Stat(vaultRoot); err != nil {
		t.Fatalf("vault root must never be removed: %v", err)
	}
}

func TestInferRepoURLAndMatchesSource(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), ".skill-lock.json")
	lockJSON := `{
  "version": 3,
  "skills": {
    "spec": { "source": "addyosmani/agent-skills" },
    "plan": { "source": "addyosmani/agent-skills", "sourceUrl": "https://github.com/addyosmani/agent-skills" },
    "gitlab-sk": { "source": "acme/kit", "sourceUrl": "https://gitlab.com/acme/kit.git" },
    "gitlab-sub": { "sourceUrl": "https://gitlab.com/group/subgroup/kit.git" },
    "ssh-sk": { "source": "git@github.com:org/repo.git" },
    "file-sk": { "source": "addyosmani/agent-skills", "sourceUrl": "file:///tmp/local-mirror" },
    "cred-sk": { "sourceUrl": "https://oauth2:secret@gitlab.com/acme/kit.git" },
    "ssh-flag": { "sourceUrl": "git@-oProxyCommand=id:acme/kit.git" },
    "local-sk": { "source": "/Users/me/custom", "sourceType": "local" },
    "bad-single": { "source": "onlyowner" },
    "bad-flag": { "sourceUrl": "--upload-pack=evil" }
  }
}`
	if err := os.WriteFile(lockPath, []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}

	urlTests := []struct {
		skill string
		want  string
	}{
		{"spec", "https://github.com/addyosmani/agent-skills.git"},
		{"plan", "https://github.com/addyosmani/agent-skills.git"},
		{"gitlab-sk", "https://gitlab.com/acme/kit.git"},
		{"gitlab-sub", "https://gitlab.com/group/subgroup/kit.git"},
		{"ssh-sk", "git@github.com:org/repo.git"},
		{"file-sk", "file:///tmp/local-mirror"},
		{"cred-sk", ""},
		{"ssh-flag", ""},
		{"local-sk", ""},
		{"bad-single", ""},
		{"bad-flag", ""},
		{"unknown", ""},
	}
	for _, tt := range urlTests {
		if got := lock.InferRepoURL(tt.skill); got != tt.want {
			t.Errorf("InferRepoURL(%q) = %q, want %q", tt.skill, got, tt.want)
		}
	}

	matchTests := []struct {
		skill  string
		source string
		want   bool
	}{
		{"spec", "addyosmani", true},
		{"spec", "addyosmani--agent-skills", true},
		{"spec", "other-owner", false},
		{"spec", "local", false},
		{"file-sk", "addyosmani", true},
		{"file-sk", "addyosmani--agent-skills", true},
		{"gitlab-sub", "subgroup", true},
		{"gitlab-sub", "subgroup--kit", true},
		{"gitlab-sub", "group", false},
		{"cred-sk", "acme", false},
		{"ssh-flag", "acme", false},
		{"local-sk", "local", false},
		{"unknown", "addyosmani", false},
	}
	for _, tt := range matchTests {
		if got := lock.MatchesSource(tt.skill, tt.source); got != tt.want {
			t.Errorf("MatchesSource(%q, %q) = %v, want %v", tt.skill, tt.source, got, tt.want)
		}
	}
}
