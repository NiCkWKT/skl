package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/google/go-cmp/cmp"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/vault"
)

func sendKey(m Model, k string) Model {
	var msg tea.KeyMsg
	switch k {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case " ":
		msg = tea.KeyMsg{Type: tea.KeySpace}
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	case "backspace":
		msg = tea.KeyMsg{Type: tea.KeyBackspace}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
	updated, _ := m.Update(msg)
	return updated.(Model)
}

func TestPickerGroupToggleFilterAndConflictRename(t *testing.T) {
	skills := []vault.Skill{
		{Source: "sourceA", Name: "plan", Ref: "sourceA/plan"},
		{Source: "sourceA", Name: "review", Ref: "sourceA/review"},
		{Source: "sourceB", Name: "review", Ref: "sourceB/review"},
	}

	m := New(Options{
		Targets: []TargetOption{
			{Name: "claude", Path: "~/.claude/skills"},
		},
		Skills:           skills,
		SkipTargetSelect: true,
	})

	// Row 0 is group "sourceA". Pressing space toggles all skills in sourceA.
	m = sendKey(m, " ")
	if len(m.selected) != 2 {
		t.Fatalf("expected 2 skills selected after group toggle, got %v", m.selected)
	}

	// Move down to sourceB/review:
	// row 0: group sourceA
	// row 1: sourceA/plan
	// row 2: sourceA/review
	// row 3: group sourceB
	// row 4: sourceB/review
	for range 4 {
		m = sendKey(m, "down")
	}

	// Toggling sourceB/review conflicts with sourceA/review -> enters stageRename with default "sourceB-review".
	m = sendKey(m, " ")
	if m.stage != stageRename {
		t.Fatalf("expected stageRename on conflict, got %v", m.stage)
	}
	if m.renameInput != "sourceB-review" {
		t.Fatalf("renameInput = %q, want %q", m.renameInput, "sourceB-review")
	}

	// Confirm default rename.
	m = sendKey(m, "enter")
	if m.stage != stagePickSkills {
		t.Fatalf("expected return to stagePickSkills after rename, got %v", m.stage)
	}

	// Filter for "plan", deselect sourceA/plan.
	m = sendKey(m, "/")
	for _, r := range "plan" {
		m = sendKey(m, string(r))
	}
	m = sendKey(m, "enter") // finish filter input
	// Filtered rows: [0]=group sourceA, [1]=sourceA/plan
	m = sendKey(m, "down")
	m = sendKey(m, " ") // deselect sourceA/plan

	// Confirm overall picker.
	m = sendKey(m, "enter")
	res := m.Result()
	if !res.Confirmed {
		t.Fatalf("expected Confirmed = true")
	}
	want := []manifest.Entry{
		{SkillRef: "sourceA/review", LinkName: "review"},
		{SkillRef: "sourceB/review", LinkName: "sourceB-review"},
	}
	if diff := cmp.Diff(want, res.Entries); diff != "" {
		t.Fatalf("Result.Entries mismatch (-want +got):\n%s", diff)
	}
}

func TestToggleGroupResolvesDoubleConflict(t *testing.T) {
	skills := []vault.Skill{
		{Source: "sourceA", Name: "review", Ref: "sourceA/review"},
		{Source: "sourceA", Name: "sourceB-review", Ref: "sourceA/sourceB-review"},
		{Source: "sourceB", Name: "review", Ref: "sourceB/review"},
	}

	m := New(Options{
		Targets: []TargetOption{{
			Name: "claude",
			Path: "~/.claude/skills",
			Preselected: []manifest.Entry{
				{SkillRef: "sourceA/review", LinkName: "review"},
				{SkillRef: "sourceA/sourceB-review", LinkName: "sourceB-review"},
			},
		}},
		Skills:           skills,
		SkipTargetSelect: true,
	})

	// Move to group sourceB (row 3) and toggle group on.
	for range 3 {
		m = sendKey(m, "down")
	}
	m = sendKey(m, " ")

	if got := m.selected["sourceB/review"]; got != "sourceB-review-2" {
		t.Fatalf("sourceB/review linkName = %q, want %q", got, "sourceB-review-2")
	}
}

func TestClampViewportResetsOffsetAfterFilterShrink(t *testing.T) {
	var skills []vault.Skill
	for i := range 25 {
		name := fmt.Sprintf("skill-%02d", i)
		skills = append(skills, vault.Skill{Source: "src", Name: name, Ref: "src/" + name})
	}

	m := New(Options{
		Targets:          []TargetOption{{Name: "claude", Path: "~/.claude/skills"}},
		Skills:           skills,
		SkipTargetSelect: true,
	})

	// Scroll to bottom so offset > 0.
	for range 25 {
		m = sendKey(m, "down")
	}
	if m.offset == 0 {
		t.Fatalf("expected non-zero offset after scrolling down")
	}

	// Filter down to a single skill (2 rows total: group + skill-00).
	m = sendKey(m, "/")
	for _, r := range "skill-00" {
		m = sendKey(m, string(r))
	}
	if m.offset != 0 {
		t.Fatalf("expected offset clamped back to 0 when rows fit in viewport, got %d", m.offset)
	}
}

func TestEnterSkillPickerDropsGhostPreselectedSkills(t *testing.T) {
	skills := []vault.Skill{
		{Source: "addyosmani", Name: "spec", Ref: "addyosmani/spec"},
	}
	m := New(Options{
		Targets: []TargetOption{{
			Name: "claude",
			Path: "~/.claude/skills",
			Preselected: []manifest.Entry{
				{SkillRef: "addyosmani/spec", LinkName: "spec"},
				{SkillRef: "deleted/ghost", LinkName: "ghost"},
			},
		}},
		Skills:           skills,
		SkipTargetSelect: true,
	})

	if _, exists := m.selected["deleted/ghost"]; exists {
		t.Fatalf("expected ghost preselected skill not in vault to be ignored, got %v", m.selected)
	}
	if len(m.selected) != 1 {
		t.Fatalf("expected 1 selected skill, got %v", m.selected)
	}
}

func TestTargetSelectRenameValidationPasteAndViews(t *testing.T) {
	skills := []vault.Skill{
		{Source: "sourceA", Name: "review", Ref: "sourceA/review"},
		{Source: "sourceB", Name: "review", Ref: "sourceB/review"},
	}

	m := New(Options{
		Targets: []TargetOption{
			{Name: "agents", Path: "~/.agents/skills"},
			{Name: "claude", Path: "~/.claude/skills"},
		},
		Skills: skills,
	})

	// Target selection view & navigation.
	if view := m.View(); !strings.Contains(view, "Select Target") {
		t.Fatalf("expected target select view, got:\n%s", view)
	}
	m = sendKey(m, "down")
	m = sendKey(m, "enter")
	if m.activeTarget.Name != "claude" || m.stage != stagePickSkills {
		t.Fatalf("expected active target claude in stagePickSkills, got %q stage=%v", m.activeTarget.Name, m.stage)
	}

	// Select sourceA/review, then press 'r' to test rename validation & paste.
	m = sendKey(m, "down")
	m = sendKey(m, " ")
	m = sendKey(m, "r")
	if m.stage != stageRename {
		t.Fatalf("expected stageRename, got %v", m.stage)
	}

	// Clear input and paste a valid name (with Paste=true, must not wrap in [...]).
	for range len("review") {
		m = sendKey(m, "backspace")
	}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("../bad"), Paste: true})
	m = updated.(Model)
	m = sendKey(m, "enter")
	if m.renameErr == "" || m.stage != stageRename {
		t.Fatalf("expected validation error for '../bad', err=%q stage=%v", m.renameErr, m.stage)
	}
	if view := m.View(); !strings.Contains(view, m.renameErr) {
		t.Fatalf("expected rename error in view:\n%s", view)
	}

	// Replace with clean pasted name.
	for range len(m.renameInput) {
		m = sendKey(m, "backspace")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("my-review"), Paste: true})
	m = updated.(Model)
	if m.renameInput != "my-review" {
		t.Fatalf("pasted renameInput = %q, want %q", m.renameInput, "my-review")
	}
	m = sendKey(m, "enter")
	if m.stage != stagePickSkills || m.selected["sourceA/review"] != "my-review" {
		t.Fatalf("expected renamed skill 'my-review', got stage=%v selected=%v", m.stage, m.selected)
	}
	if view := m.View(); !strings.Contains(view, "my-review") {
		t.Fatalf("expected alias shown in pick view:\n%s", view)
	}
}
