package ui

import (
	"context"
	"errors"
	"fmt"

	"github.com/alexivison/scry/internal/model"
)

// diffNoteLines anchors pull request notes to the diff being reviewed, since a
// pull request has no working tree to read lines from.
//
// Limitation: only new-side lines the diff shows can be looked up. A note on
// a line the diff does not show cannot be told apart from one whose line
// changed, so it reads as gone. That includes lines of a file that turned
// binary, or grew too large to show, and lines outside the diff's hunks.
// Text is hashed after the diff parser's expandTabs (tab stops every 8
// columns), so a note on "\treturn 1" is fingerprinted as eight spaces and
// "return 1" and stays open on every reload. A change of that tab width would
// stale every stored pull request note.
//
// It is meant for one Sync or Add: each file is loaded once and the result
// kept, so any number of notes on one file costs one patch load. Build a new
// one for a new diff.
type diffNoteLines struct {
	loader PatchLoader
	files  map[string]model.FileSummary
	lines  map[string]map[int]string
}

func newDiffNoteLines(loader PatchLoader, files []model.FileSummary) *diffNoteLines {
	byPath := make(map[string]model.FileSummary, len(files))
	for _, file := range files {
		byPath[file.Path] = file
	}
	return &diffNoteLines{loader: loader, files: byPath, lines: make(map[string]map[int]string)}
}

// lookup implements notes.LineLookup. A file or line the diff does not show
// reports ok=false. An error means the diff could not be read, so nothing
// can be said about the line either way.
func (d *diffNoteLines) lookup(file string, line int) (string, bool, error) {
	lines, err := d.newSide(file)
	if err != nil {
		return "", false, err
	}
	text, ok := lines[line]
	return text, ok, nil
}

func (d *diffNoteLines) newSide(file string) (map[int]string, error) {
	if lines, ok := d.lines[file]; ok {
		return lines, nil
	}
	summary, ok := d.files[file]
	if !ok {
		return nil, nil // the diff no longer includes the file
	}
	if d.loader == nil {
		return nil, errors.New("no diff is loaded")
	}
	patch, err := d.loader.LoadPatch(context.Background(), model.ResolvedCompare{}, file, summary.Status, false)
	switch {
	case errors.Is(err, model.ErrBinaryFile), errors.Is(err, model.ErrSubmodule), errors.Is(err, model.ErrOversized):
		patch = model.FilePatch{} // no lines to show, so none to verify
	case err != nil:
		return nil, fmt.Errorf("read %s from the diff: %w", file, err)
	}
	lines := newSideLines(patch)
	d.lines[file] = lines
	return lines, nil
}

// newSideLines maps the new-side line numbers of a file's hunks to their text.
// Deleted lines have no new-side number, and a "No newline" marker is not a
// line, so neither can be anchored to.
func newSideLines(patch model.FilePatch) map[int]string {
	lines := make(map[int]string)
	for _, hunk := range patch.Hunks {
		for _, line := range hunk.Lines {
			if line.NewNo == nil || line.Kind == model.LineDeleted || line.Kind == model.LineNoNewline {
				continue
			}
			lines[*line.NewNo] = line.Text
		}
	}
	return lines
}
