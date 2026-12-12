package vault

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/remote"
)

const (
	CurrentLockVersion = 1
	LockFileName       = "lock.toml"
)

// LockFile stores Git-synced upstream metadata for remote-installed skills at <vault>/lock.toml.
type LockFile struct {
	Version int                    `toml:"version"`
	Skills  map[string]LockedSkill `toml:"skills"`
}

// LockedSkill tracks the upstream Git repository and content digest of a Vault skill.
type LockedSkill struct {
	Repo        string `toml:"repo"`
	Subpath     string `toml:"subpath,omitempty"`
	Ref         string `toml:"ref,omitempty"`
	Commit      string `toml:"commit,omitempty"`
	ContentHash string `toml:"content_hash"`
	Pinned      bool   `toml:"pinned,omitempty"`
}

// NewLockFile returns an initialized empty version-1 LockFile.
func NewLockFile() *LockFile {
	return &LockFile{
		Version: CurrentLockVersion,
		Skills:  make(map[string]LockedSkill),
	}
}

// Validate verifies structural and security invariants on lf.
func (lf *LockFile) Validate() error {
	if lf == nil {
		return errors.New("lockfile is nil")
	}
	if lf.Version < 0 || lf.Version > CurrentLockVersion {
		return fmt.Errorf("unsupported lockfile version %d (supported: 1..%d)", lf.Version, CurrentLockVersion)
	}
	var errs []error
	for _, ref := range slices.Sorted(maps.Keys(lf.Skills)) {
		if _, _, err := ParseSkillRef(ref); err != nil {
			errs = append(errs, err)
			continue
		}
		entry := lf.Skills[ref]
		if err := remote.ValidateRepoURL(entry.Repo); err != nil {
			errs = append(errs, fmt.Errorf("skill %q: invalid repo: %w", ref, err))
		}
		if err := remote.ValidateSubpath(entry.Subpath); err != nil {
			errs = append(errs, fmt.Errorf("skill %q: invalid subpath %q: %w", ref, entry.Subpath, err))
		}
		if err := remote.ValidateRef(entry.Ref); err != nil {
			errs = append(errs, fmt.Errorf("skill %q: invalid ref %q: %w", ref, entry.Ref, err))
		}
	}
	return errors.Join(errs...)
}

// LoadLockFile reads and validates <vault>/lock.toml.
// If the file does not exist, it returns an empty version-1 LockFile and nil error.
func LoadLockFile(path string) (*LockFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewLockFile(), nil
		}
		return nil, fmt.Errorf("reading lockfile %s: %w", path, err)
	}

	var lf LockFile
	if err := toml.Unmarshal(data, &lf); err != nil {
		return nil, fmt.Errorf("parsing lockfile %s: %w", path, err)
	}
	lf.Version = cmp.Or(lf.Version, CurrentLockVersion)
	if lf.Skills == nil {
		lf.Skills = make(map[string]LockedSkill)
	}
	if err := lf.Validate(); err != nil {
		return nil, fmt.Errorf("validating lockfile %s: %w", path, err)
	}
	return &lf, nil
}

// SaveLockFile validates and writes lf to path in deterministic, git-diff-friendly TOML format.
func SaveLockFile(path string, lf *LockFile) error {
	if err := lf.Validate(); err != nil {
		return err
	}

	version := cmp.Or(lf.Version, CurrentLockVersion)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "version = %d\n", version)

	for _, ref := range slices.Sorted(maps.Keys(lf.Skills)) {
		entry := lf.Skills[ref]
		fmt.Fprintf(&buf, "\n[skills.%s]\n", manifest.QuoteTOMLString(ref))
		fmt.Fprintf(&buf, "repo = %s\n", manifest.QuoteTOMLString(entry.Repo))
		if entry.Subpath != "" {
			fmt.Fprintf(&buf, "subpath = %s\n", manifest.QuoteTOMLString(entry.Subpath))
		}
		if entry.Ref != "" {
			fmt.Fprintf(&buf, "ref = %s\n", manifest.QuoteTOMLString(entry.Ref))
		}
		if entry.Commit != "" {
			fmt.Fprintf(&buf, "commit = %s\n", manifest.QuoteTOMLString(entry.Commit))
		}
		if entry.ContentHash != "" {
			fmt.Fprintf(&buf, "content_hash = %s\n", manifest.QuoteTOMLString(entry.ContentHash))
		}
		if entry.Pinned {
			buf.WriteString("pinned = true\n")
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("writing lockfile %s: %w", path, err)
	}
	return nil
}

// HashDir computes a deterministic, umask-invariant sha256 digest of a skill directory's contents.
// It walks dir in lexical order, skips any ".git" entry, and hashes relative slash paths,
// entry kinds ("dir", "symlink:<target>", "file:exec" if mode&0o111 != 0 else "file:reg"),
// and length-framed file bytes.
func HashDir(dir string) (string, error) {
	rootInfo, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("lstat %s: %w", dir, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s is a symlink, expected a real directory", dir)
	}
	if !rootInfo.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}

	h := sha256.New()
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			if d.Type()&os.ModeSymlink != 0 || !d.IsDir() {
				return fmt.Errorf("%s is not a real directory", path)
			}
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		relSlash := filepath.ToSlash(rel)

		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return fmt.Errorf("readlink %s: %w", path, err)
			}
			kind := "symlink:" + target
			fmt.Fprintf(h, "%d:%s\x00%d:%s\n", len(relSlash), relSlash, len(kind), kind)
			return nil
		}

		if d.IsDir() {
			const kind = "dir"
			fmt.Fprintf(h, "%d:%s\x00%d:%s\n", len(relSlash), relSlash, len(kind), kind)
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type at %s: %v", path, info.Mode())
		}

		kind := "file:reg"
		if info.Mode().Perm()&0o111 != 0 {
			kind = "file:exec"
		}
		fmt.Fprintf(h, "%d:%s\x00%d:%s\x00%d:", len(relSlash), relSlash, len(kind), kind, info.Size())

		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		_, _ = h.Write([]byte{'\n'})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("hashing %s: %w", dir, err)
	}

	return fmt.Sprintf("sha256:%x", h.Sum(nil)), nil
}
