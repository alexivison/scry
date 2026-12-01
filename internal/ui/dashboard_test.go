package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/notes"
)

func dashboardWorktrees() []model.WorktreeInfo {
	return []model.WorktreeInfo{
		{Path: "/home/user/project", Branch: "main", CommitHash: "abc1234", Subject: "initial", Dirty: false},
		{Path: "/home/user/project-feat", Branch: "feature", CommitHash: "def5678", Subject: "add feat", Dirty: true},
		{Path: "/home/user/project-fix", Branch: "bugfix", CommitHash: "ghi9012", Subject: "fix bug", Dirty: false},
	}
}

func dashboardState() model.AppState {
	return model.AppState{
		FocusPane:    model.PaneDashboard,
		WorktreeMode: true,
		DashboardState: model.DashboardState{
			Worktrees:   dashboardWorktrees(),
			SelectedIdx: 0,
		},
		Patches: make(map[string]model.PatchLoadState),
	}
}

func TestDashboardNavigateDown(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState())
	m.width = 80
	m.height = 24

	// j moves selection down
	updated, _ := m.Update(keyMsg('j'))
	um := updated.(Model)
	if um.State.DashboardState.SelectedIdx != 1 {
		t.Errorf("SelectedIdx = %d, want 1", um.State.DashboardState.SelectedIdx)
	}
}

func TestDashboardNavigateUp(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.SelectedIdx = 2
	m := NewModel(state)
	m.width = 80
	m.height = 24

	// k moves selection up
	updated, _ := m.Update(keyMsg('k'))
	um := updated.(Model)
	if um.State.DashboardState.SelectedIdx != 1 {
		t.Errorf("SelectedIdx = %d, want 1", um.State.DashboardState.SelectedIdx)
	}
}

func TestDashboardNavigateDownAtBottom(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.SelectedIdx = 2 // last item
	m := NewModel(state)
	m.width = 80
	m.height = 24

	updated, _ := m.Update(keyMsg('j'))
	um := updated.(Model)
	if um.State.DashboardState.SelectedIdx != 2 {
		t.Errorf("SelectedIdx = %d, want 2 (should not exceed last)", um.State.DashboardState.SelectedIdx)
	}
}

func TestDashboardNavigateUpAtTop(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState())
	m.width = 80
	m.height = 24

	updated, _ := m.Update(keyMsg('k'))
	um := updated.(Model)
	if um.State.DashboardState.SelectedIdx != 0 {
		t.Errorf("SelectedIdx = %d, want 0 (should not go below 0)", um.State.DashboardState.SelectedIdx)
	}
}

type mockDrillDownProvider struct {
	result DrillDownResult
	err    error
	bases  []model.CompareBasis
}

func (m *mockDrillDownProvider) LoadDrillDown(_ context.Context, _ string, basis model.CompareBasis) (DrillDownResult, error) {
	m.bases = append(m.bases, basis)
	return m.result, m.err
}

func TestDashboardDrillDown(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.SelectedIdx = 1
	state.CompareBasis = model.CompareBasisHeadDirty
	state.PatchDiffMode = model.PatchDiffModeSideBySide
	provider := &mockDrillDownProvider{
		result: DrillDownResult{
			Compare: model.ResolvedCompare{BaseRef: "abc", WorkingTree: true, DiffRange: "abc"},
			Files: []model.FileSummary{
				{Path: "main.go", Status: model.StatusModified, Additions: 5, Deletions: 2},
			},
		},
	}
	m := NewModel(state, WithDrillDownProvider(provider))
	m.width = 80
	m.height = 24

	// l fires async drill-down loading.
	updated, cmd := m.Update(keyMsg('l'))
	um := updated.(Model)
	if !um.State.DashboardState.DrillDown {
		t.Error("DrillDown = false, want true after 'l'")
	}
	if cmd == nil {
		t.Fatal("expected async drill-down command, got nil")
	}
	if um.State.PatchDiffMode != model.PatchDiffModeUnified {
		t.Fatalf("fresh worktree review DiffMode = %v, want unified", um.State.PatchDiffMode)
	}

	// Execute the async command.
	msg := cmd()
	ddMsg, ok := msg.(DrillDownLoadedMsg)
	if !ok {
		t.Fatalf("cmd returned %T, want DrillDownLoadedMsg", msg)
	}
	if ddMsg.Err != nil {
		t.Fatalf("drill-down error: %v", ddMsg.Err)
	}
	if len(ddMsg.Result.Files) != 1 {
		t.Errorf("files len = %d, want 1", len(ddMsg.Result.Files))
	}
	if len(provider.bases) != 1 || provider.bases[0] != model.CompareBasisHeadDirty {
		t.Fatalf("drill-down basis = %v, want [%q]", provider.bases, model.CompareBasisHeadDirty)
	}
}

func TestDashboardDrillDownEnter(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState())
	m.width = 80
	m.height = 24

	updated, _ := m.Update(enterMsg())
	um := updated.(Model)
	if !um.State.DashboardState.DrillDown {
		t.Error("DrillDown = false, want true after Enter")
	}
}

func TestDashboardDrillDownBareWorktreeNoOp(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.Worktrees = []model.WorktreeInfo{
		{Path: "/repo.git", Bare: true},
		{Path: "/repo-main", Branch: "main"},
	}
	state.DashboardState.SelectedIdx = 0
	provider := &mockDrillDownProvider{}
	m := NewModel(state, WithDrillDownProvider(provider))
	m.width = 80
	m.height = 24

	updated, cmd := m.Update(keyMsg('l'))
	um := updated.(Model)

	if um.State.DashboardState.DrillDown {
		t.Fatal("bare worktree should not enter drill-down")
	}
	if cmd != nil {
		t.Fatal("bare worktree should not start a drill-down command")
	}
	if len(provider.bases) != 0 {
		t.Fatalf("provider called for bare worktree, bases=%v", provider.bases)
	}
}

func TestDashboardDrillDownLoadsFiles(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.FocusPane = model.PaneFiles
	m := NewModel(state)
	m.width = 80
	m.height = 24

	// Simulate receiving drill-down loaded message.
	files := []model.FileSummary{
		{Path: "main.go", Status: model.StatusModified, Additions: 10, Deletions: 3},
		{Path: "util.go", Status: model.StatusAdded, Additions: 20, Deletions: 0},
	}
	result, _ := m.Update(DrillDownLoadedMsg{
		Result: DrillDownResult{
			Compare: model.ResolvedCompare{BaseRef: "abc", WorkingTree: true, DiffRange: "abc"},
			Files:   files,
		},
	})
	um := result.(Model)

	if len(um.State.Files) != 2 {
		t.Errorf("Files len = %d, want 2", len(um.State.Files))
	}
	if um.State.SelectedFile != 0 {
		t.Errorf("SelectedFile = %d, want 0", um.State.SelectedFile)
	}
	if !um.State.Compare.WorkingTree {
		t.Error("Compare.WorkingTree = false, want true")
	}
}

func TestDashboardDrillDownLoadsWorktreeNotes(t *testing.T) {
	store, want := noteStoreWithOneNote(t)
	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.DashboardState.DrillGeneration = 1
	state.FocusPane = model.PaneFiles
	m := NewModel(state)

	updated, cmd := m.Update(DrillDownLoadedMsg{
		Result: DrillDownResult{
			Compare:   model.ResolvedCompare{BaseRef: "abc", WorkingTree: true, DiffRange: "abc"},
			Files:     []model.FileSummary{{Path: "main.go", Status: model.StatusModified}},
			NoteStore: store,
		},
		Generation: 1,
	})
	m = updated.(Model)
	m = deepDrain(t, m, cmd)

	if len(m.noteState.items) != 1 || m.noteState.items[0].ID != want.ID {
		t.Fatalf("drill-down notes = %#v, want note %q", m.noteState.items, want.ID)
	}
	if m.noteState.store != store {
		t.Fatal("drill-down did not install the worktree note store")
	}
}

func TestDashboardDrillDownRefreshKeepsLastGoodNotesOnLoadFailure(t *testing.T) {
	store, note := noteStoreWithOneNote(t)
	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.DashboardState.DrillGeneration = 1
	state.FocusPane = model.PaneFiles
	m := NewModel(state, WithNoteStore(store, nil))
	m.noteState.items = []notes.Note{note}
	m.noteState.selectedID = note.ID

	updated, _ := m.Update(DrillDownLoadedMsg{
		Result: DrillDownResult{
			Compare:   model.ResolvedCompare{BaseRef: "abc", WorkingTree: true, DiffRange: "abc"},
			Files:     []model.FileSummary{{Path: "main.go", Status: model.StatusModified}},
			NoteStore: store,
		},
		Generation: 1,
	})
	m = updated.(Model)
	updated, _ = m.Update(notesLoadedMsg{
		generation:      m.noteState.generation,
		storeGeneration: m.noteStoreGeneration,
		err:             errors.New("ledger unavailable"),
	})
	m = updated.(Model)
	if len(m.noteState.items) != 1 || m.noteState.items[0].ID != note.ID || m.noteState.selectedID != note.ID {
		t.Fatalf("same-worktree refresh lost last good notes: %#v", m.noteState)
	}
}

func TestReturnToDashboardClearsWorktreeNotes(t *testing.T) {
	store, note := noteStoreWithOneNote(t)
	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.FocusPane = model.PaneFiles
	m := NewModel(state, WithNoteStore(store, nil))
	m.noteState.items = []notes.Note{note}

	m.returnToDashboard()

	if m.noteState.store != nil || len(m.noteState.items) != 0 {
		t.Fatalf("note state survived dashboard return: %#v", m.noteState)
	}
}

func TestDashboardDrillDownStaleGeneration(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.DashboardState.DrillGeneration = 2 // current generation
	state.FocusPane = model.PaneFiles
	state.Files = []model.FileSummary{{Path: "existing.go", Status: model.StatusModified}}
	state.SelectedFile = 0
	m := NewModel(state)
	m.width = 80
	m.height = 24

	// Deliver a stale result with generation 1 (older than current 2).
	staleFiles := []model.FileSummary{
		{Path: "stale.go", Status: model.StatusAdded},
		{Path: "old.go", Status: model.StatusDeleted},
	}
	result, _ := m.Update(DrillDownLoadedMsg{
		Result: DrillDownResult{
			Compare: model.ResolvedCompare{BaseRef: "xyz", WorkingTree: true, DiffRange: "xyz"},
			Files:   staleFiles,
		},
		Generation: 1, // stale
	})
	um := result.(Model)

	// State should be unchanged — stale result discarded.
	if len(um.State.Files) != 1 {
		t.Errorf("Files len = %d, want 1 (stale result should be discarded)", len(um.State.Files))
	}
	if um.State.Files[0].Path != "existing.go" {
		t.Errorf("Files[0].Path = %q, want 'existing.go'", um.State.Files[0].Path)
	}
}

func TestDashboardDrillDownError(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.FocusPane = model.PaneFiles
	m := NewModel(state)
	m.width = 80
	m.height = 24

	// Simulate drill-down error.
	result, _ := m.Update(DrillDownLoadedMsg{
		Err: fmt.Errorf("no upstream"),
	})
	um := result.(Model)

	// Should return to dashboard on error.
	if um.State.DashboardState.DrillDown {
		t.Error("DrillDown = true, want false after error")
	}
	if um.State.FocusPane != model.PaneDashboard {
		t.Errorf("FocusPane = %q, want %q", um.State.FocusPane, model.PaneDashboard)
	}
}

func TestDashboardRefreshAtTopLevel(t *testing.T) {
	t.Parallel()

	loader := &mockWorktreeLoader{worktrees: dashboardWorktrees()}
	m := NewModel(dashboardState(), WithWorktreeLoader(loader))
	m.width = 80
	m.height = 24

	result, cmd := m.Update(keyMsg('r'))
	um := result.(Model)

	if !um.State.RefreshInFlight {
		t.Error("RefreshInFlight = false, want true — r should trigger refresh")
	}
	if cmd == nil {
		t.Error("expected async refresh command from r at top-level dashboard")
	}
}

func TestDashboardRefreshRetriesAfterDeleteInvalidatesInFlightRefresh(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.RefreshInFlight = true
	loader := &mockWorktreeLoader{worktrees: []model.WorktreeInfo{
		{Path: "/home/user/project", Branch: "main"},
		{Path: "/home/user/project-fix", Branch: "bugfix"},
	}}
	m := NewModel(state, WithWorktreeLoader(loader))

	updated, _ := m.Update(WorktreeRemovedMsg{Path: "/home/user/project-feat"})
	afterDelete := updated.(Model)
	updated, cmd := afterDelete.Update(WorktreeRefreshedMsg{Generation: 0})
	afterStale := updated.(Model)

	if !afterStale.State.RefreshInFlight {
		t.Error("RefreshInFlight = false, want retry after stale refresh")
	}
	if cmd == nil {
		t.Fatal("expected retry command after stale refresh")
	}
	if msg := cmd(); msg.(WorktreeRefreshedMsg).Generation != 1 {
		t.Errorf("retry generation = %d, want 1", msg.(WorktreeRefreshedMsg).Generation)
	}
}

func TestDashboardRefreshInDrillDown(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.DashboardState.SelectedIdx = 1
	state.FocusPane = model.PaneFiles
	provider := &mockDrillDownProvider{
		result: DrillDownResult{
			Compare: model.ResolvedCompare{BaseRef: "abc", WorkingTree: true, DiffRange: "abc"},
			Files:   []model.FileSummary{{Path: "main.go", Status: model.StatusModified}},
		},
	}
	m := NewModel(state, WithDrillDownProvider(provider))
	m.width = 80
	m.height = 24

	// r in drill-down should re-trigger drill-down load, not startRefresh.
	_, cmd := m.Update(keyMsg('r'))
	if cmd == nil {
		t.Fatal("expected async drill-down command from 'r' in drill-down, got nil")
	}

	// Execute and verify it returns DrillDownLoadedMsg.
	msg := cmd()
	if _, ok := msg.(DrillDownLoadedMsg); !ok {
		t.Errorf("cmd returned %T, want DrillDownLoadedMsg", msg)
	}
}

func TestDashboardReturnFromDrillDown(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		key tea.Msg
	}{
		"esc": {key: tea.KeyMsg{Type: tea.KeyEscape}},
		"h":   {key: keyMsg('h')},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			state := dashboardState()
			state.DashboardState.DrillDown = true
			state.DashboardState.SelectedIdx = 1
			state.FocusPane = model.PaneFiles
			m := NewModel(state)
			m.width = 80
			m.height = 24

			updated, _ := m.Update(tc.key)
			um := updated.(Model)
			if um.State.DashboardState.DrillDown {
				t.Errorf("DrillDown = true, want false after %s", name)
			}
			if um.State.FocusPane != model.PaneDashboard {
				t.Errorf("FocusPane = %q, want %q", um.State.FocusPane, model.PaneDashboard)
			}
			if um.State.DashboardState.SelectedIdx != 1 {
				t.Errorf("SelectedIdx = %d, want 1 (preserved)", um.State.DashboardState.SelectedIdx)
			}
		})
	}
}

func TestDrillDownHFromFlatFileReturnsToDashboard(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.FocusPane = model.PaneFiles
	state.Files = []model.FileSummary{{Path: "internal/app.go", Status: model.StatusModified}}
	state.SelectedFile = 0
	m := NewModel(state)
	m.width = 100
	m.height = 30

	m, _ = sendKey(m, "h")
	if m.State.DashboardState.DrillDown || m.State.FocusPane != model.PaneDashboard {
		t.Fatalf("h did not return from flat worktree review: drilldown=%v focus=%q", m.State.DashboardState.DrillDown, m.State.FocusPane)
	}
}

func TestDashboardReturnFromPatchView(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.DrillDown = true
	state.DashboardState.SelectedIdx = 1
	state.FocusPane = model.PanePatch // in drill-down, viewing a patch
	m := NewModel(state)
	m.width = 80
	m.height = 24

	// First Esc from patch view should return to file list (still in drill-down).
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEscape})
	um := updated.(Model)
	if !um.State.DashboardState.DrillDown {
		t.Error("DrillDown = false, want true after first Esc (back to file list)")
	}
	if um.State.FocusPane != model.PaneFiles {
		t.Errorf("FocusPane = %q, want %q after first Esc", um.State.FocusPane, model.PaneFiles)
	}

	// Second Esc from file list should return to dashboard.
	updated2, _ := um.Update(tea.KeyMsg{Type: tea.KeyEscape})
	um2 := updated2.(Model)
	if um2.State.DashboardState.DrillDown {
		t.Error("DrillDown = true, want false after second Esc")
	}
	if um2.State.FocusPane != model.PaneDashboard {
		t.Errorf("FocusPane = %q, want %q after second Esc", um2.State.FocusPane, model.PaneDashboard)
	}
	if um2.State.DashboardState.SelectedIdx != 1 {
		t.Errorf("SelectedIdx = %d, want 1 (preserved)", um2.State.DashboardState.SelectedIdx)
	}
}

func TestDashboardQuit(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState())
	m.width = 80
	m.height = 24

	_, cmd := m.Update(keyMsg('q'))
	if cmd == nil {
		t.Fatal("expected quit command, got nil")
	}
	// Execute the command and check it produces a quit message
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Errorf("cmd returned %T, want tea.QuitMsg", msg)
	}
}

func TestDashboardHelp(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState())
	m.width = 80
	m.height = 24

	updated, _ := m.Update(keyMsg('?'))
	um := updated.(Model)
	if !um.showHelp {
		t.Error("showHelp = false, want true after '?'")
	}
}

func TestDashboardViewRenders(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState())
	m.width = 80
	m.height = 24

	view := m.View()
	if view == "" {
		t.Fatal("View() returned empty string")
	}
	// Should contain branch names from worktrees
	if !strings.Contains(view, "main") {
		t.Error("View missing 'main' branch")
	}
	if !strings.Contains(view, "feature") {
		t.Error("View missing 'feature' branch")
	}
}

func TestDashboardStatusBar(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState())
	m.width = 80
	m.height = 24

	view := m.View()
	if !strings.Contains(view, "Worktree") {
		t.Error("status bar missing 'Worktree'")
	}
	if !strings.Contains(view, "3 worktrees") {
		t.Error("status bar missing worktree count")
	}
}

// --- Manual refresh tests ---

type mockWorktreeLoader struct {
	worktrees []model.WorktreeInfo
	err       error
}

func (m *mockWorktreeLoader) LoadWorktrees(_ context.Context) ([]model.WorktreeInfo, error) {
	return m.worktrees, m.err
}

func TestDashboardRefreshUpdatesState(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.RefreshInFlight = true
	m := NewModel(state)
	m.width = 80
	m.height = 24

	updated := []model.WorktreeInfo{
		{Path: "/home/user/project", Branch: "main", CommitHash: "new1234", Subject: "updated", Dirty: true},
		{Path: "/home/user/project-new", Branch: "new-branch", CommitHash: "xyz9999", Subject: "new work", Dirty: false},
	}

	result, _ := m.Update(WorktreeRefreshedMsg{Worktrees: updated})
	um := result.(Model)

	if um.State.RefreshInFlight {
		t.Error("RefreshInFlight = true, want false after refresh completes")
	}
	if len(um.State.DashboardState.Worktrees) != 2 {
		t.Errorf("worktrees len = %d, want 2", len(um.State.DashboardState.Worktrees))
	}
}

func TestDashboardRefreshPreservesSelection(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.SelectedIdx = 1 // "feature" selected
	state.RefreshInFlight = true
	m := NewModel(state)
	m.width = 80
	m.height = 24

	// Same worktrees, different order.
	updated := []model.WorktreeInfo{
		{Path: "/home/user/project-fix", Branch: "bugfix", CommitHash: "ghi9012", Subject: "fix bug", Dirty: false},
		{Path: "/home/user/project", Branch: "main", CommitHash: "abc1234", Subject: "initial", Dirty: false},
		{Path: "/home/user/project-feat", Branch: "feature", CommitHash: "def5678", Subject: "add feat", Dirty: false},
	}

	result, _ := m.Update(WorktreeRefreshedMsg{Worktrees: updated})
	um := result.(Model)

	// Selection should follow "feature" branch to index 2.
	if um.State.DashboardState.SelectedIdx != 2 {
		t.Errorf("SelectedIdx = %d, want 2 (followed 'feature' branch)", um.State.DashboardState.SelectedIdx)
	}
}

// --- Drill-down state isolation tests ---

func TestDashboardDrillDownClearsFreshness(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	// Simulate leftover freshness from a previous drill-down.
	state.FileChangeGen = map[string]int{"main.go": 3, "util.go": 2}
	state.DashboardState.SelectedIdx = 1

	provider := &mockDrillDownProvider{
		result: DrillDownResult{
			Compare: model.ResolvedCompare{BaseRef: "abc", WorkingTree: true, DiffRange: "abc"},
			Files: []model.FileSummary{
				{Path: "main.go", Status: model.StatusModified, Additions: 5, Deletions: 2},
			},
		},
	}
	m := NewModel(state, WithDrillDownProvider(provider))
	m.width = 80
	m.height = 24

	// Drill into worktree — should clear freshness.
	updated, _ := m.Update(keyMsg('l'))
	um := updated.(Model)

	if len(um.State.FileChangeGen) != 0 {
		t.Errorf("FileChangeGen should be cleared on fresh drill-down, got %v", um.State.FileChangeGen)
	}
}

func TestDashboardDrillDownRefreshPreservesFreshness(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.DrillDown = true // already drilled down (refresh path)
	state.DashboardState.SelectedIdx = 0
	state.FocusPane = model.PaneFiles
	state.FileChangeGen = map[string]int{"main.go": 3}
	state.Files = []model.FileSummary{{Path: "main.go", Status: model.StatusModified}}
	state.SelectedFile = 0

	provider := &mockDrillDownProvider{
		result: DrillDownResult{
			Compare: model.ResolvedCompare{BaseRef: "abc", WorkingTree: true, DiffRange: "abc"},
			Files: []model.FileSummary{
				{Path: "main.go", Status: model.StatusModified, Additions: 5, Deletions: 2},
			},
		},
	}
	m := NewModel(state, WithDrillDownProvider(provider))
	m.width = 80
	m.height = 24

	// Trigger a refresh drill-down (isRefresh = true since DrillDown already true).
	wt := state.DashboardState.Worktrees[0]
	updated, _ := m.startDrillDown(wt)
	um := updated.(Model)

	// Refresh should preserve existing freshness.
	if um.State.FileChangeGen["main.go"] != 3 {
		t.Errorf("FileChangeGen should be preserved on refresh, got %d", um.State.FileChangeGen["main.go"])
	}
}

// --- Activity reconciliation tests ---

func TestReconcileActivityCarriesForward(t *testing.T) {
	t.Parallel()

	past := time.Now().Add(-5 * time.Minute)
	old := []model.WorktreeInfo{
		{Path: "/p", Branch: "main", CommitHash: "abc", Dirty: false, ChangedFiles: 0, LastActivityAt: past},
	}
	new := []model.WorktreeInfo{
		{Path: "/p", Branch: "main", CommitHash: "abc", Dirty: false, ChangedFiles: 0},
	}
	reconcileActivity(old, new)

	if new[0].LastActivityAt != past {
		t.Errorf("LastActivityAt = %v, want %v (carried forward)", new[0].LastActivityAt, past)
	}
}

func TestReconcileActivityUpdatesOnDirtyTransition(t *testing.T) {
	t.Parallel()

	past := time.Now().Add(-5 * time.Minute)
	old := []model.WorktreeInfo{
		{Path: "/p", Branch: "main", CommitHash: "abc", Dirty: false, ChangedFiles: 0, LastActivityAt: past},
	}
	new := []model.WorktreeInfo{
		{Path: "/p", Branch: "main", CommitHash: "abc", Dirty: true, ChangedFiles: 1},
	}
	before := time.Now()
	reconcileActivity(old, new)

	if new[0].LastActivityAt.Before(before) {
		t.Error("LastActivityAt should be updated to now on dirty transition")
	}
}

func TestReconcileActivityUpdatesOnCountChange(t *testing.T) {
	t.Parallel()

	past := time.Now().Add(-5 * time.Minute)
	old := []model.WorktreeInfo{
		{Path: "/p", Branch: "main", CommitHash: "abc", Dirty: true, ChangedFiles: 3, LastActivityAt: past},
	}
	new := []model.WorktreeInfo{
		{Path: "/p", Branch: "main", CommitHash: "abc", Dirty: true, ChangedFiles: 5},
	}
	before := time.Now()
	reconcileActivity(old, new)

	if new[0].LastActivityAt.Before(before) {
		t.Error("LastActivityAt should be updated on count change")
	}
}

func TestReconcileActivityUpdatesOnNewCommit(t *testing.T) {
	t.Parallel()

	past := time.Now().Add(-5 * time.Minute)
	old := []model.WorktreeInfo{
		{Path: "/p", Branch: "main", CommitHash: "abc", Dirty: false, ChangedFiles: 0, LastActivityAt: past},
	}
	new := []model.WorktreeInfo{
		{Path: "/p", Branch: "main", CommitHash: "def", Dirty: false, ChangedFiles: 0},
	}
	before := time.Now()
	reconcileActivity(old, new)

	if new[0].LastActivityAt.Before(before) {
		t.Error("LastActivityAt should be updated on new commit")
	}
}

func TestReconcileActivityNewWorktree(t *testing.T) {
	t.Parallel()

	past := time.Now().Add(-5 * time.Minute)
	old := []model.WorktreeInfo{
		{Path: "/main", Branch: "main", CommitHash: "abc", LastActivityAt: past},
	}
	new := []model.WorktreeInfo{
		{Path: "/main", Branch: "main", CommitHash: "abc"},
		{Path: "/new", Branch: "feat", CommitHash: "xyz"},
	}
	before := time.Now()
	reconcileActivity(old, new)

	if new[0].LastActivityAt != past {
		t.Errorf("existing worktree LastActivityAt = %v, want %v", new[0].LastActivityAt, past)
	}
	if new[1].LastActivityAt.Before(before) {
		t.Error("new worktree should get current time as LastActivityAt")
	}
}

func TestReconcileActivityFirstLoadLeavesActivityBlank(t *testing.T) {
	t.Parallel()

	old := []model.WorktreeInfo{}
	new := []model.WorktreeInfo{
		{Path: "/main", Branch: "main", CommitHash: "abc"},
		{Path: "/feature", Branch: "feature", CommitHash: "def", Dirty: true, ChangedFiles: 2},
	}
	reconcileActivity(old, new)

	for _, wt := range new {
		if !wt.LastActivityAt.IsZero() {
			t.Fatalf("first load should not initialize activity timer for %s: %v", wt.Path, wt.LastActivityAt)
		}
	}
}

func TestReconcileActivityPreservesStableTimesWhenFreshMetadataMissing(t *testing.T) {
	t.Parallel()

	stablePast := time.Now().Add(-15 * time.Minute)
	changedPast := time.Now().Add(-30 * time.Minute)
	old := []model.WorktreeInfo{
		{Path: "/stable", Branch: "same-name", CommitHash: "aaa1111", Dirty: false, ChangedFiles: 0, LastActivityAt: stablePast},
		{Path: "/changed", Branch: "same-name", CommitHash: "bbb2222", Dirty: false, ChangedFiles: 0, LastActivityAt: changedPast},
	}
	new := []model.WorktreeInfo{
		// Commit metadata can be absent in fresh loader output; that alone is
		// not activity and should not reset every timer.
		{Path: "/stable", Branch: "same-name", Dirty: false, ChangedFiles: 0},
		{Path: "/changed", Branch: "same-name", CommitHash: "ccc3333", Dirty: false, ChangedFiles: 0},
	}
	before := time.Now()
	reconcileActivity(old, new)

	if new[0].LastActivityAt != stablePast {
		t.Errorf("stable LastActivityAt = %v, want %v", new[0].LastActivityAt, stablePast)
	}
	if new[1].LastActivityAt.Before(before) {
		t.Errorf("changed LastActivityAt = %v, want fresh timestamp after %v", new[1].LastActivityAt, before)
	}
}

// --- V3-T18: Worktree Deletion Tests ---

type mockRemover struct {
	removedPath  string
	removedForce bool
	err          error
}

func (r *mockRemover) Remove(_ context.Context, path string, force bool) error {
	r.removedPath = path
	r.removedForce = force
	return r.err
}

func TestDashboardDeleteMainWorktreeBlocked(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState())
	m.width = 80
	m.height = 30
	// Selected index 0 = main worktree.
	m.State.DashboardState.SelectedIdx = 0

	updated, _ := m.Update(keyMsg('d'))
	um := updated.(Model)

	if um.State.DashboardState.ConfirmDelete {
		t.Error("main worktree should not enter confirm state")
	}
	if !um.State.DashboardState.DeleteIsMain {
		t.Error("DeleteIsMain should be true")
	}
	// View should show the protection message.
	view := um.View()
	if !strings.Contains(view, "Cannot delete main worktree") {
		t.Errorf("expected main worktree protection message, got:\n%s", view)
	}
}

func TestDashboardDeleteBareWorktreeBlocked(t *testing.T) {
	t.Parallel()

	state := dashboardState()
	state.DashboardState.Worktrees = append(state.DashboardState.Worktrees,
		model.WorktreeInfo{Path: "/bare", Branch: "", Bare: true})
	state.DashboardState.SelectedIdx = 3 // bare worktree

	m := NewModel(state)
	m.width = 80
	m.height = 30

	updated, _ := m.Update(keyMsg('d'))
	um := updated.(Model)

	if um.State.DashboardState.ConfirmDelete {
		t.Error("bare worktree should not enter confirm state")
	}
	if !um.State.DashboardState.DeleteIsMain {
		t.Error("DeleteIsMain should be true for bare worktree (not deletable)")
	}
}

func TestDashboardDeleteConfirmFlow(t *testing.T) {
	t.Parallel()

	remover := &mockRemover{}
	loader := &mockWorktreeLoader{worktrees: dashboardWorktrees()}
	m := NewModel(dashboardState(), WithWorktreeRemover(remover), WithWorktreeLoader(loader))
	m.width = 80
	m.height = 30
	// Select linked worktree (index 1 = feature branch).
	m.State.DashboardState.SelectedIdx = 1

	// Press d — should enter confirm state.
	updated, _ := m.Update(keyMsg('d'))
	um := updated.(Model)

	if !um.State.DashboardState.ConfirmDelete {
		t.Fatal("should enter confirm state")
	}
	if um.State.DashboardState.DeletePath != "/home/user/project-feat" {
		t.Errorf("DeletePath = %q, want %q", um.State.DashboardState.DeletePath, "/home/user/project-feat")
	}
	if !um.State.DashboardState.DeleteDirty {
		t.Error("DeleteDirty should be true (feature worktree is dirty)")
	}
	// View should show bordered confirmation dialog.
	view := um.View()
	if !strings.Contains(view, "Delete worktree?") {
		t.Errorf("expected delete confirmation dialog, got:\n%s", view)
	}
	if !strings.Contains(view, "DIRTY") {
		t.Errorf("dirty worktree prompt should warn about uncommitted changes, got:\n%s", view)
	}
	if !strings.Contains(view, "┌") {
		t.Error("confirmation dialog should have border")
	}

	// Press y to confirm.
	updated2, cmd := um.Update(keyMsg('y'))
	um2 := updated2.(Model)

	if um2.State.DashboardState.ConfirmDelete {
		t.Error("confirm state should be cleared after y")
	}
	if !um2.State.DashboardState.DeleteInFlight {
		t.Error("DeleteInFlight should be true after confirming deletion")
	}
	// View should show removing indicator in footer.
	view2 := um2.View()
	if !strings.Contains(view2, "Removing") {
		t.Errorf("expected 'Removing' indicator in view during deletion, got:\n%s", view2)
	}
	if cmd == nil {
		t.Fatal("expected async remove command, got nil")
	}

	// Execute the command.
	msg := cmd()
	removedMsg, ok := msg.(WorktreeRemovedMsg)
	if !ok {
		t.Fatalf("expected WorktreeRemovedMsg, got %T", msg)
	}
	if removedMsg.Err != nil {
		t.Fatalf("unexpected error: %v", removedMsg.Err)
	}
	if remover.removedPath != "/home/user/project-feat" {
		t.Errorf("removed path = %q, want %q", remover.removedPath, "/home/user/project-feat")
	}
	if !remover.removedForce {
		t.Error("dirty worktree should use force=true")
	}
}

func TestDashboardDeleteCancelWithEsc(t *testing.T) {
	t.Parallel()

	m := NewModel(dashboardState(), WithWorktreeRemover(&mockRemover{}))
	m.width = 80
	m.height = 30
	m.State.DashboardState.SelectedIdx = 1

	// Enter confirm, then cancel with Esc.
	updated, _ := m.Update(keyMsg('d'))
	um := updated.(Model)
	if !um.State.DashboardState.ConfirmDelete {
		t.Fatal("should be in confirm state")
	}

	updated2, _ := um.Update(tea.KeyMsg{Type: tea.KeyEscape})
	um2 := updated2.(Model)
	if um2.State.DashboardState.ConfirmDelete {
		t.Error("Esc should cancel delete confirmation")
	}
}

func TestDashboardDeleteError(t *testing.T) {
	t.Parallel()

	remover := &mockRemover{err: fmt.Errorf("worktree is locked")}
	m := NewModel(dashboardState(), WithWorktreeRemover(remover))
	m.width = 80
	m.height = 30
	m.State.DashboardState.SelectedIdx = 2 // clean worktree

	// d → y → error.
	updated, _ := m.Update(keyMsg('d'))
	um := updated.(Model)
	updated2, cmd := um.Update(keyMsg('y'))
	um2 := updated2.(Model)

	if cmd == nil {
		t.Fatal("expected command")
	}
	msg := cmd()
	updated3, _ := um2.Update(msg)
	um3 := updated3.(Model)

	if um3.State.DashboardState.DeleteErr == "" {
		t.Error("DeleteErr should be set on removal failure")
	}
	view := um3.View()
	if !strings.Contains(view, "delete failed") {
		t.Errorf("expected delete error in view, got:\n%s", view)
	}
}

func TestDashboardDeleteWithoutRemoverDoesNotStick(t *testing.T) {
	t.Parallel()

	// No WithWorktreeRemover — remover is nil.
	m := NewModel(dashboardState())
	m.width = 80
	m.height = 30
	m.State.DashboardState.SelectedIdx = 1

	// d → y with nil remover.
	updated, _ := m.Update(keyMsg('d'))
	um := updated.(Model)
	updated2, cmd := um.Update(keyMsg('y'))
	um2 := updated2.(Model)

	if um2.State.DashboardState.DeleteInFlight {
		t.Error("DeleteInFlight should be false when remover is nil")
	}
	if cmd != nil {
		t.Error("expected nil command when remover is nil")
	}
}
