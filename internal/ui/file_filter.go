package ui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/ui/panes"
)

func (m Model) startFilePathFilter() (tea.Model, tea.Cmd) {
	m.filterEditing = true
	m.filterBefore = m.filePathFilter
	m.filterSelectionBefore = m.State.SelectedFile
	m.filterCursorBefore = m.State.FileTreeCursor
	m.noteState.selectedID = ""
	m.State.FocusPane = model.PaneFiles
	return m, nil
}

func (m Model) updateFilePathFilter(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		m.filterEditing = false
		m.filterBefore = ""
		m.filterSelectionBefore = -1
		m.filterCursorBefore = 0
		return m, nil
	case tea.KeyEscape:
		return m.restoreFilePathFilter()
	case tea.KeyBackspace:
		if runes := []rune(m.filePathFilter); len(runes) > 0 {
			m.filePathFilter = string(runes[:len(runes)-1])
		}
	case tea.KeySpace:
		m.filePathFilter += " "
	case tea.KeyRunes:
		m.filePathFilter += string(msg.Runes)
	default:
		return m, nil
	}
	return m.applyFilePathFilter(m.filePathFilter)
}

func (m Model) restoreFilePathFilter() (tea.Model, tea.Cmd) {
	previous := m.State.SelectedFile
	query := m.filterBefore
	selected := m.filterSelectionBefore
	cursor := m.filterCursorBefore
	m.filterEditing = false
	m.filterBefore = ""
	m.filterSelectionBefore = -1
	m.filterCursorBefore = 0
	m.filePathFilter = query
	if selected >= 0 {
		if fileCursor, ok := panes.FileListCursorForFile(m.State.Files, m.State.FileFilter, query, selected); ok {
			cursor = fileCursor
		} else {
			cursor = 0
		}
	}
	m.setFileTreeCursor(cursor)
	m.syncFileListScroll()
	if m.State.SelectedFile != previous {
		return m.loadSelectedPatch()
	}
	return m, nil
}

func (m Model) applyFilePathFilter(query string) (tea.Model, tea.Cmd) {
	previous := m.State.SelectedFile
	m.filePathFilter = query
	if cursor, ok := panes.FileListCursorForFile(m.State.Files, m.State.FileFilter, query, previous); ok {
		m.setFileTreeCursor(cursor)
	} else {
		m.setFileTreeCursor(0)
	}
	m.syncFileListScroll()
	if m.State.SelectedFile != previous {
		return m.loadSelectedPatch()
	}
	return m, nil
}

func (m Model) viewFilePathFilter() string {
	return m.renderBar("Filter files by path: "+m.filePathFilter+"▏   Enter apply · Esc cancel", statusBarStyle)
}
