// Package ui implements the Bubble Tea TUI for scry.
package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/commit"
	"github.com/alexivison/scry/internal/diff"
	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/review"
	"github.com/alexivison/scry/internal/search"
	"github.com/alexivison/scry/internal/terminal"
	"github.com/alexivison/scry/internal/ui/panes"
	"github.com/alexivison/scry/internal/ui/syntax"
	"github.com/alexivison/scry/internal/ui/theme"
)

// PatchLoader loads a file's unified diff.
type PatchLoader interface {
	LoadPatch(ctx context.Context, cmp model.ResolvedCompare, filePath string, status model.FileStatus, ignoreWhitespace bool) (model.FilePatch, error)
}

type FolderPatchLoader interface {
	LoadFolderPatch(ctx context.Context, cmp model.ResolvedCompare, folder string, files []model.FileSummary, ignoreWhitespace bool) (model.FilePatch, error)
}

// MetadataLoader lists changed files for a compare range.
type MetadataLoader interface {
	ListFiles(ctx context.Context, cmp model.ResolvedCompare) ([]model.FileSummary, error)
}

// PullRequestLoader returns file metadata, an optional PR description update,
// and a patch loader for the same GitHub snapshot. A nil description means the
// supplementary body lookup failed and the current description should be kept.
type PullRequestLoader func(context.Context) (PatchLoader, []model.FileSummary, *string, error)

// CompareReResolver re-resolves the compare specification against current refs.
type CompareReResolver interface {
	Resolve(ctx context.Context, req model.CompareRequest) (model.ResolvedCompare, error)
}

// FileDiscarder restores a file to its committed state (tracked) or removes it
// from disk (untracked). Path is repo-relative.
type FileDiscarder interface {
	Discard(ctx context.Context, path string, untracked bool) error
}

// CommitProvider generates commit messages. The implementation is responsible
// for collecting any diff/file data it needs (e.g. from the git index).
type CommitProvider interface {
	Generate(ctx context.Context) (string, error)
}

// CommitExecutor runs git commit with a message and returns the short SHA.
type CommitExecutor interface {
	Execute(ctx context.Context, message string) (string, error)
}

// Model is the top-level Bubble Tea model for scry.
type Model struct {
	State           model.AppState
	patchLoader     PatchLoader
	metadataLoader  MetadataLoader
	loadPullRequest PullRequestLoader
	pullRequest     string
	pullRequestBody string
	summaryScroll   int
	compareResolver CompareReResolver
	compareRequest  model.CompareRequest
	patchViewport   *panes.PatchViewport
	syntaxCache     *syntax.Cache
	colorProfile    terminal.ColorProfile
	patchErr        string
	patchFallback   string // fallback message for binary/submodule/oversized files
	showHelp        bool
	width           int
	height          int
	quitting        bool
	tooSmall        bool // terminal below minimum dimensions
	sizeErr         string

	pendingKey            rune          // buffered prefix key for multi-key sequences (]/[/g)
	pendingKeySeq         int           // monotonic counter to detect stale timeout cancellations
	searchInput           string        // text being typed in search mode
	searchIndex           *search.Index // built when patch is loaded
	searchNotFound        string        // "Pattern not found: <query>" message
	refreshErr            string        // shown in status bar when metadata reload fails
	fileListScroll        int           // scroll offset for file list in split mode
	filePathFilter        string        // case-insensitive substring filter for changed file paths
	filterEditing         bool
	filterBefore          string
	filterSelectionBefore int
	filterCursorBefore    int

	// Scroll preservation state: saved before refresh, restored if content unchanged.
	savedFilePath     string // path of the file whose scroll was saved
	savedContentHash  string
	savedScrollOffset int
	savedScrollDiff   int
	savedScrollRow    int
	savedSearchQuery  string

	commitProvider CommitProvider     // optional provider for AI commit messages
	commitExecutor CommitExecutor     // optional executor for git commit
	commitCancel   context.CancelFunc // cancels the in-flight commit generation request

	worktreeLoader      WorktreeLoader    // optional loader for worktree dashboard
	drillDownProvider   DrillDownProvider // optional provider for worktree drill-down
	worktreeRemover     WorktreeRemover   // optional remover for worktree deletion
	previewLoader       PreviewLoader     // optional loader for dashboard preview pane
	fileDiscarder       FileDiscarder     // optional discarder for "discard changes" action
	noteState           noteUIState
	noteStoreGeneration int

	spinner spinner.Model // shared spinner for loading states
}

// NewModel creates a Model from bootstrap data. Sets SelectedFile to -1
// when the file list is empty, 0 otherwise.
func NewModel(state model.AppState, opts ...ModelOption) Model {
	if state.CompareBasis == "" {
		if state.Compare.Basis != "" {
			state.CompareBasis = state.Compare.Basis
		} else {
			state.CompareBasis = model.CompareBasisUpstream
		}
	}
	if state.Compare.Basis == "" {
		state.Compare.Basis = state.CompareBasis
	}
	if state.FocusPane == "" {
		state.FocusPane = model.PaneFiles
	}
	if state.Patches == nil {
		state.Patches = make(map[string]model.PatchLoadState)
	}
	if state.FileChangeGen == nil {
		state.FileChangeGen = make(map[string]int)
	}
	if state.FileTreeCollapsed == nil {
		state.FileTreeCollapsed = make(map[string]bool)
	}
	state.ShowLineNumbers = true
	reconcileFileTreeToSelection(&state)
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = lipgloss.NewStyle().Foreground(theme.Accent)
	m := Model{State: state, colorProfile: terminal.ColorBasic, spinner: s}
	for _, opt := range opts {
		opt(&m)
	}
	// Options can come in any order, so only now is it known whether this is a
	// pull request review that has to go without notes. Its note keys are
	// inert, so a setup failure is no status message; c reports it instead.
	if !m.notesEnabled() {
		m.noteState.unavailable, m.noteState.err = m.noteState.err, ""
	}
	if m.hasPullRequestDescription() {
		m.setFileTreeCursor(0)
	}
	if m.syntaxCache == nil {
		m.syntaxCache = syntax.NewCache(m.colorProfile)
	}
	return m
}

// ModelOption configures optional Model dependencies.
type ModelOption func(*Model)

// WithPatchLoader sets the PatchLoader used to load file diffs on Enter.
func WithPatchLoader(pl PatchLoader) ModelOption {
	return func(m *Model) { m.patchLoader = pl }
}

// WithMetadataLoader sets the MetadataLoader used to reload file lists on refresh.
func WithMetadataLoader(ml MetadataLoader) ModelOption {
	return func(m *Model) { m.metadataLoader = ml }
}

func WithPullRequest(label string, load PullRequestLoader) ModelOption {
	return func(m *Model) {
		m.pullRequest = label
		m.loadPullRequest = load
	}
}

// WithPullRequestDescription sets the body shown in the PR summary.
func WithPullRequestDescription(body string) ModelOption {
	return func(m *Model) { m.pullRequestBody = body }
}

// WithCompareResolver sets the resolver used to re-resolve compare refs on refresh.
func WithCompareResolver(cr CompareReResolver, req model.CompareRequest) ModelOption {
	return func(m *Model) {
		m.compareResolver = cr
		m.compareRequest = req
	}
}

// WithColorProfile sets the terminal color capability used for syntax colors.
func WithColorProfile(profile terminal.ColorProfile) ModelOption {
	return func(m *Model) {
		m.colorProfile = profile
		m.syntaxCache = nil
	}
}

// WithCommitProvider sets the CommitProvider used for AI commit message generation.
func WithCommitProvider(cp CommitProvider) ModelOption {
	return func(m *Model) { m.commitProvider = cp }
}

// WithCommitExecutor sets the CommitExecutor used to run git commit.
func WithCommitExecutor(ce CommitExecutor) ModelOption {
	return func(m *Model) { m.commitExecutor = ce }
}

// WithFileDiscarder sets the FileDiscarder used to discard a file's changes.
func WithFileDiscarder(d FileDiscarder) ModelOption {
	return func(m *Model) { m.fileDiscarder = d }
}

// PatchLoadedMsg is sent when an async patch load completes.
type PatchLoadedMsg struct {
	Path  string
	Patch model.FilePatch
	Gen   int
	Err   error
}

// MetadataLoadedMsg is sent when an async metadata reload completes.
type MetadataLoadedMsg struct {
	Compare     *model.ResolvedCompare // non-nil when compare was re-resolved
	Files       []model.FileSummary
	Description *string
	Gen         int
	Err         error
	patchLoader PatchLoader // new snapshot for a pull request refresh
}

// CommitGeneratedMsg is sent when an async commit message generation completes.
type CommitGeneratedMsg struct {
	Message    string
	Err        error
	Generation int // matches CommitState.Generation to detect stale results
}

// CommitExecutedMsg is sent when an async git commit completes.
type CommitExecutedMsg struct {
	SHA        string
	Err        error
	Generation int
}

// CommitEditedMsg is sent when the user finishes editing a commit message in $EDITOR.
type CommitEditedMsg struct {
	Message string
	Err     error
}

// pendingKeyTimeoutMsg fires when the gg chord timer expires.
type pendingKeyTimeoutMsg struct {
	Seq int
}

// FileDiscardedMsg is sent when an async discard operation completes.
type FileDiscardedMsg struct {
	Path string
	Err  error
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spinner.Tick}
	if cmd := m.loadNotes(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if m.State.WorktreeMode && m.worktreeLoader != nil {
		// Fire initial async worktree load so TUI appears instantly.
		if m.State.RefreshInFlight && len(m.State.DashboardState.Worktrees) == 0 {
			loader := m.worktreeLoader
			gen := m.State.DashboardState.RefreshGeneration
			cmds = append(cmds, func() tea.Msg {
				wts, err := loader.LoadWorktrees(context.Background())
				return WorktreeRefreshedMsg{Worktrees: wts, Err: err, Generation: gen}
			})
		}
	}
	// Load initial dashboard preview if in dashboard mode.
	if m.State.FocusPane == model.PaneDashboard {
		if pc := m.maybeLoadPreview(); pc != nil {
			cmds = append(cmds, pc)
		}
	}
	return tea.Batch(cmds...)
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		if m.needsSpinner() {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
		return m, nil
	case pendingKeyTimeoutMsg:
		if msg.Seq == m.pendingKeySeq && m.pendingKey != 0 {
			m.pendingKey = 0
		}
		return m, nil

	case tea.WindowSizeMsg:
		firstUsableSize := m.width == 0 || m.tooSmall
		m.width = msg.Width
		m.height = msg.Height
		if err := terminal.CheckDimensions(msg.Width, msg.Height); err != nil {
			m.tooSmall = true
			m.sizeErr = err.Error()
		} else {
			m.tooSmall = false
			m.sizeErr = ""
		}
		if m.noteState.composer != nil {
			m.noteState.composer.input.SetWidth(max(m.noteComposerWidth(), 20))
		}
		if m.State.WorktreeMode && m.State.FocusPane == model.PaneDashboard && !m.State.DashboardState.DrillDown {
			if cmd := m.maybeLoadPreview(); cmd != nil {
				return m, cmd
			}
		}
		if firstUsableSize && !m.tooSmall && m.prSummarySelected() &&
			(m.State.Layout != model.LayoutSplit || m.widthTierNow() < terminal.WidthCompactSplit) {
			m.State.FocusPane = model.PanePatch
		}
		if firstUsableSize && !m.tooSmall && len(m.State.Patches) == 0 &&
			m.State.FocusPane != model.PaneDashboard && m.State.FocusPane != model.PaneCommit && m.State.SelectedFile >= 0 {
			return m.loadSelectedPatch()
		}
		return m, nil

	case PatchLoadedMsg:
		return m.handlePatchLoaded(msg)

	case MetadataLoadedMsg:
		return m.handleMetadataLoaded(msg)

	case CommitGeneratedMsg:
		return m.handleCommitGenerated(msg)

	case CommitExecutedMsg:
		return m.handleCommitExecuted(msg)

	case CommitEditedMsg:
		return m.handleCommitEdited(msg)

	case editorClosedMsg:
		if msg.err != nil {
			m.refreshErr = fmt.Sprintf("nvim failed: %v", msg.err)
		}
		return m, nil

	case noteEditorClosedMsg:
		return m.handleNoteEditorClosed(msg)

	case WorktreeRefreshedMsg:
		return m.handleWorktreeRefreshed(msg)

	case DrillDownLoadedMsg:
		return m.handleDrillDownLoaded(msg)

	case PreviewLoadedMsg:
		return m.handlePreviewLoaded(msg)

	case WorktreeRemovedMsg:
		return m.handleWorktreeRemoved(msg)

	case FileDiscardedMsg:
		return m.handleFileDiscarded(msg)

	case notesLoadedMsg:
		return m.handleNotesLoaded(msg)

	case noteMutationMsg:
		return m.handleNoteMutation(msg)

	case tea.KeyMsg:
		if m.tooSmall {
			if msg.String() == "q" {
				m.quitting = true
				return m, tea.Quit
			}
			return m, nil
		}
		if m.noteState.composer != nil {
			return m.updateNoteComposer(msg)
		}
		if m.noteState.confirmDelete {
			return m.updateNoteDeleteConfirm(msg)
		}
		if m.filterEditing {
			return m.updateFilePathFilter(msg)
		}
		// Discard confirmation modal consumes y/n/Esc before any other handler.
		if m.State.ConfirmDiscard {
			return m.updateDiscardConfirm(msg)
		}
		// Clear transient status messages on any key press.
		m.State.DiscardErr = ""
		// In a pull request review the status bar carries the pull request and
		// the refresh state, so a note message (advice such as "No notes", or
		// the reason notes are unavailable) lasts until the next key press
		// instead of covering them. That key press also clears a background
		// "notes refresh failed", while a failed save stays up for as long as its
		// composer is open, as composer keys return before this point. A worktree
		// review keeps its note messages until a note action replaces them.
		if m.pullRequest != "" {
			m.noteState.err = ""
		}
		// Clear pending multi-key buffer on global keys to prevent stale
		// ] / [ / g from stealing a later keystroke.
		switch msg.String() {
		case "]", "[", "c", "g":
			// These participate in multi-key sequences — don't clear.
		default:
			m.pendingKey = 0
		}
		// r triggers refresh from any pane (except help/search/commit).
		if msg.String() == "r" && !m.showHelp && m.State.FocusPane != model.PaneSearch && m.State.FocusPane != model.PaneCommit {
			if m.State.WorktreeMode {
				if m.State.DashboardState.DrillDown {
					// In drill-down, re-load the current worktree's diff.
					ds := m.State.DashboardState
					if ds.SelectedIdx >= 0 && ds.SelectedIdx < len(ds.Worktrees) {
						return m.startDrillDown(ds.Worktrees[ds.SelectedIdx])
					}
				}
				// Top-level dashboard: trigger manual refresh (blocked during modal).
				if !m.State.RefreshInFlight && !m.State.DashboardState.ConfirmDelete {
					return m.refreshDashboard()
				}
				return m, nil
			}
			return m.startRefresh()
		}
		// W toggles whitespace ignore from any pane (except help/search/commit).
		if msg.String() == "W" && m.pullRequest == "" && !m.showHelp && m.State.FocusPane != model.PaneSearch && m.State.FocusPane != model.PaneCommit {
			return m.toggleWhitespace()
		}
		if msg.String() == "L" && !m.showHelp && m.State.FocusPane != model.PaneSearch && m.State.FocusPane != model.PaneCommit {
			m.toggleLineNumbers()
			return m, nil
		}
		// b cycles the compare basis from any diff/dashboard pane (except help/search/commit).
		if msg.String() == "b" && m.pullRequest == "" && !m.showHelp && m.State.FocusPane != model.PaneSearch && m.State.FocusPane != model.PaneCommit {
			return m.toggleCompareBasis()
		}
		if msg.String() == "s" && !m.showHelp &&
			m.State.FocusPane != model.PaneSearch &&
			m.State.FocusPane != model.PaneCommit &&
			m.State.FocusPane != model.PaneDashboard {
			m.togglePatchDiffMode()
			return m, nil
		}
		if msg.String() == "f" && !m.showHelp &&
			m.State.FocusPane != model.PaneSearch &&
			m.State.FocusPane != model.PaneCommit &&
			m.State.FocusPane != model.PaneDashboard {
			return m.startFilePathFilter()
		}
		if msg.String() == "o" && m.pullRequest == "" && !m.showHelp &&
			m.State.FocusPane != model.PaneSearch &&
			m.State.FocusPane != model.PaneCommit &&
			m.State.FocusPane != model.PaneDashboard {
			return m.openInNeovim()
		}
		if msg.String() == "X" && !m.showHelp &&
			m.State.FocusPane != model.PaneSearch &&
			m.State.FocusPane != model.PaneCommit &&
			m.State.FocusPane != model.PaneDashboard {
			return m.startDiscardConfirm()
		}
		// Tab toggles layout (except during help/search/commit).
		if msg.Type == tea.KeyTab && !m.showHelp && m.State.FocusPane != model.PaneSearch && m.State.FocusPane != model.PaneCommit {
			return m.toggleLayout()
		}
		if m.showHelp {
			return m.updateHelp(msg)
		}
		// Without notes the note keys are inert, except that c says why.
		noteKeys := m.notesEnabled() || (msg.String() == "c" && m.noteState.unavailable != "")
		if noteKeys && m.State.FocusPane != model.PaneSearch && m.State.FocusPane != model.PaneCommit && m.State.FocusPane != model.PaneDashboard {
			switch msg.String() {
			case "}":
				return m.moveNoteSelection(1)
			case "{":
				return m.moveNoteSelection(-1)
			case "c":
				// The pull request summary opens with file-list focus, where c
				// would otherwise do nothing; say why it can't add a note.
				if (m.State.FocusPane == model.PanePatch || m.prSummarySelected()) && m.pendingKey == 0 {
					return m.startNoteComposer("")
				}
			case "e":
				return m.editSelectedNote()
			case "R":
				return m.resolveSelectedNote()
			case "d":
				return m.startNoteDeleteConfirm()
			}
		}
		if m.State.FocusPane == model.PaneSearch {
			return m.updateSearch(msg)
		}
		if m.State.FocusPane == model.PaneCommit {
			return m.updateCommit(msg)
		}
		if m.State.FocusPane == model.PaneDashboard {
			return m.updateDashboard(msg)
		}
		if m.State.FocusPane == model.PanePatch {
			return m.updatePatch(msg)
		}
		// In worktree drill-down, h/Esc returns to dashboard.
		if m.State.WorktreeMode && m.State.DashboardState.DrillDown {
			return m.updateDrillDown(msg)
		}
		return m.updateFiles(msg)
	}
	if m.noteState.composer != nil {
		var cmd tea.Cmd
		m.noteState.composer.input, cmd = m.noteState.composer.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m Model) updateFiles(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.syncFileTreeCursorFromSelectedFile()
	switch msg.String() {
	case "g", "G", "j", "down", "k", "up", "ctrl+d", "ctrl+u", "ctrl+f", "ctrl+b", "h", "left", "l", "right", "enter", "t", "n", "p", "/":
		m.noteState.selectedID = ""
	}

	// Handle pending multi-key sequences (]c, [c, gg).
	if m.pendingKey != 0 {
		pending := m.pendingKey
		m.pendingKey = 0
		switch {
		case pending == 'g' && msg.String() == "g":
			m.setFileTreeCursor(0)
			m.syncFileListScroll()
			if m.State.Layout == model.LayoutSplit && m.State.SelectedFile >= 0 {
				return m.selectFile()
			}
			return m, nil
		case (pending == ']' || pending == '[') && msg.String() == "c":
			return m.jumpChangedFile(pending == ']')
		}
		// Not a recognized sequence — discard pending and fall through.
	}

	switch msg.String() {
	case "]", "[":
		if len(msg.Runes) > 0 {
			m.pendingKey = msg.Runes[0]
			m.pendingKeySeq++
		}
		return m, m.pendingKeyTimeout()
	case "g":
		m.pendingKey = 'g'
		m.pendingKeySeq++
		return m, m.pendingKeyTimeout()
	case "G":
		rows := m.fileTreeRows()
		if len(rows) > 0 {
			m.setFileTreeCursor(len(rows) - 1)
			m.syncFileListScroll()
			if m.State.Layout == model.LayoutSplit && m.State.SelectedFile >= 0 {
				return m.selectFile()
			}
		}
	case "j", "down":
		return m.moveFileTreeCursor(1)
	case "k", "up":
		return m.moveFileTreeCursor(-1)
	case "ctrl+d":
		return m.fileListHalfPageDown()
	case "ctrl+u":
		return m.fileListHalfPageUp()
	case "ctrl+f":
		return m.fileListPageDown()
	case "ctrl+b":
		return m.fileListPageUp()
	case "h", "left":
		return m, nil
	case "l", "right":
		return m.activateFileTreeRow()
	case "enter":
		return m.activateFileTreeRow()
	case "t":
		return m.cycleFileFilter()
	case "/":
		if m.State.Layout == model.LayoutSplit && m.patchViewport != nil && m.searchIndex != nil {
			m.State.FocusPane = model.PaneSearch
			m.searchInput = ""
			m.searchNotFound = ""
		}
	case "n":
		if m.State.Layout == model.LayoutSplit && m.patchViewport != nil {
			m.patchViewport.NextHunk()
		}
	case "p":
		if m.State.Layout == model.LayoutSplit && m.patchViewport != nil {
			m.patchViewport.PrevHunk()
		}
	case "c":
		if m.State.CommitEnabled && m.commitProvider != nil {
			return m.startCommitGeneration()
		}
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "?":
		m.showHelp = true
	}
	return m, nil
}

// needsSpinner reports whether any loading state requires spinner animation.
func (m Model) needsSpinner() bool {
	if m.noteState.loading || m.noteState.mutating {
		return true
	}
	if m.State.CommitState.InFlight || m.State.CommitState.Executing {
		return true
	}
	if m.State.RefreshInFlight {
		return true
	}
	if m.State.DiscardInFlight {
		return true
	}
	if m.State.SelectedFile >= 0 && m.State.SelectedFile < len(m.State.Files) {
		path := m.State.Files[m.State.SelectedFile].Path
		if ps, ok := m.State.Patches[path]; ok && ps.Status == model.LoadLoading {
			return true
		}
	}
	return false
}

// pendingKeyTimeout returns a Cmd that fires a timeout message after 500ms.
func (m Model) pendingKeyTimeout() tea.Cmd {
	seq := m.pendingKeySeq
	return func() tea.Msg {
		time.Sleep(500 * time.Millisecond)
		return pendingKeyTimeoutMsg{Seq: seq}
	}
}

func reconcileFileTreeToSelection(state *model.AppState) {
	if state.FileTreeCollapsed == nil {
		state.FileTreeCollapsed = make(map[string]bool)
	}
	if len(state.Files) == 0 {
		state.SelectedFile = -1
		state.FileTreeCursor = 0
		return
	}
	if state.SelectedFile >= len(state.Files) {
		state.SelectedFile = len(state.Files) - 1
	}
	opts := panes.FileListOpts{Filter: state.FileFilter, Cursor: state.FileTreeCursor}
	if state.SelectedFile >= 0 {
		opts.Cursor, _ = panes.FileListCursorForFile(state.Files, opts, state.SelectedFile)
	}
	proj := panes.ProjectFileList(state.Files, opts)
	state.FileTreeCursor = proj.Cursor
	state.SelectedFile = proj.SelectedFile
}

func (m *Model) reconcileFileListToSelection() {
	if len(m.State.Files) == 0 {
		m.State.SelectedFile = -1
		m.State.FileTreeCursor = 0
		return
	}
	if cursor, ok := panes.FileListCursorForFile(m.State.Files, m.fileListOpts(), m.State.SelectedFile); ok {
		m.State.FileTreeCursor = cursor
	} else if m.State.SelectedFile >= 0 {
		m.State.FileTreeCursor = 0
	}
	proj := m.fileTreeProjection()
	m.State.FileTreeCursor = proj.Cursor
	m.State.SelectedFile = proj.SelectedFile
}

func (m Model) fileTreeProjection() panes.FileTreeProjection {
	return panes.ProjectFileList(m.State.Files, m.fileListOpts())
}

func (m Model) fileTreeRows() []panes.FileTreeRow {
	return m.fileTreeProjection().Rows
}

func (m Model) currentFileTreeRow() (panes.FileTreeRow, bool) {
	proj := m.fileTreeProjection()
	if len(proj.Rows) == 0 || proj.Cursor < 0 || proj.Cursor >= len(proj.Rows) {
		return panes.FileTreeRow{}, false
	}
	return proj.Rows[proj.Cursor], true
}

func (m Model) selectedPatchPath() (string, bool) {
	row, ok := m.currentFileTreeRow()
	if !ok {
		return "", false
	}
	switch row.Kind {
	case panes.FileTreeRowFile:
		if row.FileIndex < 0 || row.FileIndex >= len(m.State.Files) {
			return "", false
		}
		return m.State.Files[row.FileIndex].Path, true
	case panes.FileTreeRowDir:
		return row.Path, true
	default:
		return "", false
	}
}

func (m Model) selectedPatchSummary() (model.FileSummary, bool) {
	row, ok := m.currentFileTreeRow()
	if !ok {
		return model.FileSummary{}, false
	}
	if row.Kind == panes.FileTreeRowFile && row.FileIndex >= 0 && row.FileIndex < len(m.State.Files) {
		return m.State.Files[row.FileIndex], true
	}
	if row.Kind != panes.FileTreeRowDir {
		return model.FileSummary{}, false
	}

	summary := model.FileSummary{Path: row.Path}
	for _, file := range m.State.Files {
		if strings.HasPrefix(file.Path, row.Path+"/") {
			summary.Additions += file.Additions
			summary.Deletions += file.Deletions
		}
	}
	return summary, true
}

func (m Model) folderFiles(folder string) []model.FileSummary {
	var files []model.FileSummary
	for _, file := range m.State.Files {
		if strings.HasPrefix(file.Path, folder+"/") {
			files = append(files, file)
		}
	}
	return files
}

func (m *Model) setFileTreeCursor(cursor int) {
	m.State.FileTreeCursor = cursor
	proj := m.fileTreeProjection()
	m.State.FileTreeCursor = proj.Cursor
	m.State.SelectedFile = proj.SelectedFile
	if len(proj.Rows) > 0 && proj.Rows[proj.Cursor].Kind == panes.FileTreeRowNotes {
		m.noteState.listScroll = 0
	}
	if proj.SelectedFile < 0 {
		m.clearPatchView()
	} else {
		m.summaryScroll = 0
	}
}

func (m *Model) syncFileTreeCursorFromSelectedFile() {
	if m.State.SelectedFile < 0 || m.State.SelectedFile >= len(m.State.Files) {
		return
	}
	if row, ok := m.currentFileTreeRow(); ok && row.Kind == panes.FileTreeRowFile && row.FileIndex == m.State.SelectedFile {
		return
	}
	if cursor, ok := panes.FileListCursorForFile(m.State.Files, m.fileListOpts(), m.State.SelectedFile); ok {
		m.State.FileTreeCursor = cursor
	}
}

func (m *Model) setFileTreeCursorByPath(path string, fallback int) {
	cursor := fallback
	if path != "" {
		for i, row := range m.fileTreeRows() {
			if row.Path == path {
				cursor = i
				break
			}
		}
	}
	m.setFileTreeCursor(cursor)
}

func (m *Model) clearPatchView() {
	m.patchViewport = nil
	m.patchErr = ""
	m.patchFallback = ""
	m.searchIndex = nil
	m.State.SearchQuery = ""
	m.searchNotFound = ""
}

func (m Model) moveFileTreeCursor(delta int) (tea.Model, tea.Cmd) {
	proj := m.fileTreeProjection()
	if len(proj.Rows) == 0 {
		m.setFileTreeCursor(0)
		return m, nil
	}
	cursor := proj.Cursor + delta
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(proj.Rows) {
		cursor = len(proj.Rows) - 1
	}
	m.setFileTreeCursor(cursor)
	m.syncFileListScroll()
	return m.loadSelectedPatch()
}

func (m Model) activateFileTreeRow() (tea.Model, tea.Cmd) {
	if _, ok := m.currentFileTreeRow(); !ok {
		return m, nil
	}
	m.State.FocusPane = model.PanePatch
	return m.selectFile()
}

func (m Model) expandFileTreeRow() (tea.Model, tea.Cmd) {
	row, ok := m.currentFileTreeRow()
	if !ok || row.Kind != panes.FileTreeRowDir {
		return m.activateFileTreeRow()
	}
	delete(m.State.FileTreeCollapsed, row.Path)
	m.setFileTreeCursorByPath(row.Path, m.State.FileTreeCursor)
	m.syncFileListScroll()
	return m.loadSelectedPatch()
}

func (m Model) collapseFileTreeRow() (tea.Model, tea.Cmd) {
	row, ok := m.currentFileTreeRow()
	if !ok {
		return m, nil
	}
	switch row.Kind {
	case panes.FileTreeRowDir:
		if m.State.FileTreeCollapsed == nil {
			m.State.FileTreeCollapsed = make(map[string]bool)
		}
		m.State.FileTreeCollapsed[row.Path] = true
		m.setFileTreeCursorByPath(row.Path, m.State.FileTreeCursor)
	case panes.FileTreeRowFile:
		parent := parentDir(row.Path)
		if parent == "" {
			return m, nil
		}
		if m.State.FileTreeCollapsed == nil {
			m.State.FileTreeCollapsed = make(map[string]bool)
		}
		m.State.FileTreeCollapsed[parent] = true
		m.setFileTreeCursorByPath(parent, m.State.FileTreeCursor)
	}
	m.syncFileListScroll()
	return m.loadSelectedPatch()
}

func (m Model) cycleFileFilter() (tea.Model, tea.Cmd) {
	prevPath := ""
	prevCursor := m.State.FileTreeCursor
	if row, ok := m.currentFileTreeRow(); ok {
		prevPath = row.Path
	}

	m.State.FileFilter = m.State.FileFilter.Next()
	m.setFileTreeCursorByPath(prevPath, prevCursor)
	m.syncFileListScroll()
	return m.loadSelectedPatch()
}

func parentDir(path string) string {
	idx := strings.LastIndex(path, "/")
	if idx < 0 {
		return ""
	}
	return path[:idx]
}

// fileListInnerHeight returns the visible row count for the file list pane.
func (m Model) fileListInnerHeight() int {
	outerH := m.height - 1 // status bar
	_, h := panes.UnboxedSectionDimensions(m.width, outerH)
	return h
}

// fileListHalfPageDown moves selection half a page down in the file list.
func (m Model) fileListHalfPageDown() (tea.Model, tea.Cmd) {
	half := m.fileListInnerHeight() / 2
	if half < 1 {
		half = 1
	}
	return m.moveFileTreeCursor(half)
}

// fileListHalfPageUp moves selection half a page up in the file list.
func (m Model) fileListHalfPageUp() (tea.Model, tea.Cmd) {
	half := m.fileListInnerHeight() / 2
	if half < 1 {
		half = 1
	}
	return m.moveFileTreeCursor(-half)
}

// fileListPageDown moves selection one full page down in the file list.
func (m Model) fileListPageDown() (tea.Model, tea.Cmd) {
	page := m.fileListInnerHeight()
	if page < 1 {
		page = 1
	}
	return m.moveFileTreeCursor(page)
}

// fileListPageUp moves selection one full page up in the file list.
func (m Model) fileListPageUp() (tea.Model, tea.Cmd) {
	page := m.fileListInnerHeight()
	if page < 1 {
		page = 1
	}
	return m.moveFileTreeCursor(-page)
}

// jumpChangedFile navigates to the next (forward=true) or previous hot/warm file.
func (m Model) jumpChangedFile(forward bool) (tea.Model, tea.Cmd) {
	visibleFiles := make([]int, 0, len(m.State.Files))
	currentPosition := -1
	for _, row := range m.fileTreeProjection().Rows {
		if row.Kind != panes.FileTreeRowFile || row.FileIndex < 0 || row.FileIndex >= len(m.State.Files) {
			continue
		}
		if row.FileIndex == m.State.SelectedFile {
			currentPosition = len(visibleFiles)
		}
		visibleFiles = append(visibleFiles, row.FileIndex)
	}
	if len(visibleFiles) == 0 {
		return m, nil
	}

	target := -1
	for step := 1; step <= len(visibleFiles); step++ {
		position := 0
		if currentPosition < 0 {
			if forward {
				position = step - 1
			} else {
				position = len(visibleFiles) - step
			}
		} else if forward {
			position = (currentPosition + step) % len(visibleFiles)
		} else {
			position = (currentPosition - step + len(visibleFiles)) % len(visibleFiles)
		}
		idx := visibleFiles[position]
		changeGen, changed := m.State.FileChangeGen[m.State.Files[idx].Path]
		if changed && review.ComputeFreshness(changeGen, m.State.CacheGeneration) >= review.FreshnessWarm {
			target = idx
			break
		}
	}
	if target < 0 {
		return m, nil
	}
	cursor, ok := panes.FileListCursorForFile(m.State.Files, m.fileListOpts(), target)
	if !ok {
		return m, nil
	}
	m.setFileTreeCursor(cursor)
	m.syncFileListScroll()
	if m.State.Layout == model.LayoutSplit || m.State.FocusPane == model.PanePatch {
		return m.selectFile()
	}
	return m, nil
}

// cancelCommit cancels any in-flight commit generation request.
func (m *Model) cancelCommit() {
	if m.commitCancel != nil {
		m.commitCancel()
		m.commitCancel = nil
	}
}

// startCommitGeneration transitions to the commit pane and fires an async generation.
func (m Model) startCommitGeneration() (tea.Model, tea.Cmd) {
	m.cancelCommit()
	m.State.FocusPane = model.PaneCommit
	gen := m.State.CommitState.Generation + 1
	m.State.CommitState = model.CommitState{InFlight: true, Generation: gen}
	genCmd, cancel := m.buildCommitCmd(gen)
	m.commitCancel = cancel
	return m, tea.Batch(genCmd, m.spinner.Tick)
}

// handleCommitGenerated processes the result of an async commit generation.
func (m Model) handleCommitGenerated(msg CommitGeneratedMsg) (tea.Model, tea.Cmd) {
	if msg.Generation != m.State.CommitState.Generation {
		return m, nil // stale result from a cancelled/superseded generation
	}
	m.State.CommitState.InFlight = false
	if msg.Err != nil {
		m.State.CommitState.Err = msg.Err
		m.State.CommitState.GeneratedMessage = ""
		return m, nil
	}
	m.State.CommitState.GeneratedMessage = msg.Message
	m.State.CommitState.Err = nil

	// Auto-commit: skip confirmation and execute immediately.
	if m.State.CommitAuto && m.commitExecutor != nil {
		return m.startCommitExecution()
	}
	return m, nil
}

// handleCommitExecuted processes the result of an async git commit.
func (m Model) handleCommitExecuted(msg CommitExecutedMsg) (tea.Model, tea.Cmd) {
	if msg.Generation != m.State.CommitState.Generation {
		return m, nil
	}
	m.State.CommitState.Executing = false
	if msg.Err != nil {
		m.State.CommitState.CommitErr = msg.Err
		return m, nil
	}
	m.State.CommitState.CommitSHA = msg.SHA

	// Reuse the shared refresh orchestrator to clear stale diff state.
	return m.startRefresh()
}

// handleCommitEdited processes the result of an editor session.
func (m Model) handleCommitEdited(msg CommitEditedMsg) (tea.Model, tea.Cmd) {
	if msg.Err != nil {
		m.State.CommitState.Err = msg.Err
		m.State.CommitState.GeneratedMessage = "" // prevent committing stale pre-edit text
		return m, nil
	}
	m.State.CommitState.GeneratedMessage = msg.Message
	return m, nil
}

// updateCommit handles key events in the commit pane.
func (m Model) updateCommit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Block most actions while commit is executing (irreversible side effect).
	if m.State.CommitState.Executing {
		if msg.String() == "q" {
			m.quitting = true
			return m, tea.Quit
		}
		return m, nil
	}

	switch msg.String() {
	case "enter":
		if m.State.CommitState.GeneratedMessage != "" && m.State.CommitState.CommitSHA == "" && m.commitExecutor != nil {
			return m.startCommitExecution()
		}
	case "e":
		if m.State.CommitState.GeneratedMessage != "" && m.State.CommitState.CommitSHA == "" {
			return m.startEditor()
		}
	case "esc":
		m.cancelCommit()
		m.State.FocusPane = model.PaneFiles
		// Bump generation to invalidate any in-flight goroutine from the cancelled run.
		m.State.CommitState = model.CommitState{Generation: m.State.CommitState.Generation + 1}
	case "r":
		if m.commitProvider != nil && m.State.CommitState.CommitSHA == "" {
			m.cancelCommit()
			gen := m.State.CommitState.Generation + 1
			m.State.CommitState = model.CommitState{InFlight: true, Generation: gen}
			regenCmd, cancel := m.buildCommitCmd(gen)
			m.commitCancel = cancel
			return m, tea.Batch(regenCmd, m.spinner.Tick)
		}
	case "q":
		m.cancelCommit()
		m.quitting = true
		return m, tea.Quit
	}
	return m, nil
}

// startCommitExecution begins async commit execution.
func (m Model) startCommitExecution() (tea.Model, tea.Cmd) {
	gen := m.State.CommitState.Generation
	m.State.CommitState.Executing = true
	m.State.CommitState.CommitErr = nil
	m.State.CommitState.CommitSHA = ""

	executor := m.commitExecutor
	message := m.State.CommitState.GeneratedMessage

	execCmd := func() tea.Msg {
		sha, err := executor.Execute(context.Background(), message)
		return CommitExecutedMsg{SHA: sha, Err: err, Generation: gen}
	}
	return m, tea.Batch(execCmd, m.spinner.Tick)
}

// startEditor opens $EDITOR with the commit message for user editing.
func (m Model) startEditor() (tea.Model, tea.Cmd) {
	message := m.State.CommitState.GeneratedMessage
	cmd, tmpPath, err := commit.PrepareEditorCmd(message)
	if err != nil {
		m.State.CommitState.Err = err
		return m, nil
	}

	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			os.Remove(tmpPath)
			return CommitEditedMsg{Err: err}
		}
		edited, readErr := commit.ReadEditedMessage(tmpPath)
		os.Remove(tmpPath)
		return CommitEditedMsg{Message: edited, Err: readErr}
	})
}

// buildCommitCmd creates an async Cmd with a cancellable context and returns
// both the command and the cancel func for the caller to store on the model.
func (m Model) buildCommitCmd(gen int) (tea.Cmd, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	provider := m.commitProvider
	cmd := func() tea.Msg {
		msg, err := provider.Generate(ctx)
		return CommitGeneratedMsg{Message: msg, Err: err, Generation: gen}
	}
	return cmd, cancel
}

// selectFile checks the cache and either uses a cached result or fires an async load.
func (m Model) selectFile() (tea.Model, tea.Cmd) {
	row, ok := m.currentFileTreeRow()
	if !ok {
		return m, nil
	}
	if row.Kind == panes.FileTreeRowDir {
		return m.selectFolder(row)
	}
	if row.FileIndex < 0 || row.FileIndex >= len(m.State.Files) {
		return m, nil
	}

	file := m.State.Files[row.FileIndex]
	path := file.Path
	if ps, hit := review.CacheLookup(m.State, path); hit {
		m.applyPatchResult(ps)
		return m, nil
	}
	if m.patchLoader == nil {
		return m, nil
	}

	review.MarkLoading(&m.State, path)
	m.patchViewport = nil
	m.patchErr = ""
	m.patchFallback = ""

	gen := m.State.CacheGeneration
	cmp := m.State.Compare
	ignoreWS := m.State.IgnoreWhitespace
	loader := m.patchLoader
	loadCmd := func() tea.Msg {
		fp, err := loader.LoadPatch(context.Background(), cmp, path, file.Status, ignoreWS)
		return PatchLoadedMsg{Path: path, Patch: fp, Gen: gen, Err: err}
	}
	return m, tea.Batch(loadCmd, m.spinner.Tick)
}

func (m Model) selectFolder(row panes.FileTreeRow) (tea.Model, tea.Cmd) {
	if ps, hit := review.CacheLookup(m.State, row.Path); hit {
		m.applyPatchResult(ps)
		return m, nil
	}
	loader, ok := m.patchLoader.(FolderPatchLoader)
	if !ok {
		return m, nil
	}

	files := m.folderFiles(row.Path)
	review.MarkLoading(&m.State, row.Path)
	m.patchViewport = nil
	m.patchErr = ""
	m.patchFallback = ""

	gen := m.State.CacheGeneration
	cmp := m.State.Compare
	ignoreWS := m.State.IgnoreWhitespace
	loadCmd := func() tea.Msg {
		fp, err := loader.LoadFolderPatch(context.Background(), cmp, row.Path, files, ignoreWS)
		return PatchLoadedMsg{Path: row.Path, Patch: fp, Gen: gen, Err: err}
	}
	return m, tea.Batch(loadCmd, m.spinner.Tick)
}

func (m Model) handlePatchLoaded(msg PatchLoadedMsg) (tea.Model, tea.Cmd) {
	if review.IsStaleGeneration(msg.Gen, m.State.CacheGeneration) {
		return m, nil
	}

	var patch *model.FilePatch
	if msg.Err == nil {
		patch = &msg.Patch
	}
	review.CacheStore(&m.State, msg.Path, patch, msg.Err)

	// Only update viewport if this message is for the currently selected file or folder.
	if selected, ok := m.selectedPatchPath(); ok {
		if selected == msg.Path {
			ps := m.State.Patches[msg.Path]
			m.applyPatchResult(ps)
			// Restore scroll if same file and content hash matches pre-refresh snapshot.
			if m.savedFilePath == msg.Path && m.savedContentHash != "" &&
				ps.ContentHash == m.savedContentHash && m.patchViewport != nil {
				m.restoreSavedPatchScroll()
				m.State.SearchQuery = m.savedSearchQuery
			} else {
				// Content changed or file changed — clear search state.
				m.State.SearchQuery = ""
			}
			// Always clear saved state after use (or mismatch) to prevent bleed.
			m.savedFilePath = ""
			m.savedContentHash = ""
			m.savedScrollDiff = -1
			m.savedScrollRow = 0
			m.savedSearchQuery = ""
			m.syncSelectedNoteViewport()
		}
	}

	return m, nil
}

// startRefresh uses the shared refresh orchestrator to bump generation,
// optionally re-resolve the compare, and fire an async metadata reload.
// Patch cache is selectively invalidated when metadata arrives (not blanket-cleared).
func (m Model) startRefresh() (tea.Model, tea.Cmd) {
	if load := m.loadPullRequest; load != nil {
		if m.State.RefreshInFlight {
			return m, nil
		}
		m.State.RefreshInFlight = true
		m.refreshErr = ""
		gen := m.State.CacheGeneration
		return m, tea.Batch(func() tea.Msg {
			patches, files, description, err := load(context.Background())
			return MetadataLoadedMsg{Files: files, Description: description, Gen: gen, Err: err, patchLoader: patches}
		}, m.spinner.Tick)
	}

	review.PrepareRefresh(&m.State)
	m.refreshErr = ""
	noteCmd := m.startNoteLoad()

	if m.metadataLoader == nil {
		m.State.RefreshInFlight = false
		return m, noteCmd
	}

	gen := m.State.CacheGeneration
	cmp := m.State.Compare
	loader := m.metadataLoader
	resolver := m.compareResolver
	req := m.compareRequest

	cmd := func() tea.Msg {
		ctx := context.Background()

		// Re-resolve compare if a resolver is configured.
		var resolvedCmp *model.ResolvedCompare
		if resolver != nil {
			newCmp, err := resolver.Resolve(ctx, req)
			if err != nil {
				return MetadataLoadedMsg{Gen: gen, Err: err}
			}
			resolvedCmp = &newCmp
			cmp = newCmp
		}

		files, err := loader.ListFiles(ctx, cmp)
		return MetadataLoadedMsg{Compare: resolvedCmp, Files: files, Gen: gen, Err: err}
	}
	return m, tea.Batch(cmd, noteCmd, m.spinner.Tick)
}

// toggleWhitespace flips IgnoreWhitespace, resets the patch cache, and reloads
// the selected file's patch. Unlike startRefresh, it does NOT reload metadata.
func (m Model) toggleWhitespace() (tea.Model, tea.Cmd) {
	m.State.IgnoreWhitespace = !m.State.IgnoreWhitespace
	review.BumpGeneration(&m.State)
	review.ClearPatches(&m.State)
	m.patchViewport = nil
	m.patchErr = ""
	m.refreshErr = ""
	m.searchIndex = nil
	m.searchNotFound = ""

	return m.selectFile()
}

func (m *Model) toggleLineNumbers() {
	m.State.ShowLineNumbers = !m.State.ShowLineNumbers
	if m.patchViewport != nil {
		m.patchViewport.SetGutterVisible(m.State.ShowLineNumbers && m.width >= 60)
	}
}

func (m Model) toggleCompareBasis() (tea.Model, tea.Cmd) {
	m.State.CompareBasis = m.State.CompareBasis.Next()
	m.State.Compare.Basis = m.State.CompareBasis
	m.compareRequest.Basis = m.State.CompareBasis
	m.refreshErr = ""

	if m.State.WorktreeMode {
		if m.State.DashboardState.DrillDown {
			ds := m.State.DashboardState
			if ds.SelectedIdx >= 0 && ds.SelectedIdx < len(ds.Worktrees) {
				return m.startDrillDown(ds.Worktrees[ds.SelectedIdx])
			}
			return m, nil
		}

		m.State.DashboardState.PreviewFiles = nil
		m.State.DashboardState.PreviewSnap = ""
		m.State.DashboardState.PreviewErr = ""
		if cmd := m.maybeLoadPreview(); cmd != nil {
			return m, cmd
		}
		return m, nil
	}

	return m.startRefresh()
}

func (m Model) handleMetadataLoaded(msg MetadataLoadedMsg) (tea.Model, tea.Cmd) {
	if review.IsStaleGeneration(msg.Gen, m.State.CacheGeneration) {
		return m, nil
	}
	if msg.Err != nil {
		m.State.RefreshInFlight = false
		m.refreshErr = fmt.Sprintf("refresh failed: %v", msg.Err)
		return m, nil
	}
	m.refreshErr = ""
	wasViewingSummary := m.prSummarySelected()
	if msg.Description != nil && m.pullRequestBody != *msg.Description {
		m.pullRequestBody = *msg.Description
		m.summaryScroll = 0
	}

	// Apply re-resolved compare if present.
	if msg.Compare != nil {
		m.State.Compare = *msg.Compare
		m.State.CompareBasis = msg.Compare.Basis
	}

	// Save scroll state for the selected file before invalidation.
	m.savedFilePath = ""
	m.savedContentHash = ""
	m.savedScrollOffset = 0
	m.savedScrollDiff = -1
	m.savedScrollRow = 0
	m.savedSearchQuery = ""
	if m.State.SelectedFile >= 0 && m.State.SelectedFile < len(m.State.Files) {
		path := m.State.Files[m.State.SelectedFile].Path
		m.savedFilePath = path
		if ps, ok := m.State.Patches[path]; ok && ps.ContentHash != "" {
			m.savedContentHash = ps.ContentHash
		}
		if m.patchViewport != nil {
			m.savedScrollOffset = m.patchViewport.ScrollOffset
			if diffLine, rowOffset, ok := m.patchViewport.ScrollAnchor(); ok {
				m.savedScrollDiff = diffLine
				m.savedScrollRow = rowOffset
			}
		}
		m.savedSearchQuery = m.State.SearchQuery
	}

	if msg.patchLoader != nil {
		// A new PR diff can replace hunks while leaving file stats unchanged.
		m.patchLoader = msg.patchLoader
		review.BumpGeneration(&m.State)
		review.ClearPatches(&m.State)
	}
	// Track per-file freshness before updating the file list.
	review.UpdateFileChangeGen(&m.State, m.State.Files, msg.Files)

	if msg.patchLoader == nil {
		review.SelectiveInvalidate(&m.State, m.State.Files, msg.Files)
	}

	var selectedPath string
	if m.State.SelectedFile >= 0 && m.State.SelectedFile < len(m.State.Files) {
		selectedPath = m.State.Files[m.State.SelectedFile].Path
		// Force-evict the selected file to get a fresh content-hash comparison.
		delete(m.State.Patches, selectedPath)
	}
	m.State.Files = msg.Files
	if wasViewingSummary && m.hasPullRequestDescription() {
		m.setFileTreeCursor(0)
	} else {
		review.ReconcileSelection(&m.State, selectedPath)
		m.reconcileFileListToSelection()
	}
	m.positionSelectedNote()
	review.CompleteRefresh(&m.State)

	// Selected file was evicted for reload; clear viewport.
	m.patchViewport = nil
	m.patchErr = ""
	m.searchIndex = nil
	m.searchNotFound = ""

	// A pull request refresh brings a new diff, the only thing its notes can
	// be checked against, so check them now. A worktree refresh already
	// started its note load, which reads the files directly.
	var noteCmd tea.Cmd
	if msg.patchLoader != nil {
		noteCmd = m.startNoteLoad()
	}

	if _, ok := m.currentFileTreeRow(); !ok {
		return m, noteCmd
	}

	updated, patchCmd := m.loadSelectedPatch()
	return updated, tea.Batch(noteCmd, patchCmd)
}

// loadSelectedPatch fires an async patch load for the selected file or folder
// when the patch pane is visible.
func (m Model) loadSelectedPatch() (tea.Model, tea.Cmd) {
	needsPatch := m.State.FocusPane == model.PanePatch || m.State.Layout == model.LayoutSplit
	if needsPatch {
		return m.selectFile()
	}
	return m, nil
}

// applyPatchResult sets the viewport or error from a PatchLoadState.
func (m *Model) applyPatchResult(ps model.PatchLoadState) {
	if ps.Err != nil {
		m.patchViewport = nil
		m.searchIndex = nil

		summary, _ := m.selectedPatchSummary()

		if fb := m.buildFallback(summary, ps.Err); fb != "" {
			m.patchFallback = fb
			m.patchErr = ""
			return
		}

		m.patchErr = ps.Err.Error()
		m.patchFallback = ""
		return
	}
	m.patchErr = ""
	m.patchFallback = ""
	if ps.Patch == nil {
		m.patchViewport = nil
		return
	}
	vp := panes.NewPatchViewport(*ps.Patch)
	vp.Width = m.width
	vp.Height = m.height - 1
	vp.GutterVisible = m.State.ShowLineNumbers && m.width >= 60
	vp.ColorEnabled = m.colorProfile != terminal.ColorNone
	vp.LineMode = m.State.PatchLineMode
	vp.DiffMode = m.State.PatchDiffMode
	vp.XOffset = 0
	if m.colorProfile != terminal.ColorNone {
		if m.syntaxCache == nil {
			m.syntaxCache = syntax.NewCache(m.colorProfile)
		}
		vp.SetSyntaxHighlighter(m.syntaxCache.ForPatch(*ps.Patch, ps.ContentHash))
	}
	m.patchViewport = vp
	m.searchIndex = search.Build(*ps.Patch)
	m.searchNotFound = ""
}

func (m *Model) restoreSavedPatchScroll() {
	if m.patchViewport == nil {
		return
	}
	if m.savedScrollDiff >= 0 {
		if offset, ok := m.patchViewport.ScrollOffsetForDiffLine(m.savedScrollDiff, m.savedScrollRow); ok {
			m.patchViewport.ScrollOffset = offset
			m.patchViewport.SyncCurrentHunk()
			return
		}
	}
	m.patchViewport.ScrollOffset = m.savedScrollOffset
	m.patchViewport.SyncCurrentHunk()
}

func isSentinelError(err error) bool {
	return errors.Is(err, model.ErrBinaryFile) ||
		errors.Is(err, model.ErrSubmodule) ||
		errors.Is(err, model.ErrOversized)
}

// buildFallback returns a user-facing fallback message for sentinel errors,
// or "" if the error is not a sentinel. Uses the FileSummary from the metadata
// pipeline (not from PatchService) for full status/path info.
func (m Model) buildFallback(summary model.FileSummary, err error) string {
	if err == nil {
		return ""
	}

	path := summary.Path
	pathLine := fmt.Sprintf("  Path:   %s", path)
	if summary.OldPath != "" {
		pathLine = fmt.Sprintf("  Path:   %s -> %s", summary.OldPath, summary.Path)
	}
	statusLine := fmt.Sprintf("  Status: %s", summary.Status)

	switch {
	case errors.Is(err, model.ErrBinaryFile):
		return fmt.Sprintf("Binary file -- content not displayed\n\n%s\n%s", pathLine, statusLine)
	case errors.Is(err, model.ErrSubmodule):
		return fmt.Sprintf("Submodule change\n\n%s\n%s", pathLine, statusLine)
	case errors.Is(err, model.ErrOversized):
		message := "Patch too large to display"
		var oe *diff.OversizedError
		if errors.As(err, &oe) {
			message += fmt.Sprintf(" (%d lines, %d bytes)", oe.Lines, oe.Bytes)
		}
		message += "."
		if m.pullRequest == "" {
			message += fmt.Sprintf("\nUse `git diff -- %s` to view.", path)
		}
		return fmt.Sprintf("%s\n\n%s\n%s", message, pathLine, statusLine)
	default:
		return ""
	}
}

func (m Model) updatePatch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	row, _ := m.currentFileTreeRow()
	notesView := row.Kind == panes.FileTreeRowNotes
	summaryView := row.Kind == panes.FileTreeRowPRSummary
	if notesView {
		switch msg.String() {
		case "h", "esc", "n", "p", "N", "enter", "/":
			m.noteState.selectedID = ""
		}
	} else {
		switch msg.String() {
		case "g", "G", "ctrl+d", "ctrl+u", "ctrl+f", "ctrl+b", "h", "esc", "n", "p", "N", "enter", "/":
			m.noteState.selectedID = ""
		}
	}
	// Handle pending multi-key sequences (]c, [c, gg).
	if m.pendingKey != 0 {
		pending := m.pendingKey
		m.pendingKey = 0
		switch {
		case pending == 'g' && msg.String() == "g":
			if summaryView {
				m.summaryScroll = 0
			} else if notesView {
				m.noteState.selectedID = ""
				m.noteState.listScroll = 0
			} else if m.patchViewport != nil {
				m.patchViewport.ScrollToTop()
			}
			return m, nil
		case (pending == ']' || pending == '[') && msg.String() == "c":
			return m.jumpChangedFile(pending == ']')
		}
		// Fall through to normal handling.
	}

	if summaryView && m.scrollPRSummary(msg.String()) {
		return m, nil
	}
	switch msg.String() {
	case "]", "[":
		if len(msg.Runes) > 0 {
			m.pendingKey = msg.Runes[0]
			m.pendingKeySeq++
		}
		return m, m.pendingKeyTimeout()
	case "esc", "h":
		m.State.FocusPane = model.PaneFiles
		if m.State.Layout != model.LayoutSplit {
			m.patchViewport = nil
			m.patchErr = ""
			m.patchFallback = ""
			m.searchIndex = nil
			m.State.SearchQuery = ""
			m.searchNotFound = ""
		}
	case "j", "down":
		if notesView {
			return m.moveInactiveNoteSelection(1)
		}
		if m.patchViewport != nil {
			m.noteState.selectedID = m.patchViewport.MoveCursor(1)
		}
	case "k", "up":
		if notesView {
			return m.moveInactiveNoteSelection(-1)
		}
		if m.patchViewport != nil {
			m.noteState.selectedID = m.patchViewport.MoveCursor(-1)
		}
	case "s":
		m.togglePatchDiffMode()
	case "g":
		m.pendingKey = 'g'
		m.pendingKeySeq++
		return m, m.pendingKeyTimeout()
	case "G":
		if notesView {
			m.noteState.selectedID = ""
			width, height := m.patchPaneSize()
			m.noteState.listScroll = panes.NoteListMaxOffset(m.inactiveNotes(), "", width, height)
		} else if m.patchViewport != nil {
			m.patchViewport.ScrollToBottom()
		}
	case "ctrl+d":
		if notesView {
			m.scrollInactiveNotes(max(m.height/2, 1))
			return m, nil
		}
		if m.patchViewport != nil {
			m.patchViewport.HalfPageDown()
		}
	case "ctrl+u":
		if notesView {
			m.scrollInactiveNotes(-max(m.height/2, 1))
			return m, nil
		}
		if m.patchViewport != nil {
			m.patchViewport.HalfPageUp()
		}
	case "ctrl+f":
		if notesView {
			m.scrollInactiveNotes(max(m.height-3, 1))
			return m, nil
		}
		if m.patchViewport != nil {
			m.patchViewport.PageDown()
		}
	case "ctrl+b":
		if notesView {
			m.scrollInactiveNotes(-max(m.height-3, 1))
			return m, nil
		}
		if m.patchViewport != nil {
			m.patchViewport.PageUp()
		}
	case "n":
		if m.patchViewport != nil {
			m.patchViewport.NextHunk()
		}
	case "N":
		m.executeSearch(search.SearchPrev)
	case "enter":
		m.executeSearch(search.SearchNext)
	case "/":
		if summaryView {
			return m, nil
		}
		m.State.FocusPane = model.PaneSearch
		m.searchInput = ""
		m.searchNotFound = ""
	case "p":
		if m.patchViewport != nil {
			m.patchViewport.PrevHunk()
		}
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "?":
		m.showHelp = true
	}
	return m, nil
}

func (m *Model) scrollInactiveNotes(delta int) {
	items := m.inactiveNotes()
	width, height := m.patchPaneSize()
	base, selected := panes.NoteListOffset(items, m.noteState.selectedID, width)
	offset := m.noteState.listScroll
	if selected {
		offset += base
	}
	offset = min(max(offset+delta, 0), panes.NoteListMaxOffset(items, m.noteState.selectedID, width, height))
	if selected {
		visible, collapsedOffset := panes.NoteListSelection(items, m.noteState.selectedID, width, height, offset)
		if !visible {
			m.noteState.selectedID = ""
			m.noteState.listScroll = min(collapsedOffset, panes.NoteListMaxOffset(items, "", width, height))
			return
		}
	}
	m.noteState.listScroll = offset
	if selected {
		m.noteState.listScroll = max(offset-base, 0)
	}
}

func (m Model) patchPaneSize() (int, int) {
	outerWidth := m.width
	if m.State.Layout == model.LayoutSplit && m.widthTierNow() >= terminal.WidthCompactSplit {
		availableWidth := m.width - 1
		outerWidth = availableWidth - min(fileListWidth(availableWidth), availableWidth-1)
	}
	return panes.UnboxedSectionDimensions(outerWidth, max(m.height-1, 3))
}

func (m *Model) togglePatchDiffMode() {
	if m.State.PatchDiffMode == model.PatchDiffModeSideBySide {
		m.State.PatchDiffMode = model.PatchDiffModeUnified
	} else {
		m.State.PatchDiffMode = model.PatchDiffModeSideBySide
	}
	if m.patchViewport != nil {
		m.patchViewport.SetDiffMode(m.State.PatchDiffMode)
	}
}

func (m *Model) executeSearch(dir search.SearchDirection) {
	if m.State.SearchQuery == "" || m.searchIndex == nil || m.patchViewport == nil {
		return
	}

	currentDiff := m.patchViewport.ViewportLineToDiffLine(m.patchViewport.ScrollOffset)
	if m.patchViewport.SearchMatch.Line >= 0 &&
		m.patchViewport.DiffLineToViewportLine(m.patchViewport.SearchMatch.Line) == m.patchViewport.ScrollOffset {
		currentDiff = m.patchViewport.SearchMatch.Line
	}
	onHeader := m.patchViewport.IsHunkHeader(m.patchViewport.ScrollOffset)
	var from int
	if dir == search.SearchNext {
		if onHeader {
			from = currentDiff
		} else {
			from = currentDiff + 1
		}
	} else {
		from = currentDiff - 1
	}

	m.searchFrom(from, dir)
}

func (m *Model) searchFrom(from int, dir search.SearchDirection) {
	if m.State.SearchQuery == "" || m.searchIndex == nil || m.patchViewport == nil {
		return
	}

	match, ok := m.searchIndex.FindMatch(m.State.SearchQuery, from, dir)
	if !ok {
		m.searchNotFound = fmt.Sprintf("Pattern not found: %s", m.State.SearchQuery)
		m.patchViewport.SearchQuery = ""
		m.patchViewport.SearchMatch = panes.NoSearchMatch()
		return
	}

	m.searchNotFound = ""
	vpLine := m.patchViewport.DiffLineToViewportLine(match.Line)
	m.patchViewport.ScrollOffset = vpLine
	m.patchViewport.SyncSourceCursor()
	m.patchViewport.SyncCurrentHunk()
	m.patchViewport.SearchMatch = panes.SearchMatch{Line: match.Line, Start: match.Start, End: match.End}
	m.patchViewport.SearchQuery = m.State.SearchQuery
}

func (m Model) updateSearch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEscape:
		m.State.FocusPane = model.PanePatch
		m.searchInput = ""
	case tea.KeyEnter:
		m.State.FocusPane = model.PanePatch
		if m.searchInput == "" {
			return m, nil
		}
		m.State.SearchQuery = m.searchInput
		m.searchInput = ""
		m.executeSearch(search.SearchNext)
	case tea.KeyBackspace:
		if len(m.searchInput) > 0 {
			runes := []rune(m.searchInput)
			m.searchInput = string(runes[:len(runes)-1])
		}
	case tea.KeyRunes:
		m.searchInput += string(msg.Runes)
	}
	return m, nil
}

func (m Model) updateHelp(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q":
		m.quitting = true
		return m, tea.Quit
	case "?", "esc":
		m.showHelp = false
	}
	return m, nil
}

// View implements tea.Model.
func (m Model) View() string {
	if m.quitting {
		return ""
	}
	if m.width == 0 || m.height == 0 {
		return m.spinner.View() + " Initializing..."
	}
	if m.tooSmall {
		return m.sizeErr + "\nPress q to quit."
	}

	// Render the base content view.
	var base string
	if m.State.FocusPane == model.PaneDashboard {
		base = m.viewDashboard()
	} else if m.State.FocusPane == model.PaneCommit {
		base = m.viewCommit()
	} else if m.State.Layout == model.LayoutSplit && m.widthTierNow() >= terminal.WidthCompactSplit {
		base = m.viewSplit()
	} else if m.State.FocusPane == model.PaneSearch || m.State.FocusPane == model.PanePatch {
		base = m.viewPatch()
	} else {
		base = m.viewFileList()
	}

	if m.State.ConfirmDiscard {
		base = m.overlayDiscardConfirm(base)
	}
	if m.noteState.confirmDelete {
		base = panes.OverlayDialog(base, "Delete note?", m.noteDeleteBody(), "y confirm    n/Esc cancel", m.width, m.height-1)
	}

	var b strings.Builder
	if m.showHelp {
		b.WriteString(m.overlayHelp(base))
	} else {
		b.WriteString(base)
	}

	b.WriteString("\n")
	if m.filterEditing {
		b.WriteString(m.viewFilePathFilter())
	} else if m.State.FocusPane == model.PaneSearch {
		b.WriteString(m.viewSearchInput())
	} else {
		b.WriteString(m.viewStatusBar())
	}

	return b.String()
}

func (m Model) viewFileList() string {
	outerHeight := m.height - 1 // reserve status bar
	if outerHeight < 3 {
		outerHeight = 3
	}
	innerW, innerH := panes.UnboxedSectionDimensions(m.width, outerHeight)
	content, _ := panes.RenderFileList(
		m.State.Files, m.State.SelectedFile, 0,
		innerW, innerH, true,
		m.fileListOpts(),
	)
	meta := ""
	if m.showFooter() {
		meta = m.fileListFooter()
	}
	return panes.UnboxedSection(content, m.fileListTitle(), meta, m.width, outerHeight, true)
}

func (m Model) viewPatch() string {
	outerHeight := m.height - 1
	if outerHeight < 3 {
		outerHeight = 3
	}
	innerW, innerH := panes.UnboxedSectionDimensions(m.width, outerHeight)
	content := m.renderPatch(innerW, innerH, m.width)
	meta := ""
	if m.showFooter() {
		meta = m.patchFooter()
	}
	return panes.UnboxedSection(content, m.patchTitle(), meta, m.width, outerHeight, true)
}

// renderPatch renders the patch pane content at the given dimensions.
// outerWidth is the pane's outer width (including borders) for gutter decisions.
func (m Model) renderPatch(width, height, outerWidth int) string {
	if m.prSummarySelected() {
		return m.renderPRSummary(width, height)
	}
	if row, ok := m.currentFileTreeRow(); ok && row.Kind == panes.FileTreeRowNotes {
		if m.noteState.composer != nil {
			m.noteState.composer.input.SetWidth(max(width-4, 1))
		}
		offset, _ := panes.NoteListOffset(m.inactiveNotes(), m.noteState.selectedID, width)
		return panes.RenderNoteList(m.inactiveNotes(), m.noteState.selectedID, m.noteDraftView(), width, height, offset+m.noteState.listScroll)
	}
	if m.patchErr != "" {
		return fmt.Sprintf("Error loading patch: %s", m.patchErr)
	}
	if m.patchFallback != "" {
		return m.patchFallback
	}

	if path, ok := m.selectedPatchPath(); ok {
		if ps, ok := m.State.Patches[path]; ok && ps.Status == model.LoadLoading {
			return m.spinner.View() + " Loading..."
		}
	}

	if m.patchViewport == nil {
		return "No patch loaded."
	}
	m.patchViewport.Width = width
	m.patchViewport.Height = height
	m.patchViewport.SetGutterVisible(m.State.ShowLineNumbers && outerWidth >= 60)
	if m.noteState.composer != nil {
		m.noteState.composer.input.SetWidth(m.patchViewport.NoteBodyWidth())
	}
	if row, ok := m.currentFileTreeRow(); ok && row.Kind != panes.FileTreeRowNotes {
		m.patchViewport.SetNotes(m.attachedNotesForRow(row), m.noteState.selectedID, m.noteDraftView())
	} else {
		m.patchViewport.SetNotes(nil, "", nil)
	}
	m.patchViewport.ClampXOffset()
	return m.patchViewport.Render()
}

// viewCommit renders the commit generation pane with bordered message area
// and styled action key badges.
func (m Model) viewCommit() string {
	cs := m.State.CommitState
	contentH := m.height - 1 // reserve status bar

	var body string
	var badges []string
	title := "Commit"

	switch {
	case cs.InFlight:
		body = m.spinner.View() + " Generating commit message..."
	case cs.Executing:
		body = m.spinner.View() + " Committing..."
	case cs.CommitSHA != "":
		title = "Committed"
		body = "  " + cs.CommitSHA
		badges = []string{keyBadge("Esc", "back to files")}
	case cs.CommitErr != nil:
		title = "Commit Failed"
		body = fmt.Sprintf("  %v", cs.CommitErr)
		badges = []string{keyBadge("Enter", "retry"), keyBadge("r", "regenerate"), keyBadge("Esc", "cancel")}
	case cs.Err != nil:
		title = "Error"
		body = fmt.Sprintf("  %v", cs.Err)
		badges = []string{keyBadge("r", "regenerate"), keyBadge("Esc", "cancel")}
	case cs.GeneratedMessage != "":
		body = cs.GeneratedMessage
		badges = []string{keyBadge("Enter", "commit"), keyBadge("e", "edit"), keyBadge("r", "regenerate"), keyBadge("Esc", "cancel")}
	default:
		body = "No commit message."
	}

	// Determine box width first (needed for badge wrapping).
	boxW := m.width - 4
	if boxW < 30 {
		boxW = 30
	}

	// Build bordered box content with badge wrapping.
	content := body
	if len(badges) > 0 {
		content += "\n\n" + wrapBadges(badges, boxW-2) // -2 for border columns
	}
	boxH := strings.Count(content, "\n") + 1 + 2 // lines + borders

	box := panes.BorderedPane(content, title, "", boxW, boxH, true, false)

	return centerBox(box, contentH, m.width, boxW)
}

func centerBox(box string, contentH, totalW, boxW int) string {
	boxLines := strings.Split(box, "\n")
	startRow := max((contentH-len(boxLines))/2, 0)
	startCol := max((totalW-boxW)/2, 0)
	pad := strings.Repeat(" ", startCol)
	result := make([]string, contentH)
	for i := range result {
		if boxIdx := i - startRow; boxIdx >= 0 && boxIdx < len(boxLines) {
			result[i] = pad + boxLines[boxIdx]
		}
	}
	return strings.Join(result, "\n")
}

func wrapBadges(badges []string, maxW int) string {
	if len(badges) == 0 {
		return ""
	}
	const sep = "  "
	lines := []string{badges[0]}
	lineW := lipgloss.Width(badges[0])
	for _, badge := range badges[1:] {
		badgeW := lipgloss.Width(badge)
		if lineW+lipgloss.Width(sep)+badgeW > maxW {
			lines = append(lines, badge)
			lineW = badgeW
			continue
		}
		lines[len(lines)-1] += sep + badge
		lineW += lipgloss.Width(sep) + badgeW
	}
	return strings.Join(lines, "\n")
}

func keyBadge(key, label string) string {
	badgeStyle := lipgloss.NewStyle().Background(theme.StatusBg).Foreground(theme.BrightText).Padding(0, 1)
	return badgeStyle.Render(key) + " " + lipgloss.NewStyle().Foreground(theme.Muted).Render(label)
}

func (m Model) viewHelp() string {
	if m.State.WorktreeMode && !m.State.DashboardState.DrillDown {
		return strings.Join([]string{
			"Navigation",
			"  j/k       navigate worktree list",
			"  l/Enter   drill into worktree diff",
			"",
			"Actions",
			fmt.Sprintf("  b         cycle diff basis (current: %s)", m.State.CompareBasis.Label()),
			"  ?/Esc     close help",
			"  q         quit",
		}, "\n")
	}

	help := []string{
		"Navigation",
		"  j/k       move through changed files",
		"  l/Enter   open selected diff",
	}
	if m.State.WorktreeMode {
		help = append(help, "  Esc       back to dashboard")
	} else {
		help = append(help, "  h/Esc     back to file list")
	}
	if m.notesEnabled() {
		help = append(help, "  n/p hunk  }/{ note navigation")
	} else {
		help = append(help, "  n/p       next/previous hunk")
	}
	help = append(help,
		"  gg/G      jump to top/bottom",
		"  ctrl+d/u · ctrl+f/b page navigation",
		"  t         cycle test-file filter",
		"  f         filter files by path",
		"  s         unified/side-by-side diff",
		"  L         toggle line numbers",
		"  ]c/[c     next/prev changed file",
		"",
		"Search",
		"  /         search in patch",
		"  enter/N   next/prev match",
		"",
		"Actions",
		"  r         refresh",
		"  Tab       toggle split/modal layout",
	)
	if m.pullRequest == "" {
		help = append(help,
			fmt.Sprintf("  b         cycle diff basis (current: %s)", m.State.CompareBasis.Label()),
			"  o         open file in nvim",
			"  W         toggle whitespace ignore",
			"  X         discard selected file's changes",
		)
	}
	if m.notesEnabled() {
		help = append(help,
			"  c/e/R/d   create/edit/resolve/delete note",
			"  Enter newline · Alt+Enter submit · Ctrl+G editor · Esc cancel composer",
		)
	}
	if m.State.CommitEnabled {
		help = append(help, "  c         generate commit message (file list)")
	}
	help = append(help,
		"  ?/Esc     close help",
		"  q         quit",
	)
	return strings.Join(help, "\n")
}

// overlayHelp renders the help text as a centered overlay on top of the base content.
func (m Model) overlayHelp(base string) string {
	helpText := m.viewHelp()
	helpLines := strings.Split(helpText, "\n")

	// Calculate overlay dimensions.
	maxW := 0
	for _, l := range helpLines {
		if w := lipgloss.Width(l); w > maxW {
			maxW = w
		}
	}
	overlayW := maxW + 4 // padding
	if overlayW > m.width-4 {
		overlayW = m.width - 4
	}
	overlayH := len(helpLines) + 2 // top/bottom border
	contentH := m.height - 1       // reserve status bar

	// Build the bordered help box.
	helpBox := panes.BorderedPane(helpText, "Help", "?/Esc close", overlayW, overlayH, true, true)
	helpBoxLines := strings.Split(helpBox, "\n")

	// Dim the base content and overlay help centered.
	// Strip ANSI from base lines so dimStyle actually applies (inner escape codes
	// would override the outer Faint style otherwise).
	baseLines := strings.Split(base, "\n")
	dimStyle := lipgloss.NewStyle().Faint(true)
	startRow := (contentH - overlayH) / 2
	if startRow < 0 {
		startRow = 0
	}
	startCol := (m.width - overlayW) / 2
	if startCol < 0 {
		startCol = 0
	}

	result := make([]string, contentH)
	for i := 0; i < contentH; i++ {
		plain := ""
		if i < len(baseLines) {
			plain = ansi.Strip(baseLines[i])
		}
		helpIdx := i - startRow
		if helpIdx >= 0 && helpIdx < len(helpBoxLines) {
			// Overlay row: dimmed left + help box + dimmed right.
			left := dimStyle.Render(padOrTruncateStr(plain, startCol))
			rightStart := startCol + overlayW
			rightBg := ""
			if rightStart < m.width {
				rightPart := ""
				if lipgloss.Width(plain) > rightStart {
					rightPart = ansi.TruncateLeft(plain, rightStart, "")
				}
				rightBg = dimStyle.Render(padOrTruncateStr(rightPart, m.width-rightStart))
			}
			result[i] = left + helpBoxLines[helpIdx] + rightBg
		} else {
			result[i] = dimStyle.Render(padOrTruncateStr(plain, m.width))
		}
	}
	return strings.Join(result, "\n")
}

// padOrTruncateStr pads or truncates a string to exactly the given width.
func padOrTruncateStr(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return truncateToWidth(s, width)
	}
	return s + strings.Repeat(" ", width-w)
}

// widthTierNow returns the current width tier computed from the model dimensions.
func (m Model) widthTierNow() terminal.WidthTier {
	wt, _ := terminal.LayoutTier(m.width, m.height)
	return wt
}

// showFooter reports whether pane footers should be visible based on the height tier.
func (m Model) showFooter() bool {
	_, ht := terminal.LayoutTier(m.width, m.height)
	return ht >= terminal.HeightFooterVisible
}

// fileListOpts returns the flat changed-file list options for review screens.
func (m Model) fileListOpts() panes.FileListOpts {
	return panes.FileListOpts{
		Flat:          true,
		Filter:        m.State.FileFilter,
		PathFilter:    m.filePathFilter,
		Cursor:        m.State.FileTreeCursor,
		UseCursor:     true,
		NoteCount:     m.inactiveNoteCount(),
		ShowPRSummary: m.hasPullRequestDescription(),
	}
}

func (m Model) fileListFooter() string {
	counts := aggregateFileCounts(m.State.Files, m.State.FileFilter, m.filePathFilter)
	return panes.RenderCounts(counts, false)
}

func (m Model) fileListTitle() string {
	proj := m.fileTreeProjection()
	title := fmt.Sprintf("Files %d/%d (%s) · f filter", proj.FilteredFiles, proj.TotalFiles, fileFilterHeaderLabel(m.State.FileFilter))
	if m.filePathFilter != "" {
		title = fmt.Sprintf("Files %d/%d (%s) · path: %s · f edit", proj.FilteredFiles, proj.TotalFiles, fileFilterHeaderLabel(m.State.FileFilter), m.filePathFilter)
	}
	return title
}

func fileFilterHeaderLabel(filter model.FileFilter) string {
	if filter == model.FileFilterNonTests {
		return "Non-Tests"
	}
	return filter.Label()
}

func aggregateFileCounts(files []model.FileSummary, filter model.FileFilter, pathFilters ...string) model.FileSummary {
	pathFilter := ""
	if len(pathFilters) > 0 {
		pathFilter = pathFilters[0]
	}
	proj := panes.ProjectFileList(files, panes.FileListOpts{Filter: filter, PathFilter: pathFilter})
	var counts model.FileSummary
	for _, row := range proj.Rows {
		if row.Kind != panes.FileTreeRowFile {
			continue
		}
		file := files[row.FileIndex]
		counts.Additions += file.Additions
		counts.Deletions += file.Deletions
	}
	return counts
}

// patchScrollLine returns the inner row index for the scroll indicator,
// or -1 if no indicator should be shown.
func (m Model) patchScrollLine(innerHeight int) int {
	if m.patchViewport == nil || innerHeight <= 0 {
		return -1
	}
	total := m.patchViewport.TotalLines()
	if total <= innerHeight {
		return -1 // content fits — no scrollbar needed
	}
	pos := m.patchViewport.ScrollIndicatorPos()
	line := int(pos * float64(innerHeight-1))
	if line >= innerHeight {
		line = innerHeight - 1
	}
	return line
}

// patchTitle returns the title for the patch pane (current filename).
func (m Model) patchTitle() string {
	if m.prSummarySelected() {
		return panes.PRSummaryLabel
	}
	if row, ok := m.currentFileTreeRow(); ok && row.Kind == panes.FileTreeRowNotes {
		return "Notes"
	}
	if path, ok := m.selectedPatchPath(); ok {
		return path
	}
	return "Patch"
}

// patchFooter returns the footer for the patch pane (hunk position + scroll %).
func (m Model) patchFooter() string {
	if m.patchViewport == nil || len(m.patchViewport.Patch.Hunks) == 0 {
		return ""
	}
	hunkInfo := fmt.Sprintf("Hunk %d/%d", m.patchViewport.CurrentHunk+1, len(m.patchViewport.Patch.Hunks))
	pct := 100
	total := m.patchViewport.TotalLines()
	if maxScroll := total - m.patchViewport.Height; maxScroll > 0 {
		pct = m.patchViewport.ScrollOffset * 100 / maxScroll
		if pct > 100 {
			pct = 100
		}
	}
	footer := fmt.Sprintf("%s · %d%%", hunkInfo, pct)
	if m.notesEnabled() {
		footer += " · c note · }/{ navigate"
	}
	return footer
}

// syncFileListScroll adjusts fileListScroll so the selected file stays visible
// in split mode. Must be called from Update paths (not View) to persist state.
func (m *Model) syncFileListScroll() {
	if m.State.Layout != model.LayoutSplit || m.height == 0 {
		return
	}
	outerHeight := m.height - 1 // reserve status bar
	splitWidth := m.width - 1
	if splitWidth < 1 {
		splitWidth = 1
	}
	_, innerH := panes.UnboxedSectionDimensions(fileListWidth(splitWidth), outerHeight)
	proj := m.fileTreeProjection()
	m.fileListScroll = panes.EnsureVisible(
		proj.Cursor, m.fileListScroll, innerH, len(proj.Rows),
	)
}

// toggleLayout switches between split and modal layout modes.
func (m Model) toggleLayout() (tea.Model, tea.Cmd) {
	if m.State.Layout == model.LayoutSplit {
		m.State.Layout = model.LayoutModal
		return m, nil
	}
	m.State.Layout = model.LayoutSplit
	m.syncFileListScroll()
	path, selected := m.selectedPatchPath()
	if selected && m.patchViewport != nil && m.patchViewport.Patch.Summary.Path == path {
		return m, nil
	}
	return m.loadSelectedPatch()
}

// fileListWidth computes the file list pane width: max(25, min(termWidth*0.3, 50)).
func fileListWidth(termWidth int) int {
	w := termWidth * 3 / 10
	if w < 25 {
		w = 25
	}
	if w > 50 {
		w = 50
	}
	return w
}

// viewSplit renders the split-pane layout with unboxed file list and patch sections.
func (m Model) viewSplit() string {
	outerHeight := m.height - 1 // reserve status bar
	if outerHeight < 3 {
		return ""
	}

	availableWidth := m.width - 1 // reserve one column for the divider
	if availableWidth < 2 {
		return ""
	}
	flOuterWidth := fileListWidth(availableWidth)
	if flOuterWidth >= availableWidth {
		flOuterWidth = availableWidth - 1
	}
	patchOuterWidth := availableWidth - flOuterWidth

	flInnerW, flInnerH := panes.UnboxedSectionDimensions(flOuterWidth, outerHeight)
	patchInnerW, patchInnerH := panes.UnboxedSectionDimensions(patchOuterWidth, outerHeight)

	filesActive := m.State.FocusPane == model.PaneFiles

	leftContent, _ := panes.RenderFileList(
		m.State.Files, m.State.SelectedFile, m.fileListScroll,
		flInnerW, flInnerH, filesActive,
		m.fileListOpts(),
	)
	rightContent := m.renderPatch(patchInnerW, patchInnerH, patchOuterWidth)

	fileMeta := ""
	patchMeta := ""
	if m.showFooter() {
		fileMeta = m.fileListFooter()
		patchMeta = m.patchFooter()
	}
	left := panes.UnboxedSection(leftContent, m.fileListTitle(), fileMeta, flOuterWidth, outerHeight, filesActive)
	right := panes.UnboxedSection(rightContent, m.patchTitle(), patchMeta, patchOuterWidth, outerHeight, !filesActive)

	return panes.JoinColumns(left, right, flOuterWidth, patchOuterWidth)
}

// truncateToWidth trims a string to fit within a terminal-cell width budget.
// Uses ANSI-aware truncation to preserve escape sequences.
func truncateToWidth(s string, maxWidth int) string {
	return ansi.Truncate(s, maxWidth, "")
}

// Styles — kept minimal; will degrade gracefully when color is unavailable.
var (
	statusBarStyle = lipgloss.NewStyle().
			Foreground(theme.StatusFg)
	searchNotFoundStyle = lipgloss.NewStyle().
				Background(theme.Error).
				Foreground(theme.BrightText)
)
