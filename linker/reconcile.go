package linker

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Mount describes a single desired symlink inside a target directory.
type Mount struct {
	LinkName   string // filename inside targetDir
	TargetPath string // absolute path to the skill directory inside vault
}

// Report summarizes the changes made by Reconcile.
type Report struct {
	Created       []string
	Updated       []string
	Removed       []string
	BrokenCleaned []string
	Warnings      []string
}

// Reconcile idempotently synchronizes targetDir to match desired mounts from vaultDir.
//
// Ownership rules:
//   - All symlinks created are absolute paths.
//   - Any dangling symlink in targetDir (regardless of target) is removed.
//   - Any symlink pointing into vaultDir that is not in desired is removed.
//   - Non-symlink files/directories and valid non-vault symlinks are never deleted or overwritten.
func Reconcile(targetDir, vaultDir string, desired []Mount) (*Report, error) {
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return nil, fmt.Errorf("resolving target dir %s: %w", targetDir, err)
	}
	absVault, err := filepath.Abs(vaultDir)
	if err != nil {
		return nil, fmt.Errorf("resolving vault dir %s: %w", vaultDir, err)
	}

	desiredMap := make(map[string]string, len(desired))
	sortedDesired := slices.Clone(desired)
	slices.SortFunc(sortedDesired, func(a, b Mount) int {
		return cmp.Compare(a.LinkName, b.LinkName)
	})
	for _, m := range sortedDesired {
		if err := validateLinkName(m.LinkName); err != nil {
			return nil, fmt.Errorf("invalid mount link name %q: %w", m.LinkName, err)
		}
		if _, dup := desiredMap[m.LinkName]; dup {
			return nil, fmt.Errorf("duplicate mount link name %q", m.LinkName)
		}
		absSkill, err := filepath.Abs(m.TargetPath)
		if err != nil {
			return nil, fmt.Errorf("resolving skill path %s: %w", m.TargetPath, err)
		}
		desiredMap[m.LinkName] = absSkill
	}

	if err := os.MkdirAll(absTarget, 0o755); err != nil {
		return nil, fmt.Errorf("creating target dir %s: %w", absTarget, err)
	}

	rep := &Report{}

	// Pass 1: clean dangling symlinks and stale vault symlinks.
	entries, err := os.ReadDir(absTarget)
	if err != nil {
		return nil, fmt.Errorf("reading target dir %s: %w", absTarget, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		entryPath := filepath.Join(absTarget, name)

		info, err := os.Lstat(entryPath)
		if err != nil {
			return nil, fmt.Errorf("lstat %s: %w", entryPath, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}

		if isBrokenSymlink(entryPath) {
			if err := os.Remove(entryPath); err != nil {
				return nil, fmt.Errorf("removing broken symlink %s: %w", entryPath, err)
			}
			rep.BrokenCleaned = append(rep.BrokenCleaned, name)
			continue
		}

		if _, keep := desiredMap[name]; !keep && PointsInside(entryPath, absVault) {
			if err := os.Remove(entryPath); err != nil {
				return nil, fmt.Errorf("removing stale vault symlink %s: %w", entryPath, err)
			}
			rep.Removed = append(rep.Removed, name)
		}
	}

	// Pass 2: create or update desired symlinks.
	for _, m := range sortedDesired {
		absSkill := desiredMap[m.LinkName]
		if info, err := os.Stat(absSkill); err != nil || !info.IsDir() {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: vault skill missing at %s", m.LinkName, absSkill))
			continue
		}

		linkPath := filepath.Join(absTarget, m.LinkName)
		info, err := os.Lstat(linkPath)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("lstat %s: %w", linkPath, err)
			}
			if err := os.Symlink(absSkill, linkPath); err != nil {
				return nil, fmt.Errorf("creating symlink %s -> %s: %w", linkPath, absSkill, err)
			}
			rep.Created = append(rep.Created, m.LinkName)
			continue
		}

		if info.Mode()&os.ModeSymlink == 0 {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: existing non-symlink entry skipped (run 'skl tidy' first)", m.LinkName))
			continue
		}

		existingTarget, err := os.Readlink(linkPath)
		if err != nil {
			return nil, fmt.Errorf("readlink %s: %w", linkPath, err)
		}
		if existingTarget == absSkill {
			continue
		}

		if !PointsInside(linkPath, absVault) {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: existing non-vault symlink (%s) skipped", m.LinkName, existingTarget))
			continue
		}

		if err := os.Remove(linkPath); err != nil {
			return nil, fmt.Errorf("removing outdated symlink %s: %w", linkPath, err)
		}
		if err := os.Symlink(absSkill, linkPath); err != nil {
			return nil, fmt.Errorf("recreating symlink %s -> %s: %w", linkPath, absSkill, err)
		}
		rep.Updated = append(rep.Updated, m.LinkName)
	}

	return rep, nil
}

// CleanBroken removes all dangling symlinks inside targetDir and returns their names.
// If targetDir does not exist, it returns nil, nil.
func CleanBroken(targetDir string) ([]string, error) {
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", targetDir, err)
	}

	var cleaned []string
	for _, entry := range entries {
		entryPath := filepath.Join(targetDir, entry.Name())
		info, err := os.Lstat(entryPath)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if isBrokenSymlink(entryPath) {
			if err := os.Remove(entryPath); err != nil {
				return nil, fmt.Errorf("removing broken symlink %s: %w", entryPath, err)
			}
			cleaned = append(cleaned, entry.Name())
		}
	}
	return cleaned, nil
}

// PointsInside reports whether symlinkPath points to a path inside dir.
func PointsInside(symlinkPath, dir string) bool {
	target, err := resolveSymlinkDestination(symlinkPath)
	if err != nil {
		return false
	}
	return pathWithin(target, dir)
}

func validateLinkName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("link name must not be empty or dot-path")
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("link name must not contain path separators")
	}
	return nil
}

func isBrokenSymlink(symlinkPath string) bool {
	_, err := os.Stat(symlinkPath)
	return errors.Is(err, os.ErrNotExist)
}

func resolveSymlinkDestination(symlinkPath string) (string, error) {
	raw, err := os.Readlink(symlinkPath)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(filepath.Dir(symlinkPath), raw)
	}
	cleaned := filepath.Clean(raw)
	if evaled, err := filepath.EvalSymlinks(cleaned); err == nil {
		return evaled, nil
	}
	return cleaned, nil
}

func pathWithin(candidate, root string) bool {
	canonRoot := canonicalPath(root)
	canonCandidate := canonicalPath(candidate)

	rel, err := filepath.Rel(canonRoot, canonCandidate)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if evaled, err := filepath.EvalSymlinks(abs); err == nil {
		return evaled
	}
	return abs
}
