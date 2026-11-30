package diff

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/alexivison/scry/internal/model"
)

func TestParsePullRequestDiff(t *testing.T) {
	t.Parallel()
	const emptyFile = `diff --git a/folder/empty file b/folder/empty file
new file mode 100644
index 0000000..e69de29
`
	const quotedRename = `diff --git "a/folder/caf\303\251.txt" b/folder/renamed file.txt
similarity index 100%
rename from "folder/caf\303\251.txt"
rename to folder/renamed file.txt
`
	d, err := ParsePullRequestDiff(noNewlinePatch + quotedRename + emptyFile + binaryPatch + submodulePatch + deletePatch)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.FileSummary{
		{Path: "file.txt", Status: model.StatusModified, Additions: 1, Deletions: 1},
		{Path: "folder/renamed file.txt", OldPath: "folder/café.txt", Status: model.StatusRenamed},
		{Path: "folder/empty file", Status: model.StatusAdded},
		{Path: "image.png", Status: model.StatusModified, IsBinary: true},
		{Path: "sub", Status: model.StatusModified, Additions: 1, Deletions: 1, IsSubmodule: true},
		{Path: "old.go", Status: model.StatusDeleted, Deletions: 2},
	}
	if !slices.Equal(d.Files(), want) {
		t.Fatalf("Files() = %+v, want %+v", d.Files(), want)
	}
	patch, err := d.LoadPatch(context.Background(), model.ResolvedCompare{}, "file.txt", model.StatusModified, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(patch.Hunks) != 1 {
		t.Fatalf("got %d hunks, want 1", len(patch.Hunks))
	}
	assertLines(t, patch.Hunks[0].Lines, []model.DiffLine{
		{Kind: model.LineContext, Text: "first line", OldNo: intP(1), NewNo: intP(1)},
		{Kind: model.LineDeleted, Text: "old last", OldNo: intP(2)},
		{Kind: model.LineNoNewline},
		{Kind: model.LineAdded, Text: "new last", NewNo: intP(2)},
		{Kind: model.LineNoNewline},
	})
	for _, tc := range []struct {
		file model.FileSummary
		err  error
	}{
		{want[1], nil},
		{want[2], nil},
		{want[3], model.ErrBinaryFile},
		{want[4], model.ErrSubmodule},
	} {
		patch, err := d.LoadPatch(context.Background(), model.ResolvedCompare{}, tc.file.Path, tc.file.Status, false)
		if !errors.Is(err, tc.err) || patch.Summary != tc.file || len(patch.Hunks) != 0 {
			t.Errorf("LoadPatch(%q) = %+v, %v", tc.file.Path, patch, err)
		}
	}
}

func TestPullRequestDiffLoadsBothSidesOfATypeChange(t *testing.T) {
	t.Parallel()
	const typeChange = deletePatch + `diff --git a/old.go b/old.go
new file mode 120000
index 0000000..1234567
--- /dev/null
+++ b/old.go
@@ -0,0 +1 @@
+new.go
\ No newline at end of file
`
	d, err := ParsePullRequestDiff(typeChange)
	if err != nil {
		t.Fatal(err)
	}
	want := model.FileSummary{Path: "old.go", Status: model.StatusTypeChg, Additions: 1, Deletions: 2}
	if !slices.Equal(d.Files(), []model.FileSummary{want}) {
		t.Fatalf("Files() = %+v, want %+v", d.Files(), want)
	}
	patch, err := d.LoadFolderPatch(context.Background(), model.ResolvedCompare{}, "", d.Files(), false)
	if err != nil || len(patch.Hunks) != 2 {
		t.Fatalf("LoadFolderPatch() = %+v, %v, want both hunks", patch, err)
	}
	for _, hunk := range patch.Hunks {
		if hunk.FilePath != want.Path {
			t.Errorf("Hunk.FilePath = %q, want %q", hunk.FilePath, want.Path)
		}
	}
}
