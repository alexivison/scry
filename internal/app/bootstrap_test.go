package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/alexivison/scry/internal/config"
	"github.com/alexivison/scry/internal/model"
)

func TestPullRequestSnapshotKeepsValidDiffWhenDescriptionLookupFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell executable as gh")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	const url = "https://github.com/owner/example-app/pull/123"
	const fakeGH = `#!/bin/sh
if [ "$2" = diff ]; then
    printf 'diff --git a/main.go b/main.go\nindex 1111111..2222222 100644\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n'
    exit 0
fi
if [ "$2" = view ]; then
    printf 'description unavailable\n' >&2
    exit 1
fi
exit 2
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(fakeGH), 0o700); err != nil {
		t.Fatal(err)
	}

	loader, files, description, err := loadPullRequestSnapshot(context.Background(), url)
	if err != nil {
		t.Fatalf("loadPullRequestSnapshot() error = %v", err)
	}
	if description != nil {
		t.Fatalf("description = %v, want nil after supplementary lookup failure", description)
	}
	if len(files) != 1 || files[0].Path != "main.go" {
		t.Fatalf("files = %#v, want valid main.go diff", files)
	}
	patch, err := loader.LoadPatch(context.Background(), model.ResolvedCompare{}, "main.go", model.StatusModified, false)
	if err != nil || len(patch.Hunks) != 1 {
		t.Fatalf("valid diff patch = %#v, %v", patch, err)
	}
}

func TestNoteStoreForWorktree(t *testing.T) {
	worktree := t.TempDir()
	store, err := noteStoreForWorktree(worktree, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		t.Fatal(err)
	}
	if store.Worktree() != want {
		t.Fatalf("worktree = %q, want %q", store.Worktree(), want)
	}
}

func TestInitialDiffStateDefaultsToSplitLayout(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		IgnoreWhitespace: true,
		Commit:           true,
		CommitAuto:       true,
		GroupByDirectory: true,
	}
	cmp := model.ResolvedCompare{Basis: model.CompareBasisUpstream}
	files := []model.FileSummary{{Path: "main.go"}}

	state := initialDiffState(cfg, cmp, model.CompareBasisUpstream, files)

	if state.Layout != model.LayoutSplit {
		t.Fatalf("Layout = %q, want %q", state.Layout, model.LayoutSplit)
	}
	if state.FocusPane != model.PaneFiles {
		t.Fatalf("FocusPane = %q, want %q", state.FocusPane, model.PaneFiles)
	}
	if state.PatchDiffMode != model.PatchDiffModeUnified {
		t.Fatalf("PatchDiffMode = %v, want %v", state.PatchDiffMode, model.PatchDiffModeUnified)
	}
	if state.Patches == nil {
		t.Fatal("Patches map is nil")
	}
}

func TestInitialDashboardStateDefaultsToSplitLayout(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		GroupByDirectory: true,
	}

	state := initialDashboardState(cfg)

	if state.Layout != model.LayoutSplit {
		t.Fatalf("Layout = %q, want %q", state.Layout, model.LayoutSplit)
	}
	if state.FocusPane != model.PaneDashboard {
		t.Fatalf("FocusPane = %q, want %q", state.FocusPane, model.PaneDashboard)
	}
	if !state.WorktreeMode {
		t.Fatal("WorktreeMode = false, want true")
	}
	if state.PatchDiffMode != model.PatchDiffModeSideBySide {
		t.Fatalf("PatchDiffMode = %v, want %v", state.PatchDiffMode, model.PatchDiffModeSideBySide)
	}
	if state.Patches == nil {
		t.Fatal("Patches map is nil")
	}
}
