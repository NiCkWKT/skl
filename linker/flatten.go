package linker

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// FlattenedLink records a symlink in another target directory that was rewritten
// from a two-hop link into a direct one-hop link to the vault.
type FlattenedLink struct {
	TargetName string
	LinkName   string
}

// FlattenSymlinks scans all directories in targetDirs for symlinks whose immediate
// destination matches oldEntityPath, and rewrites them to point directly to newVaultPath.
func FlattenSymlinks(targetDirs map[string]string, oldEntityPath, newVaultPath string) ([]FlattenedLink, error) {
	absNew, err := filepath.Abs(newVaultPath)
	if err != nil {
		return nil, fmt.Errorf("resolving vault path %s: %w", newVaultPath, err)
	}
	wantOld := canonicalParentJoin(oldEntityPath)

	var flattened []FlattenedLink
	for _, targetName := range slices.Sorted(maps.Keys(targetDirs)) {
		dir := targetDirs[targetName]
		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("reading target dir %s: %w", dir, err)
		}

		for _, entry := range entries {
			linkPath := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(linkPath)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				continue
			}

			rawTarget, err := os.Readlink(linkPath)
			if err != nil {
				continue
			}
			if !filepath.IsAbs(rawTarget) {
				rawTarget = filepath.Join(dir, rawTarget)
			}
			immediateDest := canonicalParentJoin(rawTarget)
			if immediateDest != wantOld {
				continue
			}

			if err := os.Remove(linkPath); err != nil {
				return nil, fmt.Errorf("removing two-hop symlink %s: %w", linkPath, err)
			}
			if err := os.Symlink(absNew, linkPath); err != nil {
				return nil, fmt.Errorf("creating flattened symlink %s -> %s: %w", linkPath, absNew, err)
			}
			flattened = append(flattened, FlattenedLink{
				TargetName: targetName,
				LinkName:   entry.Name(),
			})
		}
	}
	return flattened, nil
}

// canonicalParentJoin resolves symlinks on the parent directory (e.g. /var -> /private/var on macOS)
// without following a symlink at the leaf itself.
func canonicalParentJoin(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	parent := filepath.Dir(abs)
	if evalParent, err := filepath.EvalSymlinks(parent); err == nil {
		parent = evalParent
	}
	return filepath.Join(parent, filepath.Base(abs))
}
