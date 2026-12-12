package vault

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/nickwkt/skl/manifest"
)

var osRename = os.Rename

// MigrateResult describes the outcome of migrating or installing a single skill directory into the vault.
type MigrateResult struct {
	Skill       Skill
	Skipped     bool
	Overwritten bool
	StrippedGit bool
}

// Migrate moves srcDir into <vault>/<source>/<name>/, stripping any nested .git directory.
// If the destination already exists in the vault, confirmOverwrite is called to decide
// whether to replace it (true) or skip migration (false).
func (v *Vault) Migrate(srcDir, source, name string, confirmOverwrite func(ref string) (bool, error)) (*MigrateResult, error) {
	if err := ValidateSegment(source); err != nil {
		return nil, fmt.Errorf("invalid source %q: %w", source, err)
	}
	if err := ValidateSegment(name); err != nil {
		return nil, fmt.Errorf("invalid skill name %q: %w", name, err)
	}
	if isSameOrWithin(srcDir, v.Root) {
		return nil, fmt.Errorf("refusing to migrate %s: source is already inside vault %s", srcDir, v.Root)
	}

	ref := source + "/" + name
	dstDir := filepath.Join(v.Root, source, name)

	res := &MigrateResult{
		Skill: Skill{
			Source: source,
			Name:   name,
			Ref:    ref,
			Path:   dstDir,
		},
	}

	var backupParent, backupPath string
	if _, err := os.Lstat(dstDir); err == nil {
		overwrite := false
		if confirmOverwrite != nil {
			ok, err := confirmOverwrite(ref)
			if err != nil {
				return nil, fmt.Errorf("confirming overwrite for %s: %w", ref, err)
			}
			overwrite = ok
		}
		if !overwrite {
			res.Skipped = true
			return res, nil
		}
		backupParent, err = os.MkdirTemp(filepath.Dir(dstDir), ".skl-backup-*")
		if err != nil {
			return nil, fmt.Errorf("creating backup dir for %s: %w", dstDir, err)
		}
		backupPath = filepath.Join(backupParent, name)
		if err := os.Rename(dstDir, backupPath); err != nil {
			_ = os.RemoveAll(backupParent)
			return nil, fmt.Errorf("backing up existing vault skill %s: %w", dstDir, err)
		}
		res.Overwritten = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("checking destination %s: %w", dstDir, err)
	}

	if err := os.MkdirAll(filepath.Dir(dstDir), 0o755); err != nil {
		restoreErr := restoreBackup(backupPath, dstDir, backupParent)
		return nil, errors.Join(fmt.Errorf("creating source directory for %s: %w", dstDir, err), restoreErr)
	}

	if err := moveDir(srcDir, dstDir); err != nil {
		restoreErr := restoreBackup(backupPath, dstDir, backupParent)
		return nil, errors.Join(fmt.Errorf("moving %s to %s: %w", srcDir, dstDir, err), restoreErr)
	}

	if backupParent != "" {
		_ = os.RemoveAll(backupParent)
	}

	nestedGit := filepath.Join(dstDir, ".git")
	if _, err := os.Lstat(nestedGit); err == nil {
		if err := os.RemoveAll(nestedGit); err != nil {
			return nil, fmt.Errorf("stripping nested .git in %s: %w", dstDir, err)
		}
		res.StrippedGit = true
	}

	return res, nil
}

// InstallDir non-destructively copies srcDir into <vault>/<source>/<name>/ while stripping
// any .git entries and leaving srcDir untouched. If the destination already exists,
// confirmOverwrite decides whether to atomically swap via a sibling .skl-backup-* directory
// (restoring the previous skill on failure) or skip installation.
func (v *Vault) InstallDir(srcDir, source, name string, confirmOverwrite func(ref string) (bool, error)) (*MigrateResult, error) {
	if err := ValidateSegment(source); err != nil {
		return nil, fmt.Errorf("invalid source %q: %w", source, err)
	}
	if err := ValidateSegment(name); err != nil {
		return nil, fmt.Errorf("invalid skill name %q: %w", name, err)
	}
	if isSameOrWithin(srcDir, v.Root) {
		return nil, fmt.Errorf("refusing to install %s: source is already inside vault %s", srcDir, v.Root)
	}

	srcInfo, err := os.Lstat(srcDir)
	if err != nil {
		return nil, fmt.Errorf("checking source directory %s: %w", srcDir, err)
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("source path %s is a symlink, expected a real directory", srcDir)
	}
	if !srcInfo.IsDir() {
		return nil, fmt.Errorf("source path %s is not a directory", srcDir)
	}

	ref := source + "/" + name
	sourceDir := filepath.Join(v.Root, source)
	dstDir := filepath.Join(sourceDir, name)

	res := &MigrateResult{
		Skill: Skill{
			Source: source,
			Name:   name,
			Ref:    ref,
			Path:   dstDir,
		},
	}

	dstExists := false
	if _, err := os.Lstat(dstDir); err == nil {
		dstExists = true
		overwrite := false
		if confirmOverwrite != nil {
			ok, err := confirmOverwrite(ref)
			if err != nil {
				return nil, fmt.Errorf("confirming overwrite for %s: %w", ref, err)
			}
			overwrite = ok
		}
		if !overwrite {
			res.Skipped = true
			return res, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("checking destination %s: %w", dstDir, err)
	}

	sourceDirExisted := true
	if _, err := os.Stat(sourceDir); errors.Is(err, os.ErrNotExist) {
		sourceDirExisted = false
	}
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating source directory for %s: %w", dstDir, err)
	}

	installed := false
	stageParent, err := os.MkdirTemp(sourceDir, ".skl-stage-*")
	if err != nil {
		if !sourceDirExisted {
			_ = os.Remove(sourceDir)
		}
		return nil, fmt.Errorf("creating staging dir for %s: %w", dstDir, err)
	}
	defer func() {
		_ = os.RemoveAll(stageParent)
		if !sourceDirExisted && !installed {
			_ = os.Remove(sourceDir)
		}
	}()

	stagePath := filepath.Join(stageParent, name)
	strippedGit, err := copyDirSkippingGit(srcDir, stagePath)
	if err != nil {
		return nil, fmt.Errorf("staging %s to %s: %w", srcDir, dstDir, err)
	}
	res.StrippedGit = strippedGit

	var backupParent, backupPath string
	if dstExists {
		backupParent, err = os.MkdirTemp(sourceDir, ".skl-backup-*")
		if err != nil {
			return nil, fmt.Errorf("creating backup dir for %s: %w", dstDir, err)
		}
		backupPath = filepath.Join(backupParent, name)
		if err := osRename(dstDir, backupPath); err != nil {
			_ = os.RemoveAll(backupParent)
			return nil, fmt.Errorf("backing up existing vault skill %s: %w", dstDir, err)
		}
		res.Overwritten = true
	}

	if err := osRename(stagePath, dstDir); err != nil {
		restoreErr := restoreBackup(backupPath, dstDir, backupParent)
		return nil, errors.Join(fmt.Errorf("installing staged skill into %s: %w", dstDir, err), restoreErr)
	}
	installed = true

	if backupParent != "" {
		_ = os.RemoveAll(backupParent)
	}

	return res, nil
}

// RemoveSkill removes <vault>/<source>/<name> if it exists and prunes <vault>/<source>
// if that parent directory becomes empty. It never removes v.Root.
func (v *Vault) RemoveSkill(source, name string) (bool, error) {
	if err := ValidateSegment(source); err != nil {
		return false, fmt.Errorf("invalid source %q: %w", source, err)
	}
	if err := ValidateSegment(name); err != nil {
		return false, fmt.Errorf("invalid skill name %q: %w", name, err)
	}

	sourceDir := filepath.Join(v.Root, source)
	skillDir := filepath.Join(sourceDir, name)

	if _, err := os.Lstat(skillDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("checking vault skill %s/%s: %w", source, name, err)
	}

	if err := os.RemoveAll(skillDir); err != nil {
		return false, fmt.Errorf("removing vault skill %s/%s: %w", source, name, err)
	}

	if filepath.Clean(sourceDir) != filepath.Clean(v.Root) {
		if entries, err := os.ReadDir(sourceDir); err == nil && len(entries) == 0 {
			_ = os.Remove(sourceDir)
		}
	}

	return true, nil
}

func restoreBackup(backupPath, dstDir, backupParent string) error {
	if backupPath == "" {
		return nil
	}
	if err := osRename(backupPath, dstDir); err != nil {
		return fmt.Errorf("restoring backup to %s failed (backup preserved at %s): %w", dstDir, backupPath, err)
	}
	_ = os.RemoveAll(backupParent)
	return nil
}

// ValidateSegment ensures a single Vault path segment (<source> or <skill>) is safe:
// non-empty, non-dot-prefixed, free of path separators, and free of control characters.
func ValidateSegment(seg string) error {
	if err := manifest.ValidateSegment(seg); err != nil {
		return err
	}
	if strings.HasPrefix(seg, ".") {
		return fmt.Errorf("segment %q must not be dot-prefixed", seg)
	}
	return nil
}

// ParseSkillRef validates and splits a strict two-level Vault "<source>/<skill>" reference,
// enforcing non-dot-prefixed and control-character-free segments.
func ParseSkillRef(ref string) (source, name string, err error) {
	source, name, err = manifest.ParseSkillRef(ref)
	if err != nil {
		return "", "", err
	}
	if err := ValidateSegment(source); err != nil {
		return "", "", fmt.Errorf("invalid source in %q: %w", ref, err)
	}
	if err := ValidateSegment(name); err != nil {
		return "", "", fmt.Errorf("invalid skill name in %q: %w", ref, err)
	}
	return source, name, nil
}

func isSameOrWithin(candidate, root string) bool {
	canonRoot := canonicalPath(root)
	canonCand := canonicalPath(candidate)
	rel, err := filepath.Rel(canonRoot, canonCand)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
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

func moveDir(src, dst string) error {
	err := os.Rename(src, dst)
	if err == nil {
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if err := copyDir(src, dst); err != nil {
		_ = os.RemoveAll(dst)
		return err
	}
	return os.RemoveAll(src)
}

func copyDir(src, dst string) error {
	_, err := copyDirInternal(src, dst, false)
	return err
}

func copyDirSkippingGit(src, dst string) (strippedGit bool, err error) {
	return copyDirInternal(src, dst, true)
}

func copyDirInternal(src, dst string, skipGit bool) (strippedGit bool, err error) {
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return false, err
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.IsDir() {
		return false, fmt.Errorf("source path %s is not a real directory", src)
	}
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return false, err
	}
	canonSrc, err := filepath.EvalSymlinks(absSrc)
	if err != nil {
		return false, err
	}

	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)

		if rel == "." {
			if d.Type()&os.ModeSymlink != 0 || !d.IsDir() {
				return fmt.Errorf("source path %s is not a real directory", path)
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		}

		if skipGit && d.Name() == ".git" {
			strippedGit = true
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := validateContainedSymlink(canonSrc, path, rel, linkTarget); err != nil {
				return err
			}
			return os.Symlink(linkTarget, target)
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type at %s: %v", path, info.Mode())
		}
		return copyFile(path, target, info.Mode().Perm())
	})
	return strippedGit, err
}

func validateContainedSymlink(canonSrc, linkPath, rel, linkTarget string) error {
	if linkTarget == "" {
		return fmt.Errorf("refusing empty symlink at %s", rel)
	}
	if filepath.IsAbs(linkTarget) || strings.HasPrefix(linkTarget, "/") || strings.HasPrefix(linkTarget, `\`) {
		return fmt.Errorf("refusing absolute symlink %s -> %s", rel, linkTarget)
	}
	cleaned := filepath.Clean(filepath.Join(filepath.Dir(rel), linkTarget))
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refusing symlink escaping skill root: %s -> %s", rel, linkTarget)
	}

	absParent, err := filepath.Abs(filepath.Dir(linkPath))
	if err != nil {
		return err
	}
	canonParent, err := filepath.EvalSymlinks(absParent)
	if err != nil {
		return err
	}
	if _, err := resolveContainedLink(canonSrc, canonParent, linkTarget, 0); err != nil {
		return fmt.Errorf("refusing unsafe symlink %s -> %s: %w", rel, linkTarget, err)
	}

	if resolved, err := filepath.EvalSymlinks(linkPath); err == nil {
		relResolved, relErr := filepath.Rel(canonSrc, resolved)
		if relErr != nil || relResolved == ".." || strings.HasPrefix(relResolved, ".."+string(filepath.Separator)) {
			return fmt.Errorf("refusing symlink resolving outside skill root: %s -> %s", rel, linkTarget)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("resolving symlink %s -> %s: %w", rel, linkTarget, err)
	}
	return nil
}

const maxSymlinkDepth = 40

func resolveContainedLink(canonSrc, startDir, linkTarget string, depth int) (string, error) {
	if depth > maxSymlinkDepth {
		return "", errors.New("too many levels of symbolic links")
	}
	if filepath.IsAbs(linkTarget) || strings.HasPrefix(linkTarget, "/") || strings.HasPrefix(linkTarget, `\`) {
		return "", errors.New("symlink target is absolute")
	}

	cur := startDir
	for _, seg := range strings.Split(filepath.ToSlash(linkTarget), "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if cur == canonSrc {
				return "", errors.New("symlink escapes skill root")
			}
			cur = filepath.Dir(cur)
			if !isWithinCanonical(cur, canonSrc) {
				return "", errors.New("symlink escapes skill root")
			}
		default:
			next := filepath.Join(cur, seg)
			info, err := os.Lstat(next)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					cur = next
					continue
				}
				return "", err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				subTarget, err := os.Readlink(next)
				if err != nil {
					return "", err
				}
				cur, err = resolveContainedLink(canonSrc, cur, subTarget, depth+1)
				if err != nil {
					return "", err
				}
				continue
			}
			cur = next
		}
	}
	if !isWithinCanonical(cur, canonSrc) {
		return "", errors.New("symlink escapes skill root")
	}
	return cur, nil
}

func isWithinCanonical(candidate, canonRoot string) bool {
	rel, err := filepath.Rel(canonRoot, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
