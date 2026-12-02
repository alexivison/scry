package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/diff"
	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/notes"
	"github.com/alexivison/scry/internal/ui/panes"
)

// New-side lines: 1 package main, 2 import "os", 3 func main() {, 4 updated(), 5 }.
const prMainFile = `diff --git a/main.go b/main.go
index 1111111..2222222 100644
--- a/main.go
+++ b/main.go
@@ -1,4 +1,5 @@
 package main
+import "os"
 func main() {
-    old()
+    updated()
 }
`

// main.go after a push that reverted the body change: lines 4 and 5 are no
// longer part of the diff.
const prMainTrimmed = `diff --git a/main.go b/main.go
index 1111111..2222222 100644
--- a/main.go
+++ b/main.go
@@ -1,2 +1,3 @@
 package main
+import "os"
 func main() {
`

// main.go after a push that put an import above import "os": that line is now
// line 3, and line 2 holds import "fmt". Old line 4 is now `func main() {`.
const prMainFmtInserted = `diff --git a/main.go b/main.go
index 1111111..3333333 100644
--- a/main.go
+++ b/main.go
@@ -1,4 +1,6 @@
 package main
+import "fmt"
+import "os"
 func main() {
-    old()
+    updated()
 }
`

// New-side lines: 1 package main, 2 (blank), 3 func other() {}.
const prOtherFile = `diff --git a/other.go b/other.go
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/other.go
@@ -0,0 +1,3 @@
+package main
+
+func other() {}
`

const prOtherRewritten = `diff --git a/other.go b/other.go
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/other.go
@@ -0,0 +1,3 @@
+package main
+
+func renamed() {}
`

// New-side lines: 1 package main, 2 // helper, 3 func util() {}.
const prUtilFile = `diff --git a/util.go b/util.go
index 5555555..6666666 100644
--- a/util.go
+++ b/util.go
@@ -1,2 +1,3 @@
 package main
+// helper
 func util() {}
`

// Every line of a deleted file is a deleted line, so it has no new-side line.
const prGoneFile = `diff --git a/gone.go b/gone.go
deleted file mode 100644
index 4444444..0000000
--- a/gone.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package gone
-func Gone() {}
`

const prBinaryOther = `diff --git a/other.go b/other.go
index 3333333..7777777 100644
Binary files a/other.go and b/other.go differ
`

// prSnapshots serves successive GitHub snapshots; the last one repeats.
type prSnapshots struct {
	diffs []string
	next  int
	err   error
	loads int
}

func (s *prSnapshots) load(context.Context) (PatchLoader, []model.FileSummary, *string, error) {
	s.loads++
	if s.err != nil {
		return nil, nil, nil, s.err
	}
	raw := s.diffs[min(s.next, len(s.diffs)-1)]
	s.next++
	patches, err := diff.ParsePullRequestDiff(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	return patches, patches.Files(), nil, nil
}

func newPullRequestNoteStore(t *testing.T) (*notes.Store, string) {
	t.Helper()
	configDir := t.TempDir()
	return openPullRequestNoteStore(t, configDir), configDir
}

func openPullRequestNoteStore(t *testing.T, configDir string) *notes.Store {
	t.Helper()
	store, err := notes.NewPullRequestStore(notes.PullRequest{Host: "github.com", Owner: "owner", Repo: "example-app", Number: 123}, configDir)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// pullRequestNoteModel opens a pull request review on diffs[0]; each refresh
// loads the next snapshot. It is wired like runPullRequest: patch loader,
// refresh loader and (through opts) the note store.
func pullRequestNoteModel(t *testing.T, layout model.LayoutMode, diffs []string, opts ...ModelOption) (Model, *prSnapshots) {
	t.Helper()
	patches, err := diff.ParsePullRequestDiff(diffs[0])
	if err != nil {
		t.Fatal(err)
	}
	state := model.AppState{
		Files:         patches.Files(),
		FocusPane:     model.PaneFiles,
		Layout:        layout,
		PatchDiffMode: model.PatchDiffModeUnified,
		Patches:       make(map[string]model.PatchLoadState),
	}
	snapshots := &prSnapshots{diffs: diffs, next: 1}
	opts = append([]ModelOption{WithPatchLoader(patches), WithPullRequest("owner/example-app#123", snapshots.load)}, opts...)
	m := settleNotes(NewModel(state, opts...))
	updated, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return deepDrain(t, updated.(Model), cmd), snapshots
}

// settleNotes applies the note load Init starts. Until it lands the model
// keeps its spinner ticking, so draining commands would never finish.
func settleNotes(m Model) Model {
	if msg, ok := findMsg[notesLoadedMsg](execAndCollect(m.Init())); ok {
		updated, _ := m.Update(msg)
		m = updated.(Model)
	}
	return m
}

func focusSelectedPatch(t *testing.T, m Model) Model {
	t.Helper()
	m, cmd := sendKey(m, "enter")
	return deepDrain(t, m, cmd)
}

func addPullRequestNote(t *testing.T, m Model, file string, line int, body string) notes.Note {
	t.Helper()
	note, err := m.diffNoteStore().Add(notes.AddInput{File: file, Line: line, Body: body, Author: notes.AuthorUser})
	if err != nil {
		t.Fatal(err)
	}
	return note
}

func reloadNotes(t *testing.T, m Model) Model {
	t.Helper()
	cmd := m.startNoteLoad()
	return deepDrain(t, m, cmd)
}

func noteStates(t *testing.T, store *notes.Store) map[string]notes.State {
	t.Helper()
	items, err := store.List(nil)
	if err != nil {
		t.Fatal(err)
	}
	states := make(map[string]notes.State, len(items))
	for _, note := range items {
		states[note.ID] = note.State
	}
	return states
}

// noteSummary lists the notes the model holds as "id state".
func noteSummary(items []notes.Note) []string {
	summary := make([]string, 0, len(items))
	for _, note := range items {
		summary = append(summary, fmt.Sprintf("%s %s", note.ID, note.State))
	}
	return summary
}

func lineSum(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func ledgerFiles(t *testing.T, configDir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(configDir, "scry", "notes", "v1", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestPullRequestNoteFlowCreatesAndShowsNote(t *testing.T) {
	for _, layout := range []model.LayoutMode{model.LayoutSplit, model.LayoutModal} {
		for _, sideBySide := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/side-by-side=%v", layout, sideBySide), func(t *testing.T) {
				store, _ := newPullRequestNoteStore(t)
				m, _ := pullRequestNoteModel(t, layout, []string{prMainFile}, WithNoteStore(store, nil))
				m = focusSelectedPatch(t, m)
				if sideBySide {
					m, _ = sendKey(m, "s")
				}
				m, _ = sendKey(m, "j") // package main -> import "os"
				m, _ = sendKey(m, "c")
				if m.noteState.composer == nil {
					t.Fatalf("c did not open the composer: %q", m.noteState.err)
				}
				m = sendNoteKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("check this import")})
				m = saveNoteComposer(t, m)

				items, err := store.List(nil)
				if err != nil || len(items) != 1 {
					t.Fatalf("stored notes = %#v, %v", items, err)
				}
				note := items[0]
				if note.File != "main.go" || note.Line != 2 || note.Body != "check this import" || note.Author != notes.AuthorUser || note.State != notes.StateOpen {
					t.Fatalf("stored note = %#v", note)
				}
				if want := lineSum(`import "os"`); note.LineFingerprint != want {
					t.Fatalf("fingerprint = %q, want the hash of the diff line %q", note.LineFingerprint, want)
				}
				if m.noteState.composer != nil || m.noteState.err != "" {
					t.Fatalf("after save: composer %v, error %q", m.noteState.composer != nil, m.noteState.err)
				}
				if attached := m.attachedNotes("main.go"); len(attached) != 1 || attached[0].ID != note.ID {
					t.Fatalf("attached notes = %#v", attached)
				}
				if view := ansi.Strip(m.View()); !strings.Contains(view, "check this import") {
					t.Fatalf("saved note is not shown inline:\n%s", view)
				}
			})
		}
	}
}

func TestPullRequestNoteAnchorsToNewSideLinesOnly(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(store, nil))
	m = focusSelectedPatch(t, m)

	var anchors []int
	for range 8 {
		if file, line, ok := m.patchViewport.CurrentSourceAnchor(); ok && file == "main.go" {
			if len(anchors) == 0 || anchors[len(anchors)-1] != line {
				anchors = append(anchors, line)
			}
		}
		m, _ = sendKey(m, "j")
	}
	// The deleted old() line sits between lines 3 and 4 and is never a target.
	if fmt.Sprint(anchors) != "[1 2 3 4 5]" {
		t.Fatalf("cursor visited new-side lines %v, want [1 2 3 4 5]", anchors)
	}
}

func TestPullRequestSummaryRowHasNoSourceLineToAnnotate(t *testing.T) {
	for _, focus := range []model.Pane{model.PanePatch, model.PaneFiles} {
		t.Run(string(focus), func(t *testing.T) {
			store, configDir := newPullRequestNoteStore(t)
			m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(store, nil), WithPullRequestDescription("Adds the import."))
			if !m.prSummarySelected() {
				t.Fatal("the PR summary row should be selected first")
			}
			m.State.FocusPane = focus

			m, cmd := sendKey(m, "c")
			if cmd != nil || m.noteState.composer != nil {
				t.Fatalf("c on the summary opened a composer or scheduled work (cmd %v)", cmd != nil)
			}
			if status := ansi.Strip(m.viewStatusBar()); !strings.Contains(status, "Select a current source line to add a note") {
				t.Fatalf("status bar = %q, want the source line message", status)
			}
			if files := ledgerFiles(t, configDir); len(files) != 0 {
				t.Fatalf("c on the summary created a ledger: %v", files)
			}
		})
	}
}

func TestPullRequestNoteOnDeletedFileShowsMessageAndChangesNothing(t *testing.T) {
	store, configDir := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile + prGoneFile}, WithNoteStore(store, nil))
	m, cmd := sendKey(m, "j") // main.go -> gone.go
	m = deepDrain(t, m, cmd)
	m = focusSelectedPatch(t, m)
	if path, _ := m.selectedPatchPath(); path != "gone.go" || m.patchViewport == nil {
		t.Fatalf("selected %q, viewport loaded %v", path, m.patchViewport != nil)
	}

	m, cmd = sendKey(m, "c")
	if cmd != nil || m.noteState.composer != nil {
		t.Fatalf("c on a deleted file opened a composer or scheduled work (cmd %v)", cmd != nil)
	}
	if status := ansi.Strip(m.viewStatusBar()); !strings.Contains(status, "Select a current source line to add a note") {
		t.Fatalf("status bar = %q, want the source line message", status)
	}
	if files := ledgerFiles(t, configDir); len(files) != 0 {
		t.Fatalf("c on a deleted file created a ledger: %v", files)
	}
}

func TestPullRequestKeepsWorktreeOnlyKeysDisabled(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	discarder := &mockDiscarder{}
	m, snapshots := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(store, nil), WithFileDiscarder(discarder))
	loads := snapshots.loads
	basis := m.State.CompareBasis

	for _, key := range []string{"W", "b", "o", "X"} {
		for _, focus := range []model.Pane{model.PaneFiles, model.PanePatch} {
			m.State.FocusPane = focus
			next, cmd := sendKey(m, key)
			if cmd != nil {
				t.Errorf("%s with %s focus scheduled work", key, focus)
			}
			if next.State.IgnoreWhitespace || next.State.CompareBasis != basis || next.State.ConfirmDiscard || next.refreshErr != "" || next.State.RefreshInFlight {
				t.Errorf("%s with %s focus changed state: whitespace=%v basis=%q confirm=%v refreshErr=%q refreshing=%v",
					key, focus, next.State.IgnoreWhitespace, next.State.CompareBasis, next.State.ConfirmDiscard, next.refreshErr, next.State.RefreshInFlight)
			}
		}
	}
	if snapshots.loads != loads || len(discarder.calls) != 0 {
		t.Fatalf("worktree-only keys reached the loaders: loads %d -> %d, discards %v", loads, snapshots.loads, discarder.calls)
	}
}

func TestPullRequestWithoutNoteStoreKeepsNoteKeysInert(t *testing.T) {
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile})
	m = focusSelectedPatch(t, m)
	focus := m.State.FocusPane

	for _, key := range []string{"c", "e", "R", "d", "{", "}"} {
		next, cmd := sendKey(m, key)
		if cmd != nil || next.noteState.composer != nil || next.noteState.confirmDelete || next.noteState.err != "" || next.State.FocusPane != focus {
			t.Errorf("%s with no note store was not inert: cmd=%v composer=%v confirm=%v err=%q focus=%s",
				key, cmd != nil, next.noteState.composer != nil, next.noteState.confirmDelete, next.noteState.err, next.State.FocusPane)
		}
	}
}

func TestNoteHintsAppearOnlyWhereNotesAreAvailable(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	withStore, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(store, nil))
	withoutStore, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile})
	unavailable, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(nil, errors.New("config unavailable")))
	local := notePatchModel() // a worktree review, as before

	for name, test := range map[string]struct {
		m    Model
		want bool
	}{
		"pull request with a store":       {withStore, true},
		"pull request without a store":    {withoutStore, false},
		"pull request, notes unavailable": {unavailable, false},
		"worktree review":                 {local, true},
	} {
		footer := test.m.patchFooter()
		if footer == "" {
			t.Errorf("%s: no footer to inspect", name)
		}
		if got := strings.Contains(footer, "c note"); got != test.want {
			t.Errorf("%s: footer %q shows the c note hint = %v, want %v", name, footer, got, test.want)
		}
		if got := strings.Contains(footer, "}/{ navigate"); got != test.want {
			t.Errorf("%s: footer %q shows the }/{ hint = %v, want %v", name, footer, got, test.want)
		}
	}
}

const noteSetupFailure = "neither $XDG_CONFIG_HOME nor $HOME are defined"

// unavailableNotesModel opens a pull request review whose note store could not
// be opened. Options can come in either order, so noteStoreFirst puts
// WithNoteStore before WithPullRequest.
func unavailableNotesModel(t *testing.T, noteStoreFirst bool, diffs ...string) (Model, *prSnapshots) {
	t.Helper()
	patches, err := diff.ParsePullRequestDiff(diffs[0])
	if err != nil {
		t.Fatal(err)
	}
	snapshots := &prSnapshots{diffs: diffs, next: 1}
	opts := []ModelOption{WithPatchLoader(patches), WithPullRequest("owner/example-app#123", snapshots.load)}
	if noteStoreFirst {
		opts = append([]ModelOption{WithNoteStore(nil, errors.New(noteSetupFailure))}, opts...)
	} else {
		opts = append(opts, WithNoteStore(nil, errors.New(noteSetupFailure)))
	}
	state := model.AppState{
		Files:         patches.Files(),
		FocusPane:     model.PaneFiles,
		Layout:        model.LayoutSplit,
		PatchDiffMode: model.PatchDiffModeUnified,
		Patches:       make(map[string]model.PatchLoadState),
	}
	updated, cmd := NewModel(state, opts...).Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return deepDrain(t, updated.(Model), cmd), snapshots
}

// A pull request review that cannot open its notes is otherwise a plain
// review: the setup failure must not take over the status bar for good.
func TestPullRequestWithUnavailableNotesKeepsItsStatusBar(t *testing.T) {
	for _, noteStoreFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("note store option first=%v", noteStoreFirst), func(t *testing.T) {
			m, snapshots := unavailableNotesModel(t, noteStoreFirst, prMainFile, prMainTrimmed)
			bar := ansi.Strip(m.viewStatusBar())
			for _, want := range []string{"owner/example-app#123", "1 files"} {
				if !strings.Contains(bar, want) {
					t.Errorf("status bar %q does not show %q", bar, want)
				}
			}
			if strings.Contains(bar, "notes unavailable") {
				t.Errorf("status bar %q is taken over by the notes setup failure", bar)
			}

			snapshots.err = errors.New("github is unreachable")
			m, refresh := sendKey(m, "r")
			if bar := ansi.Strip(m.viewStatusBar()); !strings.Contains(bar, "Refreshing owner/example-app#123") {
				t.Errorf("status bar %q does not show the refresh in flight", bar)
			}
			m = deepDrain(t, m, refresh)
			if bar := ansi.Strip(m.viewStatusBar()); !strings.Contains(bar, "refresh failed: github is unreachable") {
				t.Errorf("status bar %q does not show the failed refresh", bar)
			}
		})
	}
}

// The note keys stay inert in such a review, except that c, the key a user
// reaches for, says why instead of doing nothing, until the next key press.
func TestPullRequestWithUnavailableNotesSaysWhyOnC(t *testing.T) {
	for _, noteStoreFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("note store option first=%v", noteStoreFirst), func(t *testing.T) {
			m, _ := unavailableNotesModel(t, noteStoreFirst, prMainFile)
			m = focusSelectedPatch(t, m)

			for _, key := range []string{"e", "R", "d", "{", "}"} {
				next, cmd := sendKey(m, key)
				if cmd != nil || next.noteState.composer != nil || next.noteState.confirmDelete || next.noteState.err != "" {
					t.Errorf("%s was not inert: cmd=%v composer=%v confirm=%v err=%q",
						key, cmd != nil, next.noteState.composer != nil, next.noteState.confirmDelete, next.noteState.err)
				}
			}

			next, cmd := sendKey(m, "c")
			if cmd != nil || next.noteState.composer != nil {
				t.Fatalf("c opened a composer or scheduled work (cmd %v)", cmd != nil)
			}
			if bar := ansi.Strip(next.viewStatusBar()); !strings.Contains(bar, "notes unavailable: "+noteSetupFailure) {
				t.Fatalf("status bar = %q, want the reason notes are unavailable", bar)
			}

			next, _ = sendKey(next, "j")
			bar := ansi.Strip(next.viewStatusBar())
			if strings.Contains(bar, "notes unavailable") || !strings.Contains(bar, "owner/example-app#123") {
				t.Fatalf("the reason outlived the next key press: status bar = %q", bar)
			}
		})
	}
}

func TestPullRequestWithUnavailableNotesKeepsTheChangedFileJump(t *testing.T) {
	m, _ := unavailableNotesModel(t, false, prMainFile, prMainFile+prOtherFile)
	m, refresh := sendKey(m, "r") // the refreshed pull request adds other.go
	m = deepDrain(t, m, refresh)
	m = focusSelectedPatch(t, m)

	m, _ = sendKey(m, "]")
	m, cmd := sendKey(m, "c")
	if bar := ansi.Strip(m.viewStatusBar()); strings.Contains(bar, "notes unavailable") {
		t.Fatalf("the c of ]c was taken for a note key: status bar = %q", bar)
	}
	m = deepDrain(t, m, cmd)
	if path, _ := m.selectedPatchPath(); path != "other.go" {
		t.Fatalf("]c selected %q, want the changed file other.go", path)
	}
}

// A worktree review keeps reporting a notes setup failure in its status bar
// until a note action replaces it.
func TestWorktreeReviewKeepsReportingUnavailableNotes(t *testing.T) {
	m := NewModel(sampleState(), WithNoteStore(nil, errors.New(noteSetupFailure)))
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = updated.(Model)

	want := "notes unavailable: " + noteSetupFailure
	if bar := ansi.Strip(m.viewStatusBar()); !strings.Contains(bar, want) {
		t.Fatalf("status bar = %q, want %q", bar, want)
	}
	m, _ = sendKey(m, "j")
	if bar := ansi.Strip(m.viewStatusBar()); !strings.Contains(bar, want) {
		t.Fatalf("a key press cleared the setup failure: status bar = %q", bar)
	}

	m.State.FocusPane = model.PanePatch
	m, _ = sendKey(m, "c")
	if bar := ansi.Strip(m.viewStatusBar()); !strings.Contains(bar, "Notes are unavailable") || strings.Contains(bar, noteSetupFailure) {
		t.Fatalf("c in a worktree review: status bar = %q, want the plain unavailable message", bar)
	}
}

// noteMessageModel opens a pull request review with working notes and a
// description, with file-list focus, and puts the cursor on the summary row, on
// a changed file or on the Notes row. The Notes row needs withNotes: an open
// note and a resolved one, which is listed there rather than shown inline.
func noteMessageModel(t *testing.T, place string, withNotes bool) Model {
	t.Helper()
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(store, nil), WithPullRequestDescription("Adds the import."))
	if withNotes {
		addPullRequestNote(t, m, "main.go", 4, "an open note")
		done := addPullRequestNote(t, m, "main.go", 2, "a resolved note")
		resolved := notes.StateResolved
		if _, err := store.Edit(done.ID, notes.EditInput{State: &resolved}); err != nil {
			t.Fatal(err)
		}
		m = reloadNotes(t, m)
	}
	onPlace := func(m Model) bool {
		row, ok := m.currentFileTreeRow()
		switch place {
		case "summary row":
			return m.prSummarySelected()
		case "changed-file row":
			return ok && row.Kind == panes.FileTreeRowFile
		default:
			return ok && row.Kind == panes.FileTreeRowNotes
		}
	}
	for range 4 {
		if onPlace(m) {
			break
		}
		next, cmd := sendKey(m, "j")
		m = deepDrain(t, next, cmd)
	}
	if !onPlace(m) || m.State.FocusPane != model.PaneFiles {
		t.Fatalf("the cursor is not on the %s with file-list focus (focus %s)", place, m.State.FocusPane)
	}
	return m
}

// In a pull request review the status bar carries the pull request and the
// refresh state, so a note message lasts until the next key press instead of
// covering them.
func TestPullRequestNoteMessagesLastUntilTheNextKey(t *testing.T) {
	type pressed struct {
		place     string
		withNotes bool
		key, want string // want is the message the key leaves, if any
	}
	cases := []pressed{{"summary row", false, "c", "Select a current source line to add a note"}}
	for _, place := range []string{"summary row", "changed-file row"} {
		cases = append(cases,
			pressed{place, false, "e", "Select a note to edit"},
			pressed{place, false, "R", "Select an open note to resolve"},
			pressed{place, false, "d", "Select a note to delete"},
			pressed{place, false, "{", "No notes"},
			pressed{place, false, "}", "No notes"},
		)
	}
	cases = append(cases,
		pressed{"changed-file row", false, "c", ""},
		pressed{"Notes row", true, "c", ""},
		pressed{"Notes row", true, "e", "Select a note to edit"},
		pressed{"Notes row", true, "R", "Select an open note to resolve"},
		pressed{"Notes row", true, "d", "Select a note to delete"},
	)
	for _, c := range cases {
		t.Run(c.place+"/"+c.key, func(t *testing.T) {
			m, _ := sendKey(noteMessageModel(t, c.place, c.withNotes), c.key)
			if m.noteState.err != c.want {
				t.Fatalf("%s left the message %q, want %q", c.key, m.noteState.err, c.want)
			}
			if bar := ansi.Strip(m.viewStatusBar()); c.want != "" && !strings.Contains(bar, c.want) {
				t.Fatalf("status bar after %s = %q, want the message %q", c.key, bar, c.want)
			}

			m, _ = sendKey(m, "j")
			bar := ansi.Strip(m.viewStatusBar())
			if m.noteState.err != "" || !strings.Contains(bar, "owner/example-app#123") || !strings.Contains(bar, "1 files") {
				t.Fatalf("after the next key: note message %q, status bar %q; want no message, the pull request and the file count", m.noteState.err, bar)
			}
		})
	}
}

func TestPullRequestRefreshReplacesANoteMessageOnTheStatusBar(t *testing.T) {
	const advice = "Select a current source line to add a note"
	m, _ := sendKey(noteMessageModel(t, "summary row", false), "c")
	if m.noteState.err != advice {
		t.Fatalf("c on the summary left the message %q, want %q", m.noteState.err, advice)
	}

	m, refresh := sendKey(m, "r")
	if bar := ansi.Strip(m.viewStatusBar()); !strings.Contains(bar, "Refreshing owner/example-app#123") || strings.Contains(bar, advice) {
		t.Fatalf("status bar after r = %q, want the refresh in flight and not the old message", bar)
	}
	m = deepDrain(t, m, refresh)
	if bar := ansi.Strip(m.viewStatusBar()); m.noteState.err != "" || !strings.Contains(bar, "owner/example-app#123") || !strings.Contains(bar, "1 files") {
		t.Fatalf("after the refresh: note message %q, status bar %q; want no message, the pull request and the file count", m.noteState.err, bar)
	}
}

// A failed save is the one note message that outlasts the next key, for as
// long as its composer is open: the composer's keys never reach the key
// prologue that clears note messages.
func TestPullRequestFailedSaveStaysOnTheStatusBarWhileItsComposerIsOpen(t *testing.T) {
	store, configDir := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(store, nil))
	m = focusSelectedPatch(t, m)
	m, _ = sendKey(m, "j") // import "os"
	m, _ = sendKey(m, "c")
	if m.noteState.composer == nil {
		t.Fatal("c did not open a composer")
	}
	m = sendNoteKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a note")})

	// Make the ledger unwritable: a file stands where its directory belongs.
	notesDir := filepath.Join(configDir, "scry", "notes")
	if err := os.MkdirAll(notesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "v1"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	m = saveNoteComposer(t, m)
	failure := m.noteState.err
	if m.noteState.composer == nil || !strings.HasPrefix(failure, "note action failed:") {
		t.Fatalf("after the failed save: composer open %v, message %q", m.noteState.composer != nil, failure)
	}

	for _, key := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("x")},
		{Type: tea.KeyLeft},
		{Type: tea.KeyBackspace},
	} {
		m = sendNoteKey(m, key)
		if bar := ansi.Strip(m.viewStatusBar()); m.noteState.composer == nil || m.noteState.err != failure || !strings.Contains(bar, "note action failed:") {
			t.Fatalf("after %v in the composer: open %v, message %q, status bar %q; want the failed save still shown", key, m.noteState.composer != nil, m.noteState.err, bar)
		}
	}
}

// A worktree review keeps a note message until a note action replaces it,
// whatever keys come in between.
func TestWorktreeReviewKeepsItsNoteMessagesAfterTheNextKey(t *testing.T) {
	for key, want := range map[string]string{
		"e": "Select a note to edit",
		"R": "Select an open note to resolve",
		"d": "Select a note to delete",
		"}": "No notes",
	} {
		t.Run(key, func(t *testing.T) {
			updated, _ := NewModel(sampleState(), WithNoteStore(noteActionStore(t), nil)).Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			m, _ := sendKey(updated.(Model), key)
			if m.noteState.err != want {
				t.Fatalf("%s left the message %q, want %q", key, m.noteState.err, want)
			}

			m, _ = sendKey(m, "j")
			if bar := ansi.Strip(m.viewStatusBar()); m.noteState.err != want || !strings.Contains(bar, want) {
				t.Fatalf("a key press cleared the message: note message %q, status bar %q; want %q", m.noteState.err, bar, want)
			}
		})
	}
}

func TestPullRequestHelpListsNoteKeysButNotWorktreeKeys(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	withStore, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(store, nil))
	withoutStore, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile})

	help := withStore.viewHelp()
	for _, want := range []string{"}/{ note navigation", "c/e/R/d", "Alt+Enter submit", "Ctrl+G"} {
		if !strings.Contains(help, want) {
			t.Errorf("help with notes should contain %q", want)
		}
	}
	for _, worktreeOnly := range []string{"toggle whitespace ignore", "open file in nvim", "cycle diff basis", "discard selected file's changes"} {
		if strings.Contains(help, worktreeOnly) {
			t.Errorf("pull request help should not offer %q", worktreeOnly)
		}
	}

	help = withoutStore.viewHelp()
	for _, absent := range []string{"c/e/R/d", "note navigation", "Alt+Enter"} {
		if strings.Contains(help, absent) {
			t.Errorf("help without notes should not mention %q", absent)
		}
	}
	if !strings.Contains(help, "n/p       next/previous hunk") {
		t.Errorf("help without notes lost the hunk keys:\n%s", help)
	}
}

func TestPullRequestInitialLoadVerifiesNotesAgainstTheDiff(t *testing.T) {
	store, configDir := newPullRequestNoteStore(t)
	first, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile + prOtherFile}, WithNoteStore(store, nil))
	kept := addPullRequestNote(t, first, "main.go", 2, "kept")
	changed := addPullRequestNote(t, first, "other.go", 3, "changed")

	// A later run on the same pull request, after other.go was rewritten.
	reopened := openPullRequestNoteStore(t, configDir)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile + prOtherRewritten}, WithNoteStore(reopened, nil))

	states := noteStates(t, reopened)
	if states[kept.ID] != notes.StateOpen || states[changed.ID] != notes.StateStale {
		t.Fatalf("states after reopening = %v, want kept open and changed stale", states)
	}
	if got := m.inactiveNoteCount(); got != 1 {
		t.Fatalf("Notes view lists %d notes, want the 1 stale note", got)
	}
}

func TestPullRequestRefreshVerifiesNotesAgainstTheNewDiff(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, snapshots := pullRequestNoteModel(t, model.LayoutSplit,
		[]string{prMainFile + prOtherFile + prUtilFile, prMainTrimmed + prOtherRewritten},
		WithNoteStore(store, nil), WithPullRequestDescription("Adds a helper."))
	kept := addPullRequestNote(t, m, "main.go", 2, "kept")
	// Limitation: main.go:4 may still exist, but the refreshed diff no longer
	// shows it and only visible lines can be verified, so its note goes stale.
	trimmed := addPullRequestNote(t, m, "main.go", 4, "line left the diff")
	changed := addPullRequestNote(t, m, "other.go", 3, "text changed")
	removed := addPullRequestNote(t, m, "util.go", 2, "file left the diff")
	resolved := addPullRequestNote(t, m, "main.go", 1, "already resolved")
	state := notes.StateResolved
	if _, err := store.Edit(resolved.ID, notes.EditInput{State: &state}); err != nil {
		t.Fatal(err)
	}
	m = reloadNotes(t, m)
	if got := len(m.attachedNotes("main.go")); got != 2 {
		t.Fatalf("before refresh main.go shows %d inline notes, want kept and trimmed", got)
	}

	m, refresh := sendKey(m, "r")
	m = deepDrain(t, m, refresh)
	if snapshots.loads != 1 || m.State.RefreshInFlight {
		t.Fatalf("refresh loaded %d snapshots, in flight %v", snapshots.loads, m.State.RefreshInFlight)
	}

	want := map[string]notes.State{
		kept.ID:     notes.StateOpen,
		trimmed.ID:  notes.StateStale,
		changed.ID:  notes.StateStale,
		removed.ID:  notes.StateStale,
		resolved.ID: notes.StateResolved,
	}
	for id, state := range noteStates(t, store) {
		if want[id] != state {
			t.Errorf("stored note %s = %s, want %s", id, state, want[id])
		}
	}
	// The model shows what was stored: one inline note, the rest in Notes.
	if attached := m.attachedNotes("main.go"); len(attached) != 1 || attached[0].ID != kept.ID {
		t.Fatalf("main.go inline notes = %#v, want only the kept note", attached)
	}
	rows := m.fileTreeProjection().Rows
	if rows[0].Kind != panes.FileTreeRowPRSummary || rows[len(rows)-1].Kind != panes.FileTreeRowNotes {
		t.Fatalf("rows should run from the PR summary to the Notes row: %#v", rows)
	}
	if got := m.fileListOpts().NoteCount; got != 4 {
		t.Fatalf("Notes row counts %d notes, want 3 stale and 1 resolved", got)
	}
	m.setFileTreeCursor(len(rows) - 1)
	notesView := ansi.Strip(m.renderPatch(100, 40, 100))
	for _, body := range []string{"line left the diff", "text changed", "file left the diff", "already resolved"} {
		if !strings.Contains(notesView, body) {
			t.Errorf("Notes view is missing %q:\n%s", body, notesView)
		}
	}
}

func TestPullRequestRefreshStalesNotesOnFilesItCanNoLongerShow(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile + prOtherFile, prMainFile + prBinaryOther}, WithNoteStore(store, nil))
	note := addPullRequestNote(t, m, "other.go", 3, "now binary")

	m, refresh := sendKey(m, "r")
	m = deepDrain(t, m, refresh)
	if got := noteStates(t, store)[note.ID]; got != notes.StateStale {
		t.Fatalf("note on a file that turned binary = %s, want stale", got)
	}
}

func TestPullRequestRefreshToAnEmptyDiffStalesNotes(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile, ""}, WithNoteStore(store, nil))
	note := addPullRequestNote(t, m, "main.go", 2, "everything was reverted")

	// Step the refresh by hand: a refresh that never re-checks the notes would
	// leave them loading, and draining its spinner ticks would never end.
	m, refresh := sendKey(m, "r")
	loaded, ok := findMsg[MetadataLoadedMsg](execAndCollect(refresh))
	if !ok {
		t.Fatal("the refresh loaded no snapshot")
	}
	updated, noteCheck := m.Update(loaded)
	m = updated.(Model)
	checked, ok := findMsg[notesLoadedMsg](execAndCollect(noteCheck))
	if !ok {
		t.Fatal("a refresh to an empty diff did not re-check the notes")
	}
	updated, _ = m.Update(checked)
	m = updated.(Model)
	if len(m.State.Files) != 0 {
		t.Fatalf("refreshed pull request still lists %d files", len(m.State.Files))
	}
	if got := noteStates(t, store)[note.ID]; got != notes.StateStale {
		t.Fatalf("note after the diff emptied = %s, want stale", got)
	}
	if got := m.inactiveNoteCount(); got != 1 {
		t.Fatalf("Notes view lists %d notes, want the stale one", got)
	}
}

// The refresh re-checks notes through the same tracked load as every other
// check, so the model knows when that check is pending and which results are
// current. Both tests step the refresh by hand: while notes stay loading,
// draining the spinner's ticks would never end.

func TestPullRequestRefreshNoteCheckIsReportedLoading(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile, prMainTrimmed}, WithNoteStore(store, nil))
	addPullRequestNote(t, m, "main.go", 4, "leaves the diff")
	if m.noteState.loading {
		t.Fatal("notes are loading before the refresh starts")
	}

	m, refresh := sendKey(m, "r")
	loaded, ok := findMsg[MetadataLoadedMsg](execAndCollect(refresh))
	if !ok {
		t.Fatal("the refresh loaded no snapshot")
	}
	updated, noteCheck := m.Update(loaded)
	m = updated.(Model)
	// The new diff is in; the check of the notes against it has not run yet.
	if !m.noteState.loading {
		t.Fatal("notes are not reported as loading while the refresh's note check is pending")
	}

	checked, ok := findMsg[notesLoadedMsg](execAndCollect(noteCheck))
	if !ok {
		t.Fatal("the refresh did not check the notes")
	}
	updated, _ = m.Update(checked)
	m = updated.(Model)
	if m.noteState.loading {
		t.Fatal("notes are still loading after the refresh's note check landed")
	}
}

func TestPullRequestRefreshNoteCheckIgnoresEarlierChecks(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile, prMainTrimmed}, WithNoteStore(store, nil))
	note := addPullRequestNote(t, m, "main.go", 4, "leaves the diff")

	// A check starts against the current diff, where the note is open, and is
	// still in flight when the refresh arrives.
	earlier, ok := findMsg[notesLoadedMsg](execAndCollect(m.startNoteLoad()))
	if !ok {
		t.Fatal("the earlier note check produced no result")
	}

	m, refresh := sendKey(m, "r")
	loaded, ok := findMsg[MetadataLoadedMsg](execAndCollect(refresh))
	if !ok {
		t.Fatal("the refresh loaded no snapshot")
	}
	updated, noteCheck := m.Update(loaded)
	m = updated.(Model)
	current, ok := findMsg[notesLoadedMsg](execAndCollect(noteCheck))
	if !ok {
		t.Fatal("the refresh did not check the notes")
	}
	updated, _ = m.Update(current)
	m = updated.(Model)
	want := []string{fmt.Sprintf("%s %s", note.ID, notes.StateStale)}
	if got := noteSummary(m.noteState.items); !slices.Equal(got, want) {
		t.Fatalf("notes after the refresh = %v, want %v", got, want)
	}

	// The earlier check finishes last. It saw the previous diff, so neither its
	// notes nor a failure of its own may replace what the refresh found.
	updated, _ = m.Update(earlier)
	m = updated.(Model)
	failed := earlier
	failed.notes, failed.err = nil, errors.New("note ledger is busy")
	updated, _ = m.Update(failed)
	m = updated.(Model)
	if got := noteSummary(m.noteState.items); !slices.Equal(got, want) {
		t.Errorf("an earlier check replaced the refreshed notes: %v, want %v", got, want)
	}
	if m.noteState.err != "" {
		t.Errorf("an earlier check's failure was shown: %q", m.noteState.err)
	}
}

// A worktree refresh starts its note check along with the refresh. The new file
// list must not start a second one, which would discard the first's result.
func TestWorktreeRefreshStartsExactlyOneNoteCheck(t *testing.T) {
	m := NewModel(sampleState(), WithMetadataLoader(&mockMetadataLoader{files: sampleFiles()}), WithNoteStore(noteActionStore(t), nil))
	m = settleNotes(m)
	before := m.noteState.generation

	m, refresh := sendKey(m, "r")
	if m.noteState.generation != before+1 || !m.noteState.loading {
		t.Fatalf("after r: note generation %d -> %d, loading %v; want one new check started", before, m.noteState.generation, m.noteState.loading)
	}
	msgs := execAndCollect(refresh)
	metadata, ok := findMsg[MetadataLoadedMsg](msgs)
	if !ok {
		t.Fatal("the refresh loaded no file list")
	}
	checked, ok := findMsg[notesLoadedMsg](msgs)
	if !ok {
		t.Fatal("the refresh did not check the notes")
	}

	updated, cmd := m.Update(metadata)
	m = updated.(Model)
	if m.noteState.generation != before+1 {
		t.Fatalf("note generation after the new file list = %d, want %d: it started another check", m.noteState.generation, before+1)
	}
	if _, again := findMsg[notesLoadedMsg](execAndCollect(cmd)); again {
		t.Fatal("the new file list started another note check")
	}

	updated, _ = m.Update(checked)
	if m = updated.(Model); m.noteState.loading {
		t.Fatal("the refresh's own note check was discarded as out of date")
	}
}

func TestPullRequestRefreshFailureLeavesNotesAlone(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, snapshots := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile, prMainTrimmed}, WithNoteStore(store, nil))
	note := addPullRequestNote(t, m, "main.go", 4, "would go stale")
	m = reloadNotes(t, m)
	snapshots.err = errors.New("gh unavailable")

	m, refresh := sendKey(m, "r")
	m = deepDrain(t, m, refresh)
	if !strings.Contains(m.refreshErr, "gh unavailable") {
		t.Fatalf("refresh error = %q", m.refreshErr)
	}
	if got := noteStates(t, store)[note.ID]; got != notes.StateOpen {
		t.Fatalf("a failed refresh changed the note to %s", got)
	}
	if m.noteState.loading {
		t.Fatal("a failed refresh left notes loading")
	}
}

type failingPatchLoader struct{ err error }

func (f failingPatchLoader) LoadPatch(context.Context, model.ResolvedCompare, string, model.FileStatus, bool) (model.FilePatch, error) {
	return model.FilePatch{}, f.err
}

func TestPullRequestRefreshKeepsNotesWhenTheDiffCannotBeRead(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	patches, err := diff.ParsePullRequestDiff(prMainFile)
	if err != nil {
		t.Fatal(err)
	}
	state := model.AppState{Files: patches.Files(), FocusPane: model.PaneFiles, Layout: model.LayoutSplit, Patches: make(map[string]model.PatchLoadState)}
	load := func(context.Context) (PatchLoader, []model.FileSummary, *string, error) {
		return failingPatchLoader{errors.New("corrupt patch")}, patches.Files(), nil, nil
	}
	m := settleNotes(NewModel(state, WithPatchLoader(patches), WithPullRequest("owner/example-app#123", load), WithNoteStore(store, nil)))
	updated, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = deepDrain(t, updated.(Model), cmd)
	note := addPullRequestNote(t, m, "main.go", 2, "keep me")

	m, refresh := sendKey(m, "r")
	m = deepDrain(t, m, refresh)
	if got := noteStates(t, store)[note.ID]; got != notes.StateOpen {
		t.Fatalf("an unreadable diff staled the note: %s", got)
	}
	if !strings.Contains(m.noteState.err, "corrupt patch") {
		t.Fatalf("note error = %q, want the read failure", m.noteState.err)
	}
}

// A note is saved against the diff it was composed on. If a refresh dropped its
// line from the diff meanwhile, the save still succeeds and the sync that
// follows stales the note, instead of losing the text.
func TestPullRequestNoteOnALineThatLeftTheDiffWhileComposingGoesStale(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile, prMainTrimmed}, WithNoteStore(store, nil))
	m = focusSelectedPatch(t, m)
	for range 3 {
		m, _ = sendKey(m, "j") // line 4
	}
	m, refresh := sendKey(m, "r")
	m, _ = sendKey(m, "c")
	if m.noteState.composer == nil || m.noteState.composer.line != 4 {
		t.Fatalf("composer = %#v", m.noteState.composer)
	}
	m = sendNoteKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("late note")})
	m = deepDrain(t, m, refresh) // the new snapshot arrives while composing

	m = saveNoteComposer(t, m)
	if m.noteState.composer != nil || m.noteState.err != "" {
		t.Fatalf("after the save: composer open %v, error %q", m.noteState.composer != nil, m.noteState.err)
	}
	items, err := store.List(nil)
	if err != nil || len(items) != 1 {
		t.Fatalf("stored notes = %#v, %v; want the late note", items, err)
	}
	if note := items[0]; note.Body != "late note" || note.Line != 4 || note.State != notes.StateStale || note.LineFingerprint != lineSum("    updated()") {
		t.Fatalf("stored note = %#v, want stale on line 4 with the hash of the line it was written on", note)
	}
}

// The line a note is written on is the one the user saw. A refresh that lands
// while composing may put other text on that line number, and the save must
// still fingerprint what was written on, so the sync that follows stales it.
func TestPullRequestNoteKeepsTheDiffItWasComposedOnWhenARefreshLands(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile, prMainFmtInserted}, WithNoteStore(store, nil))
	changed := addPullRequestNote(t, m, "main.go", 4, "line 4 changes with the refresh")
	m = reloadNotes(t, m)
	m = focusSelectedPatch(t, m)
	m, _ = sendKey(m, "j") // package main -> import "os"

	m, refresh := sendKey(m, "r")
	m, _ = sendKey(m, "c")
	if m.noteState.composer == nil || m.noteState.composer.file != "main.go" || m.noteState.composer.line != 2 {
		t.Fatalf("composer = %#v, want one on main.go:2", m.noteState.composer)
	}
	m = sendNoteKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("about the os import")})
	m = deepDrain(t, m, refresh) // the new diff arrives while composing
	if m.noteState.composer == nil || m.noteState.composer.input.Value() != "about the os import" {
		t.Fatalf("the refresh disturbed the composer: %#v", m.noteState.composer)
	}
	// A refresh re-checks the notes whether or not a note is being composed.
	if got := noteStates(t, store)[changed.ID]; got != notes.StateStale {
		t.Fatalf("a note on a line the refresh changed = %s, want stale", got)
	}

	m = saveNoteComposer(t, m)
	items, err := store.List(nil)
	if err != nil || len(items) != 2 {
		t.Fatalf("stored notes = %#v, %v; want the earlier note and the new one", items, err)
	}
	var saved notes.Note
	for _, note := range items {
		if note.Body == "about the os import" {
			saved = note
		}
	}
	if saved.File != "main.go" || saved.Line != 2 {
		t.Fatalf("saved note = %#v, want one on main.go:2", saved)
	}
	if want := lineSum(`import "os"`); saved.LineFingerprint != want {
		t.Fatalf("fingerprint = %q, want %q, the hash of the line the note was written on (the new line 2 is import \"fmt\")", saved.LineFingerprint, want)
	}
	if saved.State != notes.StateStale {
		t.Fatalf("saved note = %s, want stale: line 2 holds other text in the new diff", saved.State)
	}
	if attached := m.attachedNotes("main.go"); len(attached) != 0 {
		t.Fatalf("a stale note is shown inline: %#v", attached)
	}
}

func TestPullRequestNotesWorkWithPathFilterAndNotesRow(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile + prOtherFile + prUtilFile}, WithNoteStore(store, nil), WithPullRequestDescription("Adds a helper."))
	open := addPullRequestNote(t, m, "main.go", 2, "open note")
	stale := addPullRequestNote(t, m, "util.go", 2, "stale note")
	staleState := notes.StateStale
	if _, err := store.Edit(stale.ID, notes.EditInput{State: &staleState}); err != nil {
		t.Fatal(err)
	}
	m = reloadNotes(t, m)

	m, _ = sendKey(m, "f")
	m, _ = sendKey(m, "main")
	m, cmd := sendKey(m, "enter")
	m = deepDrain(t, m, cmd)
	rows := m.fileTreeProjection().Rows
	if len(rows) != 2 || rows[0].Path != "main.go" || rows[1].Kind != panes.FileTreeRowNotes {
		t.Fatalf("filtered rows = %#v, want main.go and the Notes row", rows)
	}

	m, cmd = sendKey(m, "}")
	m = deepDrain(t, m, cmd)
	if m.noteState.selectedID != open.ID || m.State.FocusPane != model.PanePatch {
		t.Fatalf("} selected %q with focus %s, want the open note in the patch", m.noteState.selectedID, m.State.FocusPane)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "open note") {
		t.Fatalf("open note is not shown inline under the filter:\n%s", view)
	}

	m, cmd = sendKey(m, "R") // resolve moves it to the Notes view
	m = deepDrain(t, m, cmd)
	if got := noteStates(t, store)[open.ID]; got != notes.StateResolved {
		t.Fatalf("R left the note %s", got)
	}
	if got := m.fileListOpts().NoteCount; got != 2 {
		t.Fatalf("Notes row counts %d, want 2", got)
	}

	m, cmd = sendKey(m, "}")
	m = deepDrain(t, m, cmd)
	if row, ok := m.currentFileTreeRow(); !ok || row.Kind != panes.FileTreeRowNotes || m.noteState.selectedID != open.ID {
		t.Fatalf("} should select the resolved note in the Notes view, got row %#v selected %q", row, m.noteState.selectedID)
	}

	m, _ = sendKey(m, "e") // edit
	m = sendNoteKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" edited")})
	m = saveNoteComposer(t, m)
	items, err := store.List(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, note := range items {
		if note.ID == open.ID && note.Body != "open note edited" {
			t.Fatalf("edited body = %q", note.Body)
		}
	}

	m, _ = sendKey(m, "d")
	m, cmd = sendKey(m, "y")
	m = deepDrain(t, m, cmd)
	if _, err := store.Remove(open.ID); err == nil {
		t.Fatal("d, y did not delete the selected note")
	}
	if got := noteStates(t, store); len(got) != 1 || got[stale.ID] != notes.StateStale {
		t.Fatalf("remaining notes = %v, want only the stale note", got)
	}
}

func TestSetNoteStoreKeepsStateOnlyForTheSameScope(t *testing.T) {
	configDir := t.TempDir()
	open := func(number int) *notes.Store {
		store, err := notes.NewPullRequestStore(notes.PullRequest{Host: "github.com", Owner: "owner", Repo: "example-app", Number: number}, configDir)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	m := NewModel(sampleState(), WithNoteStore(open(1), nil))
	m.noteState.items = []notes.Note{uiNote("note", "main.go", 1, notes.StateOpen, "body")}

	m.setNoteStore(open(1), nil)
	if len(m.noteState.items) != 1 {
		t.Fatal("reopening the same pull request dropped its loaded notes")
	}
	m.setNoteStore(open(2), nil)
	if len(m.noteState.items) != 0 {
		t.Fatal("another pull request kept the previous pull request's notes")
	}
}

func TestWorktreeNoteStoreIsNeverBoundToDiffLines(t *testing.T) {
	m := notePatchModel()
	m.noteState.store = noteActionStore(t)
	if m.diffNoteStore() != m.noteState.store {
		t.Fatal("a worktree review must anchor through the worktree files, not diff lines")
	}
	if got := NewModel(sampleState()).diffNoteStore(); got != nil {
		t.Fatalf("no store should stay nil, got %v", got)
	}
}

func TestPullRequestSummaryRowAfterViewingAFileHasNoSourceLine(t *testing.T) {
	for _, focus := range []model.Pane{model.PaneFiles, model.PanePatch} {
		t.Run(string(focus), func(t *testing.T) {
			store, configDir := newPullRequestNoteStore(t)
			m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile}, WithNoteStore(store, nil), WithPullRequestDescription("Adds the import."))
			m, cmd := sendKey(m, "j") // summary -> main.go
			m = deepDrain(t, m, cmd)
			if m.patchViewport == nil {
				t.Fatal("main.go should be loaded")
			}
			m, _ = sendKey(m, "k") // and back to the summary
			if !m.prSummarySelected() {
				t.Fatal("the PR summary should be selected again")
			}
			m.State.FocusPane = focus

			m, cmd = sendKey(m, "c")
			if cmd != nil || m.noteState.composer != nil {
				t.Fatalf("c on the summary opened a composer (cmd %v)", cmd != nil)
			}
			if status := ansi.Strip(m.viewStatusBar()); !strings.Contains(status, "Select a current source line to add a note") {
				t.Fatalf("status bar = %q, want the source line message", status)
			}
			if files := ledgerFiles(t, configDir); len(files) != 0 {
				t.Fatalf("c on the summary created a ledger: %v", files)
			}
		})
	}
}

func TestPullRequestChangedFileJumpStillUsesC(t *testing.T) {
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{prMainFile, prMainFile + prOtherFile}, WithNoteStore(store, nil))
	m, refresh := sendKey(m, "r") // the refreshed pull request adds other.go
	m = deepDrain(t, m, refresh)
	m = focusSelectedPatch(t, m)
	if path, _ := m.selectedPatchPath(); path != "main.go" {
		t.Fatalf("selected %q before the jump, want main.go", path)
	}

	m, _ = sendKey(m, "]")
	m, cmd := sendKey(m, "c")
	// Check before draining: an open composer blinks its cursor forever.
	if m.noteState.composer != nil {
		t.Fatal("the c of ]c opened a note composer")
	}
	m = deepDrain(t, m, cmd)
	if path, _ := m.selectedPatchPath(); path != "other.go" {
		t.Fatalf("]c selected %q, want the changed file other.go", path)
	}
}

// manyFileDiff is a pull request of count one-line files: pkg000/file.go, ...
func manyFileDiff(count int) string {
	var raw strings.Builder
	for i := range count {
		fmt.Fprintf(&raw, "diff --git a/pkg%03d/file.go b/pkg%03d/file.go\nindex 1111111..2222222 100644\n--- a/pkg%03d/file.go\n+++ b/pkg%03d/file.go\n@@ -1,1 +1,2 @@\n package pkg\n+// line %d\n", i, i, i, i, i)
	}
	return raw.String()
}

// pathRecordingLoader forwards to a loader and records the files it is asked for.
type pathRecordingLoader struct {
	PatchLoader
	paths []string
}

func (r *pathRecordingLoader) LoadPatch(ctx context.Context, cmp model.ResolvedCompare, path string, status model.FileStatus, ignoreWhitespace bool) (model.FilePatch, error) {
	r.paths = append(r.paths, path)
	return r.PatchLoader.LoadPatch(ctx, cmp, path, status, ignoreWhitespace)
}

func TestPullRequestNoteSyncLoadsEachNotedFileOnce(t *testing.T) {
	raw := manyFileDiff(500)
	patches, err := diff.ParsePullRequestDiff(raw)
	if err != nil {
		t.Fatal(err)
	}
	recorder := &pathRecordingLoader{PatchLoader: patches}
	store, _ := newPullRequestNoteStore(t)
	m, _ := pullRequestNoteModel(t, model.LayoutSplit, []string{raw}, WithPatchLoader(recorder), WithNoteStore(store, nil))
	for _, anchor := range []struct {
		file string
		line int
	}{
		{"pkg007/file.go", 1}, {"pkg007/file.go", 2}, {"pkg007/file.go", 2},
		{"pkg123/file.go", 2}, {"pkg123/file.go", 2}, {"pkg499/file.go", 1},
	} {
		addPullRequestNote(t, m, anchor.file, anchor.line, "note")
	}

	recorder.paths = nil
	m = reloadNotes(t, m)
	if m.noteState.err != "" {
		t.Fatalf("note error = %q", m.noteState.err)
	}
	slices.Sort(recorder.paths)
	if want := []string{"pkg007/file.go", "pkg123/file.go", "pkg499/file.go"}; !slices.Equal(recorder.paths, want) {
		t.Fatalf("a sync of 6 notes on 3 of 500 files loaded %v, want each noted file once and no other", recorder.paths)
	}
	if got := len(m.noteState.items); got != 6 {
		t.Fatalf("loaded %d notes, want 6", got)
	}
}
