package remote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseSource(t *testing.T) {
	// Create a real local directory with .git for local repo tests.
	localRepo := filepath.Join(t.TempDir(), "my-skill-repo")
	if err := os.MkdirAll(filepath.Join(localRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	bareRepo := filepath.Join(t.TempDir(), "bare-skills.git")
	if err := os.MkdirAll(filepath.Join(bareRepo, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bareRepo, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	notARepo := filepath.Join(t.TempDir(), "plain-dir")
	if err := os.MkdirAll(notARepo, 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		raw         string
		refOverride string
		want        SourceSpec
		wantErr     bool
	}{
		{
			name: "github shorthand",
			raw:  "addyosmani/agent-skills",
			want: SourceSpec{
				RepoURL:  "https://github.com/addyosmani/agent-skills.git",
				Owner:    "addyosmani",
				RepoName: "agent-skills",
			},
		},
		{
			name: "github shorthand with @ref",
			raw:  "addyosmani/agent-skills@v1.2.0",
			want: SourceSpec{
				RepoURL:  "https://github.com/addyosmani/agent-skills.git",
				Owner:    "addyosmani",
				RepoName: "agent-skills",
				Ref:      "v1.2.0",
			},
		},
		{
			name:        "github shorthand with @ref overridden by --ref",
			raw:         "addyosmani/agent-skills@v1.2.0",
			refOverride: "main",
			want: SourceSpec{
				RepoURL:  "https://github.com/addyosmani/agent-skills.git",
				Owner:    "addyosmani",
				RepoName: "agent-skills",
				Ref:      "main",
			},
		},
		{
			name: "github tree url with subpath",
			raw:  "https://github.com/addyosmani/agent-skills/tree/main/skills/spec",
			want: SourceSpec{
				RepoURL:  "https://github.com/addyosmani/agent-skills.git",
				Owner:    "addyosmani",
				RepoName: "agent-skills",
				Ref:      "main",
				Subpath:  "skills/spec",
			},
		},
		{
			name:        "github tree url with ref override",
			raw:         "https://github.com/addyosmani/agent-skills/tree/main/skills/spec/",
			refOverride: "release/v2",
			want: SourceSpec{
				RepoURL:  "https://github.com/addyosmani/agent-skills.git",
				Owner:    "addyosmani",
				RepoName: "agent-skills",
				Ref:      "release/v2",
				Subpath:  "skills/spec",
			},
		},
		{
			name: "github tree url without subpath",
			raw:  "https://github.com/addyosmani/agent-skills/tree/develop",
			want: SourceSpec{
				RepoURL:  "https://github.com/addyosmani/agent-skills.git",
				Owner:    "addyosmani",
				RepoName: "agent-skills",
				Ref:      "develop",
			},
		},
		{
			name: "github https url without .git",
			raw:  "https://github.com/addyosmani/agent-skills",
			want: SourceSpec{
				RepoURL:  "https://github.com/addyosmani/agent-skills.git",
				Owner:    "addyosmani",
				RepoName: "agent-skills",
			},
		},
		{
			name: "gitlab https url",
			raw:  "https://gitlab.com/acme/tools/my-skills.git",
			want: SourceSpec{
				RepoURL:  "https://gitlab.com/acme/tools/my-skills.git",
				Owner:    "tools",
				RepoName: "my-skills",
			},
		},
		{
			name: "ssh scp url",
			raw:  "git@github.com:acme/agent-skills.git",
			want: SourceSpec{
				RepoURL:  "git@github.com:acme/agent-skills.git",
				Owner:    "acme",
				RepoName: "agent-skills",
			},
		},
		{
			name: "file url",
			raw:  "file://" + filepath.ToSlash(localRepo),
			want: SourceSpec{
				RepoURL:  "file://" + filepath.ToSlash(localRepo),
				Owner:    "",
				RepoName: "my-skill-repo",
			},
		},
		{
			name: "local git repo path",
			raw:  localRepo,
			want: SourceSpec{
				RepoURL:  "file://" + filepath.ToSlash(localRepo),
				Owner:    "",
				RepoName: "my-skill-repo",
			},
		},
		{
			name: "local bare git repo path",
			raw:  bareRepo,
			want: SourceSpec{
				RepoURL:  "file://" + filepath.ToSlash(bareRepo),
				Owner:    "",
				RepoName: "bare-skills",
			},
		},
		{
			name:    "local non-git directory rejected",
			raw:     notARepo,
			wantErr: true,
		},
		{
			name:    "empty spec rejected",
			raw:     "   ",
			wantErr: true,
		},
		{
			name:    "flag injection in spec rejected",
			raw:     "--upload-pack=evil",
			wantErr: true,
		},
		{
			name:        "flag injection in ref override rejected",
			raw:         "addyosmani/agent-skills",
			refOverride: "--branch=evil",
			wantErr:     true,
		},
		{
			name:    "flag injection in @ref rejected",
			raw:     "addyosmani/agent-skills@-evil",
			wantErr: true,
		},
		{
			name:    "path traversal in github tree subpath rejected",
			raw:     "https://github.com/addyosmani/agent-skills/tree/main/skills/../../etc",
			wantErr: true,
		},
		{
			name:    "dot-prefixed owner rejected",
			raw:     ".hidden/repo",
			wantErr: true,
		},
		{
			name: "gitlab https url with query and fragment stripped",
			raw:  "https://gitlab.com/acme/tools/my-skills.git?ref=main#readme",
			want: SourceSpec{
				RepoURL:  "https://gitlab.com/acme/tools/my-skills.git",
				Owner:    "tools",
				RepoName: "my-skills",
			},
		},
		{
			name: "ssh scheme url with user",
			raw:  "ssh://git@gitlab.com:2222/acme/agent-skills.git/",
			want: SourceSpec{
				RepoURL:  "ssh://git@gitlab.com:2222/acme/agent-skills.git",
				Owner:    "acme",
				RepoName: "agent-skills",
			},
		},
		{
			name:    "https embedded token rejected",
			raw:     "https://glpat-secret-token@gitlab.com/org/skills.git",
			wantErr: true,
		},
		{
			name:    "https embedded user and password rejected",
			raw:     "https://oauth2:supersecret@gitlab.com/org/skills.git",
			wantErr: true,
		},
		{
			name:    "github embedded credentials rejected",
			raw:     "https://user:pass@github.com/org/skills.git",
			wantErr: true,
		},
		{
			name:    "ssh url embedded password rejected",
			raw:     "ssh://git:supersecret@gitlab.com/org/skills.git",
			wantErr: true,
		},
		{
			name:    "scp host leading dash rejected",
			raw:     "git@-oProxyCommand=id:owner/repo.git",
			wantErr: true,
		},
		{
			name:    "ssh url host leading dash rejected",
			raw:     "ssh://-oProxyCommand=id/owner/repo.git",
			wantErr: true,
		},
		{
			name:    "scp host whitespace rejected",
			raw:     "git@bad host:owner/repo.git",
			wantErr: true,
		},
		{
			name:    "ssh url user leading dash rejected",
			raw:     "ssh://-oProxyCommand=id@github.com/owner/repo.git",
			wantErr: true,
		},
		{
			name:    "github shorthand spaces rejected",
			raw:     "owner/my repo",
			wantErr: true,
		},
		{
			name:    "github url spaces rejected",
			raw:     "https://github.com/owner/my%20repo",
			wantErr: true,
		},
		{
			name:    "control character in spec rejected",
			raw:     "owner/demo\x1b[31m",
			wantErr: true,
		},
		{
			name:    "file url with unencoded fragment rejected",
			raw:     "file:///tmp/work#1/repo",
			wantErr: true,
		},
		{
			name:    "missing repo in shorthand rejected",
			raw:     "just-an-owner",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseSource(tt.raw, tt.refOverride)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseSource(%q, %q) error = %v, wantErr %v", tt.raw, tt.refOverride, err, tt.wantErr)
			}
			if !tt.wantErr {
				if diff := cmp.Diff(tt.want, got); diff != "" {
					t.Fatalf("ParseSource(%q, %q) mismatch (-want +got):\n%s", tt.raw, tt.refOverride, diff)
				}
			}
		})
	}
}

func TestSameRepo(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{
			name: "https with and without .git",
			a:    "https://github.com/addyosmani/agent-skills.git",
			b:    "https://github.com/addyosmani/agent-skills",
			want: true,
		},
		{
			name: "trailing slash and mixed host case",
			a:    "https://GitHub.com/addyosmani/agent-skills/",
			b:    "https://github.com/addyosmani/agent-skills.git",
			want: true,
		},
		{
			name: "ssh and https same repo",
			a:    "git@github.com:addyosmani/agent-skills.git",
			b:    "https://github.com/addyosmani/agent-skills.git",
			want: true,
		},
		{
			name: "ssh with and without .git",
			a:    "git@gitlab.com:acme/kit.git",
			b:    "git@gitlab.com:acme/kit",
			want: true,
		},
		{
			name: "file url trailing slash and .git",
			a:    "file:///tmp/my-repo/",
			b:    "file:///tmp/my-repo.git",
			want: true,
		},
		{
			name: "different repos same owner",
			a:    "https://github.com/addyosmani/agent-skills.git",
			b:    "https://github.com/addyosmani/other-skills.git",
			want: false,
		},
		{
			name: "different hosts same path",
			a:    "https://github.com/acme/skills.git",
			b:    "https://gitlab.com/acme/skills.git",
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SameRepo(tt.a, tt.b); got != tt.want {
				t.Fatalf("SameRepo(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestParseSourceCredentialErrorRedactsSecret(t *testing.T) {
	_, err := ParseSource("https://oauth2:glpat-super-secret-value@gitlab.com/org/skills.git", "")
	if err == nil {
		t.Fatalf("expected error for embedded credentials")
	}
	if strings.Contains(err.Error(), "glpat-super-secret-value") {
		t.Fatalf("error message leaked secret: %v", err)
	}
}

func TestParseSourceAndSameRepoSpecialCharLocalPaths(t *testing.T) {
	base := filepath.Join(t.TempDir(), "work #1 100% ?q")
	repoA := filepath.Join(base, "repo a")
	repoB := filepath.Join(base, "repo b")
	for _, d := range []string{repoA, repoB} {
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	specA, err := ParseSource(repoA, "")
	if err != nil {
		t.Fatalf("ParseSource(repoA) error = %v", err)
	}
	specB, err := ParseSource(repoB, "")
	if err != nil {
		t.Fatalf("ParseSource(repoB) error = %v", err)
	}

	if !strings.Contains(specA.RepoURL, "%23") || !strings.Contains(specA.RepoURL, "%25") || !strings.Contains(specA.RepoURL, "%20") || !strings.Contains(specA.RepoURL, "%3F") {
		t.Fatalf("expected percent-encoded file URL, got %q", specA.RepoURL)
	}
	if err := ValidateRepoURL(specA.RepoURL); err != nil {
		t.Fatalf("ValidateRepoURL(%q) error = %v", specA.RepoURL, err)
	}

	// Re-parsing the encoded file:// URL must round-trip losslessly.
	reparsedA, err := ParseSource(specA.RepoURL, "")
	if err != nil {
		t.Fatalf("ParseSource(encoded file URL) error = %v", err)
	}
	if diff := cmp.Diff(specA, reparsedA); diff != "" {
		t.Fatalf("encoded file URL round-trip mismatch (-want +got):\n%s", diff)
	}

	if SameRepo(specA.RepoURL, specB.RepoURL) {
		t.Fatalf("SameRepo falsely matched distinct repos %q and %q", specA.RepoURL, specB.RepoURL)
	}
	if !SameRepo(specA.RepoURL, specA.RepoURL+"/") {
		t.Fatalf("SameRepo failed on trailing slash for %q", specA.RepoURL)
	}
}

func TestValidateRepoURLAndRefAndSubpath(t *testing.T) {
	validRepos := []string{
		"https://github.com/addyosmani/agent-skills.git",
		"http://git.example.com/org/repo.git",
		"ssh://git@gitlab.com:2222/org/repo.git",
		"git://git.example.com/org/repo.git",
		"git@github.com:org/repo.git",
		"file:///tmp/my-repo",
		"file:///tmp/work%20%231/100%25/my%20repo",
	}
	for _, r := range validRepos {
		if err := ValidateRepoURL(r); err != nil {
			t.Errorf("ValidateRepoURL(%q) = %v, want nil", r, err)
		}
	}

	invalidRepos := []string{
		"",
		"   ",
		"--upload-pack=evil",
		"ext::sh -c touch /tmp/pwn",
		"fd::3",
		"git@github.com::owner/repo.git",
		"https://token@gitlab.com/org/repo.git",
		"https://user:pass@gitlab.com/org/repo.git",
		"ssh://git:pass@gitlab.com/org/repo.git",
		"ssh://-oProxyCommand=id/org/repo.git",
		"git@-oProxyCommand=id:org/repo.git",
		"https://github.com/owner/repo/tree/main/skills/plan",
		"https://gitlab.com/org/repo.git?token=secret",
		"https://gitlab.com/org/repo.git#frag",
		"file://evil.com/share/repo",
		"file:///tmp/work#1/repo",
		"owner/repo",
		"https://github.com/org/repo\x1b.git",
	}
	for _, r := range invalidRepos {
		if err := ValidateRepoURL(r); err == nil {
			t.Errorf("ValidateRepoURL(%q) = nil, want error", r)
		}
	}

	invalidRefs := []string{
		"-evil", "--branch=x", "*", "v1.*", "main?", "feat[0]",
		"HEAD~1", "HEAD^", "a:b", "main@{0}", "a..b", `a\b`, "/main", "main/",
		"main branch", "main\x1b", "main\x7f",
	}
	for _, ref := range invalidRefs {
		if err := ValidateRef(ref); err == nil {
			t.Errorf("ValidateRef(%q) = nil, want error", ref)
		}
	}

	invalidSubpaths := []string{
		"/abs", "trailing/", "../escape", "a/../b", `a\b`,
		"skills/demo\x1b[31m", "skills/a\nb", "skills/a\x00b", "skills/a\x7fb",
	}
	for _, sp := range invalidSubpaths {
		if err := ValidateSubpath(sp); err == nil {
			t.Errorf("ValidateSubpath(%q) = nil, want error", sp)
		}
	}
}
