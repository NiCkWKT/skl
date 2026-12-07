package linker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncGitExcludeFromSubdirAndCleanup(t *testing.T) {
	repoRoot := t.TempDir()
	gitInfoDir := filepath.Join(repoRoot, ".git", "info")
	subDir := filepath.Join(repoRoot, "pkg", "nested")
	if err := os.MkdirAll(gitInfoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	excludePath := filepath.Join(gitInfoDir, "exclude")
	if err := os.WriteFile(excludePath, []byte("# user comment\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	agentsTarget := filepath.Join(repoRoot, ".agents", "skills")
	updated, err := SyncGitExclude(subDir, agentsTarget, []string{"spec", "plan"})
	if err != nil {
		t.Fatalf("SyncGitExclude() error = %v", err)
	}
	if !updated {
		t.Fatalf("expected updated = true")
	}

	data, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{"# user comment", "*.log", "/.agents/skills/plan", "/.agents/skills/spec"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in exclude file:\n%s", want, got)
		}
	}

	// Update to only "spec" -> "plan" must disappear.
	if _, err := SyncGitExclude(subDir, agentsTarget, []string{"spec"}); err != nil {
		t.Fatalf("SyncGitExclude(update) error = %v", err)
	}
	data, _ = os.ReadFile(excludePath)
	if strings.Contains(string(data), "/.agents/skills/plan") {
		t.Fatalf("expected removed skill to be cleared from exclude:\n%s", string(data))
	}

	// Clear all -> managed block removed, user lines preserved.
	if _, err := SyncGitExclude(subDir, agentsTarget, nil); err != nil {
		t.Fatalf("SyncGitExclude(clear) error = %v", err)
	}
	data, _ = os.ReadFile(excludePath)
	wantFinal := "# user comment\n*.log\n"
	if string(data) != wantFinal {
		t.Fatalf("exclude after clear = %q, want %q", string(data), wantFinal)
	}
}

func TestSyncGitExcludeNonGitDir(t *testing.T) {
	dir := t.TempDir()
	updated, err := SyncGitExclude(dir, filepath.Join(dir, ".agents", "skills"), []string{"spec"})
	if err != nil {
		t.Fatalf("SyncGitExclude(non-git) error = %v", err)
	}
	if updated {
		t.Fatalf("expected updated = false outside git repo")
	}
}
