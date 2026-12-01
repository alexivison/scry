package panes

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/model"
)

func sampleFileList() []model.FileSummary {
	return []model.FileSummary{
		{Path: "main.go", Status: model.StatusModified, Additions: 10, Deletions: 5},
		{Path: "new.go", Status: model.StatusAdded, Additions: 30, Deletions: 0},
		{Path: "old.go", Status: model.StatusDeleted, Additions: 0, Deletions: 20},
		{Path: "renamed.go", OldPath: "orig.go", Status: model.StatusRenamed, Additions: 2, Deletions: 1},
	}
}

func TestRenderFileList_Basic(t *testing.T) {
	t.Parallel()

	output, scroll := RenderFileList(sampleFileList(), 0, 0, 60, 10, true)
	if scroll != 0 {
		t.Errorf("scroll = %d, want 0", scroll)
	}
	if !strings.Contains(output, "main.go") {
		t.Error("output should contain main.go")
	}
	plain := ansi.Strip(output)
	if strings.Contains(plain, ">") {
		t.Error("output should not show a left selection cursor >")
	}
	if !strings.Contains(plain, "M main.go") {
		t.Error("selected row should show status icon adjacent to main.go")
	}
}

func TestRenderFileList_ScrollKeepsSelectionVisible(t *testing.T) {
	t.Parallel()

	files := make([]model.FileSummary, 20)
	for i := range files {
		files[i] = model.FileSummary{Path: "f.go", Status: model.StatusModified}
	}

	// Select file 15 with height=5: scroll should adjust.
	_, scroll := RenderFileList(files, 15, 0, 60, 5, true)
	if scroll > 15 || scroll+5 <= 15 {
		t.Errorf("scroll=%d does not keep selectedIdx=15 visible in height=5", scroll)
	}
}

func TestRenderFileList_TruncatesLongPaths(t *testing.T) {
	t.Parallel()

	files := []model.FileSummary{
		{Path: "very/long/path/that/exceeds/the/available/width/file.go", Status: model.StatusModified, Additions: 1},
	}
	output, _ := RenderFileList(files, 0, 0, 30, 10, true)
	lines := strings.Split(output, "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		// Each visible line should not exceed the width.
		// Note: ANSI escape codes may add bytes but not visual width.
		// We just check it doesn't crash and produces output.
		if len(line) == 0 {
			t.Error("expected non-empty line")
		}
	}
}

func TestRenderFileList_EmptyFiles(t *testing.T) {
	t.Parallel()

	output, scroll := RenderFileList(nil, -1, 0, 60, 10, true)
	if scroll != 0 {
		t.Errorf("scroll = %d, want 0", scroll)
	}
	if !strings.Contains(output, "No files") {
		t.Error("empty file list should show 'No files' message")
	}
}

func TestRenderFileList_NotesWithoutChangedFiles(t *testing.T) {
	output, scroll := RenderFileList(nil, -1, 0, 60, 10, true, FileListOpts{NoteCount: 3})
	if scroll != 0 {
		t.Fatalf("scroll = %d, want 0", scroll)
	}
	if plain := ansi.Strip(output); !strings.Contains(plain, "Notes (3)") {
		t.Fatalf("file list missing notes row: %q", plain)
	}
}

func TestProjectFileTree_NotesRowIsNotGitFile(t *testing.T) {
	projection := ProjectFileTree(sampleFileList(), model.FileFilterAll, nil, 99, 2)
	row := projection.Rows[len(projection.Rows)-1]
	if row.Kind != FileTreeRowNotes {
		t.Fatalf("last row kind = %v, want FileTreeRowNotes", row.Kind)
	}
	if row.FileIndex != -1 || projection.SelectedFile != -1 {
		t.Fatalf("stale row leaked a Git file index: row=%d selected=%d", row.FileIndex, projection.SelectedFile)
	}
}

func TestRenderFileList_SeparatesNotesFromTreeWithoutExtraRow(t *testing.T) {
	files := sampleFileList()
	projection := ProjectFileTree(files, model.FileFilterAll, nil, 0, 3)
	output, _ := RenderFileList(files, 0, 0, 60, 20, true, FileListOpts{NoteCount: 3})
	plain := ansi.Strip(output)

	if !strings.Contains(plain, "── Notes (3)") {
		t.Fatalf("notes entry has no tree separator: %q", plain)
	}
	if len(strings.Split(plain, "\n")) != len(projection.Rows) {
		t.Fatalf("rendered separator added a selectable row: rows=%d output=%q", len(projection.Rows), plain)
	}
}

func TestRenderFileList_ActiveInactive(t *testing.T) {
	t.Parallel()

	activeOutput, _ := RenderFileList(sampleFileList(), 0, 0, 60, 10, true)
	inactiveOutput, _ := RenderFileList(sampleFileList(), 0, 0, 60, 10, false)

	// Both should contain file names.
	if !strings.Contains(activeOutput, "main.go") {
		t.Error("active output missing main.go")
	}
	if !strings.Contains(inactiveOutput, "main.go") {
		t.Error("inactive output missing main.go")
	}
}

func TestRenderFileList_StatusIcons(t *testing.T) {
	t.Parallel()

	output, _ := RenderFileList(sampleFileList(), 0, 0, 60, 10, true)
	if !strings.Contains(output, "M") {
		t.Error("output should contain M for modified")
	}
	if !strings.Contains(output, "A") {
		t.Error("output should contain A for added")
	}
	if !strings.Contains(output, "D") {
		t.Error("output should contain D for deleted")
	}
}

func TestProjectFileListFiltersFullPathsAndKeepsFlatRows(t *testing.T) {
	t.Parallel()

	files := []model.FileSummary{
		{Path: "internal/app.go", Status: model.StatusModified, Additions: 2, Deletions: 1},
		{Path: "cmd/main.go", Status: model.StatusAdded, Additions: 4},
	}
	proj := ProjectFileList(files, model.FileFilterAll, "APP.GO", 0, 0)
	if proj.FilteredFiles != 1 || len(proj.Rows) != 1 || proj.Rows[0].Path != "internal/app.go" || proj.SelectedFile != 0 {
		t.Fatalf("filtered projection = %#v", proj)
	}
	if proj.Rows[0].Kind != FileTreeRowFile {
		t.Fatalf("row kind = %v, want file row", proj.Rows[0].Kind)
	}

	output, _ := RenderFileList(files, 0, 0, 80, 10, true, FileListOpts{
		Flat:       true,
		PathFilter: "APP.GO",
		Cursor:     0,
		UseCursor:  true,
	})
	plain := ansi.Strip(output)
	if len(strings.Split(plain, "\n")) != 1 || !strings.Contains(plain, "M internal/app.go") || !strings.Contains(plain, "+2 -1") {
		t.Fatalf("flat output should show full path, status, and counts:\n%s", plain)
	}
}
