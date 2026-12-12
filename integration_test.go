package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/remote"
	"github.com/nickwkt/skl/tui"
	"github.com/nickwkt/skl/vault"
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

func TestFullLifecycle(t *testing.T) {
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
	ctx := context.Background()

	// 1. skl init
	var out bytes.Buffer
	if err := runInit(strings.NewReader(""), &out, opts, vaultDir); err != nil {
		t.Fatalf("runInit() error = %v", err)
	}

	// Prepare offline local Git repositories:
	// - single-skill root repo with annotated tag v1.0.0
	// - monorepo with plan, spec, retired
	// - legacy repo for tidy backfill
	soloRepo, _ := initLocalSkillRepo(t, "solo-skill", map[string]string{
		"SKILL.md": "# solo v1\n",
	})
	gitExec(t, soloRepo, "tag", "-a", "v1.0.0", "-m", "v1")

	monoRepo, _ := initLocalSkillRepo(t, "agent-skills", map[string]string{
		"skills/plan/SKILL.md":    "# plan v1\n",
		"skills/spec/SKILL.md":    "# spec v1\n",
		"skills/retired/SKILL.md": "# retired v1\n",
	})

	legacyRepo, _ := initLocalSkillRepo(t, "legacy-kit", map[string]string{
		"skills/legacy-one/SKILL.md": "# legacy-one v2\n",
	})
	legacyRepoURL := "file://" + filepath.ToSlash(legacyRepo)

	runner := &repoRewriteRunner{
		inner: &remote.ExecGit{},
		mapping: map[string]string{
			"https://github.com/solo-org/solo-skill.git":    "file://" + filepath.ToSlash(soloRepo),
			"https://github.com/addyosmani/agent-skills.git": "file://" + filepath.ToSlash(monoRepo),
		},
	}

	// 2. skl add:
	//    - single-skill tagged repo (auto-pinned, no --target -> manifest untouched)
	out.Reset()
	if err := runAdd(ctx, strings.NewReader(""), &out, opts, "solo-org/solo-skill@v1.0.0", addOptions{}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(solo @tag) error = %v", err)
	}
	//    - monorepo with --all and --target claude
	out.Reset()
	if err := runAdd(ctx, strings.NewReader(""), &out, opts, "addyosmani/agent-skills", addOptions{
		all:     true,
		targets: []string{"claude"},
	}, false, runner, nil); err != nil {
		t.Fatalf("runAdd(monorepo --target claude) error = %v", err)
	}

	// 3. skl pick --target agents (mount addyosmani/plan into agents too)
	out.Reset()
	if err := runPick(&out, opts, home, "agents", false, func(uiOpts tui.Options) (tui.Result, error) {
		return tui.Result{
			Confirmed: true,
			Target:    uiOpts.Targets[0],
			Entries:   []manifest.Entry{{SkillRef: "addyosmani/plan", LinkName: "plan"}},
		}, nil
	}); err != nil {
		t.Fatalf("runPick(agents) error = %v", err)
	}

	// Verify zero .git directories anywhere inside Vault.
	assertNoGitInVault(t, vaultDir)

	// 4. Advance upstream monorepo: update plan & spec, delete retired, add extra.
	if err := os.WriteFile(filepath.Join(monoRepo, "skills", "plan", "SKILL.md"), []byte("# plan v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoRepo, "skills", "spec", "SKILL.md"), []byte("# spec v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(monoRepo, "skills", "retired")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(monoRepo, "skills", "extra"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoRepo, "skills", "extra", "SKILL.md"), []byte("# extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, monoRepo, "add", "-A")
	gitExec(t, monoRepo, "commit", "-m", "v2")

	// Locally modify addyosmani/spec so dirty guard triggers.
	vaultSpecFile := filepath.Join(vaultDir, "addyosmani", "spec", "SKILL.md")
	if err := os.WriteFile(vaultSpecFile, []byte("# spec local override\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. skl update --check: zero clones, detects update available + modified locally.
	spy := &countingGitRunner{inner: runner}
	out.Reset()
	if err := runUpdate(ctx, &out, opts, "", true, false, spy); err != nil {
		t.Fatalf("runUpdate(--check) error = %v", err)
	}
	if spy.cloneHits.Load() != 0 {
		t.Fatalf("expected 0 clones on --check, got %d", spy.cloneHits.Load())
	}
	if !strings.Contains(out.String(), "update available") || !strings.Contains(out.String(), "[modified locally]") {
		t.Fatalf("unexpected --check output:\n%s", out.String())
	}

	// 6. Normal skl update:
	//    - solo-org/solo-skill skipped (auto-pinned)
	//    - addyosmani/spec skipped (modified locally)
	//    - addyosmani/plan updated in-place and immediately visible through 1-hop symlink
	//    - addyosmani/retired preserved locally
	//    - new-skill hint printed for extra
	spy = &countingGitRunner{inner: runner}
	out.Reset()
	if err := runUpdate(ctx, &out, opts, "", false, false, spy); err != nil {
		t.Fatalf("runUpdate() error = %v", err)
	}
	if spy.cloneHits.Load() != 1 {
		t.Fatalf("expected 1 clone for monorepo group, got %d", spy.cloneHits.Load())
	}
	// Reading through claude's 1-hop symlink yields v2 immediately without re-linking!
	viaSymlink, err := os.ReadFile(filepath.Join(claudeSkills, "plan", "SKILL.md"))
	if err != nil || string(viaSymlink) != "# plan v2\n" {
		t.Fatalf("reading plan via 1-hop symlink = %q (err=%v), want '# plan v2\\n'", string(viaSymlink), err)
	}
	// Dirty spec untouched.
	if got, _ := os.ReadFile(vaultSpecFile); string(got) != "# spec local override\n" {
		t.Fatalf("dirty spec overwritten without --force: %q", string(got))
	}
	// Upstream-deleted retired preserved locally.
	if _, err := os.Stat(filepath.Join(vaultDir, "addyosmani", "retired", "SKILL.md")); err != nil {
		t.Fatalf("expected upstream-deleted retired preserved locally: %v", err)
	}
	if !strings.Contains(out.String(), "note: 1 new skill(s) available") || !strings.Contains(out.String(), "extra") {
		t.Fatalf("expected new-skill hint for extra:\n%s", out.String())
	}

	// 7. skl update --force on addyosmani/spec overwrites local modification with upstream v2.
	out.Reset()
	if err := runUpdate(ctx, &out, opts, "addyosmani/spec", false, true, runner); err != nil {
		t.Fatalf("runUpdate(--force spec) error = %v", err)
	}
	if got, _ := os.ReadFile(vaultSpecFile); string(got) != "# spec v2\n" {
		t.Fatalf("expected --force to update spec to v2, got %q", string(got))
	}

	// 8. skl tidy backfill from .skill-lock.json + subsequent skl update.
	legacyInAgents := filepath.Join(agentsSkills, "legacy-one")
	if err := os.MkdirAll(legacyInAgents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyInAgents, "SKILL.md"), []byte("# legacy-one v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockJSON := `{"version":3,"skills":{"legacy-one":{"source":"legacyorg/legacy-kit","sourceUrl":"` + legacyRepoURL + `"}}}`
	if err := os.WriteFile(filepath.Join(home, ".agents", ".skill-lock.json"), []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runTidy(strings.NewReader(""), &out, opts, ""); err != nil {
		t.Fatalf("runTidy() error = %v", err)
	}
	out.Reset()
	if err := runUpdate(ctx, &out, opts, "legacyorg/legacy-one", false, false, runner); err != nil {
		t.Fatalf("runUpdate(backfilled legacy) error = %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(vaultDir, "legacyorg", "legacy-one", "SKILL.md")); string(got) != "# legacy-one v2\n" {
		t.Fatalf("expected backfilled legacy-one updated to v2, got %q", string(got))
	}

	assertNoGitInVault(t, vaultDir)

	// 9. skl rm --yes removes all skills, prunes empty <source> dirs, and leaves zero dangling symlinks.
	allRefs := []string{
		"solo-org/solo-skill",
		"addyosmani/plan",
		"addyosmani/spec",
		"addyosmani/retired",
		"legacyorg/legacy-one",
	}
	out.Reset()
	if err := runRm(strings.NewReader(""), &out, opts, allRefs, true, false); err != nil {
		t.Fatalf("runRm(--yes) error = %v\noutput:\n%s", err, out.String())
	}

	// Verify lock.toml and manifest.toml are clean and deterministic.
	lf, err := vault.LoadLockFile(filepath.Join(vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(lf.Skills) != 0 {
		t.Fatalf("expected empty lock.toml after removing all skills, got %+v", lf.Skills)
	}
	m, err := manifest.Load(filepath.Join(vaultDir, manifest.FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range allRefs {
		if m.HasSkill(ref) {
			t.Fatalf("expected %s removed from manifest.toml", ref)
		}
	}

	// Verify zero dangling or stale symlinks in claude and agents target directories.
	for _, dir := range []string{agentsSkills, claudeSkills} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected empty target dir %s after removing all skills, got %d entries", dir, len(entries))
		}
	}
}

func assertNoGitInVault(t *testing.T, vaultDir string) {
	t.Helper()
	err := filepath.WalkDir(vaultDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != vaultDir && d.Name() == ".git" {
			t.Fatalf("found forbidden .git entry inside vault at %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking vault %s: %v", vaultDir, err)
	}
}
