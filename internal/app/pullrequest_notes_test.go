package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/config"
	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/notes"
	"github.com/alexivison/scry/internal/terminal"
	"github.com/alexivison/scry/internal/ui"
)

var examplePullRequest = config.PullRequest{Repository: "owner/example-app", Number: 123}

func pullRequestLedgers(t *testing.T, configDir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(configDir, "scry", "notes", "v1", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestNoteStoreForPullRequestKeepsOneLedgerPerPullRequest(t *testing.T) {
	configDir := t.TempDir()
	anyLine := func(string, int) (string, bool, error) { return "line text", true, nil }
	open := func(pr config.PullRequest) *notes.Store {
		t.Helper()
		store, err := noteStoreForPullRequest(pr, configDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		return store.WithLines(anyLine)
	}
	if _, err := open(examplePullRequest).Add(notes.AddInput{File: "main.go", Line: 1, Body: "kept", Author: notes.AuthorUser}); err != nil {
		t.Fatal(err)
	}

	// GitHub resolves owners and repositories case-insensitively, so must the ledger.
	if items, err := open(config.PullRequest{Repository: "Owner/Example-App", Number: 123}).List(nil); err != nil || len(items) != 1 {
		t.Fatalf("same pull request, other case: %v, %v; want the note", items, err)
	}
	for _, other := range []config.PullRequest{
		{Repository: "owner/example-app", Number: 124},
		{Repository: "owner/other-app", Number: 123},
		{Repository: "other/example-app", Number: 123},
	} {
		if items, err := open(other).List(nil); err != nil || len(items) != 0 {
			t.Errorf("%s sees %v, %v; want its own empty ledger", other, items, err)
		}
	}

	files := pullRequestLedgers(t, configDir)
	if len(files) != 1 || !strings.HasPrefix(filepath.Base(files[0]), "pr-") {
		t.Fatalf("ledgers = %v, want one pr-* file under the config dir", files)
	}
}

// Ledgers differing per pull request does not show they are keyed by the right
// identity: a store that swapped owner and repository would still keep distinct
// ledgers. The owner and repository of examplePullRequest differ, so a swapped
// pair cannot pass for the right one.
func TestNoteStoreForPullRequestRecordsTheIdentityOfThePullRequest(t *testing.T) {
	configDir := t.TempDir()
	store, err := noteStoreForPullRequest(examplePullRequest, configDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	const identity = "github.com/owner/example-app/pull/123"
	if got := store.PullRequest(); got != identity {
		t.Errorf("store identity = %q, want %q", got, identity)
	}

	anyLine := func(string, int) (string, bool, error) { return "line text", true, nil }
	if _, err := store.WithLines(anyLine).Add(notes.AddInput{File: "main.go", Line: 1, Body: "recorded", Author: notes.AuthorUser}); err != nil {
		t.Fatal(err)
	}
	ledgers := pullRequestLedgers(t, configDir)
	if len(ledgers) != 1 {
		t.Fatalf("ledgers = %v, want the one written by the note", ledgers)
	}
	raw, err := os.ReadFile(ledgers[0])
	if err != nil {
		t.Fatal(err)
	}
	var ledger struct {
		Worktree    string `json:"worktree"`
		PullRequest string `json:"pullRequest"`
	}
	if err := json.Unmarshal(raw, &ledger); err != nil {
		t.Fatalf("ledger is not JSON: %v\n%s", err, raw)
	}
	if ledger.Worktree != "" {
		t.Errorf("pull request ledger records worktree %q, want none", ledger.Worktree)
	}
	// The ledger records the identity as host/owner/repo/pull/number.
	parts := strings.Split(ledger.PullRequest, "/")
	if len(parts) != 5 || parts[3] != "pull" {
		t.Fatalf("ledger records pull request %q, want host/owner/repo/pull/number", ledger.PullRequest)
	}
	for _, field := range []struct{ name, got, want string }{
		{"host", parts[0], "github.com"},
		{"owner", parts[1], "owner"},
		{"repo", parts[2], "example-app"},
		{"number", parts[4], "123"},
	} {
		if field.got != field.want {
			t.Errorf("ledger records %s %q, want %q", field.name, field.got, field.want)
		}
	}
}

func TestNoteStoreForPullRequestReportsMissingConfigDir(t *testing.T) {
	store, err := noteStoreForPullRequest(examplePullRequest, "", errors.New("no config dir"))
	if store != nil || err == nil || !strings.Contains(err.Error(), "no config dir") {
		t.Fatalf("store = %v, error = %v; want no store and the setup error", store, err)
	}
}

// A review whose notes cannot be opened is still a review: the status bar keeps
// the pull request and file count, and c says why there are no notes.
func TestPullRequestOptionsKeepTheStatusBarWhenNotesAreUnavailable(t *testing.T) {
	state := initialDiffState(config.Config{}, model.ResolvedCompare{}, "", []model.FileSummary{{Path: "main.go", Status: model.StatusModified}})
	opts := pullRequestOptions(examplePullRequest, terminal.ColorNone, nil, nil, nil, "", errors.New("no config dir"))
	var m tea.Model = ui.NewModel(state, opts...)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	view := ansi.Strip(m.View())
	if strings.Contains(view, "notes unavailable") {
		t.Fatalf("the notes setup failure is on the status bar:\n%s", view)
	}
	for _, want := range []string{examplePullRequest.String(), "1 files"} {
		if !strings.Contains(view, want) {
			t.Fatalf("the status bar does not show %q:\n%s", want, view)
		}
	}

	review := m.(ui.Model)
	review.State.FocusPane = model.PanePatch
	m, _ = review.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "notes unavailable: no config dir") {
		t.Fatalf("c does not say why notes are unavailable:\n%s", view)
	}
}

func TestPullRequestOptionsCarryTheDescription(t *testing.T) {
	state := initialDiffState(config.Config{}, model.ResolvedCompare{}, "", []model.FileSummary{{Path: "main.go", Status: model.StatusModified}})
	description := "Adds the import."
	opts := pullRequestOptions(examplePullRequest, terminal.ColorNone, nil, nil, &description, t.TempDir(), nil)
	var m tea.Model = ui.NewModel(state, opts...)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	if view := ansi.Strip(m.View()); !strings.Contains(view, description) {
		t.Fatalf("the review does not show the pull request description:\n%s", view)
	}
}

// pump runs a command and feeds what it returns back to the model, as Bubble
// Tea would. Spinner ticks are left out so nothing animates forever.
func pump(t *testing.T, m tea.Model, cmd tea.Cmd) tea.Model {
	t.Helper()
	for _, msg := range run(cmd) {
		if _, tick := msg.(spinner.TickMsg); tick {
			continue
		}
		var next tea.Cmd
		m, next = m.Update(msg)
		m = pump(t, m, next)
	}
	return m
}

func run(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		var msgs []tea.Msg
		for _, c := range msg {
			msgs = append(msgs, run(c)...)
		}
		return msgs
	default:
		return []tea.Msg{msg}
	}
}

// installFakeGH serves diff as the pull request's diff and fails every other
// gh call, so a review has no description.
func installFakeGH(t *testing.T, dir, diff string) {
	t.Helper()
	const script = `#!/bin/sh
if [ "$2" = diff ]; then
    while IFS= read -r line; do printf '%s\n' "$line"; done < "${0%/*}/diff.patch"
    exit 0
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "diff.patch"), []byte(diff), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mainGoDiff(added string) string {
	return "diff --git a/main.go b/main.go\nindex 1111111..2222222 100644\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+" + added + "\n"
}

func TestPullRequestReviewKeepsPrivateNotesInTheConfigDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell executable as gh")
	}
	ghDir := t.TempDir()
	t.Setenv("PATH", ghDir)
	installFakeGH(t, ghDir, mainGoDiff("new"))
	pr := examplePullRequest
	load := func(ctx context.Context) (ui.PatchLoader, []model.FileSummary, *string, error) {
		return loadPullRequestSnapshot(ctx, pr.URL())
	}
	patches, files, description, err := load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	state := initialDiffState(config.Config{}, model.ResolvedCompare{}, "", files)
	var m tea.Model = ui.NewModel(state, pullRequestOptions(pr, terminal.ColorNone, patches, load, description, configDir, nil)...)
	m = pump(t, m, m.Init())
	m, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = pump(t, m, cmd)

	// Open the file, add a note to its only new line, and save it.
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = pump(t, m, cmd)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("wired note")})
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	m = pump(t, m, cmd)

	store, err := noteStoreForPullRequest(pr, configDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	items, err := store.List(nil)
	if err != nil || len(items) != 1 {
		t.Fatalf("stored notes = %#v, %v; want the note added in the review", items, err)
	}
	if note := items[0]; note.File != "main.go" || note.Line != 1 || note.Body != "wired note" || note.State != notes.StateOpen {
		t.Fatalf("stored note = %#v", note)
	}
	if ledgers := pullRequestLedgers(t, configDir); len(ledgers) != 1 || !strings.HasPrefix(filepath.Base(ledgers[0]), "pr-") {
		t.Fatalf("ledgers = %v, want one pr-* file under the config dir", ledgers)
	}

	// The pull request changes under the review; a refresh must re-check the note.
	installFakeGH(t, ghDir, mainGoDiff("changed"))
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	m = pump(t, m, cmd)
	items, err = store.List(nil)
	if err != nil || len(items) != 1 || items[0].State != notes.StateStale {
		t.Fatalf("notes after the refreshed diff changed line 1 = %#v, %v; want the note stale", items, err)
	}
}
