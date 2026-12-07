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
)

// MigrateResult describes the outcome of migrating a single skill directory into the vault.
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
	if err := validateVaultSegment(source); err != nil {
		return nil, fmt.Errorf("invalid source %q: %w", source, err)
	}
	if err := validateVaultSegment(name); err != nil {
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
		restoreBackup(backupPath, dstDir, backupParent)
		return nil, fmt.Errorf("creating source directory for %s: %w", dstDir, err)
	}

	if err := moveDir(srcDir, dstDir); err != nil {
		restoreBackup(backupPath, dstDir, backupParent)
		return nil, fmt.Errorf("moving %s to %s: %w", srcDir, dstDir, err)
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

func restoreBackup(backupPath, dstDir, backupParent string) {
	if backupPath == "" {
		return
	}
	_ = os.Rename(backupPath, dstDir)
	_ = os.RemoveAll(backupParent)
}

func validateVaultSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
		return fmt.Errorf("segment %q must not be empty or dot-prefixed", seg)
	}
	if strings.ContainsAny(seg, `/\`) {
		return fmt.Errorf("segment %q must not contain path separators", seg)
	}
	return nil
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
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)

		info, err := d.Info()
		if err != nil {
			return err
		}

		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(linkTarget, target)
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		return copyFile(path, target, info.Mode().Perm())
	})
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
