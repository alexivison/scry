package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alexivison/scry/internal/model"
)

func TestPullRequestRefreshReplacesTheSnapshot(t *testing.T) {
	t.Parallel()
	state := sampleState()
	state.Layout = model.LayoutSplit
	state.Files = []model.FileSummary{
		{Path: "main.go", Status: model.StatusModified, Additions: 1},
		{Path: "other.go", Status: model.StatusModified, Additions: 1},
	}
	previous := samplePatch()
	updated := samplePatch()
	updated.Hunks[0].Lines[0].Text = "refreshed text"
	oldLoader := &countingPatchLoader{patches: map[string]model.FilePatch{"main.go": previous}}
	newLoader := &countingPatchLoader{patches: map[string]model.FilePatch{"main.go": updated}}
	m := NewModel(state, WithPatchLoader(oldLoader), WithPullRequest("owner/example-app#123", func(context.Context) (PatchLoader, []model.FileSummary, *string, error) {
		description := "refreshed description"
		return newLoader, state.Files, &description, nil
	}), WithPullRequestDescription("initial description"))

	resized, initialPatch := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = deepDrain(t, resized.(Model), initialPatch)
	m, firstFile := sendKey(m, "j")
	m = deepDrain(t, m, firstFile)
	if m.patchViewport == nil || !strings.Contains(m.viewStatusBar(), "owner/example-app#123") {
		t.Fatalf("expected the PR label and patch after selecting the first file")
	}
	gen := m.State.CacheGeneration
	m.State.Patches["other.go"] = model.PatchLoadState{Patch: &previous, Status: model.LoadLoaded, Generation: gen}

	refreshing, refresh := m.Update(keyMsg('r'))
	m = refreshing.(Model)
	if _, duplicate := m.Update(keyMsg('r')); duplicate != nil || !m.State.RefreshInFlight {
		t.Fatal("expected one refresh in flight")
	}
	m = deepDrain(t, m, refresh)
	if m.State.RefreshInFlight {
		t.Fatal("refresh did not finish")
	}
	if m.pullRequestBody != "refreshed description" {
		t.Fatalf("description = %q, want refreshed description", m.pullRequestBody)
	}
	if m.prSummarySelected() || m.State.SelectedFile != 0 {
		t.Fatal("refresh should retain the selected file")
	}
	patch := m.State.Patches["main.go"].Patch
	if patch == nil || patch.Hunks[0].Lines[0].Text != "refreshed text" {
		t.Fatal("expected the selected patch from the new snapshot")
	}
	late, _ := m.Update(PatchLoadedMsg{Path: "other.go", Patch: previous, Gen: gen})
	if _, cached := late.(Model).State.Patches["other.go"]; cached {
		t.Fatal("a patch from the previous snapshot survived refresh")
	}
}

func TestPullRequestRefreshKeepsBodyOnLookupFailureAndClearsOnEmptySuccess(t *testing.T) {
	state := sampleState()
	state.Layout = model.LayoutSplit
	state.Files = []model.FileSummary{{Path: "main.go", Status: model.StatusModified}}
	loader := &countingPatchLoader{patches: map[string]model.FilePatch{"main.go": samplePatch()}}
	loads := 0
	m := NewModel(state, WithPatchLoader(loader), WithPullRequest("owner/example-app#123", func(context.Context) (PatchLoader, []model.FileSummary, *string, error) {
		loads++
		if loads == 1 {
			return loader, state.Files, nil, nil
		}
		empty := ""
		return loader, state.Files, &empty, nil
	}), WithPullRequestDescription("keep this body"))

	updated, cmd := m.startRefresh()
	m = deepDrain(t, updated.(Model), cmd)
	if m.pullRequestBody != "keep this body" || !m.prSummarySelected() {
		t.Fatalf("body after failed lookup = %q, want prior body", m.pullRequestBody)
	}

	updated, cmd = m.startRefresh()
	m = deepDrain(t, updated.(Model), cmd)
	if m.pullRequestBody != "" || m.prSummarySelected() || m.State.SelectedFile != 0 {
		t.Fatalf("body after successful empty lookup = %q, want empty", m.pullRequestBody)
	}
}
