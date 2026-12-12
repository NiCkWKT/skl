package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/remote"
	"github.com/nickwkt/skl/vault"
)

func TestRmValidationConfirmationAndCleanup(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "kit", map[string]string{
		"skills/plan/SKILL.md": "# plan\n",
		"skills/spec/SKILL.md": "# spec\n",
	})

	// Install plan and spec into vault and mount into claude & agents.
	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		all:     true,
		source:  "acme",
		targets: []string{"claude", "agents"},
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	// Place a real non-symlink file in claude target to ensure rm NEVER touches it.
	realFile := filepath.Join(ws.claudeSkills, "keep-me.txt")
	if err := os.WriteFile(realFile, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Validation before mutation: one valid + one unknown ref must error without deleting the valid skill!
	out.Reset()
	if err := runRm(strings.NewReader(""), &out, ws.opts, []string{"acme/plan", "acme/does-not-exist"}, true, false); err == nil {
		t.Fatalf("expected error when any arg is unknown")
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, "acme", "plan", "SKILL.md")); err != nil {
		t.Fatalf("valid skill must not be deleted when batch validation fails: %v", err)
	}

	// Invalid format rejected up front.
	if err := runRm(strings.NewReader(""), &out, ws.opts, []string{"not-two-levels"}, true, false); err == nil {
		t.Fatalf("expected error for invalid skill ref format")
	}

	// 2. Non-TTY without --yes must abort with error.
	out.Reset()
	if err := runRm(strings.NewReader("y\n"), &out, ws.opts, []string{"acme/plan"}, false, false); err == nil {
		t.Fatalf("expected error in non-TTY mode without --yes")
	}

	// 3. Interactive decline ('n') preserves everything.
	out.Reset()
	if err := runRm(strings.NewReader("n\n"), &out, ws.opts, []string{"acme/plan"}, false, true); err != nil {
		t.Fatalf("runRm(decline) error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, "acme", "plan", "SKILL.md")); err != nil {
		t.Fatalf("skill must be preserved on decline: %v", err)
	}

	// 4. Interactive confirm ('y') removes acme/plan while keeping acme/ (since acme/spec remains).
	out.Reset()
	if err := runRm(strings.NewReader("y\n"), &out, ws.opts, []string{"acme/plan"}, false, true); err != nil {
		t.Fatalf("runRm(confirm) error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, "acme", "plan")); !os.IsNotExist(err) {
		t.Fatalf("expected acme/plan deleted from vault")
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, "acme")); err != nil {
		t.Fatalf("expected acme source dir kept while acme/spec remains: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(ws.claudeSkills, "plan")); !os.IsNotExist(err) {
		t.Fatalf("expected claude/plan symlink removed")
	}
	if _, err := os.Lstat(filepath.Join(ws.agentsSkills, "plan")); !os.IsNotExist(err) {
		t.Fatalf("expected agents/plan symlink removed")
	}

	// 5. Remove final skill acme/spec with --yes: prunes empty acme/ dir, updates lock.toml & manifest.toml,
	//    cleans symlinks, and leaves real non-symlink file untouched!
	out.Reset()
	if err := runRm(strings.NewReader(""), &out, ws.opts, []string{"acme/spec"}, true, false); err != nil {
		t.Fatalf("runRm(--yes) error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, "acme")); !os.IsNotExist(err) {
		t.Fatalf("expected empty acme source dir pruned")
	}
	if _, err := os.Lstat(filepath.Join(ws.claudeSkills, "spec")); !os.IsNotExist(err) {
		t.Fatalf("expected claude/spec symlink removed")
	}
	if data, err := os.ReadFile(realFile); err != nil || string(data) != "precious" {
		t.Fatalf("real non-symlink file in target must remain untouched: %q (err=%v)", string(data), err)
	}

	lf, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(lf.Skills) != 0 {
		t.Fatalf("expected empty lock.toml after removing all remote skills, got %+v", lf.Skills)
	}
	m, err := manifest.Load(filepath.Join(ws.vaultDir, manifest.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if m.HasSkill("acme/plan") || m.HasSkill("acme/spec") {
		t.Fatalf("expected removed skills absent from manifest.toml: %+v", m.Targets)
	}
}

func TestRmLocalSkillDoesNotCreateEmptyLockFile(t *testing.T) {
	ws := setupTestWorkspace(t)
	localSkill := filepath.Join(ws.vaultDir, "local", "scratch")
	if err := os.MkdirAll(localSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localSkill, "SKILL.md"), []byte("# scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runRm(strings.NewReader(""), &out, ws.opts, []string{"local/scratch"}, true, false); err != nil {
		t.Fatalf("runRm(local/scratch) error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, vault.LockFileName)); !os.IsNotExist(err) {
		t.Fatalf("removing local skill when lock.toml does not exist must not create lock.toml")
	}
}

func TestRmRejectsDotPrefixedRefUpFront(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "kit", map[string]string{
		"skills/plan/SKILL.md": "# plan\n",
	})

	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		source:  "acme",
		targets: []string{"claude"},
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	// Simulate a Git-tracked vault containing .git/hooks.
	if err := os.MkdirAll(filepath.Join(ws.vaultDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := runRm(strings.NewReader(""), &out, ws.opts, []string{"acme/plan", ".git/hooks"}, true, false); err == nil {
		t.Fatalf("expected error for dot-prefixed ref .git/hooks")
	}

	// Valid sibling skill acme/plan must NOT have been deleted because pre-validation caught .git/hooks!
	if _, err := os.Stat(filepath.Join(ws.vaultDir, "acme", "plan", "SKILL.md")); err != nil {
		t.Fatalf("acme/plan was deleted despite invalid sibling ref .git/hooks: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, ".git", "hooks")); err != nil {
		t.Fatalf(".git/hooks must not be removed: %v", err)
	}
}

func TestRmPartialBatchFailurePersistsAndSyncs(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod read-only test requires non-root user")
	}
	ws := setupTestWorkspace(t)
	repoA, _ := initLocalSkillRepo(t, "kit-a", map[string]string{
		"skills/one/SKILL.md": "# one\n",
	})
	repoB, _ := initLocalSkillRepo(t, "kit-b", map[string]string{
		"skills/two/SKILL.md": "# two\n",
	})

	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoA, addOptions{
		source:  "acme",
		targets: []string{"claude"},
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoB, addOptions{
		source:  "beta",
		targets: []string{"claude"},
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatal(err)
	}

	// Make <vault>/beta read-only so removing beta/two fails mid-loop after acme/one succeeds.
	betaDir := filepath.Join(ws.vaultDir, "beta")
	betaSkillDir := filepath.Join(betaDir, "two")
	if err := os.Chmod(betaSkillDir, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(betaDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(betaDir, 0o755)
		_ = os.Chmod(betaSkillDir, 0o755)
	})

	out.Reset()
	err := runRm(strings.NewReader(""), &out, ws.opts, []string{"acme/one", "beta/two"}, true, false)
	if err == nil {
		t.Fatalf("expected mid-loop removal error for read-only beta/two")
	}

	// acme/one was removed from disk: lock.toml, manifest.toml, and claude target MUST reflect its removal!
	lf, loadErr := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if _, ok := lf.Skills["acme/one"]; ok {
		t.Fatalf("expected acme/one removed from lock.toml on partial failure")
	}
	if _, ok := lf.Skills["beta/two"]; !ok {
		t.Fatalf("expected failed beta/two preserved in lock.toml")
	}
	m, mErr := manifest.Load(filepath.Join(ws.vaultDir, manifest.FileName))
	if mErr != nil {
		t.Fatal(mErr)
	}
	if m.HasSkill("acme/one") {
		t.Fatalf("expected acme/one removed from manifest.toml on partial failure")
	}
	if _, lstatErr := os.Lstat(filepath.Join(ws.claudeSkills, "one")); !os.IsNotExist(lstatErr) {
		t.Fatalf("expected claude/one symlink cleaned by sync on partial failure")
	}
}
