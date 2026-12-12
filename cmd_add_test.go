package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickwkt/skl/config"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/remote"
	"github.com/nickwkt/skl/tui"
	"github.com/nickwkt/skl/vault"
)

type testWorkspace struct {
	home         string
	vaultDir     string
	cfgPath      string
	agentsSkills string
	claudeSkills string
	opts         *appOptions
}

func setupTestWorkspace(t *testing.T) *testWorkspace {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)

	vaultDir := filepath.Join(home, "skill-vault")
	agentsSkills := filepath.Join(home, ".agents", "skills")
	claudeSkills := filepath.Join(home, ".claude", "skills")
	cfgPath := filepath.Join(home, ".config", "skl", "config.toml")

	for _, d := range []string{vaultDir, agentsSkills, claudeSkills} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cfg := &config.Config{
		Version:   config.CurrentVersion,
		VaultPath: vaultDir,
		Targets: map[string]string{
			"agents": agentsSkills,
			"claude": claudeSkills,
			"ghost":  filepath.Join(home, ".ghost-not-installed", "skills"),
		},
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Save(filepath.Join(vaultDir, manifest.FileName), manifest.New()); err != nil {
		t.Fatal(err)
	}

	return &testWorkspace{
		home:         home,
		vaultDir:     vaultDir,
		cfgPath:      cfgPath,
		agentsSkills: agentsSkills,
		claudeSkills: claudeSkills,
		opts:         &appOptions{configPath: cfgPath},
	}
}

func gitExec(t *testing.T, dir string, args ...string) string {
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

func initLocalSkillRepo(t *testing.T, name string, files map[string]string) (dir, sha string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitExec(t, dir, "init", "-b", "main")
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitExec(t, dir, "add", ".")
	gitExec(t, dir, "commit", "-m", "initial")
	return dir, gitExec(t, dir, "rev-parse", "HEAD")
}

// repoRewriteRunner maps fake GitHub URLs to real local temp Git repos while executing real git.
type repoRewriteRunner struct {
	inner   remote.GitRunner
	mapping map[string]string
}

func (r *repoRewriteRunner) mapRepo(repo string) string {
	if mapped, ok := r.mapping[repo]; ok {
		return mapped
	}
	return repo
}

func (r *repoRewriteRunner) LSRemote(ctx context.Context, repo, ref string) (string, error) {
	return r.inner.LSRemote(ctx, r.mapRepo(repo), ref)
}

func (r *repoRewriteRunner) Clone(ctx context.Context, repo, ref, dstDir string) error {
	return r.inner.Clone(ctx, r.mapRepo(repo), ref, dstDir)
}

func (r *repoRewriteRunner) RevParseHEAD(ctx context.Context, repoDir string) (string, error) {
	return r.inner.RevParseHEAD(ctx, repoDir)
}

func (r *repoRewriteRunner) IsDetachedHEAD(ctx context.Context, repoDir string) (bool, error) {
	return r.inner.IsDetachedHEAD(ctx, repoDir)
}

func TestAddSingleSkillDefaultNoMountAndStripGit(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, headSHA := initLocalSkillRepo(t, "solo-kit", map[string]string{
		"SKILL.md": "# solo skill\n",
	})

	var out bytes.Buffer
	err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{}, false, &remote.ExecGit{}, nil)
	if err != nil {
		t.Fatalf("runAdd() error = %v\noutput:\n%s", err, out.String())
	}

	// Installed into <vault>/local/solo-kit with no .git.
	installedDir := filepath.Join(ws.vaultDir, "local", "solo-kit")
	if _, err := os.Stat(filepath.Join(installedDir, "SKILL.md")); err != nil {
		t.Fatalf("expected installed SKILL.md: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(installedDir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("expected .git stripped from vault skill")
	}

	// lock.toml populated with subpath=".", commit, content_hash.
	lf, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := lf.Skills["local/solo-kit"]
	if !ok {
		t.Fatalf("expected local/solo-kit in lock.toml, got %+v", lf.Skills)
	}
	if entry.Subpath != "." || entry.Commit != headSHA || entry.Pinned || entry.ContentHash == "" {
		t.Fatalf("unexpected lock entry: %+v", entry)
	}

	// Default: manifest.toml untouched, no symlinks in targets, hint printed.
	m, err := manifest.Load(filepath.Join(ws.vaultDir, manifest.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Targets) != 0 {
		t.Fatalf("expected manifest.toml untouched by default, got %+v", m.Targets)
	}
	if !strings.Contains(out.String(), "Run 'skl pick' to mount") {
		t.Fatalf("expected pick hint in output:\n%s", out.String())
	}
}

func TestAddMonorepoFlagsTUIAndNonTTYError(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, headSHA := initLocalSkillRepo(t, "agent-skills", map[string]string{
		"skills/plan/SKILL.md":   "# plan\n",
		"skills/spec/SKILL.md":   "# spec\n",
		"skills/review/SKILL.md": "# review\n",
	})
	gitExec(t, repoDir, "tag", "-a", "v1.0.0", "-m", "v1")

	runner := &repoRewriteRunner{
		inner: &remote.ExecGit{},
		mapping: map[string]string{
			"https://github.com/addyosmani/agent-skills.git": "file://" + filepath.ToSlash(repoDir),
		},
	}

	// 1. Non-TTY without --skill or --all must error cleanly.
	var out bytes.Buffer
	err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "addyosmani/agent-skills", addOptions{}, false, runner, nil)
	if err == nil || !strings.Contains(err.Error(), "--skill") || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("expected non-TTY error mentioning --skill/--all, got %v", err)
	}

	// 2. --skill installs requested skill and @tag auto-pins.
	out.Reset()
	err = runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "addyosmani/agent-skills@v1.0.0", addOptions{
		skills: []string{"plan"},
	}, false, runner, nil)
	if err != nil {
		t.Fatalf("runAdd(--skill plan @tag) error = %v", err)
	}
	lf, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	planEntry, ok := lf.Skills["addyosmani/plan"]
	if !ok {
		t.Fatalf("expected addyosmani/plan in lock.toml")
	}
	if !planEntry.Pinned || planEntry.Ref != "v1.0.0" || planEntry.Subpath != "skills/plan" || planEntry.Commit != headSHA {
		t.Fatalf("unexpected auto-pinned lock entry: %+v", planEntry)
	}

	// 3. Interactive TUI receives Installed=true for plan and selects spec.
	out.Reset()
	calledUI := false
	err = runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "addyosmani/agent-skills", addOptions{}, true, runner, func(uiOpts tui.MultiSelectOptions) (tui.MultiSelectResult, error) {
		calledUI = true
		foundPlanInstalled := false
		for _, item := range uiOpts.Items {
			if item.Name == "plan" && item.Installed {
				foundPlanInstalled = true
			}
		}
		if !foundPlanInstalled {
			t.Fatalf("expected plan marked Installed=true in TUI options: %+v", uiOpts.Items)
		}
		return tui.MultiSelectResult{
			Confirmed: true,
			Selected:  []tui.MultiSelectItem{{Name: "spec", Subpath: "skills/spec"}},
		}, nil
	})
	if err != nil {
		t.Fatalf("runAdd(interactive TUI) error = %v", err)
	}
	if !calledUI {
		t.Fatalf("expected multi-select UI to be invoked")
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, "addyosmani", "spec", "SKILL.md")); err != nil {
		t.Fatalf("expected addyosmani/spec installed: %v", err)
	}

	// 4. GitHub /tree/<ref>/<subpath> URL installs single skill with --target mounting.
	out.Reset()
	treeURL := "https://github.com/addyosmani/agent-skills/tree/main/skills/review"
	err = runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, treeURL, addOptions{
		targets: []string{"claude", "ghost"},
	}, false, runner, nil)
	if err != nil {
		t.Fatalf("runAdd(/tree/ URL with --target) error = %v", err)
	}
	gotLink, err := os.Readlink(filepath.Join(ws.claudeSkills, "review"))
	if err != nil || gotLink != filepath.Join(ws.vaultDir, "addyosmani", "review") {
		t.Fatalf("expected claude/review symlink to vault, got %q (err=%v)", gotLink, err)
	}
	m, err := manifest.Load(filepath.Join(ws.vaultDir, manifest.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Targets["claude"].Skills) != 1 || m.Targets["claude"].Skills[0] != "addyosmani/review" {
		t.Fatalf("unexpected manifest claude skills: %+v", m.Targets["claude"].Skills)
	}
}

func TestAddDisambiguationOverwriteAndTargetValidation(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoA, _ := initLocalSkillRepo(t, "kit-a", map[string]string{
		"skills/review/SKILL.md": "# from repo A\n",
	})
	repoB, _ := initLocalSkillRepo(t, "kit-b", map[string]string{
		"skills/review/SKILL.md": "# from repo B\n",
	})

	runner := &repoRewriteRunner{
		inner: &remote.ExecGit{},
		mapping: map[string]string{
			"https://github.com/acme/kit-a.git": "file://" + filepath.ToSlash(repoA),
			"https://github.com/acme/kit-b.git": "file://" + filepath.ToSlash(repoB),
		},
	}

	// Unknown --target fails up front before mutating anything.
	var out bytes.Buffer
	err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "acme/kit-a", addOptions{
		targets: []string{"nonexistent-agent"},
	}, false, runner, nil)
	if err == nil {
		t.Fatalf("expected error for unknown --target")
	}

	// Install from acme/kit-a -> lands at acme/review.
	out.Reset()
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "acme/kit-a", addOptions{}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(kit-a) error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.vaultDir, "acme", "review", "SKILL.md")); err != nil {
		t.Fatalf("expected acme/review installed: %v", err)
	}

	// Install conflicting skill from acme/kit-b -> disambiguates to acme--kit-b/review!
	out.Reset()
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "acme/kit-b", addOptions{}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(kit-b) error = %v", err)
	}
	dataB, err := os.ReadFile(filepath.Join(ws.vaultDir, "acme--kit-b", "review", "SKILL.md"))
	if err != nil || string(dataB) != "# from repo B\n" {
		t.Fatalf("expected disambiguated acme--kit-b/review, got %q (err=%v)", string(dataB), err)
	}

	// Re-adding same repo acme/kit-a after upstream edit: prompt decline preserves old, --force overwrites.
	if err := os.WriteFile(filepath.Join(repoA, "skills", "review", "SKILL.md"), []byte("# from repo A v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoA, "add", ".")
	gitExec(t, repoA, "commit", "-m", "v2")

	out.Reset()
	if err := runAdd(context.Background(), strings.NewReader("n\n"), &out, ws.opts, "acme/kit-a", addOptions{}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(kit-a decline) error = %v", err)
	}
	dataA, _ := os.ReadFile(filepath.Join(ws.vaultDir, "acme", "review", "SKILL.md"))
	if string(dataA) != "# from repo A\n" {
		t.Fatalf("expected acme/review preserved on decline, got %q", string(dataA))
	}

	out.Reset()
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "acme/kit-a", addOptions{force: true}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(kit-a --force) error = %v", err)
	}
	dataA, _ = os.ReadFile(filepath.Join(ws.vaultDir, "acme", "review", "SKILL.md"))
	if string(dataA) != "# from repo A v2\n" {
		t.Fatalf("expected acme/review overwritten with --force, got %q", string(dataA))
	}
}

func TestAddTagAutoPinsWithoutSecondNetworkCall(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "tagged-kit", map[string]string{
		"SKILL.md": "# v1\n",
	})
	gitExec(t, repoDir, "tag", "-a", "v1.0.0", "-m", "v1")

	spy := &countingGitRunner{inner: &remote.ExecGit{}}
	var out bytes.Buffer
	err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		ref:    "v1.0.0",
		source: "acme",
	}, false, spy, nil)
	if err != nil {
		t.Fatalf("runAdd(@tag) error = %v", err)
	}
	if spy.lsRemoteHits.Load() != 0 {
		t.Fatalf("expected 0 LSRemote calls during skl add --ref tag, got %d", spy.lsRemoteHits.Load())
	}
	if spy.cloneHits.Load() != 1 {
		t.Fatalf("expected 1 Clone call, got %d", spy.cloneHits.Load())
	}

	lf, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !lf.Skills["acme/tagged-kit"].Pinned {
		t.Fatalf("expected tag checkout auto-pinned in lock.toml: %+v", lf.Skills["acme/tagged-kit"])
	}
}

func TestAddPartialFailurePersistsLockAndCorruptManifestFailsFast(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "mixed-kit", map[string]string{
		"skills/aaa-good/SKILL.md": "# good\n",
		"skills/zzz-bad/SKILL.md":  "# bad\n",
	})
	// Plant an escaping symlink inside zzz-bad so InstallDir fails on the second skill.
	if err := os.Symlink("../../outside.txt", filepath.Join(repoDir, "skills", "zzz-bad", "escape.txt")); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoDir, "add", ".")
	gitExec(t, repoDir, "commit", "-m", "add escaping symlink")

	// 1. Corrupt manifest.toml with --target must fail fast before cloning or mutating Vault.
	manifestPath := filepath.Join(ws.vaultDir, manifest.FileName)
	if err := os.WriteFile(manifestPath, []byte("not valid toml [[["), 0o644); err != nil {
		t.Fatal(err)
	}
	spy := &countingGitRunner{inner: &remote.ExecGit{}}
	var out bytes.Buffer
	err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		all:     true,
		source:  "acme",
		targets: []string{"claude"},
	}, false, spy, nil)
	if err == nil {
		t.Fatalf("expected error on corrupt manifest.toml with --target")
	}
	if spy.cloneHits.Load() != 0 {
		t.Fatalf("expected 0 clones when manifest.toml fails fast, got %d", spy.cloneHits.Load())
	}
	if _, statErr := os.Stat(filepath.Join(ws.vaultDir, "acme", "aaa-good")); !os.IsNotExist(statErr) {
		t.Fatalf("vault must not be mutated when manifest.toml fails fast")
	}

	// Restore valid manifest.toml.
	if err := manifest.Save(manifestPath, manifest.New()); err != nil {
		t.Fatal(err)
	}

	// 2. Mid-batch install failure: aaa-good succeeds and zzz-bad fails -> aaa-good MUST be persisted in lock.toml!
	out.Reset()
	err = runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		all:    true,
		source: "acme",
	}, false, &remote.ExecGit{}, nil)
	if err == nil {
		t.Fatalf("expected error from escaping symlink in zzz-bad")
	}
	if _, statErr := os.Stat(filepath.Join(ws.vaultDir, "acme", "aaa-good", "SKILL.md")); statErr != nil {
		t.Fatalf("expected first skill acme/aaa-good installed on disk: %v", statErr)
	}
	lf, loadErr := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if loadErr != nil {
		t.Fatalf("LoadLockFile() error = %v", loadErr)
	}
	if _, ok := lf.Skills["acme/aaa-good"]; !ok {
		t.Fatalf("expected already-installed acme/aaa-good persisted in lock.toml on partial failure, got %+v", lf.Skills)
	}
	if _, ok := lf.Skills["acme/zzz-bad"]; ok {
		t.Fatalf("failed skill acme/zzz-bad must not appear in lock.toml")
	}
}

func TestAddTargetPreservesExistingAlias(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoA, _ := initLocalSkillRepo(t, "kit-a", map[string]string{
		"skills/review/SKILL.md": "# review A\n",
	})
	repoB, _ := initLocalSkillRepo(t, "kit-b", map[string]string{
		"skills/review/SKILL.md": "# review B v1\n",
	})

	runner := &repoRewriteRunner{
		inner: &remote.ExecGit{},
		mapping: map[string]string{
			"https://github.com/sourceA/kit-a.git": "file://" + filepath.ToSlash(repoA),
			"https://github.com/sourceB/kit-b.git": "file://" + filepath.ToSlash(repoB),
		},
	}

	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "sourceA/kit-a", addOptions{
		targets: []string{"claude"},
	}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(sourceA) error = %v", err)
	}
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "sourceB/kit-b", addOptions{}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(sourceB) error = %v", err)
	}

	// Mount sourceB/review into claude with alias "sourceB-review" (resolving collision with sourceA/review).
	mPath := filepath.Join(ws.vaultDir, manifest.FileName)
	m, err := manifest.Load(mPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddSkill("claude", "sourceB/review", "sourceB-review"); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	if err := runSync(&out, ws.opts); err != nil {
		t.Fatal(err)
	}

	// Advance repoB to v2 and re-add with --target claude --force -> must preserve "sourceB-review" alias!
	if err := os.WriteFile(filepath.Join(repoB, "skills", "review", "SKILL.md"), []byte("# review B v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoB, "add", ".")
	gitExec(t, repoB, "commit", "-m", "v2")

	out.Reset()
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, "sourceB/kit-b", addOptions{
		skills:  []string{"review"},
		targets: []string{"claude"},
		force:   true,
	}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(--target --force on aliased skill) error = %v", err)
	}

	mAfter, err := manifest.Load(mPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := mAfter.Targets["claude"].Aliases["sourceB/review"]; got != "sourceB-review" {
		t.Fatalf("existing alias lost on re-add: got %q, want %q", got, "sourceB-review")
	}
	data, err := os.ReadFile(filepath.Join(ws.claudeSkills, "sourceB-review", "SKILL.md"))
	if err != nil || string(data) != "# review B v2\n" {
		t.Fatalf("aliased symlink content = %q (err=%v), want '# review B v2\\n'", string(data), err)
	}
}

func TestAddAndUpdateSpecialCharLocalRepoPath(t *testing.T) {
	ws := setupTestWorkspace(t)
	parent := filepath.Join(t.TempDir(), "work #1 100%")
	repoDir := filepath.Join(parent, "my skill repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "SKILL.md"), []byte("# special v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoDir, "add", ".")
	gitExec(t, repoDir, "commit", "-m", "v1")

	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd(special char path) error = %v", err)
	}

	// Advance upstream and run skl update against the percent-encoded file:// URL saved in lock.toml.
	if err := os.WriteFile(filepath.Join(repoDir, "SKILL.md"), []byte("# special v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoDir, "add", ".")
	gitExec(t, repoDir, "commit", "-m", "v2")

	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "", false, false, &remote.ExecGit{}); err != nil {
		t.Fatalf("runUpdate(special char path) error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(ws.vaultDir, "local", "my skill repo", "SKILL.md"))
	if err != nil || string(data) != "# special v2\n" {
		t.Fatalf("updated special-path skill = %q (err=%v), want '# special v2\\n'", string(data), err)
	}
}
