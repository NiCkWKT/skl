package linker

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func makeSkillDir(t *testing.T, vaultDir, source, name string) string {
	t.Helper()
	p := filepath.Join(vaultDir, source, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte("# "+name), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReconcileFullLifecycle(t *testing.T) {
	vaultDir := t.TempDir()
	targetDir := filepath.Join(t.TempDir(), "skills")

	specPath := makeSkillDir(t, vaultDir, "addyosmani", "spec")
	planPath := makeSkillDir(t, vaultDir, "addyosmani", "plan")
	altSpecPath := makeSkillDir(t, vaultDir, "other", "spec")

	// Pre-populate targetDir with:
	// 1. A non-symlink system directory (.system) -> must stay untouched.
	// 2. A dangling symlink -> must be cleaned.
	// 3. A valid non-vault symlink -> must stay untouched.
	// 4. A real directory conflicting with a desired mount -> must warn and stay untouched.
	if err := os.MkdirAll(filepath.Join(targetDir, ".system"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/dangling/path", filepath.Join(targetDir, "broken-link")); err != nil {
		t.Fatal(err)
	}
	externalDir := t.TempDir()
	if err := os.Symlink(externalDir, filepath.Join(targetDir, "ext-skill")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(targetDir, "real-conflict"), 0o755); err != nil {
		t.Fatal(err)
	}
	conflictVaultPath := makeSkillDir(t, vaultDir, "local", "real-conflict")

	// First reconcile: create spec, plan; clean broken-link; warn on real-conflict.
	rep, err := Reconcile(targetDir, vaultDir, []Mount{
		{LinkName: "spec", TargetPath: specPath},
		{LinkName: "plan", TargetPath: planPath},
		{LinkName: "real-conflict", TargetPath: conflictVaultPath},
	})
	if err != nil {
		t.Fatalf("Reconcile() #1 error = %v", err)
	}

	if diff := cmp.Diff([]string{"plan", "spec"}, rep.Created); diff != "" {
		t.Fatalf("Created mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"broken-link"}, rep.BrokenCleaned); diff != "" {
		t.Fatalf("BrokenCleaned mismatch (-want +got):\n%s", diff)
	}
	if len(rep.Warnings) != 1 {
		t.Fatalf("expected 1 warning for real-conflict, got %v", rep.Warnings)
	}

	// Verify symlinks are absolute and point to vault.
	gotTarget, err := os.Readlink(filepath.Join(targetDir, "spec"))
	if err != nil {
		t.Fatal(err)
	}
	if gotTarget != specPath {
		t.Fatalf("spec symlink target = %q, want %q", gotTarget, specPath)
	}

	// Verify .system and ext-skill are still intact.
	if _, err := os.Stat(filepath.Join(targetDir, ".system")); err != nil {
		t.Fatalf(".system should remain intact: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(targetDir, "ext-skill")); err != nil {
		t.Fatalf("ext-skill should remain intact: %v", err)
	}

	// Second reconcile (idempotency): no changes.
	rep2, err := Reconcile(targetDir, vaultDir, []Mount{
		{LinkName: "spec", TargetPath: specPath},
		{LinkName: "plan", TargetPath: planPath},
	})
	if err != nil {
		t.Fatalf("Reconcile() #2 error = %v", err)
	}
	if len(rep2.Created)+len(rep2.Updated)+len(rep2.Removed)+len(rep2.BrokenCleaned) != 0 {
		t.Fatalf("expected idempotent reconcile, got %+v", rep2)
	}

	// Third reconcile: repoint spec -> altSpecPath, remove plan.
	rep3, err := Reconcile(targetDir, vaultDir, []Mount{
		{LinkName: "spec", TargetPath: altSpecPath},
	})
	if err != nil {
		t.Fatalf("Reconcile() #3 error = %v", err)
	}
	if diff := cmp.Diff([]string{"spec"}, rep3.Updated); diff != "" {
		t.Fatalf("Updated mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"plan"}, rep3.Removed); diff != "" {
		t.Fatalf("Removed mismatch (-want +got):\n%s", diff)
	}

	gotTarget, err = os.Readlink(filepath.Join(targetDir, "spec"))
	if err != nil {
		t.Fatal(err)
	}
	if gotTarget != altSpecPath {
		t.Fatalf("repointed spec symlink = %q, want %q", gotTarget, altSpecPath)
	}
}

func TestReconcileMissingVaultSkillAndNonVaultCollision(t *testing.T) {
	vaultDir := t.TempDir()
	targetDir := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Pre-existing valid non-vault symlink colliding with a desired LinkName.
	externalDir := t.TempDir()
	if err := os.Symlink(externalDir, filepath.Join(targetDir, "ext")); err != nil {
		t.Fatal(err)
	}
	extVaultSkill := makeSkillDir(t, vaultDir, "local", "ext")
	missingVaultSkill := filepath.Join(vaultDir, "local", "missing")

	rep, err := Reconcile(targetDir, vaultDir, []Mount{
		{LinkName: "ext", TargetPath: extVaultSkill},
		{LinkName: "missing", TargetPath: missingVaultSkill},
	})
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(rep.Created)+len(rep.Updated) != 0 {
		t.Fatalf("expected no created/updated links, got %+v", rep)
	}
	if len(rep.Warnings) != 2 {
		t.Fatalf("expected 2 warnings (non-vault collision + missing vault skill), got %v", rep.Warnings)
	}

	// Non-vault symlink must remain untouched.
	gotExt, err := os.Readlink(filepath.Join(targetDir, "ext"))
	if err != nil || gotExt != externalDir {
		t.Fatalf("ext symlink = %q (err=%v), want %q", gotExt, err, externalDir)
	}
	// Missing vault skill must not create a broken symlink.
	if _, err := os.Lstat(filepath.Join(targetDir, "missing")); !os.IsNotExist(err) {
		t.Fatalf("expected no symlink created for missing vault skill")
	}
}

func TestReconcileRejectsInvalidAndDuplicateLinkNames(t *testing.T) {
	vaultDir := t.TempDir()
	targetDir := filepath.Join(t.TempDir(), "skills")
	specPath := makeSkillDir(t, vaultDir, "addyosmani", "spec")

	for _, badName := range []string{"", ".", "..", "../escape", "a/b"} {
		if _, err := Reconcile(targetDir, vaultDir, []Mount{{LinkName: badName, TargetPath: specPath}}); err == nil {
			t.Fatalf("Reconcile() expected error for invalid link name %q", badName)
		}
	}

	if _, err := Reconcile(targetDir, vaultDir, []Mount{
		{LinkName: "spec", TargetPath: specPath},
		{LinkName: "spec", TargetPath: specPath},
	}); err == nil {
		t.Fatalf("Reconcile() expected error for duplicate link name")
	}
}
