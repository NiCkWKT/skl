package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/vault"
)

// TargetOption represents one selectable destination in skl pick.
type TargetOption struct {
	Name        string
	Path        string
	Preselected []manifest.Entry
}

// Options configures the interactive picker model.
type Options struct {
	Targets          []TargetOption
	Skills           []vault.Skill
	SkipTargetSelect bool
}

// Result holds the final user selection after the TUI exits.
type Result struct {
	Confirmed bool
	Target    TargetOption
	Entries   []manifest.Entry
}

type stage int

const (
	stageSelectTarget stage = iota
	stagePickSkills
	stageFilter
	stageRename
)

type rowKind int

const (
	rowGroup rowKind = iota
	rowSkill
)

type listRow struct {
	kind   rowKind
	source string
	skill  vault.Skill
}

// Model implements tea.Model for skl pick.
type Model struct {
	targets []TargetOption
	skills  []vault.Skill

	stage        stage
	targetCursor int
	activeTarget TargetOption

	selected map[string]string // skillRef -> linkName
	rows     []listRow
	cursor   int
	offset   int

	filterText string

	renameRef   string
	renameInput string
	renameErr   string

	width  int
	height int

	confirmed bool
	quitting  bool
}

// New creates a new Bubble Tea picker Model.
func New(opts Options) Model {
	m := Model{
		targets:  opts.Targets,
		skills:   opts.Skills,
		selected: make(map[string]string),
		width:    80,
		height:   24,
	}

	if opts.SkipTargetSelect && len(opts.Targets) > 0 {
		m.enterSkillPicker(opts.Targets[0])
	} else {
		m.stage = stageSelectTarget
	}
	return m
}

// Run launches the Bubble Tea program and returns the user's selection.
func Run(opts Options) (Result, error) {
	p := tea.NewProgram(New(opts))
	finalModel, err := p.Run()
	if err != nil {
		return Result{}, err
	}
	m, ok := finalModel.(Model)
	if !ok {
		return Result{}, fmt.Errorf("unexpected TUI model type %T", finalModel)
	}
	return m.Result(), nil
}

// Result extracts the final selection from the model.
func (m Model) Result() Result {
	if !m.confirmed {
		return Result{Confirmed: false}
	}
	entries := make([]manifest.Entry, 0, len(m.selected))
	for ref, linkName := range m.selected {
		entries = append(entries, manifest.Entry{
			SkillRef: ref,
			LinkName: linkName,
		})
	}
	slices.SortFunc(entries, func(a, b manifest.Entry) int {
		return cmp.Compare(a.LinkName, b.LinkName)
	})
	return Result{
		Confirmed: true,
		Target:    m.activeTarget,
		Entries:   entries,
	}
}

func (m Model) Init() tea.Cmd {
	return nil
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.clampViewport()
		return m, nil

	case tea.KeyMsg:
		switch m.stage {
		case stageSelectTarget:
			return m.updateSelectTarget(msg)
		case stagePickSkills:
			return m.updatePickSkills(msg)
		case stageFilter:
			return m.updateFilter(msg)
		case stageRename:
			return m.updateRename(msg)
		}
	}
	return m, nil
}

func (m Model) updateSelectTarget(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q", "esc":
		m.quitting = true
		return m, tea.Quit
	case "up", "k":
		if m.targetCursor > 0 {
			m.targetCursor--
		}
	case "down", "j":
		if m.targetCursor < len(m.targets)-1 {
			m.targetCursor++
		}
	case "enter", " ":
		if len(m.targets) > 0 {
			m.enterSkillPicker(m.targets[m.targetCursor])
		}
	}
	return m, nil
}

func (m Model) updatePickSkills(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		m.quitting = true
		return m, tea.Quit
	case "esc":
		if m.filterText != "" {
			m.filterText = ""
			m.rebuildRows()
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
		if m.cursor < len(m.rows)-1 {
			m.cursor++
			m.clampViewport()
		}
	case "/":
		m.stage = stageFilter
	case " ":
		m.toggleCurrentRow()
	case "r":
		if len(m.rows) > 0 && m.rows[m.cursor].kind == rowSkill {
			sk := m.rows[m.cursor].skill
			if curLink, ok := m.selected[sk.Ref]; ok {
				m.stage = stageRename
				m.renameRef = sk.Ref
				m.renameInput = curLink
				m.renameErr = ""
			}
		}
	case "enter":
		m.confirmed = true
		m.quitting = true
		return m, tea.Quit
	}
	return m, nil
}

func (m Model) updateFilter(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "enter", "esc":
		m.stage = stagePickSkills
		return m, nil
	case "backspace":
		if len(m.filterText) > 0 {
			runes := []rune(m.filterText)
			m.filterText = string(runes[:len(runes)-1])
			m.rebuildRows()
		}
	default:
		switch msg.Type {
		case tea.KeySpace:
			m.filterText += " "
			m.rebuildRows()
		case tea.KeyRunes:
			m.filterText += string(msg.Runes)
			m.rebuildRows()
		}
	}
	return m, nil
}

func (m Model) updateRename(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "esc":
		m.stage = stagePickSkills
		m.renameErr = ""
		return m, nil
	case "backspace":
		if len(m.renameInput) > 0 {
			runes := []rune(m.renameInput)
			m.renameInput = string(runes[:len(runes)-1])
			m.renameErr = ""
		}
	case "enter":
		candidate := strings.TrimSpace(m.renameInput)
		if err := manifest.ValidateSegment(candidate); err != nil {
			m.renameErr = err.Error()
			return m, nil
		}
		if conflictRef, conflict := m.findLinkConflict(candidate, m.renameRef); conflict {
			m.renameErr = fmt.Sprintf("%q already used by %s", candidate, conflictRef)
			return m, nil
		}
		m.selected[m.renameRef] = candidate
		m.stage = stagePickSkills
		m.renameErr = ""
		return m, nil
	default:
		if msg.Type == tea.KeyRunes {
			m.renameInput += string(msg.Runes)
			m.renameErr = ""
		}
	}
	return m, nil
}

func (m *Model) enterSkillPicker(t TargetOption) {
	m.activeTarget = t
	m.stage = stagePickSkills
	known := make(map[string]struct{}, len(m.skills))
	for _, sk := range m.skills {
		known[sk.Ref] = struct{}{}
	}
	m.selected = make(map[string]string, len(t.Preselected))
	for _, e := range t.Preselected {
		if _, ok := known[e.SkillRef]; ok {
			m.selected[e.SkillRef] = e.LinkName
		}
	}
	m.filterText = ""
	m.cursor = 0
	m.offset = 0
	m.rebuildRows()
}

func (m *Model) toggleCurrentRow() {
	if len(m.rows) == 0 {
		return
	}
	row := m.rows[m.cursor]
	if row.kind == rowGroup {
		m.toggleGroup(row.source)
		return
	}

	sk := row.skill
	if _, ok := m.selected[sk.Ref]; ok {
		delete(m.selected, sk.Ref)
		return
	}

	// Check for link-name conflict with another selected skill.
	if _, conflict := m.findLinkConflict(sk.Name, sk.Ref); conflict {
		m.stage = stageRename
		m.renameRef = sk.Ref
		m.renameInput = m.nextAvailableLinkName(sk)
		m.renameErr = ""
		return
	}
	m.selected[sk.Ref] = sk.Name
}

func (m *Model) toggleGroup(source string) {
	var groupSkills []vault.Skill
	allSelected := true
	for _, r := range m.rows {
		if r.kind == rowSkill && r.source == source {
			groupSkills = append(groupSkills, r.skill)
			if _, ok := m.selected[r.skill.Ref]; !ok {
				allSelected = false
			}
		}
	}
	if len(groupSkills) == 0 {
		return
	}

	if allSelected {
		for _, sk := range groupSkills {
			delete(m.selected, sk.Ref)
		}
		return
	}

	for _, sk := range groupSkills {
		if _, ok := m.selected[sk.Ref]; ok {
			continue
		}
		m.selected[sk.Ref] = m.nextAvailableLinkName(sk)
	}
}

func (m *Model) nextAvailableLinkName(sk vault.Skill) string {
	if _, conflict := m.findLinkConflict(sk.Name, sk.Ref); !conflict {
		return sk.Name
	}
	base := sk.Source + "-" + sk.Name
	if _, conflict := m.findLinkConflict(base, sk.Ref); !conflict {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if _, conflict := m.findLinkConflict(cand, sk.Ref); !conflict {
			return cand
		}
	}
}

func (m *Model) findLinkConflict(linkName, excludeRef string) (string, bool) {
	for ref, existing := range m.selected {
		if ref == excludeRef {
			continue
		}
		if existing == linkName {
			return ref, true
		}
	}
	return "", false
}

func (m *Model) rebuildRows() {
	query := strings.ToLower(strings.TrimSpace(m.filterText))
	m.rows = m.rows[:0]

	var currentSource string
	for _, sk := range m.skills {
		if query != "" && !strings.Contains(strings.ToLower(sk.Ref), query) {
			continue
		}
		if sk.Source != currentSource {
			currentSource = sk.Source
			m.rows = append(m.rows, listRow{
				kind:   rowGroup,
				source: sk.Source,
			})
		}
		m.rows = append(m.rows, listRow{
			kind:   rowSkill,
			source: sk.Source,
			skill:  sk,
		})
	}

	if m.cursor >= len(m.rows) {
		m.cursor = max(0, len(m.rows)-1)
	}
	m.clampViewport()
}

func (m *Model) visibleHeight() int {
	// Reserve lines for header, filter/rename bar, and help footer.
	h := m.height - 7
	return max(5, h)
}

func (m *Model) clampViewport() {
	vh := m.visibleHeight()
	if m.cursor < m.offset {
		m.offset = m.cursor
	} else if m.cursor >= m.offset+vh {
		m.offset = m.cursor - vh + 1
	}
	maxOffset := max(0, len(m.rows)-vh)
	if m.offset > maxOffset {
		m.offset = maxOffset
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

func (m Model) groupStats(source string) (selected, total int) {
	for _, r := range m.rows {
		if r.kind == rowSkill && r.source == source {
			total++
			if _, ok := m.selected[r.skill.Ref]; ok {
				selected++
			}
		}
	}
	return selected, total
}
