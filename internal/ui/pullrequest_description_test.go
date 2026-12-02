package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/ui/panes"
)

func TestPullRequestOpensOnSummaryAndMovesBetweenChangedFiles(t *testing.T) {
	t.Parallel()

	state := sampleState()
	state.Layout = model.LayoutSplit
	state.Files = []model.FileSummary{{Path: "main.go", Status: model.StatusModified}}
	loader := &countingPatchLoader{patches: map[string]model.FilePatch{"main.go": samplePatch()}}
	m := NewModel(state, WithPatchLoader(loader), WithPullRequestDescription("A one-line description."))

	resized, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = resized.(Model)
	proj := m.fileTreeProjection()
	if !m.prSummarySelected() || len(proj.Rows) != 2 || proj.Rows[0].Kind != panes.FileTreeRowPRSummary ||
		proj.FilteredFiles != 1 || cmd != nil || m.State.FocusPane != model.PaneFiles {
		t.Fatalf("summary was not the initial explorer selection: %+v", proj)
	}
	if view := m.View(); !strings.Contains(view, "A one-line description.") || !strings.Contains(view, "PR summary") {
		t.Fatalf("summary was not shown on launch:\n%s", view)
	}

	m, cmd = sendKey(m, "j")
	m = deepDrain(t, m, cmd)
	if view := m.View(); m.State.SelectedFile != 0 || !strings.Contains(view, "package main") || strings.Contains(view, "A one-line description.") {
		t.Fatalf("moving to the file did not show just its diff:\n%s", view)
	}

	m, _ = sendKey(m, "k")
	if !m.prSummarySelected() || m.patchViewport != nil || !strings.Contains(m.View(), "A one-line description.") {
		t.Fatal("moving back to the first row did not reopen the summary")
	}

	m, _ = sendKey(m, "f")
	m, cmd = sendKey(m, "MAIN")
	m = deepDrain(t, m, cmd)
	if m.prSummarySelected() || m.State.SelectedFile != 0 || len(m.fileTreeRows()) != 1 {
		t.Fatal("path filtering should select the first matching changed file")
	}
	m, _ = sendKey(m, "esc")
	if !m.prSummarySelected() {
		t.Fatal("cancelling the filter should restore the summary selection")
	}
}

func TestNarrowPullRequestSummaryOpensAndScrollsLikeAFile(t *testing.T) {
	t.Parallel()

	state := sampleState()
	state.Layout = model.LayoutSplit
	var body strings.Builder
	for i := 1; i <= 45; i++ {
		fmt.Fprintf(&body, "Description line %02d\n", i)
	}
	m := NewModel(state, WithPullRequestDescription(body.String()))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 64, Height: 23})
	m = resized.(Model)
	if m.State.FocusPane != model.PanePatch || !strings.Contains(m.View(), "Description line 01") {
		t.Fatal("a narrow terminal should show the summary first")
	}

	for range 10 {
		m, _ = sendKey(m, "ctrl+f")
	}
	bottom := m.summaryScroll
	if bottom == 0 || !strings.Contains(m.View(), "Description line 45") {
		t.Fatal("paging should reach the end of the summary")
	}
	m, _ = sendKey(m, "k")
	if m.summaryScroll != bottom-1 {
		t.Fatal("scrolling back from the bottom should move immediately")
	}

	m, _ = sendKey(m, "esc")
	if m.State.FocusPane != model.PaneFiles || !m.prSummarySelected() || !strings.Contains(m.View(), "PR summary") {
		t.Fatal("Esc should return to the explorer with the summary selected")
	}
	m, _ = sendKey(m, "enter")
	if m.State.FocusPane != model.PanePatch || !m.prSummarySelected() {
		t.Fatal("Enter should reopen the summary from the explorer")
	}
}

func TestPullRequestSummaryRequiresBodyButNoChangedFiles(t *testing.T) {
	t.Parallel()

	state := sampleState()
	for _, body := range []string{"", "\n  \n"} {
		m := NewModel(state, WithPullRequestDescription(body))
		if m.prSummarySelected() || len(m.fileTreeRows()) != len(state.Files) {
			t.Fatalf("review with body %q has a summary row", body)
		}
	}

	state.Files = nil
	m := NewModel(state, WithPullRequestDescription("Only a description."))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = resized.(Model)
	if view := m.View(); !m.prSummarySelected() || !strings.Contains(view, "PR summary") || !strings.Contains(view, "Only a description.") {
		t.Fatalf("PR with no changed files should still show its summary:\n%s", view)
	}
}

func TestPullRequestSummaryShowsRenderedMarkdown(t *testing.T) {
	t.Parallel()

	body := "# Retry support\n\nAdds **backoff** to the `sync` client, see [the notes](https://docs.example.com/retries).\n\n" +
		"- [x] tests\n- [ ] docs\n\n| Key | Value |\n|---|---|\n| a | 1 |\n\n<!-- template help, hidden -->\n"
	m := NewModel(sampleState(), WithPullRequestDescription(body))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	view := ansi.Strip(resized.(Model).View())

	for _, want := range []string{
		"Retry support", "Adds backoff to the sync client", "the notes (https://docs.example.com/retries)",
		"[x] tests", "[ ] docs", "Key  Value", "a    1",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("summary lacks %q:\n%s", want, view)
		}
	}
	for _, leaked := range []string{"# Retry", "**", "`sync`", "<!--", "template help", "|---|", "- [x]"} {
		if strings.Contains(view, leaked) {
			t.Errorf("summary shows raw Markdown %q:\n%s", leaked, view)
		}
	}
}

func TestPullRequestSummaryScrollsOverRenderedLines(t *testing.T) {
	t.Parallel()

	var body strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&body, "## Section %02d\n\n- point %02d\n\n", i, i)
	}
	m := NewModel(sampleState(), WithPullRequestDescription(body.String()))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 64, Height: 23})
	m = resized.(Model)
	width, height := m.patchPaneSize()
	total := len(m.prSummaryLines(width))
	if total <= height {
		t.Fatalf("test body should overflow the pane: %d lines for height %d", total, height)
	}

	m, _ = sendKey(m, "G")
	if m.summaryScroll != total-height || !strings.Contains(m.View(), "point 30") {
		t.Fatalf("G should show the last rendered line: scroll %d, total %d, height %d", m.summaryScroll, total, height)
	}
	m, _ = sendKey(m, "j")
	m, _ = sendKey(m, "ctrl+f")
	if m.summaryScroll != total-height {
		t.Fatalf("scrolling past the end should clamp to %d, got %d", total-height, m.summaryScroll)
	}
	for range 10 {
		m, _ = sendKey(m, "ctrl+u")
	}
	if m.summaryScroll >= total-height || m.summaryScroll < 0 {
		t.Fatalf("ctrl+u should scroll back up, got %d", m.summaryScroll)
	}
}

func TestPullRequestSummaryCannotInjectTerminalEscapes(t *testing.T) {
	t.Parallel()

	body := "hello \x1b]0;pwned\x07 \x1b[2J world &#27;[31m **bold**\n\n```\ncode \x1b[31mred\n```"
	m := NewModel(sampleState(), WithPullRequestDescription(body))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	view := resized.(Model).View()
	for _, injected := range []string{"\x1b]", "\x07", "\x1b[2J", "\x1b[31mred"} {
		if strings.Contains(view, injected) {
			t.Fatalf("body escape %q reached the terminal:\n%q", injected, view)
		}
	}
	if plain := ansi.Strip(view); !strings.Contains(plain, "hello") || !strings.Contains(plain, "world") {
		t.Fatalf("visible text should survive:\n%s", plain)
	}
}

func TestPullRequestSummaryStaysResponsiveOnHostileCode(t *testing.T) {
	t.Parallel()

	// Highlighting this block took seconds in every View and every key press.
	body := "Summary\n\n```yaml\n" + strings.Repeat("-", 8000) + "\n```\n\n```makefile\n" + strings.Repeat("_", 3000) + "\n```\n"
	m := NewModel(sampleState(), WithPullRequestDescription(body))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 64, Height: 23})
	m = resized.(Model)

	start := time.Now()
	view := m.View()
	m.View()
	m, _ = sendKey(m, "j")
	m.View()
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("launch view, a repaint and a scroll key took %v", elapsed)
	}
	if !strings.Contains(ansi.Strip(view), "Summary") {
		t.Fatalf("summary missing:\n%s", ansi.Strip(view))
	}
}

// A raw tab survives the diff text sanitiser. The terminal jumps it to the next
// 8-column stop while every width calculation counts it as zero columns, which
// garbled the file list beside the summary.
func TestPullRequestSummaryViewNeverContainsATab(t *testing.T) {
	t.Parallel()

	bodies := map[string]string{
		"list":        "- item one\n\t- tab child\n\t\t- deeper\nEnd.",
		"paragraph":   "word\twith\ttabs\tin a paragraph\t",
		"fenced code": "```go\n\tfunc main() {\n\t\treturn\n\t}\n```",
		"indented":    "para\n\n\tindented code\twith tab",
		"quote":       ">\tquoted\ttext\n>\t- \tlist in quote",
		"table":       "| a\tb | c |\n|---|---|\n| \tx | y\tz |",
		"raw html":    "text <span\tclass=\"x\">tabbed</span>\n\n<div>\n\tblock\ttext\n</div>\n\n<pre>\n\tpre\ttext\n</pre>",
		"heading":     "#\tHeading\twith tabs\n\nSetext\theading\n===",
		"link":        "[link\ttext](https://example.com/a\tb) and ![alt\ttext](a.png)",
		"entity":      "a&#9;b &Tab; c",
		// goldmark takes about a second on this, so the render falls back to plain text
		"plain fallback": "\ttabbed\ttext\n\t- " + strings.Repeat("[a](", 16000),
	}
	for name, body := range bodies {
		for _, size := range []tea.WindowSizeMsg{{Width: 100, Height: 30}, {Width: 64, Height: 23}} {
			m := NewModel(sampleState(), WithPullRequestDescription(body))
			resized, _ := m.Update(size)
			m = resized.(Model)
			if !m.prSummarySelected() {
				t.Fatalf("%s: summary not selected", name)
			}
			if view := m.View(); strings.ContainsRune(view, '\t') {
				t.Errorf("%s at %dx%d: View has a tab:\n%q", name, size.Width, size.Height, view)
			}
			m, _ = sendKey(m, "enter")
			if view := m.View(); strings.ContainsRune(view, '\t') {
				t.Errorf("%s at %dx%d focused: View has a tab:\n%q", name, size.Width, size.Height, view)
			}
		}
	}
}

// longDescription has n paragraphs, so the rendered summary is longer than any
// pane the tests use.
func longDescription(n int) string {
	var body strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&body, "Description line %02d\n\n", i)
	}
	return body.String()
}

// pressKey sends a real bubbletea key, so keys such as space reach the model
// with the name the terminal gives them.
func pressKey(m Model, msg tea.KeyMsg) Model {
	updated, _ := m.Update(msg)
	return updated.(Model)
}

func TestPullRequestSummaryKeysScroll(t *testing.T) {
	t.Parallel()

	m := NewModel(sampleState(), WithPullRequestDescription(longDescription(60)))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 64, Height: 23})
	m = resized.(Model)
	width, height := m.patchPaneSize()
	last := len(m.prSummaryLines(width)) - height
	half := height / 2
	if m.State.FocusPane != model.PanePatch || half < 2 || last < 3*height {
		t.Fatalf("test pane is unsuitable: focus %v, height %d, last offset %d", m.State.FocusPane, height, last)
	}

	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	steps := []struct {
		name string
		key  tea.KeyMsg
		want int
	}{
		{"j", runes("j"), 1},
		{"down", tea.KeyMsg{Type: tea.KeyDown}, 2},
		{"k", runes("k"), 1},
		{"up", tea.KeyMsg{Type: tea.KeyUp}, 0},
		{"up at the top stays", tea.KeyMsg{Type: tea.KeyUp}, 0},
		{"ctrl+d", tea.KeyMsg{Type: tea.KeyCtrlD}, half},
		{"ctrl+d again", tea.KeyMsg{Type: tea.KeyCtrlD}, 2 * half},
		{"ctrl+u", tea.KeyMsg{Type: tea.KeyCtrlU}, half},
		{"ctrl+f", tea.KeyMsg{Type: tea.KeyCtrlF}, half + height},
		{"ctrl+b", tea.KeyMsg{Type: tea.KeyCtrlB}, half},
		{"space is not a paging key", tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}, half},
		{"G", runes("G"), last},
		{"j at the bottom stays", runes("j"), last},
		{"ctrl+f at the bottom stays", tea.KeyMsg{Type: tea.KeyCtrlF}, last},
		{"gg", runes("g"), last},
		{"gg completes", runes("g"), 0},
	}
	for _, step := range steps {
		m = pressKey(m, step.key)
		if m.summaryScroll != step.want {
			t.Fatalf("after %s the scroll is %d, want %d", step.name, m.summaryScroll, step.want)
		}
	}
	if !strings.Contains(m.View(), "Description line 01") {
		t.Fatal("the top of the summary should show after gg")
	}
	m = pressKey(m, runes("G"))
	if view := m.View(); !strings.Contains(view, "Description line 60") || strings.Contains(view, "Description line 01") {
		t.Fatalf("G should show the end of the summary:\n%s", view)
	}
}

func TestSlashDoesNotStartASearchOnTheSummary(t *testing.T) {
	t.Parallel()

	m := NewModel(sampleState(), WithPullRequestDescription(longDescription(5)))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 64, Height: 23})
	m = resized.(Model)
	if m.State.FocusPane != model.PanePatch || !m.prSummarySelected() {
		t.Fatal("a narrow terminal should show the summary first")
	}
	m, _ = sendKey(m, "/")
	if m.State.FocusPane != model.PanePatch || m.searchInput != "" {
		t.Fatalf("/ opened a search over the description: focus %v", m.State.FocusPane)
	}
}

func TestStatusBarHintsDescribeTheSummary(t *testing.T) {
	t.Parallel()

	state := sampleState()
	state.Layout = model.LayoutSplit
	loader := &countingPatchLoader{patches: map[string]model.FilePatch{"main.go": samplePatch()}}
	m := NewModel(state, WithPatchLoader(loader), WithPullRequestDescription(longDescription(5)))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m = resized.(Model)
	const files, scroll = "j/k files · Enter read", "j/k scroll · Esc"

	bar := ansi.Strip(m.viewStatusBar())
	if m.State.FocusPane != model.PaneFiles || !strings.Contains(bar, files) || strings.Contains(bar, scroll) {
		t.Fatalf("explorer on the summary should hint at %q: %q", files, bar)
	}
	m, _ = sendKey(m, "enter")
	bar = ansi.Strip(m.viewStatusBar())
	if m.State.FocusPane != model.PanePatch || !strings.Contains(bar, scroll) || strings.Contains(bar, files) {
		t.Fatalf("reading the summary should hint at %q: focus %v, %q", scroll, m.State.FocusPane, bar)
	}
	m, _ = sendKey(m, "esc")
	m, cmd := sendKey(m, "j")
	m = deepDrain(t, m, cmd)
	bar = ansi.Strip(m.viewStatusBar())
	if m.prSummarySelected() || strings.Contains(bar, files) || strings.Contains(bar, scroll) {
		t.Fatalf("a file should not show the summary hints: %q", bar)
	}
}

func TestPathFilterWithoutMatchesHidesTheSummary(t *testing.T) {
	t.Parallel()

	state := sampleState()
	state.Layout = model.LayoutSplit
	m := NewModel(state, WithPullRequestDescription(longDescription(5)))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = resized.(Model)
	if !m.prSummarySelected() {
		t.Fatal("the summary should be selected on launch")
	}
	m, _ = sendKey(m, "f")
	m, _ = sendKey(m, "zzzz")
	view := m.View()
	if m.prSummarySelected() || !strings.Contains(view, "No files match path filter.") || strings.Contains(view, "Description line 01") {
		t.Fatalf("a filter without matches should show neither the summary row nor the description:\n%s", view)
	}
}

func TestSummaryScrollIsClampedWhenThePaneGrows(t *testing.T) {
	t.Parallel()

	m := NewModel(sampleState(), WithPullRequestDescription(longDescription(30)))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 64, Height: 23})
	m = resized.(Model)
	m = pressKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")})
	if m.summaryScroll == 0 {
		t.Fatal("the body should overflow the small pane")
	}
	resized, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 100})
	m = resized.(Model)
	if view := m.View(); !strings.Contains(view, "Description line 01") || !strings.Contains(view, "Description line 30") {
		t.Fatalf("a pane that fits the whole description should show all of it:\n%s", view)
	}
}

func TestSummaryScrollResetsOnlyWhenTheDescriptionOrSelectionChanges(t *testing.T) {
	t.Parallel()

	state := sampleState()
	state.Layout = model.LayoutSplit
	state.Files = []model.FileSummary{{Path: "main.go", Status: model.StatusModified}}
	loader := &countingPatchLoader{patches: map[string]model.FilePatch{"main.go": samplePatch()}}
	body := longDescription(60)
	next := body
	m := NewModel(state, WithPatchLoader(loader), WithPullRequest("owner/example-app#123",
		func(context.Context) (PatchLoader, []model.FileSummary, *string, error) {
			return loader, state.Files, &next, nil
		}), WithPullRequestDescription(body))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = resized.(Model)

	m, _ = sendKey(m, "enter")
	m = pressKey(m, tea.KeyMsg{Type: tea.KeyCtrlF})
	scrolled := m.summaryScroll
	if m.State.FocusPane != model.PanePatch || scrolled == 0 {
		t.Fatalf("could not scroll the summary: focus %v, scroll %d", m.State.FocusPane, scrolled)
	}

	updated, cmd := m.startRefresh()
	m = deepDrain(t, updated.(Model), cmd)
	if m.summaryScroll != scrolled {
		t.Fatalf("a refresh that left the description alone moved the scroll from %d to %d", scrolled, m.summaryScroll)
	}

	next = body + "\nA new last paragraph.\n"
	updated, cmd = m.startRefresh()
	m = deepDrain(t, updated.(Model), cmd)
	if m.summaryScroll != 0 {
		t.Fatalf("a changed description should start from the top, scroll is %d", m.summaryScroll)
	}

	// leaving for a file and coming back also starts from the top
	m = pressKey(m, tea.KeyMsg{Type: tea.KeyCtrlF})
	if m.summaryScroll == 0 {
		t.Fatal("could not scroll the changed description")
	}
	m, _ = sendKey(m, "esc")
	m, cmd = sendKey(m, "j")
	m = deepDrain(t, m, cmd)
	if m.prSummarySelected() || m.State.SelectedFile != 0 {
		t.Fatal("j should select the first file")
	}
	m, _ = sendKey(m, "k")
	if !m.prSummarySelected() || m.summaryScroll != 0 || !strings.Contains(m.View(), "Description line 01") {
		t.Fatalf("returning to the summary should show its top, scroll is %d", m.summaryScroll)
	}
}
