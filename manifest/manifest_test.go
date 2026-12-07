package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestSaveAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)

	orig := &Manifest{
		Version: CurrentVersion,
		Targets: map[string]Target{
			"claude": {
				Skills: []string{"sourceB/review", "addyosmani/spec", "addyosmani/plan", "sourceA/review"},
				Aliases: map[string]string{
					"sourceB/review": "sourceB-review",
				},
			},
			"agents": {
				Skills: []string{"ponytail/ponytail"},
			},
		},
	}

	if err := Save(path, orig); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)

	// Verify deterministic ordering: agents before claude, skills sorted, no empty aliases block.
	if strings.Index(content, "[targets.agents]") > strings.Index(content, "[targets.claude]") {
		t.Fatalf("expected targets.agents before targets.claude:\n%s", content)
	}
	if strings.Contains(content, "[targets.agents.aliases]") {
		t.Fatalf("expected empty aliases to be omitted for agents:\n%s", content)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	want := &Manifest{
		Version: CurrentVersion,
		Targets: map[string]Target{
			"agents": {
				Skills: []string{"ponytail/ponytail"},
			},
			"claude": {
				Skills: []string{"addyosmani/plan", "addyosmani/spec", "sourceA/review", "sourceB/review"},
				Aliases: map[string]string{
					"sourceB/review": "sourceB-review",
				},
			},
		},
	}
	if diff := cmp.Diff(want, loaded); diff != "" {
		t.Fatalf("Load() mismatch (-want +got):\n%s", diff)
	}
}

func TestResolvedEntries(t *testing.T) {
	tests := []struct {
		name    string
		target  Target
		want    []Entry
		wantErr bool
	}{
		{
			name: "valid with alias resolving conflict",
			target: Target{
				Skills:  []string{"sourceA/review", "sourceB/review", "addyosmani/spec"},
				Aliases: map[string]string{"sourceB/review": "sourceB-review"},
			},
			want: []Entry{
				{SkillRef: "sourceA/review", LinkName: "review"},
				{SkillRef: "sourceB/review", LinkName: "sourceB-review"},
				{SkillRef: "addyosmani/spec", LinkName: "spec"},
			},
		},
		{
			name: "unresolved name conflict",
			target: Target{
				Skills: []string{"sourceA/review", "sourceB/review"},
			},
			wantErr: true,
		},
		{
			name: "invalid skill ref depth",
			target: Target{
				Skills: []string{"only-one-level"},
			},
			wantErr: true,
		},
		{
			name: "invalid alias with slash",
			target: Target{
				Skills:  []string{"sourceA/review"},
				Aliases: map[string]string{"sourceA/review": "../evil"},
			},
			wantErr: true,
		},
		{
			name: "orphan alias",
			target: Target{
				Skills:  []string{"sourceA/review"},
				Aliases: map[string]string{"sourceB/review": "b-review"},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.target.ResolvedEntries()
			if (err != nil) != tt.wantErr {
				t.Fatalf("ResolvedEntries() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr {
				if diff := cmp.Diff(tt.want, got); diff != "" {
					t.Fatalf("ResolvedEntries() mismatch (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func TestAddSkillAndSetTarget(t *testing.T) {
	m := New()
	if err := m.AddSkill("claude", "addyosmani/spec", ""); err != nil {
		t.Fatalf("AddSkill() error = %v", err)
	}
	if err := m.AddSkill("claude", "addyosmani/spec", ""); err != nil {
		t.Fatalf("AddSkill() duplicate idempotency error = %v", err)
	}
	if err := m.AddSkill("claude", "other/spec", "other-spec"); err != nil {
		t.Fatalf("AddSkill() with alias error = %v", err)
	}

	entries, err := m.Targets["claude"].ResolvedEntries()
	if err != nil {
		t.Fatalf("ResolvedEntries() error = %v", err)
	}
	want := []Entry{
		{SkillRef: "other/spec", LinkName: "other-spec"},
		{SkillRef: "addyosmani/spec", LinkName: "spec"},
	}
	if diff := cmp.Diff(want, entries); diff != "" {
		t.Fatalf("ResolvedEntries() mismatch (-want +got):\n%s", diff)
	}

	if err := m.SetTarget("claude", []Entry{{SkillRef: "addyosmani/spec", LinkName: "spec"}}); err != nil {
		t.Fatalf("SetTarget() error = %v", err)
	}
	if len(m.Targets["claude"].Aliases) != 0 {
		t.Fatalf("expected aliases cleared after SetTarget, got %v", m.Targets["claude"].Aliases)
	}
}

func TestAddSkillDoesNotMutateOnError(t *testing.T) {
	m := New()
	if err := m.AddSkill("claude", "sourceA/review", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.AddSkill("claude", "sourceB/review", "b-review"); err != nil {
		t.Fatal(err)
	}

	// Clearing alias causes conflict on "review" -> must fail and preserve existing alias.
	if err := m.AddSkill("claude", "sourceB/review", ""); err == nil {
		t.Fatalf("expected conflict error when clearing alias")
	}
	if got := m.Targets["claude"].Aliases["sourceB/review"]; got != "b-review" {
		t.Fatalf("existing alias was mutated on failed AddSkill: got %q, want %q", got, "b-review")
	}

	// Adding a third skill with an alias colliding with "b-review" -> must fail without leaving an orphan alias.
	if err := m.AddSkill("claude", "sourceC/other", "b-review"); err == nil {
		t.Fatalf("expected conflict error on duplicate alias")
	}
	if _, leaked := m.Targets["claude"].Aliases["sourceC/other"]; leaked {
		t.Fatalf("orphan alias leaked into target on failed AddSkill: %v", m.Targets["claude"].Aliases)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest should remain valid after failed AddSkill: %v", err)
	}
}

func TestValidateRejectsNegativeVersion(t *testing.T) {
	m := &Manifest{Version: -1, Targets: map[string]Target{}}
	if err := m.Validate(); err == nil {
		t.Fatalf("expected error for negative manifest version")
	}
}
