package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/terminal"
	"github.com/alexivison/scry/internal/ui/panes"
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
		truncated := len(body) > bodyLimit
		if truncated {
			bodyLimit = max(bodyLimit-1, 0)
		}
		bodyLimit = min(bodyLimit, len(body))
		for _, line := range body[:bodyLimit] {
			lines = append(lines, prDescriptionStyle.Render(line))
		}
		if truncated {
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
	delta := 0
	switch msg.String() {
	case "D", "esc":
		m.descriptionReading = false
		m.State.FocusPane = m.descriptionReturnTo
		return m, nil
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "j", "down":
		delta = 1
	case "k", "up":
		delta = -1
	case "ctrl+d":
		delta = max(m.height/2, 1)
	case "ctrl+u":
		delta = -max(m.height/2, 1)
	case "ctrl+f", "space":
		delta = max(m.height-4, 1)
	case "ctrl+b":
		delta = -max(m.height-4, 1)
	}
	wrapWidth, visible := m.descriptionReaderViewport()
	maxOffset := max(len(m.pullRequestDescriptionLines(wrapWidth))-visible, 0)
	m.descriptionScroll = min(max(m.descriptionScroll+delta, 0), maxOffset)
	return m, nil
}

// descriptionReaderViewport returns the body's wrap width and visible line count
// for the same pane geometry used by View.
func (m Model) descriptionReaderViewport() (wrapWidth, visible int) {
	outerWidth := m.width
	outerHeight := max(m.height-1, 3)
	if m.State.Layout == model.LayoutSplit && m.widthTierNow() >= terminal.WidthCompactSplit {
		availableWidth := max(m.width-1, 2)
		fileWidth := fileListWidth(availableWidth)
		if fileWidth >= availableWidth {
			fileWidth = availableWidth - 1
		}
		outerWidth = availableWidth - fileWidth
	}
	width, height := panes.UnboxedSectionDimensions(outerWidth, outerHeight)
	return max(width-2, 1), max(height-2, 0)
}
