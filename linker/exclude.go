package linker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// FindGitRoot walks upward from startDir looking for a .git directory or gitdir file.
// Returns (workTreeRoot, gitDir, true, nil) when inside a Git repository, or ("", "", false, nil) otherwise.
func FindGitRoot(startDir string) (workTreeRoot, gitDir string, found bool, err error) {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return "", "", false, fmt.Errorf("resolving path %s: %w", startDir, err)
	}

	for {
		dotGit := filepath.Join(dir, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				return dir, dotGit, true, nil
			}
			// Handle git worktree / submodule .git file ("gitdir: <path>").
			data, readErr := os.ReadFile(dotGit)
			if readErr != nil {
				return "", "", false, fmt.Errorf("reading %s: %w", dotGit, readErr)
			}
			line := strings.TrimSpace(string(data))
			if after, ok := strings.CutPrefix(line, "gitdir:"); ok {
				gdir := strings.TrimSpace(after)
				if !filepath.IsAbs(gdir) {
					gdir = filepath.Join(dir, gdir)
				}
				return dir, resolveCommonGitDir(filepath.Clean(gdir)), true, nil
			}
			return "", "", false, fmt.Errorf("unexpected .git file format at %s", dotGit)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", "", false, fmt.Errorf("checking %s: %w", dotGit, err)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false, nil
		}
		dir = parent
	}
}

// SyncGitExclude updates .git/info/exclude for the Git repository containing startDir,
// maintaining a dedicated skl marker block for targetDir's mounted linkNames.
// Returns (true, nil) if exclude was updated, or (false, nil) if startDir is not inside a Git repo.
func SyncGitExclude(startDir, targetDir string, linkNames []string) (bool, error) {
	workRoot, gitDir, found, err := FindGitRoot(startDir)
	if err != nil || !found {
		return false, err
	}

	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return false, fmt.Errorf("resolving target dir %s: %w", targetDir, err)
	}
	relTarget, err := filepath.Rel(workRoot, absTarget)
	if err != nil || relTarget == ".." || strings.HasPrefix(relTarget, ".."+string(filepath.Separator)) {
		return false, fmt.Errorf("target dir %s is outside git worktree %s", absTarget, workRoot)
	}
	relTargetSlash := filepath.ToSlash(relTarget)

	beginMarker := fmt.Sprintf("# skl:local:%s:begin", relTargetSlash)
	endMarker := fmt.Sprintf("# skl:local:%s:end", relTargetSlash)

	excludePath := filepath.Join(gitDir, "info", "exclude")
	existing, err := os.ReadFile(excludePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("reading %s: %w", excludePath, err)
	}

	// Strip existing managed block for this targetSubdir.
	keptLines := stripBlock(string(existing), beginMarker, endMarker)

	// Build new block if any links remain.
	if len(linkNames) > 0 {
		sorted := slices.Clone(linkNames)
		slices.Sort(sorted)
		sorted = slices.Compact(sorted)

		if len(keptLines) > 0 && keptLines[len(keptLines)-1] != "" {
			keptLines = append(keptLines, "")
		}
		keptLines = append(keptLines, beginMarker)
		for _, name := range sorted {
			if relTargetSlash == "." {
				keptLines = append(keptLines, "/"+name)
			} else {
				keptLines = append(keptLines, "/"+relTargetSlash+"/"+name)
			}
		}
		keptLines = append(keptLines, endMarker)
	}

	var out strings.Builder
	for _, line := range keptLines {
		out.WriteString(line)
		out.WriteByte('\n')
	}

	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return false, fmt.Errorf("creating %s: %w", filepath.Dir(excludePath), err)
	}
	if err := os.WriteFile(excludePath, []byte(out.String()), 0o644); err != nil {
		return false, fmt.Errorf("writing %s: %w", excludePath, err)
	}
	return true, nil
}

func stripBlock(content, beginMarker, endMarker string) []string {
	if content == "" {
		return nil
	}
	rawLines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	var kept []string
	inBlock := false
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == beginMarker {
			inBlock = true
			continue
		}
		if trimmed == endMarker {
			inBlock = false
			continue
		}
		if !inBlock {
			kept = append(kept, line)
		}
	}
	// Trim trailing blank lines left behind when a block is removed.
	for len(kept) > 0 && kept[len(kept)-1] == "" {
		kept = kept[:len(kept)-1]
	}
	return kept
}

// resolveCommonGitDir follows a git worktree's commondir file so info/exclude is
// written to $GIT_COMMON_DIR/info/exclude, where Git actually reads it.
func resolveCommonGitDir(gitDir string) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	common := strings.TrimSpace(string(data))
	if common == "" {
		return gitDir
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	return filepath.Clean(common)
}
