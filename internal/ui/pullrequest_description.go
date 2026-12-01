package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/ui/theme"
)

var (
	prDescriptionStyle = lipgloss.NewStyle().Foreground(theme.Muted)
	prDescriptionRule  = lipgloss.NewStyle().Foreground(theme.PaneBorder)
)

func (m Model) hasPullRequestDescription() bool {
	return strings.TrimSpace(m.pullRequestBody) != ""
}

func (m Model) pullRequestDescriptionLines(width int) []string {
	if width < 1 {
		width = 1
	}
	body := strings.TrimRight(m.pullRequestBody, "\r\n")
	if body == "" {
		return nil
	}
	return strings.Split(ansi.Hardwrap(body, width, false), "\n")
}

// renderReviewPatch places the collapsible PR description above the diff and
// limits its initial height so the selected patch remains visible.
func (m Model) renderReviewPatch(width, height, outerWidth int) string {
	if !m.hasPullRequestDescription() {
		return m.renderPatch(width, height, outerWidth)
	}
	if m.descriptionReading {
		return m.renderDescriptionReader(width, height)
	}
	if height < 3 {
		return m.renderPatch(width, height, outerWidth)
	}

	lines := []string{prDescriptionStyle.Render("PR description · d collapse · D read full")}
	lines = append(lines, prDescriptionRule.Render(strings.Repeat("─", max(width, 1))))
	if !m.descriptionCollapsed {
		body := m.pullRequestDescriptionLines(max(width-2, 1))
		bodyLimit := min(6, max(height/3, 1))
		if len(body) > bodyLimit {
			bodyLimit = max(bodyLimit-1, 0)
		}
		for _, line := range body[:bodyLimit] {
			lines = append(lines, prDescriptionStyle.Render(line))
		}
		if len(body) > bodyLimit {
			lines = append(lines, prDescriptionStyle.Render("… (D read full description)"))
		}
	}

	patchHeight := max(height-len(lines), 0)
	if patchHeight > 0 {
		lines = append(lines, strings.Split(m.renderPatch(width, patchHeight, outerWidth), "\n")...)
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderDescriptionReader(width, height int) string {
	if height < 1 {
		return ""
	}
	lines := []string{prDescriptionStyle.Render("PR description · j/k scroll · D or Esc back")}
	if height == 1 {
		return strings.Join(lines, "\n")
	}
	lines = append(lines, prDescriptionRule.Render(strings.Repeat("─", max(width, 1))))
	body := m.pullRequestDescriptionLines(max(width-2, 1))
	visible := height - len(lines)
	maxOffset := max(len(body)-visible, 0)
	offset := min(max(m.descriptionScroll, 0), maxOffset)
	end := min(offset+visible, len(body))
	for _, line := range body[offset:end] {
		lines = append(lines, prDescriptionStyle.Render(line))
	}
	return strings.Join(lines, "\n")
}

func (m Model) updateDescriptionReader(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "D", "esc":
		m.descriptionReading = false
		m.State.FocusPane = m.descriptionReturnTo
		return m, nil
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "j", "down":
		m.descriptionScroll++
	case "k", "up":
		m.descriptionScroll = max(m.descriptionScroll-1, 0)
	case "ctrl+d":
		m.descriptionScroll += max(m.height/2, 1)
	case "ctrl+u":
		m.descriptionScroll = max(m.descriptionScroll-max(m.height/2, 1), 0)
	case "ctrl+f", "space":
		m.descriptionScroll += max(m.height-4, 1)
	case "ctrl+b":
		m.descriptionScroll = max(m.descriptionScroll-max(m.height-4, 1), 0)
	}
	return m, nil
}
