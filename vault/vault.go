package vault

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	SkillFileName      = "SKILL.md"
	DefaultLocalSource = "local"
)

// Skill represents a discovered skill inside the vault at <vault>/<source>/<name>/.
type Skill struct {
	Source string
	Name   string
	Ref    string // "<source>/<name>"
	Path   string // absolute path "<vault>/<source>/<name>"
}

// Vault is the single source of truth directory holding all archived skills.
type Vault struct {
	Root string
}

// Open validates that root exists as a directory and returns a Vault handle.
func Open(root string) (*Vault, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolving vault path %s: %w", root, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("opening vault %s: %w", abs, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("vault path %s is not a directory", abs)
	}
	return &Vault{Root: abs}, nil
}

// Init creates the vault directory if it does not exist and returns a Vault handle.
func Init(root string) (*Vault, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolving vault path %s: %w", root, err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("creating vault directory %s: %w", abs, err)
	}
	return &Vault{Root: abs}, nil
}

// ManifestPath returns the absolute path to <vault>/manifest.toml.
func (v *Vault) ManifestPath() string {
	return filepath.Join(v.Root, "manifest.toml")
}

// LockPath returns the absolute path to <vault>/lock.toml.
func (v *Vault) LockPath() string {
	return filepath.Join(v.Root, LockFileName)
}

// SkillPath returns the absolute path to a skill referenced by "<source>/<name>".
func (v *Vault) SkillPath(ref string) string {
	return filepath.Join(v.Root, filepath.FromSlash(ref))
}

// HasSkill reports whether <vault>/<source>/<name> exists as a directory.
func (v *Vault) HasSkill(source, name string) bool {
	info, err := os.Stat(filepath.Join(v.Root, source, name))
	return err == nil && info.IsDir()
}

// IsSkillDir reports whether dir contains a regular SKILL.md file.
func IsSkillDir(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, SkillFileName))
	return err == nil && !info.IsDir()
}

// ListSkills scans the vault strictly two levels deep (<source>/<skill>/)
// and returns all directories containing SKILL.md, sorted by Source then Name.
func (v *Vault) ListSkills() ([]Skill, error) {
	sourceEntries, err := os.ReadDir(v.Root)
	if err != nil {
		return nil, fmt.Errorf("reading vault root %s: %w", v.Root, err)
	}

	var skills []Skill
	for _, srcEntry := range sourceEntries {
		srcName := srcEntry.Name()
		if strings.HasPrefix(srcName, ".") || !srcEntry.IsDir() {
			continue
		}

		srcDir := filepath.Join(v.Root, srcName)
		skillEntries, err := os.ReadDir(srcDir)
		if err != nil {
			return nil, fmt.Errorf("reading source directory %s: %w", srcDir, err)
		}

		for _, skEntry := range skillEntries {
			skName := skEntry.Name()
			if strings.HasPrefix(skName, ".") || !skEntry.IsDir() {
				continue
			}
			skDir := filepath.Join(srcDir, skName)
			if !IsSkillDir(skDir) {
				continue
			}
			skills = append(skills, Skill{
				Source: srcName,
				Name:   skName,
				Ref:    srcName + "/" + skName,
				Path:   skDir,
			})
		}
	}

	slices.SortFunc(skills, func(a, b Skill) int {
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return skills, nil
}
