package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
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

// parseOwnerRepo extracts (owner, repo) from strings like:
//   - "addyosmani/agent-skills"
//   - "https://github.com/addyosmani/agent-skills.git"
//   - "git@github.com:addyosmani/agent-skills.git"
//   - "addyosmani"
func parseOwnerRepo(raw string) (owner, repo string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimSuffix(s, "/")

	// Strip URL scheme + host.
	if idx := strings.Index(s, "://"); idx != -1 {
		rest := s[idx+3:]
		if slash := strings.Index(rest, "/"); slash != -1 {
			s = rest[slash+1:]
		} else {
			return "", ""
		}
	} else if strings.HasPrefix(s, "git@") {
		if colon := strings.Index(s, ":"); colon != -1 {
			s = s[colon+1:]
		}
	}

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
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, ".") {
		return ""
	}
	return s
}
