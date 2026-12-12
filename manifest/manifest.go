package manifest

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
)

const (
	CurrentVersion = 1
	FileName       = "manifest.toml"
)

// Manifest is the Git-synced declarative mount list stored at <vault>/manifest.toml.
type Manifest struct {
	Version int               `toml:"version"`
	Targets map[string]Target `toml:"targets"`
}

// Target describes the skills mounted into one logical target (e.g. "claude").
type Target struct {
	Skills  []string          `toml:"skills"`
	Aliases map[string]string `toml:"aliases,omitempty"`
}

// Entry is a resolved mount item pairing a vault skill reference with its final symlink name.
type Entry struct {
	SkillRef string // "<source>/<skill>"
	LinkName string // alias if set, otherwise "<skill>"
}

// New returns an initialized empty Manifest.
func New() *Manifest {
	return &Manifest{
		Version: CurrentVersion,
		Targets: make(map[string]Target),
	}
}

// ParseSkillRef validates and splits a strict two-level "<source>/<skill>" reference.
func ParseSkillRef(ref string) (source, name string, err error) {
	parts := strings.Split(ref, "/")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("invalid skill reference %q: expected <source>/<skill>", ref)
	}
	source, name = parts[0], parts[1]
	if err := ValidateSegment(source); err != nil {
		return "", "", fmt.Errorf("invalid source in %q: %w", ref, err)
	}
	if err := ValidateSegment(name); err != nil {
		return "", "", fmt.Errorf("invalid skill name in %q: %w", ref, err)
	}
	return source, name, nil
}

// ValidateSegment ensures a single path segment (source, skill name, or symlink name) is safe.
func ValidateSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." {
		return fmt.Errorf("segment %q must not be empty or dot-path", seg)
	}
	if strings.ContainsAny(seg, `/\`) {
		return fmt.Errorf("segment %q must not contain path separators", seg)
	}
	for _, r := range seg {
		if unicode.IsControl(r) {
			return fmt.Errorf("segment %q must not contain control characters", seg)
		}
	}
	return nil
}

// QuoteTOMLString encodes s as a TOML v1.0-compliant basic string.
func QuoteTOMLString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if unicode.IsControl(r) {
				if r <= 0xFFFF {
					fmt.Fprintf(&b, `\u%04X`, r)
				} else {
					fmt.Fprintf(&b, `\U%08X`, r)
				}
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// ResolvedEntries validates the target's skills and aliases, returning entries sorted by LinkName.
func (t Target) ResolvedEntries() ([]Entry, error) {
	skillSet := make(map[string]struct{}, len(t.Skills))
	for _, ref := range t.Skills {
		if _, _, err := ParseSkillRef(ref); err != nil {
			return nil, err
		}
		if _, dup := skillSet[ref]; dup {
			return nil, fmt.Errorf("duplicate skill reference %q", ref)
		}
		skillSet[ref] = struct{}{}
	}

	for ref, alias := range t.Aliases {
		if _, ok := skillSet[ref]; !ok {
			return nil, fmt.Errorf("alias defined for unlisted skill %q", ref)
		}
		if err := ValidateSegment(alias); err != nil {
			return nil, fmt.Errorf("invalid alias %q for skill %q: %w", alias, ref, err)
		}
	}

	entries := make([]Entry, 0, len(t.Skills))
	seenLinks := make(map[string]string, len(t.Skills))
	for _, ref := range t.Skills {
		_, skillName, _ := ParseSkillRef(ref)
		linkName := cmp.Or(t.Aliases[ref], skillName)
		if prev, conflict := seenLinks[linkName]; conflict {
			return nil, fmt.Errorf("symlink name conflict %q between %q and %q (set an alias to resolve)", linkName, prev, ref)
		}
		seenLinks[linkName] = ref
		entries = append(entries, Entry{
			SkillRef: ref,
			LinkName: linkName,
		})
	}

	slices.SortFunc(entries, func(a, b Entry) int {
		return cmp.Compare(a.LinkName, b.LinkName)
	})
	return entries, nil
}

// Validate checks every target in the manifest for structural and naming validity.
func (m *Manifest) Validate() error {
	if m == nil {
		return errors.New("manifest is nil")
	}
	if m.Version < 0 || m.Version > CurrentVersion {
		return fmt.Errorf("unsupported manifest version %d (supported: 1..%d)", m.Version, CurrentVersion)
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(m.Targets)) {
		if _, err := m.Targets[name].ResolvedEntries(); err != nil {
			errs = append(errs, fmt.Errorf("target %q: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// AddSkill idempotently adds skillRef (with optional alias) to targetName.
func (m *Manifest) AddSkill(targetName, skillRef, alias string) error {
	_, skillName, err := ParseSkillRef(skillRef)
	if err != nil {
		return err
	}
	if alias != "" {
		if err := ValidateSegment(alias); err != nil {
			return fmt.Errorf("invalid alias %q: %w", alias, err)
		}
	}
	if m.Targets == nil {
		m.Targets = make(map[string]Target)
	}

	t := m.Targets[targetName]
	t.Skills = slices.Clone(t.Skills)
	t.Aliases = maps.Clone(t.Aliases)

	if !slices.Contains(t.Skills, skillRef) {
		t.Skills = append(t.Skills, skillRef)
	}
	slices.Sort(t.Skills)

	if alias != "" && alias != skillName {
		if t.Aliases == nil {
			t.Aliases = make(map[string]string)
		}
		t.Aliases[skillRef] = alias
	} else if t.Aliases != nil {
		delete(t.Aliases, skillRef)
		if len(t.Aliases) == 0 {
			t.Aliases = nil
		}
	}

	if _, err := t.ResolvedEntries(); err != nil {
		return fmt.Errorf("target %q: %w", targetName, err)
	}
	m.Targets[targetName] = t
	return nil
}

// HasSkill reports whether skillRef is referenced in any target's skills or aliases.
func (m *Manifest) HasSkill(skillRef string) bool {
	if m == nil {
		return false
	}
	for _, t := range m.Targets {
		if slices.Contains(t.Skills, skillRef) {
			return true
		}
		if _, ok := t.Aliases[skillRef]; ok {
			return true
		}
	}
	return false
}

// RemoveSkill removes skillRef (and any alias) from every target in the manifest.
// It returns true if at least one target was modified.
func (m *Manifest) RemoveSkill(skillRef string) bool {
	if m == nil {
		return false
	}
	removed := false
	for name, t := range m.Targets {
		inSkills := slices.Contains(t.Skills, skillRef)
		_, inAliases := t.Aliases[skillRef]
		if !inSkills && !inAliases {
			continue
		}

		updated := Target{
			Skills:  slices.Clone(t.Skills),
			Aliases: maps.Clone(t.Aliases),
		}
		if inSkills {
			updated.Skills = slices.DeleteFunc(updated.Skills, func(s string) bool {
				return s == skillRef
			})
		}
		if inAliases {
			delete(updated.Aliases, skillRef)
			if len(updated.Aliases) == 0 {
				updated.Aliases = nil
			}
		}
		m.Targets[name] = updated
		removed = true
	}
	return removed
}

// SetTarget replaces targetName's skills and aliases from resolved entries.
func (m *Manifest) SetTarget(targetName string, entries []Entry) error {
	if m.Targets == nil {
		m.Targets = make(map[string]Target)
	}

	var t Target
	for _, e := range entries {
		_, skillName, err := ParseSkillRef(e.SkillRef)
		if err != nil {
			return err
		}
		t.Skills = append(t.Skills, e.SkillRef)
		if e.LinkName != "" && e.LinkName != skillName {
			if t.Aliases == nil {
				t.Aliases = make(map[string]string)
			}
			t.Aliases[e.SkillRef] = e.LinkName
		}
	}
	slices.Sort(t.Skills)

	if _, err := t.ResolvedEntries(); err != nil {
		return fmt.Errorf("target %q: %w", targetName, err)
	}
	m.Targets[targetName] = t
	return nil
}

// Load reads and validates manifest.toml from path.
func Load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading manifest %s: %w", path, err)
	}

	var m Manifest
	if err := toml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parsing manifest %s: %w", path, err)
	}

	m.Version = cmp.Or(m.Version, CurrentVersion)
	if m.Targets == nil {
		m.Targets = make(map[string]Target)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("validating manifest %s: %w", path, err)
	}
	return &m, nil
}

// Save validates and writes m to path in deterministic, git-diff-friendly TOML format.
func Save(path string, m *Manifest) error {
	if err := m.Validate(); err != nil {
		return err
	}

	version := cmp.Or(m.Version, CurrentVersion)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "version = %d\n", version)

	for _, name := range slices.Sorted(maps.Keys(m.Targets)) {
		t := m.Targets[name]
		skills := slices.Clone(t.Skills)
		slices.Sort(skills)

		fmt.Fprintf(&buf, "\n[targets.%s]\n", formatTOMLKey(name))
		if len(skills) == 0 {
			buf.WriteString("skills = []\n")
		} else {
			buf.WriteString("skills = [\n")
			for _, s := range skills {
				fmt.Fprintf(&buf, "  %s,\n", QuoteTOMLString(s))
			}
			buf.WriteString("]\n")
		}

		if len(t.Aliases) > 0 {
			fmt.Fprintf(&buf, "\n[targets.%s.aliases]\n", formatTOMLKey(name))
			for _, ref := range slices.Sorted(maps.Keys(t.Aliases)) {
				fmt.Fprintf(&buf, "%s = %s\n", QuoteTOMLString(ref), QuoteTOMLString(t.Aliases[ref]))
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("writing manifest %s: %w", path, err)
	}
	return nil
}

func formatTOMLKey(k string) string {
	for _, r := range k {
		isBare := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if !isBare {
			return QuoteTOMLString(k)
		}
	}
	if k == "" {
		return `""`
	}
	return k
}
