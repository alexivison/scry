package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/alexivison/scry/internal/diff"
	"github.com/alexivison/scry/internal/model"
)

type patchLoad struct {
	path             string
	status           model.FileStatus
	cmp              model.ResolvedCompare
	ignoreWhitespace bool
}

// recordingPatchLoader serves canned patches and records how it is asked.
type recordingPatchLoader struct {
	patches map[string]model.FilePatch
	errs    map[string]error
	loads   []patchLoad
}

func (r *recordingPatchLoader) LoadPatch(_ context.Context, cmp model.ResolvedCompare, path string, status model.FileStatus, ignoreWhitespace bool) (model.FilePatch, error) {
	r.loads = append(r.loads, patchLoad{path: path, status: status, cmp: cmp, ignoreWhitespace: ignoreWhitespace})
	return r.patches[path], r.errs[path]
}

func addedLines(file string, texts ...string) model.FilePatch {
	lines := make([]model.DiffLine, len(texts))
	for i, text := range texts {
		lines[i] = model.DiffLine{Kind: model.LineAdded, NewNo: intP(i + 1), Text: text}
	}
	return model.FilePatch{
		Summary: model.FileSummary{Path: file},
		Hunks:   []model.Hunk{{Lines: lines}},
	}
}

func TestDiffNoteLinesLooksUpNewSideTextFromTheDiff(t *testing.T) {
	t.Parallel()
	patches, err := diff.ParsePullRequestDiff(prMainFile + prOtherFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := newDiffNoteLines(patches, patches.Files())

	for _, want := range []struct {
		file string
		line int
		text string
	}{
		{"main.go", 1, "package main"},
		{"main.go", 2, `import "os"`},
		{"main.go", 4, "    updated()"},
		{"main.go", 5, "}"},
		{"other.go", 2, ""},
		{"other.go", 3, "func other() {}"},
	} {
		text, ok, err := lines.lookup(want.file, want.line)
		if err != nil || !ok || text != want.text {
			t.Errorf("lookup(%s, %d) = %q, %v, %v; want %q, true, nil", want.file, want.line, text, ok, err, want.text)
		}
	}
	// The deleted old() line has no new-side number and the diff stops at 5.
	for line := range 10 {
		if text, ok, _ := lines.lookup("main.go", line); ok && strings.Contains(text, "old()") {
			t.Errorf("a deleted line is anchorable at line %d: %q", line, text)
		}
	}
	for _, line := range []int{-1, 0, 6, 99} {
		if text, ok, err := lines.lookup("main.go", line); ok || err != nil {
			t.Errorf("lookup(main.go, %d) = %q, %v, %v; want a line the diff does not show", line, text, ok, err)
		}
	}
}

func TestDiffNoteLinesReportsAFileOutsideTheDiffWithoutLoadingIt(t *testing.T) {
	t.Parallel()
	loader := &recordingPatchLoader{}
	lines := newDiffNoteLines(loader, []model.FileSummary{{Path: "main.go"}})

	text, ok, err := lines.lookup("gone.go", 1)
	if text != "" || ok || err != nil {
		t.Fatalf("lookup of a file the diff lacks = %q, %v, %v; want empty, false, nil", text, ok, err)
	}
	if len(loader.loads) != 0 {
		t.Fatalf("loaded %v for a file the diff does not include", loader.loads)
	}
}

func TestDiffNoteLinesShowsNothingOfFilesThatCannotBeShown(t *testing.T) {
	t.Parallel()
	for name, loadErr := range map[string]error{
		"binary":    model.ErrBinaryFile,
		"submodule": model.ErrSubmodule,
		"oversized": &diff.OversizedError{Bytes: 1 << 30, Lines: 1 << 20},
		"wrapped":   fmt.Errorf("load: %w", model.ErrBinaryFile),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Whatever hunks come back with the error must not be trusted.
			loader := &recordingPatchLoader{
				patches: map[string]model.FilePatch{"big.go": addedLines("big.go", "text")},
				errs:    map[string]error{"big.go": loadErr},
			}
			lines := newDiffNoteLines(loader, []model.FileSummary{{Path: "big.go"}})
			if text, ok, err := lines.lookup("big.go", 1); ok || err != nil {
				t.Fatalf("lookup = %q, %v, %v; want a line the diff does not show", text, ok, err)
			}
		})
	}
}

func TestDiffNoteLinesFailsWhenTheDiffCannotBeRead(t *testing.T) {
	t.Parallel()
	loader := &recordingPatchLoader{errs: map[string]error{"main.go": errors.New("corrupt patch")}}
	lines := newDiffNoteLines(loader, []model.FileSummary{{Path: "main.go"}})
	text, ok, err := lines.lookup("main.go", 1)
	if err == nil || ok || text != "" || !strings.Contains(err.Error(), "corrupt patch") || !strings.Contains(err.Error(), "main.go") {
		t.Fatalf("lookup = %q, %v, %v; want an error naming the file and the cause", text, ok, err)
	}

	// Without a loader, no file the diff lists can be read either...
	lines = newDiffNoteLines(nil, []model.FileSummary{{Path: "main.go"}})
	if _, ok, err := lines.lookup("main.go", 1); ok || err == nil {
		t.Fatalf("lookup without a loader = %v, %v; want an error", ok, err)
	}
	// ...but a file it does not list needs no loading to be reported gone.
	if _, ok, err := lines.lookup("gone.go", 1); ok || err != nil {
		t.Fatalf("lookup of an unlisted file without a loader = %v, %v; want gone", ok, err)
	}
}

func TestDiffNoteLinesLoadsEachFileOnceWithItsStatus(t *testing.T) {
	t.Parallel()
	loader := &recordingPatchLoader{patches: map[string]model.FilePatch{
		"a.go": addedLines("a.go", "one", "two", "three"),
		"b.go": addedLines("b.go", "uno"),
	}}
	lines := newDiffNoteLines(loader, []model.FileSummary{
		{Path: "a.go", Status: model.StatusRenamed},
		{Path: "b.go", Status: model.StatusAdded},
		{Path: "c.go", Status: model.StatusModified},
	})
	for range 50 {
		for line := 1; line <= 4; line++ {
			lines.lookup("a.go", line)
		}
		lines.lookup("b.go", 1)
	}
	want := []patchLoad{
		{path: "a.go", status: model.StatusRenamed},
		{path: "b.go", status: model.StatusAdded},
	}
	if !reflect.DeepEqual(loader.loads, want) {
		t.Fatalf("loads = %+v, want one per file read, in order, with the file's status and no whitespace option: %+v", loader.loads, want)
	}
}

func TestNewSideLinesKeepsOnlyLinesThatExistOnTheNewSide(t *testing.T) {
	t.Parallel()
	patch := model.FilePatch{Hunks: []model.Hunk{
		{Lines: []model.DiffLine{
			{Kind: model.LineContext, OldNo: intP(1), NewNo: intP(1), Text: "context"},
			{Kind: model.LineDeleted, OldNo: intP(2), Text: "deleted"},
			{Kind: model.LineAdded, NewNo: intP(2), Text: "added"},
			{Kind: model.LineNoNewline, Text: `\ No newline at end of file`},
			// Even a stray number must not turn a deletion or a marker into a line.
			{Kind: model.LineDeleted, OldNo: intP(3), NewNo: intP(3), Text: "deleted with a number"},
			{Kind: model.LineNoNewline, NewNo: intP(4), Text: "marker with a number"},
		}},
		{Lines: []model.DiffLine{{Kind: model.LineAdded, NewNo: intP(10), Text: "later hunk"}}},
	}}
	got := newSideLines(patch)
	want := map[int]string{1: "context", 2: "added", 10: "later hunk"}
	if !maps.Equal(got, want) {
		t.Fatalf("newSideLines = %v, want %v", got, want)
	}
}
