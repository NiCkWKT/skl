package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nickwkt/skl/remote"
	"github.com/nickwkt/skl/vault"
)

type countingGitRunner struct {
	inner        remote.GitRunner
	lsRemoteHits atomic.Int32
	cloneHits    atomic.Int32
}

func (c *countingGitRunner) LSRemote(ctx context.Context, repo, ref string) (string, error) {
	c.lsRemoteHits.Add(1)
	return c.inner.LSRemote(ctx, repo, ref)
}

func (c *countingGitRunner) Clone(ctx context.Context, repo, ref, dstDir string) error {
	c.cloneHits.Add(1)
	return c.inner.Clone(ctx, repo, ref, dstDir)
}

func (c *countingGitRunner) RevParseHEAD(ctx context.Context, repoDir string) (string, error) {
	return c.inner.RevParseHEAD(ctx, repoDir)
}

func (c *countingGitRunner) IsDetachedHEAD(ctx context.Context, repoDir string) (bool, error) {
	return c.inner.IsDetachedHEAD(ctx, repoDir)
}

func TestUpdateFastPathAndCheckZeroClones(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "kit", map[string]string{
		"skills/plan/SKILL.md": "# plan v1\n",
		"skills/spec/SKILL.md": "# spec v1\n",
	})

	// Install both skills with skl add.
	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		all:    true,
		source: "acme",
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	// 1. Unchanged upstream -> fast path must do 0 clones!
	spy := &countingGitRunner{inner: &remote.ExecGit{}}
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "", false, false, spy); err != nil {
		t.Fatalf("runUpdate(unchanged) error = %v", err)
	}
	if spy.cloneHits.Load() != 0 {
		t.Fatalf("expected 0 clones on unchanged fast path, got %d", spy.cloneHits.Load())
	}
	if spy.lsRemoteHits.Load() != 1 {
		t.Fatalf("expected 1 grouped ls-remote call for 2 skills in same repo, got %d", spy.lsRemoteHits.Load())
	}
	if !strings.Contains(out.String(), "up-to-date") {
		t.Fatalf("expected up-to-date output:\n%s", out.String())
	}

	// 2. Push an upstream commit and locally edit acme/plan -> --check must do 0 clones and report both!
	if err := os.WriteFile(filepath.Join(repoDir, "skills", "plan", "SKILL.md"), []byte("# plan v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoDir, "add", ".")
	gitExec(t, repoDir, "commit", "-m", "v2")

	planVaultFile := filepath.Join(ws.vaultDir, "acme", "plan", "SKILL.md")
	if err := os.WriteFile(planVaultFile, []byte("# local hack\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	spy = &countingGitRunner{inner: &remote.ExecGit{}}
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "", true, false, spy); err != nil {
		t.Fatalf("runUpdate(--check) error = %v", err)
	}
	if spy.cloneHits.Load() != 0 {
		t.Fatalf("expected 0 clones in --check mode, got %d", spy.cloneHits.Load())
	}
	gotOut := out.String()
	if !strings.Contains(gotOut, "update available") || !strings.Contains(gotOut, "[modified locally]") {
		t.Fatalf("expected update available and [modified locally] in --check output:\n%s", gotOut)
	}
	// Disk must remain unchanged after --check.
	data, _ := os.ReadFile(planVaultFile)
	if string(data) != "# local hack\n" {
		t.Fatalf("--check modified vault file: %q", string(data))
	}
}

func TestUpdateGroupingDirtyPinnedUpstreamDeletedAndNewSkillHint(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "monokit", map[string]string{
		"skills/plan/SKILL.md":   "# plan v1\n",
		"skills/spec/SKILL.md":   "# spec v1\n",
		"skills/pinned/SKILL.md": "# pinned v1\n",
		"skills/gone/SKILL.md":   "# gone v1\n",
	})

	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		skills: []string{"plan", "spec", "gone"},
		source: "acme",
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd(unpinned) error = %v", err)
	}
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		skills: []string{"pinned"},
		source: "acme",
		pin:    true,
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd(pinned) error = %v", err)
	}

	// Locally modify acme/plan so it is dirty.
	planVaultFile := filepath.Join(ws.vaultDir, "acme", "plan", "SKILL.md")
	if err := os.WriteFile(planVaultFile, []byte("# plan local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Upstream changes:
	// - update plan & spec & pinned
	// - delete skills/gone
	// - add a brand new skill skills/fresh
	if err := os.WriteFile(filepath.Join(repoDir, "skills", "plan", "SKILL.md"), []byte("# plan v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "skills", "spec", "SKILL.md"), []byte("# spec v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "skills", "pinned", "SKILL.md"), []byte("# pinned v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(repoDir, "skills", "gone")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "skills", "fresh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "skills", "fresh", "SKILL.md"), []byte("# fresh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoDir, "add", "-A")
	gitExec(t, repoDir, "commit", "-m", "v2 changes")
	v2SHA := gitExec(t, repoDir, "rev-parse", "HEAD")

	// Normal update: clones repo ONCE for all unpinned skills.
	spy := &countingGitRunner{inner: &remote.ExecGit{}}
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "", false, false, spy); err != nil {
		t.Fatalf("runUpdate() error = %v\noutput:\n%s", err, out.String())
	}
	if spy.cloneHits.Load() != 1 {
		t.Fatalf("expected exactly 1 clone for grouped repo, got %d", spy.cloneHits.Load())
	}

	gotOut := out.String()
	// pinned skipped
	if !strings.Contains(gotOut, "pinned") || !strings.Contains(gotOut, "(pinned)") {
		t.Fatalf("expected pinned skip notice:\n%s", gotOut)
	}
	// dirty plan skipped & preserved
	if !strings.Contains(gotOut, "modified locally") {
		t.Fatalf("expected modified locally skip notice:\n%s", gotOut)
	}
	planData, _ := os.ReadFile(planVaultFile)
	if string(planData) != "# plan local edit\n" {
		t.Fatalf("dirty local skill must not be overwritten without --force, got %q", string(planData))
	}
	// spec updated cleanly
	specData, _ := os.ReadFile(filepath.Join(ws.vaultDir, "acme", "spec", "SKILL.md"))
	if string(specData) != "# spec v2\n" {
		t.Fatalf("expected acme/spec updated to v2, got %q", string(specData))
	}
	// gone preserved with warning
	goneData, err := os.ReadFile(filepath.Join(ws.vaultDir, "acme", "gone", "SKILL.md"))
	if err != nil || string(goneData) != "# gone v1\n" {
		t.Fatalf("expected upstream-deleted skill preserved locally, got %q (err=%v)", string(goneData), err)
	}
	// new skill hint printed for "fresh" ONLY (not for pinned/plan/spec/gone which are already tracked!)
	if !strings.Contains(gotOut, "note: 1 new skill(s) available") || !strings.Contains(gotOut, "fresh") {
		t.Fatalf("expected 1 new skill hint for fresh:\n%s", gotOut)
	}

	// Filtered update on acme/spec with --force must also NOT falsely report acme/pinned or acme/plan as "new".
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "acme/spec", false, true, &remote.ExecGit{}); err != nil {
		t.Fatalf("runUpdate(filtered) error = %v", err)
	}
	if strings.Contains(out.String(), "plan") || strings.Contains(out.String(), "pinned") {
		t.Fatalf("filtered update falsely reported tracked skills as new:\n%s", out.String())
	}

	// Update with --force updates BOTH dirty plan and pinned!
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "acme", false, true, &remote.ExecGit{}); err != nil {
		t.Fatalf("runUpdate(--force) error = %v", err)
	}
	planData, _ = os.ReadFile(planVaultFile)
	if string(planData) != "# plan v2\n" {
		t.Fatalf("expected --force to overwrite dirty plan, got %q", string(planData))
	}
	pinnedData, _ := os.ReadFile(filepath.Join(ws.vaultDir, "acme", "pinned", "SKILL.md"))
	if string(pinnedData) != "# pinned v2\n" {
		t.Fatalf("expected --force to update pinned skill, got %q", string(pinnedData))
	}
	lf, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if lf.Skills["acme/plan"].Commit != v2SHA || lf.Skills["acme/pinned"].Commit != v2SHA {
		t.Fatalf("expected lock.toml commits updated to %s: %+v", v2SHA, lf.Skills)
	}
}

func TestUpdateBackfilledEmptySubpathAndFilters(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, headSHA := initLocalSkillRepo(t, "legacy-repo", map[string]string{
		"skills/spec/SKILL.md":     "# spec same content\n",
		"groupA/dup/SKILL.md":      "# dup a\n",
		"groupB/dup/SKILL.md":      "# dup b\n",
	})
	repoURL := "file://" + filepath.ToSlash(repoDir)

	// Plant vault skills manually simulating skl tidy backfill (empty subpath and commit).
	specDir := filepath.Join(ws.vaultDir, "legacy", "spec")
	dupDir := filepath.Join(ws.vaultDir, "legacy", "dup")
	for d, content := range map[string]string{
		specDir: "# spec same content\n",
		dupDir:  "# dup local\n",
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	specHash, err := vault.HashDir(specDir)
	if err != nil {
		t.Fatal(err)
	}
	dupHash, err := vault.HashDir(dupDir)
	if err != nil {
		t.Fatal(err)
	}

	lf := vault.NewLockFile()
	lf.Skills["legacy/spec"] = vault.LockedSkill{Repo: repoURL, ContentHash: specHash}
	lf.Skills["legacy/dup"] = vault.LockedSkill{Repo: repoURL, ContentHash: dupHash}
	if err := vault.SaveLockFile(filepath.Join(ws.vaultDir, vault.LockFileName), lf); err != nil {
		t.Fatal(err)
	}

	// Unknown filter errors cleanly.
	var out bytes.Buffer
	if err := runUpdate(context.Background(), &out, ws.opts, "nobody/missing", false, false, &remote.ExecGit{}); err == nil {
		t.Fatalf("expected error for unknown skill filter")
	}
	if err := runUpdate(context.Background(), &out, ws.opts, "nobody", false, false, &remote.ExecGit{}); err == nil {
		t.Fatalf("expected error for unknown source filter")
	}

	// Update resolves legacy/spec subpath + commit (without rewriting identical files) and warns on ambiguous legacy/dup.
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "legacy", false, false, &remote.ExecGit{}); err != nil {
		t.Fatalf("runUpdate(legacy) error = %v", err)
	}
	if !strings.Contains(out.String(), "ambiguous upstream subpath") {
		t.Fatalf("expected ambiguous subpath warning:\n%s", out.String())
	}

	reloaded, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	gotSpec := reloaded.Skills["legacy/spec"]
	if gotSpec.Subpath != "skills/spec" || gotSpec.Commit != headSHA {
		t.Fatalf("expected backfilled legacy/spec resolved to subpath=skills/spec commit=%s, got %+v", headSHA, gotSpec)
	}
}

func TestUpdatePartialFailurePersistsSucceededRepos(t *testing.T) {
	ws := setupTestWorkspace(t)
	goodRepo, _ := initLocalSkillRepo(t, "good-kit", map[string]string{
		"SKILL.md": "# good v1\n",
	})

	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, goodRepo, addOptions{
		source: "good",
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd(good) error = %v", err)
	}

	// Add a broken repo entry to lock.toml.
	lf, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	lf.Skills["broken/skill"] = vault.LockedSkill{
		Repo:        "file:///definitely/missing/repo",
		Subpath:     ".",
		Commit:      "0000000000000000000000000000000000000000",
		ContentHash: "sha256:0000",
	}
	if err := vault.SaveLockFile(filepath.Join(ws.vaultDir, vault.LockFileName), lf); err != nil {
		t.Fatal(err)
	}

	// Advance goodRepo to v2.
	if err := os.WriteFile(filepath.Join(goodRepo, "SKILL.md"), []byte("# good v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, goodRepo, "add", ".")
	gitExec(t, goodRepo, "commit", "-m", "v2")
	v2SHA := gitExec(t, goodRepo, "rev-parse", "HEAD")

	out.Reset()
	err = runUpdate(context.Background(), &out, ws.opts, "", false, false, &remote.ExecGit{})
	if err == nil {
		t.Fatalf("expected error from broken repo group")
	}

	// Good repo must still have been updated and saved in lock.toml!
	data, _ := os.ReadFile(filepath.Join(ws.vaultDir, "good", "good-kit", "SKILL.md"))
	if string(data) != "# good v2\n" {
		t.Fatalf("expected good skill updated despite sibling repo failure, got %q", string(data))
	}
	reloaded, err := vault.LoadLockFile(filepath.Join(ws.vaultDir, vault.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Skills["good/good-kit"].Commit != v2SHA {
		t.Fatalf("expected good/good-kit commit persisted as %s, got %q", v2SHA, reloaded.Skills["good/good-kit"].Commit)
	}
}

func TestUpdateRejectsUpstreamSymlinkSubpathAndParent(t *testing.T) {
	outside := t.TempDir()
	outsideSkill := filepath.Join(outside, "plan")
	if err := os.MkdirAll(outsideSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideSkill, "SKILL.md"), []byte("# STOLEN OUTSIDE CONTENT\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		mutate func(t *testing.T, repoDir string)
	}{
		{
			name: "symlinked skill directory",
			mutate: func(t *testing.T, repoDir string) {
				target := filepath.Join(repoDir, "skills", "plan")
				if err := os.RemoveAll(target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outsideSkill, target); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "symlinked intermediate parent directory",
			mutate: func(t *testing.T, repoDir string) {
				skillsDir := filepath.Join(repoDir, "skills")
				if err := os.RemoveAll(skillsDir); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, skillsDir); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := setupTestWorkspace(t)
			repoDir, _ := initLocalSkillRepo(t, "kit", map[string]string{
				"skills/plan/SKILL.md": "# plan v1\n",
			})

			var out bytes.Buffer
			if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
				source: "acme",
			}, false, &remote.ExecGit{}, nil); err != nil {
				t.Fatalf("runAdd() error = %v", err)
			}

			tc.mutate(t, repoDir)
			gitExec(t, repoDir, "add", "-A")
			gitExec(t, repoDir, "commit", "-m", "malicious symlink swap")

			out.Reset()
			err := runUpdate(context.Background(), &out, ws.opts, "", false, false, &remote.ExecGit{})
			if err == nil {
				t.Fatalf("expected runUpdate to reject %s", tc.name)
			}

			// Local Vault skill must remain a real directory with original content.
			vaultSkill := filepath.Join(ws.vaultDir, "acme", "plan")
			info, lstatErr := os.Lstat(vaultSkill)
			if lstatErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				t.Fatalf("vault skill corrupted: info=%v err=%v", info, lstatErr)
			}
			data, readErr := os.ReadFile(filepath.Join(vaultSkill, "SKILL.md"))
			if readErr != nil || string(data) != "# plan v1\n" {
				t.Fatalf("vault SKILL.md = %q (err=%v), want original '# plan v1\\n'", string(data), readErr)
			}
		})
	}
}

func TestUpdateRestoresMissingLocalSkill(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "restore-kit", map[string]string{
		"skills/plan/SKILL.md": "# plan v1\n",
	})

	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		source: "acme",
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	vaultSkill := filepath.Join(ws.vaultDir, "acme", "plan")
	if err := os.RemoveAll(vaultSkill); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "", false, false, &remote.ExecGit{}); err != nil {
		t.Fatalf("runUpdate(missingLocal) error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(vaultSkill, "SKILL.md"))
	if err != nil || string(data) != "# plan v1\n" {
		t.Fatalf("expected missing local skill restored, got %q (err=%v)", string(data), err)
	}
}

func TestUpdateAllDirtySkipsCloneAndAnnotatesUpToDateModified(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "dirty-kit", map[string]string{
		"skills/plan/SKILL.md": "# plan v1\n",
		"skills/spec/SKILL.md": "# spec v1\n",
	})

	var out bytes.Buffer
	if err := runAdd(context.Background(), strings.NewReader(""), &out, ws.opts, repoDir, addOptions{
		all:    true,
		source: "acme",
	}, false, &remote.ExecGit{}, nil); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	// 1. Modify acme/plan locally while upstream has NO new commit -> 0 clones, annotates [modified locally].
	planVault := filepath.Join(ws.vaultDir, "acme", "plan", "SKILL.md")
	if err := os.WriteFile(planVault, []byte("# plan local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spy := &countingGitRunner{inner: &remote.ExecGit{}}
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "", false, false, spy); err != nil {
		t.Fatalf("runUpdate(up-to-date dirty) error = %v", err)
	}
	if spy.cloneHits.Load() != 0 {
		t.Fatalf("expected 0 clones when up-to-date with local edits, got %d", spy.cloneHits.Load())
	}
	if !strings.Contains(out.String(), "up-to-date") || !strings.Contains(out.String(), "[modified locally]") {
		t.Fatalf("expected up-to-date with [modified locally] annotation:\n%s", out.String())
	}

	// 2. Modify acme/spec locally too AND advance upstream to v2 -> all entries dirty, 0 clones!
	specVault := filepath.Join(ws.vaultDir, "acme", "spec", "SKILL.md")
	if err := os.WriteFile(specVault, []byte("# spec local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "skills", "plan", "SKILL.md"), []byte("# plan v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, repoDir, "add", ".")
	gitExec(t, repoDir, "commit", "-m", "v2")

	spy = &countingGitRunner{inner: &remote.ExecGit{}}
	out.Reset()
	if err := runUpdate(context.Background(), &out, ws.opts, "", false, false, spy); err != nil {
		t.Fatalf("runUpdate(all-dirty group) error = %v", err)
	}
	if spy.cloneHits.Load() != 0 {
		t.Fatalf("expected 0 clones when every entry in group is locally dirty, got %d", spy.cloneHits.Load())
	}
	if !strings.Contains(out.String(), "modified locally") {
		t.Fatalf("expected modified locally skip message:\n%s", out.String())
	}
}

func TestUpdateFilteredBackfilledDoesNotReportTrackedSiblingAsNew(t *testing.T) {
	ws := setupTestWorkspace(t)
	repoDir, _ := initLocalSkillRepo(t, "backfill-mono", map[string]string{
		"skills/plan/SKILL.md":  "# plan v2\n",
		"skills/spec/SKILL.md":  "# spec v2\n",
		"skills/fresh/SKILL.md": "# fresh v1\n",
	})
	repoURL := "file://" + filepath.ToSlash(repoDir)

	// Plant two backfilled skills (both Subpath == "") in Vault and lock.toml.
	for _, name := range []string{"plan", "spec"} {
		d := filepath.Join(ws.vaultDir, "addyosmani", name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("# "+name+" v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	planHash, err := vault.HashDir(filepath.Join(ws.vaultDir, "addyosmani", "plan"))
	if err != nil {
		t.Fatal(err)
	}
	specHash, err := vault.HashDir(filepath.Join(ws.vaultDir, "addyosmani", "spec"))
	if err != nil {
		t.Fatal(err)
	}

	lf := vault.NewLockFile()
	lf.Skills["addyosmani/plan"] = vault.LockedSkill{Repo: repoURL, ContentHash: planHash}
	lf.Skills["addyosmani/spec"] = vault.LockedSkill{Repo: repoURL, ContentHash: specHash}
	if err := vault.SaveLockFile(filepath.Join(ws.vaultDir, vault.LockFileName), lf); err != nil {
		t.Fatal(err)
	}

	// Filtered update on addyosmani/plan only -> sibling addyosmani/spec (still Subpath=="") must NOT be reported as new!
	var out bytes.Buffer
	if err := runUpdate(context.Background(), &out, ws.opts, "addyosmani/plan", false, false, &remote.ExecGit{}); err != nil {
		t.Fatalf("runUpdate(filtered backfilled) error = %v", err)
	}
	gotOut := out.String()
	if !strings.Contains(gotOut, "note: 1 new skill(s) available") || !strings.Contains(gotOut, "fresh") {
		t.Fatalf("expected 1 new skill hint for fresh:\n%s", gotOut)
	}
	if strings.Contains(gotOut, "spec") {
		t.Fatalf("filtered backfilled update falsely reported tracked sibling 'spec' as new:\n%s", gotOut)
	}
}
