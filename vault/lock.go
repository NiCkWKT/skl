package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/nickwkt/skl/remote"
)

// SkillLock represents the subset of ~/.agents/.skill-lock.json used for source inference.
type SkillLock struct {
	Version int                  `json:"version"`
	Skills  map[string]LockEntry `json:"skills"`
}

// LockEntry describes one installed skill record in .skill-lock.json.
type LockEntry struct {
	Source     string `json:"source"`
	SourceType string `json:"sourceType"`
	SourceURL  string `json:"sourceUrl"`
}

// LoadLock reads a .skill-lock.json file. If the file does not exist, it returns
// an empty SkillLock and a nil error.
func LoadLock(path string) (*SkillLock, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &SkillLock{Skills: make(map[string]LockEntry)}, nil
		}
		return nil, fmt.Errorf("reading skill lock %s: %w", path, err)
	}

	var lock SkillLock
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("parsing skill lock %s: %w", path, err)
	}
	if lock.Skills == nil {
		lock.Skills = make(map[string]LockEntry)
	}
	return &lock, nil
}

// InferSource determines the vault <source> directory name for skillName.
// It extracts the owner from the lock file's source field, using "<owner>--<repo>"
// if a repo-disambiguated entry already exists in v, and falling back to "local"
// when no valid source can be determined.
func (l *SkillLock) InferSource(skillName string, v *Vault) string {
	if l == nil {
		return DefaultLocalSource
	}
	entry, ok := l.Skills[skillName]
	if !ok {
		return DefaultLocalSource
	}

	raw := entry.Source
	if raw == "" {
		raw = entry.SourceURL
	}
	owner, repo := parseOwnerRepo(raw)
	if owner == "" {
		return DefaultLocalSource
	}

	if repo != "" {
		disambiguated := owner + "--" + repo
		if v != nil && v.HasSkill(disambiguated, skillName) {
			return disambiguated
		}
	}
	return owner
}

// InferRepoURL returns a canonical cloneable Git URL for skillName from .skill-lock.json,
// or an empty string if the entry is local, missing, or not a valid remote Git repository.
func (l *SkillLock) InferRepoURL(skillName string) string {
	if l == nil {
		return ""
	}
	entry, ok := l.Skills[skillName]
	if !ok {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(entry.SourceType), DefaultLocalSource) {
		return ""
	}
	if u := parseLockRepoURL(entry.SourceURL); u != "" {
		return u
	}
	return parseLockRepoURL(entry.Source)
}

// MatchesSource reports whether the .skill-lock.json record for skillName corresponds to
// a remote skill archived under vaultSource (matching either <owner> or <owner>--<repo>).
func (l *SkillLock) MatchesSource(skillName, vaultSource string) bool {
	if l == nil || vaultSource == "" || vaultSource == DefaultLocalSource {
		return false
	}
	if l.InferRepoURL(skillName) == "" {
		return false
	}
	entry, ok := l.Skills[skillName]
	if !ok {
		return false
	}
	raw := entry.Source
	if raw == "" {
		raw = entry.SourceURL
	}
	owner, repo := parseOwnerRepo(raw)
	if owner == "" {
		return false
	}
	if vaultSource == owner {
		return true
	}
	return repo != "" && vaultSource == owner+"--"+repo
}

func parseLockRepoURL(raw string) string {
	spec, err := remote.ParseRemoteSource(raw)
	if err != nil {
		return ""
	}
	if spec.Ref != "" || spec.Subpath != "" {
		return ""
	}
	if err := remote.ValidateRepoURL(spec.RepoURL); err != nil {
		return ""
	}
	return spec.RepoURL
}

// parseOwnerRepo extracts (owner, repo) from strings like:
//   - "addyosmani/agent-skills"
//   - "https://github.com/addyosmani/agent-skills.git"
//   - "https://gitlab.com/group/subgroup/repo.git"
//   - "git@github.com:addyosmani/agent-skills.git"
//   - "addyosmani"
func parseOwnerRepo(raw string) (owner, repo string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	if spec, err := remote.ParseRemoteSource(s); err == nil {
		return spec.Owner, spec.RepoName
	}
	// Do not fall back for URLs or SCP specs that failed remote validation.
	if strings.Contains(s, "://") || strings.Contains(s, ":") {
		return "", ""
	}

	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimSuffix(s, "/")
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return "", ""
	}
	owner = sanitizeSegment(parts[0])
	if len(parts) >= 2 && parts[1] != "" {
		repo = sanitizeSegment(parts[1])
	}
	return owner, repo
}

func sanitizeSegment(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, `\`, "-")
	if err := ValidateSegment(s); err != nil {
		return ""
	}
	return s
}
