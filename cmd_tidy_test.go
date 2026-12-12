package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nickwkt/skl/config"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/remote"
	"github.com/nickwkt/skl/vault"
)

func TestTidyMigratesFlattensAndCleans(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	vaultDir := filepath.Join(home, "skill-vault")
	agentsSkills := filepath.Join(home, ".agents", "skills")
	claudeSkills := filepath.Join(home, ".claude", "skills")
	codexSkills := filepath.Join(home, ".codex", "skills")

	for _, d := range []string{vaultDir, agentsSkills, claudeSkills, codexSkills} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Write config and empty manifest.
	cfgPath := filepath.Join(home, ".config", "skl", "config.toml")
	cfg := &config.Config{
		Version:   config.CurrentVersion,
		VaultPath: vaultDir,
		Targets: map[string]string{
			"agents": agentsSkills,
			"claude": claudeSkills,
			"codex":  codexSkills,
		},
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Save(filepath.Join(vaultDir, manifest.FileName), manifest.New()); err != nil {
		t.Fatal(err)
	}

	// Write ~/.agents/.skill-lock.json.
	lockPath := filepath.Join(home, ".agents", ".skill-lock.json")
	lockJSON := `{"version":3,"skills":{"spec":{"source":"addyosmani/agent-skills"}}}`
	if err := os.WriteFile(lockPath, []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create real skill "spec" with a nested .git directory inside ~/.agents/skills/spec.
	specSrc := filepath.Join(agentsSkills, "spec")
	if err := os.MkdirAll(filepath.Join(specSrc, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specSrc, "SKILL.md"), []byte("# spec"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create local unknown-source skill "my-custom" inside ~/.agents/skills/my-custom.
	customSrc := filepath.Join(agentsSkills, "my-custom")
	if err := os.MkdirAll(customSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customSrc, "SKILL.md"), []byte("# custom"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate npx skills two-hop setup:
	// - claude/spec -> relative symlink to ../../.agents/skills/spec
	// - codex/spec -> absolute symlink to ~/.agents/skills/spec
	// - codex/dangling -> broken symlink
	if err := os.Symlink(filepath.Join("..", "..", ".agents", "skills", "spec"), filepath.Join(claudeSkills, "spec")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(specSrc, filepath.Join(codexSkills, "spec")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/target", filepath.Join(codexSkills, "dangling")); err != nil {
		t.Fatal(err)
	}

	// Run skl tidy.
	var out bytes.Buffer
	opts := &appOptions{configPath: cfgPath}
	if err := runTidy(strings.NewReader(""), &out, opts, ""); err != nil {
		t.Fatalf("runTidy() error = %v\noutput:\n%s", err, out.String())
	}

	wantSpecVault := filepath.Join(vaultDir, "addyosmani", "spec")
	wantCustomVault := filepath.Join(vaultDir, "local", "my-custom")

	// 1. Verify skills moved into vault and nested .git stripped.
	if _, err := os.Stat(filepath.Join(wantSpecVault, "SKILL.md")); err != nil {
		t.Fatalf("expected spec in vault: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wantSpecVault, ".git")); !os.IsNotExist(err) {
		t.Fatalf("expected nested .git stripped from vault skill")
	}
	if _, err := os.Stat(filepath.Join(wantCustomVault, "SKILL.md")); err != nil {
		t.Fatalf("expected my-custom in vault/local: %v", err)
	}

	// 2. Verify all three agent directories now have 1-hop absolute symlinks directly to Vault.
	for _, check := range []struct {
		name string
		path string
		want string
	}{
		{"agents/spec", filepath.Join(agentsSkills, "spec"), wantSpecVault},
		{"claude/spec", filepath.Join(claudeSkills, "spec"), wantSpecVault},
		{"codex/spec", filepath.Join(codexSkills, "spec"), wantSpecVault},
		{"agents/my-custom", filepath.Join(agentsSkills, "my-custom"), wantCustomVault},
	} {
		got, err := os.Readlink(check.path)
		if err != nil {
			t.Fatalf("Readlink(%s) error = %v", check.name, err)
		}
		if got != check.want {
			t.Fatalf("%s symlink = %q, want %q", check.name, got, check.want)
		}
	}

	// 3. Verify broken symlink was cleaned.
	if _, err := os.Lstat(filepath.Join(codexSkills, "dangling")); !os.IsNotExist(err) {
		t.Fatalf("expected dangling symlink in codex to be cleaned")
	}

	// 4. Verify manifest.toml recorded agents, claude, and codex.
	m, err := manifest.Load(filepath.Join(vaultDir, manifest.FileName))
	if err != nil {
		t.Fatalf("manifest.Load() error = %v", err)
	}
	if len(m.Targets["agents"].Skills) != 2 || len(m.Targets["claude"].Skills) != 1 || len(m.Targets["codex"].Skills) != 1 {
		t.Fatalf("unexpected manifest targets after tidy: %+v", m.Targets)
	}
}

func TestTidyOverwritePrompt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	vaultDir := filepath.Join(home, "skill-vault")
	agentsSkills := filepath.Join(home, ".agents", "skills")
	existingInVault := filepath.Join(vaultDir, "local", "dup")
	newInAgents := filepath.Join(agentsSkills, "dup")

	for _, d := range []string{existingInVault, newInAgents} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(existingInVault, "SKILL.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newInAgents, "SKILL.md"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(home, ".config", "skl", "config.toml")
	if err := config.Save(cfgPath, &config.Config{
		Version:   config.CurrentVersion,
		VaultPath: vaultDir,
		Targets:   map[string]string{"agents": agentsSkills},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Save(filepath.Join(vaultDir, manifest.FileName), manifest.New()); err != nil {
		t.Fatal(err)
	}

	opts := &appOptions{configPath: cfgPath}

	// Decline overwrite ("n") -> vault keeps "old" and entity stays in agents.
	var out bytes.Buffer
	if err := runTidy(strings.NewReader("n\n"), &out, opts, ""); err != nil {
		t.Fatalf("runTidy(n) error = %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(existingInVault, "SKILL.md"))
	if string(data) != "old" {
		t.Fatalf("expected vault skill preserved on decline, got %q", string(data))
	}

	// Confirm overwrite ("y") -> vault updated to "new" and agents gets symlink.
	out.Reset()
	if err := runTidy(strings.NewReader("y\n"), &out, opts, ""); err != nil {
		t.Fatalf("runTidy(y) error = %v", err)
	}
	data, _ = os.ReadFile(filepath.Join(existingInVault, "SKILL.md"))
	if string(data) != "new" {
		t.Fatalf("expected vault skill overwritten on confirm, got %q", string(data))
	}
	if got, err := os.Readlink(newInAgents); err != nil || got != existingInVault {
		t.Fatalf("expected agents/dup to be symlink to %q, got %q (err=%v)", existingInVault, got, err)
	}
}

func TestTidyRefusesFromInsideVault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	vaultDir := filepath.Join(home, "skill-vault")
	localSkill := filepath.Join(vaultDir, "local", "safe-skill")
	if err := os.MkdirAll(localSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localSkill, "SKILL.md"), []byte("# safe"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(home, ".config", "skl", "config.toml")
	if err := config.Save(cfgPath, &config.Config{
		Version:   config.CurrentVersion,
		VaultPath: vaultDir,
		Targets:   map[string]string{"agents": filepath.Join(home, ".agents", "skills")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Save(filepath.Join(vaultDir, manifest.FileName), manifest.New()); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	opts := &appOptions{configPath: cfgPath}
	err := runTidy(strings.NewReader("y\n"), &out, opts, filepath.Join(vaultDir, "local"))
	if err == nil {
		t.Fatalf("expected error when running tidy --from inside vault")
	}
	if _, statErr := os.Stat(filepath.Join(localSkill, "SKILL.md")); statErr != nil {
		t.Fatalf("vault skill must remain intact after refused tidy: %v", statErr)
	}
}

func TestTidyBackfillsLockfileAndEnablesUpdate(t *testing.T) {
	ws := setupTestWorkspace(t)

	// Create a real local upstream monorepo so backfilled entries can be updated offline.
	repoDir, _ := initLocalSkillRepo(t, "agent-skills", map[string]string{
		"skills/plan/SKILL.md": "# plan v2 upstream\n",
		"skills/spec/SKILL.md": "# spec v2 upstream\n",
	})
	repoURL := "file://" + filepath.ToSlash(repoDir)

	// 1. Existing vault skill addyosmani/plan (already in vault, not yet in lock.toml) -> should be backfilled.
	existingPlan := filepath.Join(ws.vaultDir, "addyosmani", "plan")
	if err := os.MkdirAll(existingPlan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingPlan, "SKILL.md"), []byte("# plan v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Existing handwritten local/my-note skill -> must NOT be added to lock.toml.
	localNote := filepath.Join(ws.vaultDir, "local", "my-note")
	if err := os.MkdirAll(localNote, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localNote, "SKILL.md"), []byte("# handwritten\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Newly migrated skill "spec" inside ~/.agents/skills/spec -> should be migrated AND recorded in lock.toml.
	newSpec := filepath.Join(ws.agentsSkills, "spec")
	if err := os.MkdirAll(newSpec, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newSpec, "SKILL.md"), []byte("# spec v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	lockJSON := `{
  "version": 3,
  "skills": {
    "plan": { "source": "addyosmani/agent-skills", "sourceUrl": "` + repoURL + `" },
    "spec": { "source": "addyosmani/agent-skills", "sourceUrl": "` + repoURL + `" },
    "my-note": { "source": "addyosmani/agent-skills", "sourceUrl": "` + repoURL + `" }
  }
}`
	if err := os.WriteFile(filepath.Join(ws.home, ".agents", ".skill-lock.json"), []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runTidy(strings.NewReader(""), &out, ws.opts, ""); err != nil {
		t.Fatalf("runTidy() error = %v\noutput:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "backfilled") {
		t.Fatalf("expected backfill count reported in tidy output:\n%s", out.String())
	}

	lf, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, hasLocal := lf.Skills["local/my-note"]; hasLocal {
		t.Fatalf("handwritten local/* skill must never be added to lock.toml")
	}
	for _, ref := range []string{"addyosmani/plan", "addyosmani/spec"} {
		e, ok := lf.Skills[ref]
		if !ok {
			t.Fatalf("expected %s in lock.toml, got %+v", ref, lf.Skills)
		}
		if e.Repo != repoURL || e.ContentHash == "" || e.Subpath != "" || e.Commit != "" {
			t.Fatalf("unexpected backfilled entry for %s: %+v", ref, e)
		}
	}

	// Now run skl update: both backfilled skills should resolve subpath + commit and update to v2!
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "", false, false, &remote.ExecGit{}); err != nil {
		t.Fatalf("runUpdate(after tidy backfill) error = %v\noutput:\n%s", err, out.String())
	}
	planData, _ := os.ReadFile(filepath.Join(existingPlan, "SKILL.md"))
	specData, _ := os.ReadFile(filepath.Join(ws.vaultDir, "addyosmani", "spec", "SKILL.md"))
	if string(planData) != "# plan v2 upstream\n" || string(specData) != "# spec v2 upstream\n" {
		t.Fatalf("expected backfilled skills updated to v2, got plan=%q spec=%q", string(planData), string(specData))
	}
	lfAfter, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if lfAfter.Skills["addyosmani/plan"].Subpath != "skills/plan" || lfAfter.Skills["addyosmani/spec"].Subpath != "skills/spec" {
		t.Fatalf("expected subpaths populated after first update: %+v", lfAfter.Skills)
	}
	if lfAfter.Skills["addyosmani/plan"].Commit == "" || lfAfter.Skills["addyosmani/spec"].Commit == "" {
		t.Fatalf("expected commits populated after first update: %+v", lfAfter.Skills)
	}
}

func TestTidyPartialFailurePersistsLockFile(t *testing.T) {
	ws := setupTestWorkspace(t)

	// Plant two non-local vault skills: aaa-good succeeds backfill, zzz-bad has a FIFO causing HashDir to fail.
	goodDir := filepath.Join(ws.vaultDir, "addyosmani", "aaa-good")
	badDir := filepath.Join(ws.vaultDir, "addyosmani", "zzz-bad")
	for _, d := range []string{goodDir, badDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("# skill\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(badDir, "pipe"), 0o600); err != nil {
		t.Fatalf("Mkfifo failed: %v", err)
	}

	lockJSON := `{
  "version": 3,
  "skills": {
    "aaa-good": { "source": "addyosmani/agent-skills" },
    "zzz-bad":  { "source": "addyosmani/agent-skills" }
  }
}`
	if err := os.WriteFile(filepath.Join(ws.home, ".agents", ".skill-lock.json"), []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := runTidy(strings.NewReader(""), &out, ws.opts, "")
	if err == nil {
		t.Fatalf("expected error when hashing zzz-bad containing FIFO")
	}

	lf, loadErr := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if loadErr != nil {
		t.Fatalf("LoadLockFile() error = %v", loadErr)
	}
	if _, ok := lf.Skills["addyosmani/aaa-good"]; !ok {
		t.Fatalf("expected already-backfilled addyosmani/aaa-good persisted in lock.toml on mid-loop failure, got %+v", lf.Skills)
	}
}
