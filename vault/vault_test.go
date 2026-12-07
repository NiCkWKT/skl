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
    "ssh-skill": { "source": "git@github.com:org/repo.git" }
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
		name         string
		skill        string
		repoConflict bool
		want         string
	}{
		{"owner from owner/repo", "spec", false, "addyosmani"},
		{"owner--repo when conflict flagged", "spec", true, "addyosmani--agent-skills"},
		{"owner--repo when already exists in vault", "ponytail", false, "acme--ponytail-kit"},
		{"ssh url source", "ssh-skill", false, "org"},
		{"unknown skill defaults to local", "my-custom", false, "local"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lock.InferSource(tt.skill, v, tt.repoConflict)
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
	if got := lock.InferSource("anything", nil, false); got != DefaultLocalSource {
		t.Fatalf("InferSource() = %q, want %q", got, DefaultLocalSource)
	}
}
