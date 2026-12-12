package remote

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const skillFileName = "SKILL.md"

// DiscoveredSkill represents one skill directory found inside a cloned Git repository.
type DiscoveredSkill struct {
	Name    string // Skill directory name (or sanitized repoName for single-skill root repos)
	Subpath string // "." for root single-skill repos, else slash-separated relative path
	Dir     string // Absolute path to the skill directory inside the cloned repo
}

// DiscoverSkills locates skills containing SKILL.md inside repoDir.
//
// Resolution order:
//  1. If explicitSubpath is non-empty, verifies <repoDir>/<explicitSubpath>/SKILL.md exists.
//  2. Else if <repoDir>/SKILL.md exists, treats the repo as a single-skill root repo (subpath ".").
//  3. Else walks repoDir in lexical order, skipping .git, .github, node_modules, vendor, and
//     dot-directories other than .claude and .agents, returning filepath.SkipDir whenever a skill
//     directory is found so nested reference directories are never misidentified as separate skills.
func DiscoverSkills(repoDir, repoName, explicitSubpath string) ([]DiscoveredSkill, error) {
	absRoot, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, fmt.Errorf("resolving repo directory %s: %w", repoDir, err)
	}
	info, err := os.Lstat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("checking repo directory %s: %w", absRoot, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("repo path %s is a symlink, expected a real directory", absRoot)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("repo path %s is not a directory", absRoot)
	}

	if explicitSubpath != "" {
		return discoverExplicitSubpath(absRoot, repoName, explicitSubpath)
	}

	if hasSkillFile(absRoot) {
		name := cleanSegment(strings.TrimSuffix(cmp.Or(repoName, filepath.Base(absRoot)), ".git"))
		if name == "" {
			return nil, fmt.Errorf("could not determine valid skill name from repository %q", repoName)
		}
		return []DiscoveredSkill{{
			Name:    name,
			Subpath: ".",
			Dir:     absRoot,
		}}, nil
	}

	var skills []DiscoveredSkill
	err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(absRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}

		name := d.Name()
		if shouldSkipDir(name) {
			return filepath.SkipDir
		}

		if hasSkillFile(path) {
			subpath := filepath.ToSlash(rel)
			if validName := cleanSegment(name); validName != "" && ValidateSubpath(subpath) == nil {
				skills = append(skills, DiscoveredSkill{
					Name:    validName,
					Subpath: subpath,
					Dir:     path,
				})
			}
			// Never descend into nested folders inside an identified skill.
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking repository %s: %w", absRoot, err)
	}

	if len(skills) == 0 {
		return nil, errors.New("no skills (SKILL.md) found in repository")
	}
	return skills, nil
}

// ResolveSubpath safely resolves subpath inside repoDir by walking every path component with
// os.Lstat (rejecting any symlink component), verifying canonical root containment, and
// confirming the target is a real directory containing a safe SKILL.md inside that directory.
func ResolveSubpath(repoDir, subpath string) (string, error) {
	if subpath == "" {
		return "", errors.New("subpath cannot be empty")
	}
	if err := ValidateSubpath(subpath); err != nil {
		return "", fmt.Errorf("invalid subpath %q: %w", subpath, err)
	}

	absRoot, err := filepath.Abs(repoDir)
	if err != nil {
		return "", fmt.Errorf("resolving repo directory %s: %w", repoDir, err)
	}
	rootInfo, err := os.Lstat(absRoot)
	if err != nil {
		return "", fmt.Errorf("checking repo directory %s: %w", absRoot, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("repo path %s is a symlink, expected a real directory", absRoot)
	}
	if !rootInfo.IsDir() {
		return "", fmt.Errorf("repo path %s is not a directory", absRoot)
	}

	cur := absRoot
	if subpath != "." {
		for _, seg := range strings.Split(subpath, "/") {
			cur = filepath.Join(cur, seg)
			info, err := os.Lstat(cur)
			if err != nil {
				return "", fmt.Errorf("checking subpath %q: %w", subpath, err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("subpath %q traverses symlink at %q", subpath, seg)
			}
			if !info.IsDir() {
				return "", fmt.Errorf("subpath %q component %q is not a directory", subpath, seg)
			}
		}
	}

	if !isWithinRoot(cur, absRoot) {
		return "", fmt.Errorf("subpath %q escapes repository root", subpath)
	}
	if err := validateSkillFile(cur); err != nil {
		return "", fmt.Errorf("subpath %q: %w", subpath, err)
	}
	return cur, nil
}

func discoverExplicitSubpath(absRoot, repoName, subpath string) ([]DiscoveredSkill, error) {
	targetDir, err := ResolveSubpath(absRoot, subpath)
	if err != nil {
		return nil, err
	}

	var rawName string
	if subpath == "." {
		rawName = strings.TrimSuffix(cmp.Or(repoName, filepath.Base(absRoot)), ".git")
	} else {
		rawName = filepath.Base(targetDir)
	}
	name := cleanSegment(rawName)
	if name == "" {
		return nil, fmt.Errorf("invalid skill name %q derived from subpath %q", rawName, subpath)
	}

	return []DiscoveredSkill{{
		Name:    name,
		Subpath: subpath,
		Dir:     targetDir,
	}}, nil
}

func shouldSkipDir(name string) bool {
	switch name {
	case ".git", ".github", "node_modules", "vendor":
		return true
	case ".claude", ".agents":
		return false
	default:
		return strings.HasPrefix(name, ".")
	}
}

func hasSkillFile(dir string) bool {
	return validateSkillFile(dir) == nil
}

func validateSkillFile(dir string) error {
	skillPath := filepath.Join(dir, skillFileName)
	info, err := os.Lstat(skillPath)
	if err != nil {
		return fmt.Errorf("missing %s: %w", skillFileName, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		linkTarget, err := os.Readlink(skillPath)
		if err != nil {
			return fmt.Errorf("reading %s symlink: %v", skillFileName, err)
		}
		if filepath.IsAbs(linkTarget) {
			return fmt.Errorf("%s symlink %q must not be absolute", skillFileName, linkTarget)
		}
		cleaned := filepath.Clean(linkTarget)
		if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%s symlink %q escapes skill directory", skillFileName, linkTarget)
		}
		resolved, err := filepath.EvalSymlinks(skillPath)
		if err != nil {
			return fmt.Errorf("%s symlink %q cannot be resolved safely: %v", skillFileName, linkTarget, err)
		}
		if !isWithinRoot(resolved, dir) {
			return fmt.Errorf("%s symlink %q resolves outside skill directory", skillFileName, linkTarget)
		}
		targetInfo, err := os.Stat(resolved)
		if err != nil || !targetInfo.Mode().IsRegular() {
			return fmt.Errorf("%s symlink %q does not point to a regular file", skillFileName, linkTarget)
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", skillFileName)
	}
	return nil
}

func isWithinRoot(candidate, root string) bool {
	canonRoot, err := canonicalExistingPath(root)
	if err != nil {
		return false
	}
	canonCand, err := canonicalExistingPath(candidate)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(canonRoot, canonCand)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func canonicalExistingPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}
