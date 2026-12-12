package remote

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// GitRunner abstracts system Git operations so CLI commands can be tested deterministically
// against real local repositories or wrapped in spies.
type GitRunner interface {
	LSRemote(ctx context.Context, repo, ref string) (string, error)
	Clone(ctx context.Context, repo, ref, dstDir string) error
	RevParseHEAD(ctx context.Context, repoDir string) (string, error)
	IsDetachedHEAD(ctx context.Context, repoDir string) (bool, error)
}

// ExecGit implements GitRunner by invoking the system git binary via os/exec.
type ExecGit struct {
	// GitBinary optionally overrides the executable name looked up in PATH (defaults to "git").
	GitBinary string
}

func (g *ExecGit) lookPath() (string, error) {
	bin := cmp.Or(g.GitBinary, "git")
	path, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("git binary %q not found in PATH (install git to manage remote skills): %w", bin, err)
	}
	return path, nil
}

func (g *ExecGit) run(ctx context.Context, subcmd string, args ...string) (string, error) {
	gitPath, err := g.lookPath()
	if err != nil {
		return "", err
	}
	cmdArgs := append([]string{"-c", "protocol.ext.allow=never"}, args...)
	cmd := exec.CommandContext(ctx, gitPath, cmdArgs...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errDetail := strings.TrimSpace(stderr.String())
		if errDetail != "" {
			return "", fmt.Errorf("git %s: %w: %s", subcmd, err, errDetail)
		}
		return "", fmt.Errorf("git %s: %w", subcmd, err)
	}
	return stdout.String(), nil
}

func validateRepoArg(repo string) error {
	return ValidateRepoURL(repo)
}

// LSRemote queries the upstream commit SHA for ref (or HEAD when ref is empty) without cloning.
// For annotated tags, it prefers the peeled refs/tags/<ref>^{} commit SHA so the returned SHA
// matches git rev-parse HEAD.
func (g *ExecGit) LSRemote(ctx context.Context, repo, ref string) (string, error) {
	if err := validateRepoArg(repo); err != nil {
		return "", err
	}
	if err := ValidateRef(ref); err != nil {
		return "", fmt.Errorf("invalid ref %q: %w", ref, err)
	}

	var args []string
	if ref == "" {
		args = []string{"ls-remote", "--", repo, "HEAD"}
	} else {
		args = []string{
			"ls-remote", "--", repo,
			"refs/heads/" + ref,
			"refs/tags/" + ref,
			"refs/tags/" + ref + "^{}",
		}
	}

	out, err := g.run(ctx, "ls-remote", args...)
	if err != nil {
		return "", err
	}

	refs := parseLSRemoteOutput(out)
	if ref == "" {
		if sha, ok := refs["HEAD"]; ok && sha != "" {
			return sha, nil
		}
		return "", fmt.Errorf("remote repository %s has no HEAD ref", repo)
	}

	if sha, ok := refs["refs/heads/"+ref]; ok && sha != "" {
		return sha, nil
	}
	if sha, ok := refs["refs/tags/"+ref+"^{}"]; ok && sha != "" {
		return sha, nil
	}
	if sha, ok := refs["refs/tags/"+ref]; ok && sha != "" {
		return sha, nil
	}
	return "", fmt.Errorf("ref %q not found in %s", ref, repo)
}

// Clone performs a shallow clone (depth 1, without recursing submodules) of repo into dstDir,
// optionally checking out ref.
func (g *ExecGit) Clone(ctx context.Context, repo, ref, dstDir string) error {
	if err := validateRepoArg(repo); err != nil {
		return err
	}
	if err := ValidateRef(ref); err != nil {
		return fmt.Errorf("invalid ref %q: %w", ref, err)
	}
	trimmedDst := strings.TrimSpace(dstDir)
	if trimmedDst == "" || strings.HasPrefix(trimmedDst, "-") || hasControlChar(dstDir) {
		return fmt.Errorf("invalid clone destination %q", dstDir)
	}

	args := []string{"clone", "--depth", "1", "--no-recurse-submodules"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, "--", repo, dstDir)

	_, err := g.run(ctx, "clone", args...)
	return err
}

// RevParseHEAD returns the full commit SHA checked out at HEAD in repoDir.
func (g *ExecGit) RevParseHEAD(ctx context.Context, repoDir string) (string, error) {
	trimmedDir := strings.TrimSpace(repoDir)
	if trimmedDir == "" || strings.HasPrefix(trimmedDir, "-") || hasControlChar(repoDir) {
		return "", fmt.Errorf("invalid repo directory %q", repoDir)
	}
	out, err := g.run(ctx, "rev-parse", "-C", repoDir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", fmt.Errorf("empty HEAD commit SHA in %s", repoDir)
	}
	return sha, nil
}

// IsDetachedHEAD reports whether repoDir has a detached HEAD (e.g., checked out at a tag
// rather than a branch) using a local git symbolic-ref check without any network call.
func (g *ExecGit) IsDetachedHEAD(ctx context.Context, repoDir string) (bool, error) {
	trimmedDir := strings.TrimSpace(repoDir)
	if trimmedDir == "" || strings.HasPrefix(trimmedDir, "-") || hasControlChar(repoDir) {
		return false, fmt.Errorf("invalid repo directory %q", repoDir)
	}
	_, err := g.run(ctx, "symbolic-ref", "-C", repoDir, "symbolic-ref", "-q", "HEAD")
	if err == nil {
		return false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return true, nil
	}
	return false, err
}

func parseLSRemoteOutput(out string) map[string]string {
	refs := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		refs[fields[1]] = fields[0]
	}
	return refs
}
