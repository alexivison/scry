package ui

import (
	"strings"

	"github.com/alexivison/scry/internal/ui/markdown"
)

func (m Model) hasPullRequestDescription() bool {
	return strings.TrimSpace(m.pullRequestBody) != ""
}

func (m Model) prSummarySelected() bool {
	return m.State.SelectedFile < 0 && m.State.FileTreeCursor == 0 &&
		m.filePathFilter == "" && m.hasPullRequestDescription()
}

// prSummaryLines renders the description's Markdown, leaving room for the
// two-column indent and a right margin.
func (m Model) prSummaryLines(width int) []string {
	return markdown.Render(m.pullRequestBody, max(width-4, 1), m.colorProfile)
}

func (m Model) renderPRSummary(width, height int) string {
	if height <= 0 {
		return ""
	}
	lines := m.prSummaryLines(width)
	offset := min(m.summaryScroll, max(len(lines)-height, 0))
	end := min(offset+height, len(lines))
	return "  " + strings.Join(lines[offset:end], "\n  ")
}

func (m *Model) scrollPRSummary(key string) bool {
	width, height := m.patchPaneSize()
	var delta int
	switch key {
	case "j", "down":
		delta = 1
	case "k", "up":
		delta = -1
	case "ctrl+d":
		delta = max(height/2, 1)
	case "ctrl+u":
		delta = -max(height/2, 1)
	case "ctrl+f":
		delta = height
	case "ctrl+b":
		delta = -height
	case "G":
		m.summaryScroll = max(len(m.prSummaryLines(width))-height, 0)
		return true
	default:
		return false
	}
	last := max(len(m.prSummaryLines(width))-height, 0)
	offset := min(m.summaryScroll, last)
	m.summaryScroll = min(max(offset+delta, 0), last)
	return true
}
