package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/search"
	"github.com/alexivison/scry/internal/ui/panes"
)

func treeState() model.AppState {
	return model.AppState{
		Compare:      sampleCompare(),
		CompareBasis: model.CompareBasisUpstream,
		Files: []model.FileSummary{
			{Path: "cmd/main.go", Status: model.StatusModified, Additions: 10, Deletions: 2},
			{Path: "internal/app_test.go", Status: model.StatusModified, Additions: 3, Deletions: 4},
			{Path: "internal/app.go", Status: model.StatusAdded, Additions: 7, Deletions: 1},
		},
		SelectedFile: 0,
		FocusPane:    model.PaneFiles,
		Layout:       model.LayoutSplit,
		Patches:      make(map[string]model.PatchLoadState),
	}
}

func TestFlatFileNavigationMovesOneFileAtATime(t *testing.T) {
	t.Parallel()

	m := NewModel(treeState())
	m.width = 120
	m.height = 30
	m, _ = sendKey(m, "j")

	if m.State.SelectedFile != 1 {
		t.Fatalf("SelectedFile = %d, want second file index 1", m.State.SelectedFile)
	}
	if got := selectedTreePath(m); got != "internal/app_test.go" {
		t.Fatalf("cursor path = %q, want internal/app_test.go", got)
	}
	for _, row := range m.fileTreeRows() {
		if row.Kind == panes.FileTreeRowDir {
			t.Fatalf("flat review list contains directory row: %#v", row)
		}
	}
}

func TestPathFilterSelectsByFullPathAndCanBeCancelled(t *testing.T) {
	t.Parallel()

	m := NewModel(treeState())
	m.width = 120
	m.height = 30
	m, _ = sendKey(m, "f")
	if !m.filterEditing {
		t.Fatal("f did not open the file path filter")
	}
	m, _ = sendKey(m, "internal/app.go")

	if m.filePathFilter != "internal/app.go" {
		t.Fatalf("filePathFilter = %q", m.filePathFilter)
	}
	if m.State.SelectedFile != 2 {
		t.Fatalf("SelectedFile = %d, want internal/app.go index 2", m.State.SelectedFile)
	}
	proj := m.fileTreeProjection()
	if len(proj.Rows) != 1 || proj.Rows[0].Path != "internal/app.go" {
		t.Fatalf("filtered rows = %#v, want one matching file", proj.Rows)
	}
	output := ansi.Strip(m.View())
	if !strings.Contains(output, "internal/app.go") || !strings.Contains(output, "+7 -1") {
		t.Fatalf("flat file row should retain full path and line counts:\n%s", output)
	}

	m, _ = sendKey(m, "esc")
	if m.filePathFilter != "" || m.filterEditing {
		t.Fatalf("Esc did not restore the previous filter: query=%q editing=%v", m.filePathFilter, m.filterEditing)
	}
	if m.State.SelectedFile != 0 {
		t.Fatalf("selected file after restoring filter = %d, want original selection 0", m.State.SelectedFile)
	}

	m, _ = sendKey(m, "f")
	m, _ = sendKey(m, "missing")
	if m.State.SelectedFile != -1 {
		t.Fatalf("selected file for no matches = %d, want -1", m.State.SelectedFile)
	}
	m, _ = sendKey(m, "esc")
	if m.filePathFilter != "" || m.State.SelectedFile != 0 {
		t.Fatalf("cancel did not restore prior filter and selection: query=%q selected=%d", m.filePathFilter, m.State.SelectedFile)
	}
}

func TestPathFilterAndPatchSearchUseSeparateShortcuts(t *testing.T) {
	t.Parallel()

	m := NewModel(treeState())
	m.width = 120
	m.height = 30
	m.patchViewport = panes.NewPatchViewport(samplePatch())
	m.searchIndex = search.Build(samplePatch())
	m, _ = sendKey(m, "f")
	m, _ = sendKey(m, "main.go")
	m, _ = sendKey(m, "enter")
	m, _ = sendKey(m, "/")

	if m.State.FocusPane != model.PaneSearch {
		t.Fatalf("slash after path filtering focused %q, want patch search", m.State.FocusPane)
	}
}

func TestJumpChangedFileStaysWithinPathFilteredFiles(t *testing.T) {
	t.Parallel()

	state := treeState()
	state.Files = []model.FileSummary{
		{Path: "src/a.go", Status: model.StatusModified},
		{Path: "docs/change.md", Status: model.StatusModified},
		{Path: "src/b.go", Status: model.StatusModified},
	}
	state.CacheGeneration = 5
	state.FileChangeGen = map[string]int{"docs/change.md": 5, "src/b.go": 5}
	m := NewModel(state)
	m.filePathFilter = "src/"
	m.width = 120
	m.height = 30

	m, _ = sendKey(m, "]")
	m, _ = sendKey(m, "c")
	if m.State.SelectedFile != 2 || selectedTreePath(m) != "src/b.go" {
		t.Fatalf("next changed file under path filter selected index %d path %q, want src/b.go", m.State.SelectedFile, selectedTreePath(m))
	}
}

func TestPreviousChangedFileWithNoPathMatchesIsSafe(t *testing.T) {
	t.Parallel()

	state := treeState()
	state.SelectedFile = -1
	m := NewModel(state)
	m.filePathFilter = "no-match"
	m.State.SelectedFile = -1
	m.width = 120
	m.height = 30

	m, _ = sendKey(m, "[")
	m, _ = sendKey(m, "c")
	if m.State.SelectedFile != -1 {
		t.Fatalf("SelectedFile = %d after [c with no matching files, want -1", m.State.SelectedFile)
	}
}

func TestFileFilterCycleUpdatesSelectionAndEmptyState(t *testing.T) {
	t.Parallel()

	state := treeState()
	state.Files = []model.FileSummary{{Path: "cmd/main.go", Status: model.StatusModified}}
	m := NewModel(state)
	m.width = 100
	m.height = 30

	m, _ = sendKey(m, "t")
	m, _ = sendKey(m, "t")
	if m.State.SelectedFile != -1 {
		t.Fatalf("SelectedFile = %d, want -1 for empty test filter", m.State.SelectedFile)
	}
	if output := m.View(); !strings.Contains(output, "No test files changed.") {
		t.Fatalf("empty test filter message missing:\n%s", output)
	}
}

func selectedTreePath(m Model) string {
	rows := m.fileTreeRows()
	if m.State.FileTreeCursor < 0 || m.State.FileTreeCursor >= len(rows) {
		return ""
	}
	return rows[m.State.FileTreeCursor].Path
}
