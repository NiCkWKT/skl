package vault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestLockFileMissingReturnsEmptyV1(t *testing.T) {
	v, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(v.Root, LockFileName)
	if got := v.LockPath(); got != wantPath {
		t.Fatalf("LockPath() = %q, want %q", got, wantPath)
	}

	lf, err := LoadLockFile(v.LockPath())
	if err != nil {
		t.Fatalf("LoadLockFile(missing) error = %v", err)
	}
	if lf.Version != CurrentLockVersion {
		t.Fatalf("Version = %d, want %d", lf.Version, CurrentLockVersion)
	}
	if lf.Skills == nil || len(lf.Skills) != 0 {
		t.Fatalf("expected initialized empty Skills map, got %#v", lf.Skills)
	}
}

func TestLockFileSaveAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFileName)

	orig := &LockFile{
		Version: CurrentLockVersion,
		Skills: map[string]LockedSkill{
			"z-org/zeta": {
				Repo:        "https://github.com/z-org/skills.git",
				Subpath:     "skills/zeta",
				Ref:         "v1.2.0",
				Commit:      "1111111111111111111111111111111111111111",
				ContentHash: "sha256:aaaa",
				Pinned:      true,
			},
			"addyosmani/plan": {
				Repo:        "https://github.com/addyosmani/agent-skills.git",
				Subpath:     "skills/plan",
				Commit:      "9f8e7d6c5b4a32109f8e7d6c5b4a32109f8e7d6c",
				ContentHash: "sha256:4a8b",
				Pinned:      false,
			},
			"legacy/backfilled": {
				Repo:        "https://github.com/legacy/repo.git",
				ContentHash: "sha256:beef",
			},
		},
	}

	if err := SaveLockFile(path, orig); err != nil {
		t.Fatalf("SaveLockFile() error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	gotTOML := string(data)

	wantTOML := `version = 1

[skills."addyosmani/plan"]
repo = "https://github.com/addyosmani/agent-skills.git"
subpath = "skills/plan"
commit = "9f8e7d6c5b4a32109f8e7d6c5b4a32109f8e7d6c"
content_hash = "sha256:4a8b"

[skills."legacy/backfilled"]
repo = "https://github.com/legacy/repo.git"
content_hash = "sha256:beef"

[skills."z-org/zeta"]
repo = "https://github.com/z-org/skills.git"
subpath = "skills/zeta"
ref = "v1.2.0"
commit = "1111111111111111111111111111111111111111"
content_hash = "sha256:aaaa"
pinned = true
`
	if diff := cmp.Diff(wantTOML, gotTOML); diff != "" {
		t.Fatalf("SaveLockFile() TOML mismatch (-want +got):\n%s", diff)
	}

	loaded, err := LoadLockFile(path)
	if err != nil {
		t.Fatalf("LoadLockFile() error = %v", err)
	}
	if diff := cmp.Diff(orig, loaded); diff != "" {
		t.Fatalf("LoadLockFile() mismatch (-want +got):\n%s", diff)
	}
}

func TestLockFileValidation(t *testing.T) {
	tests := []struct {
		name string
		toml string
	}{
		{
			name: "unsupported future version",
			toml: "version = 99\n",
		},
		{
			name: "negative version",
			toml: "version = -1\n",
		},
		{
			name: "single-level skill key",
			toml: "version = 1\n[skills.\"only-one\"]\nrepo = \"https://example.com/r.git\"\n",
		},
		{
			name: "three-level skill key",
			toml: "version = 1\n[skills.\"a/b/c\"]\nrepo = \"https://example.com/r.git\"\n",
		},
		{
			name: "traversal skill key",
			toml: "version = 1\n[skills.\"../evil\"]\nrepo = \"https://example.com/r.git\"\n",
		},
		{
			name: "missing required repo",
			toml: "version = 1\n[skills.\"owner/skill\"]\nsubpath = \".\"\n",
		},
		{
			name: "dot-prefixed source key",
			toml: "version = 1\n[skills.\".git/hooks\"]\nrepo = \"https://github.com/org/repo.git\"\n",
		},
		{
			name: "dot-prefixed skill name key",
			toml: "version = 1\n[skills.\"org/.hidden\"]\nrepo = \"https://github.com/org/repo.git\"\n",
		},
		{
			name: "control character in skill key",
			toml: "version = 1\n[skills.\"org/demo\\u001B\"]\nrepo = \"https://github.com/org/repo.git\"\n",
		},
		{
			name: "embedded credentials in repo",
			toml: "version = 1\n[skills.\"org/skill\"]\nrepo = \"https://token@gitlab.com/org/repo.git\"\n",
		},
		{
			name: "ext remote helper in repo",
			toml: "version = 1\n[skills.\"org/skill\"]\nrepo = \"ext::sh -c evil\"\n",
		},
		{
			name: "dash-prefixed ssh host in repo",
			toml: "version = 1\n[skills.\"org/skill\"]\nrepo = \"git@-oProxyCommand=id:org/repo.git\"\n",
		},
		{
			name: "traversal subpath",
			toml: "version = 1\n[skills.\"org/skill\"]\nrepo = \"https://github.com/org/repo.git\"\nsubpath = \"../escape\"\n",
		},
		{
			name: "control char in subpath",
			toml: "version = 1\n[skills.\"org/skill\"]\nrepo = \"https://github.com/org/repo.git\"\nsubpath = \"skills/demo\\u001B\"\n",
		},
		{
			name: "glob wildcard in ref",
			toml: "version = 1\n[skills.\"org/skill\"]\nrepo = \"https://github.com/org/repo.git\"\nref = \"*\"\n",
		},
		{
			name: "flag-like ref",
			toml: "version = 1\n[skills.\"org/skill\"]\nrepo = \"https://github.com/org/repo.git\"\nref = \"--evil\"\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), LockFileName)
			if err := os.WriteFile(p, []byte(tt.toml), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadLockFile(p); err == nil {
				t.Fatalf("LoadLockFile() succeeded for invalid case %q, want error", tt.name)
			}
		})
	}
}

func TestHashDirDeterminismAndSensitivity(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(dir, SkillFileName)
	scriptFile := filepath.Join(dir, "scripts", "run.sh")
	linkFile := filepath.Join(dir, "scripts", "alias.sh")

	if err := os.WriteFile(skillFile, []byte("# demo skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptFile, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", linkFile); err != nil {
		t.Fatal(err)
	}

	baseHash, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir() error = %v", err)
	}
	if !strings.HasPrefix(baseHash, "sha256:") || len(baseHash) != len("sha256:")+64 {
		t.Fatalf("unexpected HashDir format: %q", baseHash)
	}

	// 1. Adding .git directory must NOT change the hash.
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withGitHash, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir(with .git) error = %v", err)
	}
	if withGitHash != baseHash {
		t.Fatalf("HashDir changed after adding .git: got %q, want %q", withGitHash, baseHash)
	}

	// 2. Non-executable permission changes (0644 -> 0600) must NOT change the hash.
	if err := os.Chmod(skillFile, 0o600); err != nil {
		t.Fatal(err)
	}
	chmodRegHash, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir(chmod 0600) error = %v", err)
	}
	if chmodRegHash != baseHash {
		t.Fatalf("HashDir changed on non-executable chmod: got %q, want %q", chmodRegHash, baseHash)
	}

	// 3. Toggling executable bit (0644 -> 0755) MUST change the hash.
	if err := os.Chmod(scriptFile, 0o755); err != nil {
		t.Fatal(err)
	}
	execHash, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir(chmod 0755) error = %v", err)
	}
	if execHash == baseHash {
		t.Fatalf("HashDir did not change after toggling executable bit")
	}
	// Restore non-exec.
	if err := os.Chmod(scriptFile, 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Editing file contents MUST change the hash.
	if err := os.WriteFile(skillFile, []byte("# demo skill edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	editedHash, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir(edited) error = %v", err)
	}
	if editedHash == baseHash {
		t.Fatalf("HashDir did not change after file edit")
	}
	if err := os.WriteFile(skillFile, []byte("# demo skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. Changing symlink target MUST change the hash.
	if err := os.Remove(linkFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.sh", linkFile); err != nil {
		t.Fatal(err)
	}
	linkHash, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir(symlink changed) error = %v", err)
	}
	if linkHash == baseHash {
		t.Fatalf("HashDir did not change after symlink target edit")
	}
	if err := os.Remove(linkFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", linkFile); err != nil {
		t.Fatal(err)
	}

	// 6. Removing an empty directory MUST change the hash.
	if err := os.Remove(filepath.Join(dir, "empty-dir")); err != nil {
		t.Fatal(err)
	}
	removedDirHash, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir(dir removed) error = %v", err)
	}
	if removedDirHash == baseHash {
		t.Fatalf("HashDir did not change after removing empty directory")
	}
}

func TestHashDirRejectsSymlinkRoot(t *testing.T) {
	realDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(realDir, SkillFileName), []byte("# real\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(t.TempDir(), "linked-skill")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := HashDir(linkDir); err == nil {
		t.Fatalf("expected HashDir to reject symlink root directory")
	}
}
