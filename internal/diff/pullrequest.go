package diff

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/alexivison/scry/internal/model"
)

const gitPatchHeader = "diff --git "

// PullRequestDiff indexes a single GitHub diff response for lazy patch loading.
type PullRequestDiff struct {
	files   []model.FileSummary
	patches map[string]pullRequestPatch
}

type pullRequestPatch struct {
	fileIndex int
	sections  []string
	bytes     int
	lines     int
}

func ParsePullRequestDiff(raw string) (*PullRequestDiff, error) {
	d := &PullRequestDiff{patches: make(map[string]pullRequestPatch)}
	if strings.TrimSpace(raw) == "" {
		return d, nil
	}
	for raw != "" {
		if !strings.HasPrefix(raw, gitPatchHeader) {
			return nil, fmt.Errorf("expected a Git patch from GitHub")
		}
		section := raw
		raw = ""
		if next := strings.Index(section, "\n"+gitPatchHeader); next >= 0 {
			section, raw = section[:next+1], section[next+1:]
		}
		file, err := pullRequestFileSummary(section)
		if err != nil {
			return nil, err
		}

		entry, exists := d.patches[file.Path]
		if !exists {
			entry.fileIndex = len(d.files)
			d.files = append(d.files, file)
		} else {
			// Git can express a type change as separate delete and add patches.
			previous := &d.files[entry.fileIndex]
			previous.Status = model.StatusTypeChg
			previous.Additions += file.Additions
			previous.Deletions += file.Deletions
			previous.IsBinary = previous.IsBinary || file.IsBinary
			previous.IsSubmodule = previous.IsSubmodule || file.IsSubmodule
		}
		entry.sections = append(entry.sections, section)
		entry.bytes += len(section)
		entry.lines += strings.Count(section, "\n")
		d.patches[file.Path] = entry
	}
	return d, nil
}

func (d *PullRequestDiff) Files() []model.FileSummary { return d.files }

func (d *PullRequestDiff) LoadPatch(_ context.Context, _ model.ResolvedCompare, path string, _ model.FileStatus, _ bool) (model.FilePatch, error) {
	entry, ok := d.patches[path]
	if !ok {
		return model.FilePatch{}, fmt.Errorf("missing pull request patch for %q", path)
	}
	return d.loadPatch(entry)
}

func (d *PullRequestDiff) loadPatch(entry pullRequestPatch) (model.FilePatch, error) {
	patch := model.FilePatch{Summary: d.files[entry.fileIndex]}
	switch {
	case entry.bytes > maxPatchBytes || entry.lines > maxPatchLines:
		return patch, &OversizedError{Bytes: entry.bytes, Lines: entry.lines}
	case patch.Summary.IsBinary:
		return patch, model.ErrBinaryFile
	case patch.Summary.IsSubmodule:
		return patch, model.ErrSubmodule
	}
	for _, section := range entry.sections {
		if !strings.Contains(section, "\n@@ ") {
			continue
		}
		text, err := parseTextPatch(section, patch.Summary)
		if err != nil {
			return patch, err
		}
		patch.Hunks = append(patch.Hunks, text.Hunks...)
	}
	return patch, nil
}

func (d *PullRequestDiff) LoadFolderPatch(_ context.Context, _ model.ResolvedCompare, folder string, files []model.FileSummary, _ bool) (model.FilePatch, error) {
	patch := model.FilePatch{Summary: model.FileSummary{Path: folder}}
	var totalBytes, totalLines int
	for _, file := range files {
		patch.Summary.Additions += file.Additions
		patch.Summary.Deletions += file.Deletions
		if file.IsBinary || file.IsSubmodule {
			continue
		}
		entry, ok := d.patches[file.Path]
		if !ok {
			return model.FilePatch{}, fmt.Errorf("missing pull request patch for %q", file.Path)
		}
		totalBytes += entry.bytes
		totalLines += entry.lines
		if totalBytes > maxPatchBytes || totalLines > maxPatchLines {
			return model.FilePatch{Summary: patch.Summary}, &OversizedError{Bytes: totalBytes, Lines: totalLines}
		}
		filePatch, err := d.loadPatch(entry)
		if err != nil {
			return model.FilePatch{Summary: patch.Summary}, err
		}
		for _, hunk := range filePatch.Hunks {
			hunk.FilePath = file.Path
			patch.Hunks = append(patch.Hunks, hunk)
		}
	}
	return patch, nil
}

func pullRequestFileSummary(section string) (model.FileSummary, error) {
	header, hunks, _ := strings.Cut(section, "\n@@ ")
	first, extended, _ := strings.Cut(header, "\n")
	file := model.FileSummary{Status: model.StatusModified, IsSubmodule: hasGitlinkMode(header)}
	for line := range strings.SplitSeq(extended, "\n") {
		switch {
		case strings.HasPrefix(line, "new file mode "):
			file.Status = model.StatusAdded
		case strings.HasPrefix(line, "deleted file mode "):
			file.Status = model.StatusDeleted
		case strings.HasPrefix(line, "rename from "):
			file.Status = model.StatusRenamed
			file.OldPath = displayGitPath(strings.TrimPrefix(line, "rename from "), "")
		case strings.HasPrefix(line, "rename to "):
			file.Path = displayGitPath(strings.TrimPrefix(line, "rename to "), "")
		case strings.HasPrefix(line, "copy from "):
			file.Status = model.StatusCopied
			file.OldPath = displayGitPath(strings.TrimPrefix(line, "copy from "), "")
		case strings.HasPrefix(line, "copy to "):
			file.Path = displayGitPath(strings.TrimPrefix(line, "copy to "), "")
		case strings.HasPrefix(line, "Binary files "), line == "GIT binary patch":
			file.IsBinary = true
		}
	}
	if file.Path == "" {
		// Unchanged paths occupy equal halves, even with spaces or Git quotes.
		pair := strings.TrimPrefix(first, gitPatchHeader)
		middle := len(pair) / 2
		if len(pair) >= 7 && len(pair)%2 == 1 && pair[middle] == ' ' {
			file.Path = displayGitPath(pair[middle+1:], "b/")
		}
	}
	if file.Path == "" {
		return model.FileSummary{}, fmt.Errorf("missing file path in GitHub patch header %q", first)
	}
	_, hunks, _ = strings.Cut(hunks, "\n")
	for line := range strings.SplitSeq(hunks, "\n") {
		if strings.HasPrefix(line, "+") {
			file.Additions++
		} else if strings.HasPrefix(line, "-") {
			file.Deletions++
		}
	}
	return file, nil
}

func displayGitPath(path, prefix string) string {
	if unquoted, err := strconv.Unquote(path); err == nil && strings.HasPrefix(path, "\"") {
		path = unquoted
	}
	path, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return ""
	}
	quoted := strconv.QuoteToGraphic(path)
	return quoted[1 : len(quoted)-1]
}
