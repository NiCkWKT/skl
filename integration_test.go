package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/tui"
)

func TestFullWorkflowInitTidyPickSyncAndLocal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	vaultDir := filepath.Join(home, "skill-vault")
	agentsSkills := filepath.Join(home, ".agents", "skills")
	claudeSkills := filepath.Join(home, ".claude", "skills")
	cfgPath := filepath.Join(home, ".config", "skl", "config.toml")

	for _, d := range []string{agentsSkills, claudeSkills} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	opts := &appOptions{configPath: cfgPath}

	// 1. skl init
	var out bytes.Buffer
	if err := runInit(strings.NewReader(""), &out, opts, vaultDir); err != nil {
		t.Fatalf("runInit() error = %v", err)
	}

	// 2. Plant two real skills in ~/.agents/skills and run skl tidy.
	for _, name := range []string{"spec", "plan"} {
		d := filepath.Join(agentsSkills, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("# "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lockJSON := `{"version":3,"skills":{"spec":{"source":"addyosmani/agent-skills"},"plan":{"source":"addyosmani/agent-skills"}}}`
	if err := os.WriteFile(filepath.Join(home, ".agents", ".skill-lock.json"), []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := runTidy(strings.NewReader(""), &out, opts, ""); err != nil {
		t.Fatalf("runTidy() error = %v", err)
	}

	// 3. skl pick --target claude (simulated UI selecting only addyosmani/spec).
	out.Reset()
	err := runPick(&out, opts, home, "claude", false, func(uiOpts tui.Options) (tui.Result, error) {
		if !uiOpts.SkipTargetSelect || len(uiOpts.Targets) != 1 || uiOpts.Targets[0].Name != "claude" {
			t.Fatalf("unexpected uiOpts for --target claude: %+v", uiOpts)
		}
		return tui.Result{
			Confirmed: true,
			Target:    uiOpts.Targets[0],
			Entries:   []manifest.Entry{{SkillRef: "addyosmani/spec", LinkName: "spec"}},
		}, nil
	})
	if err != nil {
		t.Fatalf("runPick(global) error = %v", err)
	}

	// Verify claude has spec symlink and manifest.toml was updated.
	gotLink, err := os.Readlink(filepath.Join(claudeSkills, "spec"))
	if err != nil {
		t.Fatalf("expected claude/spec symlink: %v", err)
	}
	wantVaultSpec := filepath.Join(vaultDir, "addyosmani", "spec")
	if gotLink != wantVaultSpec {
		t.Fatalf("claude/spec = %q, want %q", gotLink, wantVaultSpec)
	}

	// 4. skl pick --local inside a project git repository (including a conflicting real dir).
	projectDir := filepath.Join(home, "work", "demo-repo")
	if err := os.MkdirAll(filepath.Join(projectDir, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-create a real directory named "spec" in project .agents/skills -> must be skipped and NOT added to exclude.
	if err := os.MkdirAll(filepath.Join(projectDir, ".agents", "skills", "spec"), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = runPick(&out, opts, projectDir, "agents", true, func(uiOpts tui.Options) (tui.Result, error) {
		return tui.Result{
			Confirmed: true,
			Target:    uiOpts.Targets[0],
			Entries: []manifest.Entry{
				{SkillRef: "addyosmani/plan", LinkName: "plan"},
				{SkillRef: "addyosmani/spec", LinkName: "spec"},
			},
		}, nil
	})
	if err != nil {
		t.Fatalf("runPick(local) error = %v", err)
	}

	// Verify local symlink created and .git/info/exclude updated only for mounted vault symlinks.
	localLink, err := os.Readlink(filepath.Join(projectDir, ".agents", "skills", "plan"))
	if err != nil {
		t.Fatalf("expected local plan symlink: %v", err)
	}
	if localLink != filepath.Join(vaultDir, "addyosmani", "plan") {
		t.Fatalf("local plan symlink = %q, want vault plan", localLink)
	}
	excludeData, err := os.ReadFile(filepath.Join(projectDir, ".git", "info", "exclude"))
	if err != nil {
		t.Fatalf("reading .git/info/exclude: %v", err)
	}
	if !strings.Contains(string(excludeData), "/.agents/skills/plan") {
		t.Fatalf("expected /.agents/skills/plan in exclude:\n%s", string(excludeData))
	}
	if strings.Contains(string(excludeData), "/.agents/skills/spec") {
		t.Fatalf("skipped real dir 'spec' must not be added to exclude:\n%s", string(excludeData))
	}

	// 5. Simulate fresh machine: delete claude/spec symlink and run skl sync to restore it.
	if err := os.Remove(filepath.Join(claudeSkills, "spec")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runSync(&out, opts); err != nil {
		t.Fatalf("runSync() error = %v", err)
	}
	if gotLink, err := os.Readlink(filepath.Join(claudeSkills, "spec")); err != nil || gotLink != wantVaultSpec {
		t.Fatalf("expected sync to restore claude/spec -> %q, got %q (err=%v)", wantVaultSpec, gotLink, err)
	}
}
