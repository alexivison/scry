package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/ui/panes"
)

func TestPullRequestDescriptionSharesSpaceWithDiffAndCanCollapse(t *testing.T) {
	t.Parallel()

	state := sampleState()
	state.Layout = model.LayoutSplit
	m := NewModel(state, WithPullRequestDescription(strings.Repeat("A long PR description explains the change. ", 20)))
	m.width = 100
	m.height = 30
	m.patchViewport = panes.NewPatchViewport(samplePatch())

	output := ansi.Strip(m.renderReviewPatch(70, 20, 70))
	if !strings.Contains(output, "PR description") || !strings.Contains(output, "A long PR description") {
		t.Fatalf("expanded PR description is missing:\n%s", output)
	}
	if !strings.Contains(output, "package main") || m.patchViewport.Height < 2 || m.patchViewport.Height >= 20 {
		t.Fatalf("description did not leave useful diff space (height=%d):\n%s", m.patchViewport.Height, output)
	}

	m, _ = sendKey(m, "d")
	output = ansi.Strip(m.renderReviewPatch(70, 20, 70))
	if !m.descriptionCollapsed || strings.Contains(output, "A long PR description") || !strings.Contains(output, "package main") {
		t.Fatalf("d should collapse the description while keeping the diff:\n%s", output)
	}
}

func TestLongPullRequestDescriptionCanBeReadAndReturnsToReview(t *testing.T) {
	t.Parallel()

	state := sampleState()
	m := NewModel(state, WithPullRequestDescription(strings.Repeat("Long description text for scrolling. ", 40)))
	m.width = 80
	m.height = 12
	m.patchViewport = panes.NewPatchViewport(samplePatch())

	m, _ = sendKey(m, "D")
	if !m.descriptionReading || m.State.FocusPane != model.PanePatch {
		t.Fatal("D did not open the full description reader")
	}
	first := ansi.Strip(m.renderReviewPatch(70, 8, 70))
	m, _ = sendKey(m, "ctrl+f")
	if m.descriptionScroll == 0 {
		t.Fatal("page down did not scroll the long description")
	}
	second := ansi.Strip(m.renderReviewPatch(70, 8, 70))
	if first == second || strings.Contains(second, "package main") {
		t.Fatalf("description reader did not show a separate scrollable body:\n%s", second)
	}
	m, _ = sendKey(m, "esc")
	if m.descriptionReading || m.State.FocusPane != model.PaneFiles {
		t.Fatalf("Esc did not return to the prior review focus: reading=%v focus=%q", m.descriptionReading, m.State.FocusPane)
	}
}

func TestEmptyPullRequestDescriptionAndLocalReviewHaveNoSection(t *testing.T) {
	t.Parallel()

	state := sampleState()
	m := NewModel(state)
	m.width = 80
	m.height = 24
	m.patchViewport = panes.NewPatchViewport(samplePatch())
	if output := m.renderReviewPatch(70, 16, 70); strings.Contains(output, "PR description") {
		t.Fatalf("local review rendered a PR description section:\n%s", output)
	}

	pr := NewModel(state, WithPullRequestDescription("\n  \n"))
	pr.width = 80
	pr.height = 24
	pr.patchViewport = panes.NewPatchViewport(samplePatch())
	if output := pr.renderReviewPatch(70, 16, 70); strings.Contains(output, "PR description") {
		t.Fatalf("empty PR body rendered a description section:\n%s", output)
	}
}
