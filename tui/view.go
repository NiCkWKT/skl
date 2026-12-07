package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	subtitleStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	cursorStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("14"))
	groupStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("11"))
	selectedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	aliasStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("13"))
	errorStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	helpStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
)

func (m Model) View() string {
	if m.quitting {
		return ""
	}
	if m.stage == stageSelectTarget {
		return m.viewSelectTarget()
	}
	return m.viewPickSkills()
}

func (m Model) viewSelectTarget() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("skl pick — Select Target"))
	b.WriteString("\n\n")

	for i, t := range m.targets {
		prefix := "  "
		nameCol := fmt.Sprintf("%-14s", t.Name)
		line := nameCol + " " + subtitleStyle.Render(t.Path)
		if i == m.targetCursor {
			prefix = cursorStyle.Render("> ")
			line = cursorStyle.Render(nameCol) + " " + subtitleStyle.Render(t.Path)
		}
		b.WriteString(prefix + line + "\n")
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("↑/↓ move • enter select • q quit"))
	return b.String()
}

func (m Model) viewPickSkills() string {
	var b strings.Builder

	header := fmt.Sprintf("skl pick — %s (%d selected)", m.activeTarget.Name, len(m.selected))
	b.WriteString(titleStyle.Render(header))
	b.WriteString("  ")
	b.WriteString(subtitleStyle.Render(m.activeTarget.Path))
	b.WriteString("\n")

	if m.stage == stageFilter {
		b.WriteString(fmt.Sprintf("Filter: %s█\n", m.filterText))
	} else if m.filterText != "" {
		b.WriteString(subtitleStyle.Render(fmt.Sprintf("Filter: %s (esc to clear)", m.filterText)) + "\n")
	} else {
		b.WriteString("\n")
	}

	if len(m.rows) == 0 {
		b.WriteString(subtitleStyle.Render("  (no matching skills in vault)\n"))
	} else {
		vh := m.visibleHeight()
		end := min(len(m.rows), m.offset+vh)
		for i := m.offset; i < end; i++ {
			row := m.rows[i]
			pointer := "  "
			if i == m.cursor {
				pointer = cursorStyle.Render("> ")
			}

			if row.kind == rowGroup {
				sel, tot := m.groupStats(row.source)
				box := "[ ]"
				if sel == tot && tot > 0 {
					box = selectedStyle.Render("[x]")
				} else if sel > 0 {
					box = "[-]"
				}
				label := groupStyle.Render(row.source)
				count := subtitleStyle.Render(fmt.Sprintf("(%d/%d)", sel, tot))
				b.WriteString(fmt.Sprintf("%s%s %s %s\n", pointer, box, label, count))
			} else {
				sk := row.skill
				linkName, isSel := m.selected[sk.Ref]
				box := "[ ]"
				name := sk.Name
				if isSel {
					box = selectedStyle.Render("[x]")
					name = selectedStyle.Render(sk.Name)
				}
				aliasSuffix := ""
				if isSel && linkName != sk.Name {
					aliasSuffix = " " + aliasStyle.Render("→ "+linkName)
				}
				b.WriteString(fmt.Sprintf("%s  %s %s%s\n", pointer, box, name, aliasSuffix))
			}
		}
	}

	b.WriteString("\n")
	if m.stage == stageRename {
		b.WriteString(fmt.Sprintf("Rename link for %s: %s█\n", m.renameRef, m.renameInput))
		if m.renameErr != "" {
			b.WriteString(errorStyle.Render("  "+m.renameErr) + "\n")
		}
		b.WriteString(helpStyle.Render("enter confirm • esc cancel"))
	} else if m.stage == stageFilter {
		b.WriteString(helpStyle.Render("type to filter • enter/esc done filtering"))
	} else {
		b.WriteString(helpStyle.Render("↑/↓ move • space toggle (item/group) • / filter • r rename • enter save • q quit"))
	}
	return b.String()
}
