package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/google/go-cmp/cmp"
)

func sendMultiKey(m MultiSelectModel, k string) MultiSelectModel {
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
	case "ctrl+c":
		msg = tea.KeyMsg{Type: tea.KeyCtrlC}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
	updated, _ := m.Update(msg)
	return updated.(MultiSelectModel)
}

func TestMultiSelectToggleAllFilterAndConfirm(t *testing.T) {
	items := []MultiSelectItem{
		{Name: "plan", Subpath: "skills/plan", Installed: true},
		{Name: "spec", Subpath: "skills/spec", Installed: false},
		{Name: "review", Subpath: "tools/review", Installed: false},
	}

	m := NewMultiSelect(MultiSelectOptions{
		Title: "addyosmani/agent-skills",
		Items: items,
	})

	// View displays (installed) badge next to already-installed skill.
	view := m.View()
	if !strings.Contains(view, "(installed)") {
		t.Fatalf("expected (installed) badge in view:\n%s", view)
	}

	// 'a' selects all visible items.
	m = sendMultiKey(m, "a")
	if len(m.selected) != 3 {
		t.Fatalf("expected 3 selected after 'a', got %d", len(m.selected))
	}

	// Pressing 'a' again deselects all visible items.
	m = sendMultiKey(m, "a")
	if len(m.selected) != 0 {
		t.Fatalf("expected 0 selected after second 'a', got %d", len(m.selected))
	}

	// Move down to "spec" and toggle with space.
	m = sendMultiKey(m, "j")
	m = sendMultiKey(m, " ")

	// Filter by subpath "tools" (case-insensitive) and toggle "review" with 'a'.
	m = sendMultiKey(m, "/")
	for _, r := range "TOOLS" {
		m = sendMultiKey(m, string(r))
	}
	m = sendMultiKey(m, "enter") // exit filter typing
	if len(m.visible) != 1 || m.items[m.visible[0]].Name != "review" {
		t.Fatalf("expected filtered visible=[review], got %v", m.visible)
	}
	m = sendMultiKey(m, "a") // selects visible item "review"

	// First esc clears active filter without quitting.
	m = sendMultiKey(m, "esc")
	if m.quitting {
		t.Fatalf("first esc with active filter should clear filter, not quit")
	}
	if len(m.visible) != 3 {
		t.Fatalf("expected all 3 items visible after clearing filter, got %d", len(m.visible))
	}

	// Confirm selection.
	m = sendMultiKey(m, "enter")
	res := m.Result()
	if !res.Confirmed {
		t.Fatalf("expected Confirmed = true")
	}
	want := []MultiSelectItem{
		{Name: "spec", Subpath: "skills/spec", Installed: false},
		{Name: "review", Subpath: "tools/review", Installed: false},
	}
	if diff := cmp.Diff(want, res.Selected); diff != "" {
		t.Fatalf("Selected mismatch (-want +got):\n%s", diff)
	}
}

func TestMultiSelectCancellationKeys(t *testing.T) {
	items := []MultiSelectItem{
		{Name: "a", Subpath: "skills/a"},
		{Name: "b", Subpath: "skills/b"},
	}

	for _, key := range []string{"q", "esc", "ctrl+c"} {
		t.Run("cancel with "+key, func(t *testing.T) {
			m := NewMultiSelect(MultiSelectOptions{Title: "repo", Items: items})
			m = sendMultiKey(m, " ") // select first item
			m = sendMultiKey(m, key)
			if !m.quitting {
				t.Fatalf("expected quitting=true after %q", key)
			}
			if res := m.Result(); res.Confirmed || len(res.Selected) != 0 {
				t.Fatalf("expected cancelled empty result, got %+v", res)
			}
			if view := m.View(); view != "" {
				t.Fatalf("expected empty view when quitting, got %q", view)
			}
		})
	}
}

func TestMultiSelectViewportClampingOnWindowResize(t *testing.T) {
	var items []MultiSelectItem
	for i := range 20 {
		items = append(items, MultiSelectItem{
			Name:    fmt.Sprintf("skill-%02d", i),
			Subpath: fmt.Sprintf("skills/skill-%02d", i),
		})
	}

	m := NewMultiSelect(MultiSelectOptions{Title: "big-repo", Items: items})
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	m = updated.(MultiSelectModel)

	for range 15 {
		m = sendMultiKey(m, "down")
	}
	if m.offset == 0 {
		t.Fatalf("expected scrolled offset > 0 in small viewport")
	}

	// Filter down to 1 item -> offset must clamp back to 0.
	m = sendMultiKey(m, "/")
	for _, r := range "skill-00" {
		m = sendMultiKey(m, string(r))
	}
	if m.offset != 0 || m.cursor != 0 {
		t.Fatalf("expected offset=0 cursor=0 after filter shrink, got offset=%d cursor=%d", m.offset, m.cursor)
	}
}
