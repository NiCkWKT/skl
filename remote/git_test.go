package remote

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func createTestGitRepo(t *testing.T) (repoURL string, mainSHA, branchSHA, lightTagSHA, annotTagSHA string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "origin-repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	runTestGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-m", "initial commit")
	lightTagSHA = runTestGit(t, dir, "rev-parse", "HEAD")
	runTestGit(t, dir, "tag", "v1.0.0")

	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-m", "second commit")
	annotTagSHA = runTestGit(t, dir, "rev-parse", "HEAD")
	runTestGit(t, dir, "tag", "-a", "v2.0.0", "-m", "release v2.0.0")

	// Add one more commit on main after tags.
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# main head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-m", "third commit on main")
	mainSHA = runTestGit(t, dir, "rev-parse", "HEAD")

	// Create a feature branch with its own commit, then switch back to main.
	runTestGit(t, dir, "checkout", "-b", "dev")
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# dev branch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-m", "dev commit")
	branchSHA = runTestGit(t, dir, "rev-parse", "HEAD")
	runTestGit(t, dir, "checkout", "main")

	return "file://" + filepath.ToSlash(dir), mainSHA, branchSHA, lightTagSHA, annotTagSHA
}

func TestExecGitMissingBinary(t *testing.T) {
	g := &ExecGit{GitBinary: "skl-nonexistent-git-binary-for-test"}
	_, err := g.LSRemote(context.Background(), "file:///tmp/unused", "")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "git") {
		t.Fatalf("expected clear missing git error, got %v", err)
	}
}

func TestLSRemote(t *testing.T) {
	repoURL, mainSHA, branchSHA, lightTagSHA, annotTagSHA := createTestGitRepo(t)
	g := &ExecGit{}
	ctx := context.Background()

	// Default HEAD
	got, err := g.LSRemote(ctx, repoURL, "")
	if err != nil || got != mainSHA {
		t.Fatalf("LSRemote(HEAD) = (%q, %v), want (%q, nil)", got, err, mainSHA)
	}

	// Branch
	got, err = g.LSRemote(ctx, repoURL, "dev")
	if err != nil || got != branchSHA {
		t.Fatalf("LSRemote(dev) = (%q, %v), want (%q, nil)", got, err, branchSHA)
	}

	// Lightweight tag
	got, err = g.LSRemote(ctx, repoURL, "v1.0.0")
	if err != nil || got != lightTagSHA {
		t.Fatalf("LSRemote(v1.0.0) = (%q, %v), want (%q, nil)", got, err, lightTagSHA)
	}

	// Annotated tag must peel to commit SHA (matching rev-parse HEAD), not tag object SHA.
	got, err = g.LSRemote(ctx, repoURL, "v2.0.0")
	if err != nil || got != annotTagSHA {
		t.Fatalf("LSRemote(v2.0.0 annotated) = (%q, %v), want commit SHA (%q, nil)", got, err, annotTagSHA)
	}

	// Missing ref returns error.
	if _, err := g.LSRemote(ctx, repoURL, "does-not-exist"); err == nil {
		t.Fatalf("expected error for missing ref")
	}

	// Unreachable repo returns error.
	if _, err := g.LSRemote(ctx, "file:///definitely/does/not/exist/repo", ""); err == nil {
		t.Fatalf("expected error for unreachable repo")
	}

	// Leading '-' flag injection, ext:: helper, and glob ref rejected.
	if _, err := g.LSRemote(ctx, "--upload-pack=evil", ""); err == nil {
		t.Fatalf("expected error for flag-like repo arg")
	}
	if _, err := g.LSRemote(ctx, "ext::sh -c echo", ""); err == nil {
		t.Fatalf("expected error for ext:: remote helper repo arg")
	}
	if _, err := g.LSRemote(ctx, repoURL, "*"); err == nil {
		t.Fatalf("expected error for wildcard glob ref")
	}
}

func TestCloneRevParseHEADAndIsDetachedHEAD(t *testing.T) {
	repoURL, mainSHA, branchSHA, lightTagSHA, annotTagSHA := createTestGitRepo(t)
	g := &ExecGit{}
	ctx := context.Background()

	cases := []struct {
		name         string
		ref          string
		wantSHA      string
		wantContent  string
		wantDetached bool
	}{
		{"default branch", "", mainSHA, "# main head\n", false},
		{"named branch", "dev", branchSHA, "# dev branch\n", false},
		{"lightweight tag", "v1.0.0", lightTagSHA, "# v1\n", true},
		{"annotated tag", "v2.0.0", annotTagSHA, "# v2\n", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "clone")
			if err := g.Clone(ctx, repoURL, tc.ref, dst); err != nil {
				t.Fatalf("Clone(%q) error = %v", tc.ref, err)
			}
			gotSHA, err := g.RevParseHEAD(ctx, dst)
			if err != nil {
				t.Fatalf("RevParseHEAD() error = %v", err)
			}
			if gotSHA != tc.wantSHA {
				t.Fatalf("RevParseHEAD() = %q, want %q", gotSHA, tc.wantSHA)
			}
			detached, err := g.IsDetachedHEAD(ctx, dst)
			if err != nil {
				t.Fatalf("IsDetachedHEAD() error = %v", err)
			}
			if detached != tc.wantDetached {
				t.Fatalf("IsDetachedHEAD() = %v, want %v", detached, tc.wantDetached)
			}
			data, err := os.ReadFile(filepath.Join(dst, "SKILL.md"))
			if err != nil || string(data) != tc.wantContent {
				t.Fatalf("SKILL.md = %q (err=%v), want %q", string(data), err, tc.wantContent)
			}
		})
	}

	// Non-git dir error formatting must say "git rev-parse:" (not "git -C:" or "git -c:").
	nonGitDir := t.TempDir()
	_, err := g.RevParseHEAD(ctx, nonGitDir)
	if err == nil {
		t.Fatalf("expected RevParseHEAD error for non-git dir")
	}
	if !strings.HasPrefix(err.Error(), "git rev-parse:") {
		t.Fatalf("RevParseHEAD error = %q, want prefix 'git rev-parse:'", err.Error())
	}
	if _, err := g.IsDetachedHEAD(ctx, nonGitDir); err == nil {
		t.Fatalf("expected IsDetachedHEAD error for non-git dir")
	}

	// Leading whitespace + '-' rejected in Clone/RevParseHEAD/IsDetachedHEAD.
	if err := g.Clone(ctx, repoURL, "", " -evil"); err == nil {
		t.Fatalf("expected Clone error for whitespace-prefixed dash dstDir")
	}
	if _, err := g.RevParseHEAD(ctx, " -evil"); err == nil {
		t.Fatalf("expected RevParseHEAD error for whitespace-prefixed dash repoDir")
	}
	if _, err := g.IsDetachedHEAD(ctx, " -evil"); err == nil {
		t.Fatalf("expected IsDetachedHEAD error for whitespace-prefixed dash repoDir")
	}
}

func TestExecGitSpecialCharFileURLOffline(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work #1 100% ?q", "my repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# special\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-m", "init")
	wantSHA := runTestGit(t, dir, "rev-parse", "HEAD")

	spec, err := ParseSource(dir, "")
	if err != nil {
		t.Fatalf("ParseSource(%q) error = %v", dir, err)
	}

	g := &ExecGit{}
	ctx := context.Background()
	gotSHA, err := g.LSRemote(ctx, spec.RepoURL, "")
	if err != nil || gotSHA != wantSHA {
		t.Fatalf("LSRemote(%q) = (%q, %v), want (%q, nil)", spec.RepoURL, gotSHA, err, wantSHA)
	}

	dst := filepath.Join(t.TempDir(), "cloned")
	if err := g.Clone(ctx, spec.RepoURL, "", dst); err != nil {
		t.Fatalf("Clone(%q) error = %v", spec.RepoURL, err)
	}
	data, err := os.ReadFile(filepath.Join(dst, "SKILL.md"))
	if err != nil || string(data) != "# special\n" {
		t.Fatalf("cloned SKILL.md = %q (err=%v)", string(data), err)
	}
}
