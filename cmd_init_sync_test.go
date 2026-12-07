package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickwkt/skl/config"
	"github.com/nickwkt/skl/manifest"
)

func TestInitAndSyncEndToEnd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Simulate machine with ~/.claude installed, but ~/.pi NOT installed.
	claudeParent := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeParent, 0o755); err != nil {
		t.Fatal(err)
	}

	vaultDir := filepath.Join(home, "skill-vault")
	cfgPath := filepath.Join(home, ".config", "skl", "config.toml")
	opts := &appOptions{configPath: cfgPath}

	// 1. Run skl init via prompt (empty line -> default ~/skill-vault).
	var initOut bytes.Buffer
	if err := runInit(strings.NewReader("\n"), &initOut, opts, ""); err != nil {
		t.Fatalf("runInit() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(vaultDir, manifest.FileName)); err != nil {
		t.Fatalf("expected manifest.toml created: %v", err)
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("expected config.toml created: %v", err)
	}

	// 2. Populate vault with a skill and configure manifest for both claude and pi.
	specDir := filepath.Join(vaultDir, "addyosmani", "spec")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDir, "SKILL.md"), []byte("# spec"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := manifest.New()
	if err := m.AddSkill("claude", "addyosmani/spec", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.AddSkill("pi", "addyosmani/spec", ""); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Save(filepath.Join(vaultDir, manifest.FileName), m); err != nil {
		t.Fatal(err)
	}

	// 3. Re-running init on existing vault must preserve manifest.toml.
	initOut.Reset()
	if err := runInit(strings.NewReader(""), &initOut, opts, vaultDir); err != nil {
		t.Fatalf("runInit(existing) error = %v", err)
	}
	if !strings.Contains(initOut.String(), "Using existing") {
		t.Fatalf("expected init to preserve existing manifest, got:\n%s", initOut.String())
	}

	// 4. Plant a broken symlink in ~/.claude/skills before sync.
	claudeSkills := filepath.Join(claudeParent, "skills")
	if err := os.MkdirAll(claudeSkills, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/does/not/exist", filepath.Join(claudeSkills, "dead")); err != nil {
		t.Fatal(err)
	}

	// 5. Run skl sync.
	var syncOut bytes.Buffer
	if err := runSync(&syncOut, opts); err != nil {
		t.Fatalf("runSync() error = %v", err)
	}

	// Verify claude got absolute symlink and dead symlink was cleaned.
	linkTarget, err := os.Readlink(filepath.Join(claudeSkills, "spec"))
	if err != nil {
		t.Fatalf("expected spec symlink in claude: %v", err)
	}
	if linkTarget != specDir {
		t.Fatalf("claude spec symlink = %q, want %q", linkTarget, specDir)
	}
	if _, err := os.Lstat(filepath.Join(claudeSkills, "dead")); !os.IsNotExist(err) {
		t.Fatalf("expected dead symlink to be removed")
	}

	// Verify pi was skipped and ~/.pi was NOT created.
	if _, err := os.Stat(filepath.Join(home, ".pi")); !os.IsNotExist(err) {
		t.Fatalf("expected ~/.pi not to be created when parent missing")
	}
	if !strings.Contains(syncOut.String(), "skip pi") {
		t.Fatalf("expected skip notice for pi, got:\n%s", syncOut.String())
	}

	// Verify config loads cleanly.
	if _, err := config.Load(cfgPath); err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
}
