package remote

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func writeSkillFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverSkillsRootSingleSkill(t *testing.T) {
	repoDir := t.TempDir()
	writeSkillFile(t, repoDir)
	// Nested reference SKILL.md inside root skill must not be returned as another skill.
	writeSkillFile(t, filepath.Join(repoDir, "references", "example"))

	got, err := DiscoverSkills(repoDir, "my-skill-kit", "")
	if err != nil {
		t.Fatalf("DiscoverSkills(root) error = %v", err)
	}
	want := []DiscoveredSkill{
		{Name: "my-skill-kit", Subpath: ".", Dir: repoDir},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("DiscoverSkills(root) mismatch (-want +got):\n%s", diff)
	}
}

func TestDiscoverSkillsExplicitSubpath(t *testing.T) {
	repoDir := t.TempDir()
	specDir := filepath.Join(repoDir, "skills", "spec")
	writeSkillFile(t, specDir)

	got, err := DiscoverSkills(repoDir, "agent-skills", "skills/spec")
	if err != nil {
		t.Fatalf("DiscoverSkills(explicit) error = %v", err)
	}
	want := []DiscoveredSkill{
		{Name: "spec", Subpath: "skills/spec", Dir: specDir},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("DiscoverSkills(explicit) mismatch (-want +got):\n%s", diff)
	}

	// Missing SKILL.md in explicit subpath -> error.
	if err := os.MkdirAll(filepath.Join(repoDir, "skills", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := DiscoverSkills(repoDir, "agent-skills", "skills/empty"); err == nil {
		t.Fatalf("expected error when explicit subpath lacks SKILL.md")
	}

	// Traversal subpath -> error.
	if _, err := DiscoverSkills(repoDir, "agent-skills", "../escape"); err == nil {
		t.Fatalf("expected error for escaping explicit subpath")
	}
}

func TestDiscoverSkillsMonorepoFiltersAndSkipDir(t *testing.T) {
	repoDir := t.TempDir()

	// Valid skills (including .agents and .claude dot-dirs).
	pAgents := filepath.Join(repoDir, ".agents", "skills", "agent-one")
	pClaude := filepath.Join(repoDir, ".claude", "skills", "claude-one")
	pPlan := filepath.Join(repoDir, "skills", "plan")
	pSpec := filepath.Join(repoDir, "skills", "spec")
	writeSkillFile(t, pAgents)
	writeSkillFile(t, pClaude)
	writeSkillFile(t, pPlan)
	writeSkillFile(t, pSpec)

	// Nested SKILL.md inside a skill folder -> must be skipped via filepath.SkipDir!
	writeSkillFile(t, filepath.Join(pPlan, "references", "template"))

	// Directories that must be skipped.
	writeSkillFile(t, filepath.Join(repoDir, ".git", "hooks"))
	writeSkillFile(t, filepath.Join(repoDir, ".github", "workflows"))
	writeSkillFile(t, filepath.Join(repoDir, ".vscode", "ext"))
	writeSkillFile(t, filepath.Join(repoDir, "node_modules", "pkg"))
	writeSkillFile(t, filepath.Join(repoDir, "vendor", "dep"))

	got, err := DiscoverSkills(repoDir, "monorepo", "")
	if err != nil {
		t.Fatalf("DiscoverSkills(monorepo) error = %v", err)
	}

	want := []DiscoveredSkill{
		{Name: "agent-one", Subpath: ".agents/skills/agent-one", Dir: pAgents},
		{Name: "claude-one", Subpath: ".claude/skills/claude-one", Dir: pClaude},
		{Name: "plan", Subpath: "skills/plan", Dir: pPlan},
		{Name: "spec", Subpath: "skills/spec", Dir: pSpec},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("DiscoverSkills(monorepo) mismatch (-want +got):\n%s", diff)
	}
}

func TestDiscoverSkillsEmptyRepoReturnsError(t *testing.T) {
	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# nothing here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := DiscoverSkills(repoDir, "empty-repo", ""); err == nil {
		t.Fatalf("expected error when no skills found in repo")
	}
}

func TestResolveSubpathAndDiscoverRejectSymlinksAndControlChars(t *testing.T) {
	outside := t.TempDir()
	outsideSkill := filepath.Join(outside, "stolen")
	writeSkillFile(t, outsideSkill)
	outsideFile := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	repoDir := t.TempDir()
	realSkill := filepath.Join(repoDir, "skills", "real")
	writeSkillFile(t, realSkill)

	// 1. Symlinked skill directory pointing to another in-repo skill -> rejected by ResolveSubpath & explicit discovery.
	aliasSkill := filepath.Join(repoDir, "skills", "alias")
	if err := os.Symlink("real", aliasSkill); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveSubpath(repoDir, "skills/alias"); err == nil {
		t.Fatalf("expected ResolveSubpath to reject symlinked skill dir")
	}
	if _, err := DiscoverSkills(repoDir, "repo", "skills/alias"); err == nil {
		t.Fatalf("expected DiscoverSkills(explicit) to reject symlinked skill dir")
	}

	// 2. Symlinked intermediate parent directory pointing outside repo -> rejected.
	if err := os.Symlink(outside, filepath.Join(repoDir, "linked-parent")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveSubpath(repoDir, "linked-parent/stolen"); err == nil {
		t.Fatalf("expected ResolveSubpath to reject symlinked parent component")
	}

	// 3. SKILL.md symlink escaping skill directory -> rejected in both ResolveSubpath and monorepo walk.
	escapeSkillDir := filepath.Join(repoDir, "skills", "escape-md")
	if err := os.MkdirAll(escapeSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(escapeSkillDir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveSubpath(repoDir, "skills/escape-md"); err == nil {
		t.Fatalf("expected ResolveSubpath to reject escaping SKILL.md symlink")
	}

	// 4. Relative escaping SKILL.md symlink -> rejected.
	relEscapeDir := filepath.Join(repoDir, "skills", "rel-escape-md")
	if err := os.MkdirAll(relEscapeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../real/SKILL.md", filepath.Join(relEscapeDir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveSubpath(repoDir, "skills/rel-escape-md"); err == nil {
		t.Fatalf("expected ResolveSubpath to reject relative escaping SKILL.md symlink")
	}

	// 5. Intra-skill SKILL.md symlink (SKILL.md -> docs/SKILL.md) -> allowed!
	intraDir := filepath.Join(repoDir, "skills", "intra-md")
	writeSkillFile(t, filepath.Join(intraDir, "docs"))
	if err := os.Symlink(filepath.Join("docs", "SKILL.md"), filepath.Join(intraDir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if resolved, err := ResolveSubpath(repoDir, "skills/intra-md"); err != nil || resolved != intraDir {
		t.Fatalf("expected intra-skill SKILL.md symlink allowed, got (%q, %v)", resolved, err)
	}

	// 6. Control character in skill directory name -> skipped in walk and rejected in ResolveSubpath.
	ctrlDir := filepath.Join(repoDir, "skills", "demo\x1b[31m")
	writeSkillFile(t, ctrlDir)
	if _, err := ResolveSubpath(repoDir, "skills/demo\x1b[31m"); err == nil {
		t.Fatalf("expected ResolveSubpath to reject control characters")
	}

	got, err := DiscoverSkills(repoDir, "repo", "")
	if err != nil {
		t.Fatalf("DiscoverSkills(repo) error = %v", err)
	}
	want := []DiscoveredSkill{
		{Name: "intra-md", Subpath: "skills/intra-md", Dir: intraDir},
		{Name: "real", Subpath: "skills/real", Dir: realSkill},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("DiscoverSkills(repo) mismatch (-want +got):\n%s", diff)
	}

	// 7. Symlinked repo root itself -> rejected.
	linkRoot := filepath.Join(t.TempDir(), "repo-link")
	if err := os.Symlink(repoDir, linkRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveSubpath(linkRoot, "skills/real"); err == nil {
		t.Fatalf("expected ResolveSubpath to reject symlinked repo root")
	}
	if _, err := DiscoverSkills(linkRoot, "repo", ""); err == nil {
		t.Fatalf("expected DiscoverSkills to reject symlinked repo root")
	}
}
