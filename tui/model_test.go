package tui

import (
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
