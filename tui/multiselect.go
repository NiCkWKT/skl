package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// MultiSelectItem represents one selectable skill discovered in a repository.
type MultiSelectItem struct {
	Name      string
	Subpath   string
	Installed bool
}

// MultiSelectOptions configures the monorepo multi-skill selection UI.
type MultiSelectOptions struct {
	Title string
	Items []MultiSelectItem
}

// MultiSelectResult holds the outcome of RunMultiSelect.
type MultiSelectResult struct {
	Confirmed bool
	Selected  []MultiSelectItem
}

// MultiSelectModel implements tea.Model for selecting skills from a monorepo during skl add.
type MultiSelectModel struct {
	title string
	items []MultiSelectItem

	selected map[int]bool
	visible  []int
	cursor   int
	offset   int

	filtering  bool
	filterText string

	width  int
	height int

	confirmed bool
	quitting  bool
}

// NewMultiSelect creates a new Bubble Tea multi-select model.
func NewMultiSelect(opts MultiSelectOptions) MultiSelectModel {
	m := MultiSelectModel{
		title:    opts.Title,
		items:    opts.Items,
		selected: make(map[int]bool),
		width:    80,
		height:   24,
	}
	m.rebuildVisible()
	return m
}

// RunMultiSelect launches the Bubble Tea multi-select UI and returns the chosen items.
func RunMultiSelect(opts MultiSelectOptions) (MultiSelectResult, error) {
	p := tea.NewProgram(NewMultiSelect(opts))
	finalModel, err := p.Run()
	if err != nil {
		return MultiSelectResult{}, err
	}
	m, ok := finalModel.(MultiSelectModel)
	if !ok {
		return MultiSelectResult{}, fmt.Errorf("unexpected multi-select model type %T", finalModel)
	}
	return m.Result(), nil
}

// Result extracts the final user selection preserving original item order.
func (m MultiSelectModel) Result() MultiSelectResult {
	if !m.confirmed {
		return MultiSelectResult{Confirmed: false}
	}
	selected := make([]MultiSelectItem, 0, len(m.selected))
	for i, item := range m.items {
		if m.selected[i] {
			selected = append(selected, item)
		}
	}
	return MultiSelectResult{
		Confirmed: true,
		Selected:  selected,
	}
}

func (m MultiSelectModel) Init() tea.Cmd {
	return nil
}

func (m MultiSelectModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.clampViewport()
		return m, nil

	case tea.KeyMsg:
		if m.filtering {
			return m.updateFilter(msg)
		}
		return m.updateList(msg)
	}
	return m, nil
}

func (m MultiSelectModel) updateList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		m.quitting = true
		return m, tea.Quit
	case "esc":
		if m.filterText != "" {
			m.filterText = ""
			m.rebuildVisible()
			return m, nil
		}
		m.quitting = true
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
			m.clampViewport()
		}
	case "down", "j":
		if m.cursor < len(m.visible)-1 {
			m.cursor++
			m.clampViewport()
		}
	case "/":
		m.filtering = true
	case " ":
		if len(m.visible) > 0 {
			idx := m.visible[m.cursor]
			if m.selected[idx] {
				delete(m.selected, idx)
			} else {
				m.selected[idx] = true
			}
		}
	case "a":
		m.toggleAllVisible()
	case "enter":
		m.confirmed = true
		m.quitting = true
		return m, tea.Quit
	}
	return m, nil
}

func (m MultiSelectModel) updateFilter(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "enter", "esc":
		m.filtering = false
		return m, nil
	case "backspace":
		if len(m.filterText) > 0 {
			runes := []rune(m.filterText)
			m.filterText = string(runes[:len(runes)-1])
			m.rebuildVisible()
		}
	default:
		switch msg.Type {
		case tea.KeySpace:
			m.filterText += " "
			m.rebuildVisible()
		case tea.KeyRunes:
			m.filterText += string(msg.Runes)
			m.rebuildVisible()
		}
	}
	return m, nil
}

func (m *MultiSelectModel) toggleAllVisible() {
	if len(m.visible) == 0 {
		return
	}
	allSelected := true
	for _, idx := range m.visible {
		if !m.selected[idx] {
			allSelected = false
			break
		}
	}
	if allSelected {
		for _, idx := range m.visible {
			delete(m.selected, idx)
		}
		return
	}
	for _, idx := range m.visible {
		m.selected[idx] = true
	}
}

func (m *MultiSelectModel) rebuildVisible() {
	query := strings.ToLower(strings.TrimSpace(m.filterText))
	m.visible = m.visible[:0]
	for i, item := range m.items {
		if query != "" &&
			!strings.Contains(strings.ToLower(item.Name), query) &&
			!strings.Contains(strings.ToLower(item.Subpath), query) {
			continue
		}
		m.visible = append(m.visible, i)
	}
	if m.cursor >= len(m.visible) {
		m.cursor = max(0, len(m.visible)-1)
	}
	m.clampViewport()
}

func (m *MultiSelectModel) visibleHeight() int {
	return max(5, m.height-7)
}

func (m *MultiSelectModel) clampViewport() {
	vh := m.visibleHeight()
	if m.cursor < m.offset {
		m.offset = m.cursor
	} else if m.cursor >= m.offset+vh {
		m.offset = m.cursor - vh + 1
	}
	maxOffset := max(0, len(m.visible)-vh)
	if m.offset > maxOffset {
		m.offset = maxOffset
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

func (m MultiSelectModel) View() string {
	if m.quitting {
		return ""
	}

	var b strings.Builder

	label := "Select Skills"
	if m.title != "" {
		label = m.title
	}
	header := fmt.Sprintf("skl add — %s (%d selected)", label, len(m.selected))
	b.WriteString(titleStyle.Render(header))
	b.WriteString("\n")

	if m.filtering {
		b.WriteString(fmt.Sprintf("Filter: %s█\n", m.filterText))
	} else if m.filterText != "" {
		b.WriteString(subtitleStyle.Render(fmt.Sprintf("Filter: %s (esc to clear)", m.filterText)) + "\n")
	} else {
		b.WriteString("\n")
	}

	if len(m.visible) == 0 {
		b.WriteString(subtitleStyle.Render("  (no matching skills)\n"))
	} else {
		vh := m.visibleHeight()
		end := min(len(m.visible), m.offset+vh)
		for row := m.offset; row < end; row++ {
			idx := m.visible[row]
			item := m.items[idx]

			pointer := "  "
			if row == m.cursor {
				pointer = cursorStyle.Render("> ")
			}

			box := "[ ]"
			name := item.Name
			if m.selected[idx] {
				box = selectedStyle.Render("[x]")
				name = selectedStyle.Render(item.Name)
			}

			var extra strings.Builder
			if item.Subpath != "" && item.Subpath != "." {
				extra.WriteString(" ")
				extra.WriteString(subtitleStyle.Render(item.Subpath))
			}
			if item.Installed {
				extra.WriteString(" ")
				extra.WriteString(aliasStyle.Render("(installed)"))
			}

			b.WriteString(fmt.Sprintf("%s%s %s%s\n", pointer, box, name, extra.String()))
		}
	}

	b.WriteString("\n")
	if m.filtering {
		b.WriteString(helpStyle.Render("type to filter • enter/esc done filtering"))
	} else {
		b.WriteString(helpStyle.Render("↑/↓ move • space toggle • a toggle all • / filter • enter install • q cancel"))
	}
	return b.String()
}
