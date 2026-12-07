package vault

import (
	"os"
	"path/filepath"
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
