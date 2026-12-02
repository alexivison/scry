package panes

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/terminal"
	"github.com/alexivison/scry/internal/ui/syntax"
)

var sgrSequence = regexp.MustCompile("\x1b\\[([0-9;]*)m")

// withBackground applies one SGR sequence to the background in effect, such as
// "48;5;22" or "42"; "" means the terminal background.
func withBackground(bg string, params []string) string {
	if len(params) == 1 && (params[0] == "" || params[0] == "0") {
		return ""
	}
	for i := 0; i < len(params); i++ {
		n, _ := strconv.Atoi(params[i])
		switch {
		case n == 49:
			bg = ""
		case n >= 40 && n <= 47, n >= 100 && n <= 107:
			bg = params[i]
		case n == 48 && i+2 < len(params) && params[i+1] == "5":
			bg = strings.Join(params[i:i+3], ";")
			i += 2
		case n == 48 && i+4 < len(params) && params[i+1] == "2":
			bg = strings.Join(params[i:i+5], ";")
			i += 4
		case n == 38 && i+1 < len(params) && params[i+1] == "5":
			i += 2
		case n == 38 && i+1 < len(params) && params[i+1] == "2":
			i += 4
		}
	}
	return bg
}

// lastSequenceBefore returns the parameters of the last SGR sequence that ends
// at or before byte index.
func lastSequenceBefore(line string, index int) []string {
	found := sgrSequence.FindAllStringSubmatchIndex(line[:index], -1)
	if len(found) == 0 {
		return nil
	}
	m := found[len(found)-1]
	return strings.Split(line[m[2]:m[3]], ";")
}

func hasParams(params []string, want string) bool {
	return strings.Contains(";"+strings.Join(params, ";")+";", ";"+want+";")
}

// backgroundAt returns the background in effect at byte index.
func backgroundAt(line string, index int) string {
	bg := ""
	for _, m := range sgrSequence.FindAllStringSubmatchIndex(line[:index], -1) {
		bg = withBackground(bg, strings.Split(line[m[2]:m[3]], ";"))
	}
	return bg
}

// backgroundsIn returns every background the line sets.
func backgroundsIn(line string) map[string]bool {
	seen := map[string]bool{}
	bg := ""
	for _, m := range sgrSequence.FindAllStringSubmatch(line, -1) {
		bg = withBackground(bg, strings.Split(m[1], ";"))
		if bg != "" {
			seen[bg] = true
		}
	}
	return seen
}

// tintDepths is what each color depth must draw for changed lines.
var tintDepths = []struct {
	name          string
	text          string // bright text color drawn over the markers
	profile       termenv.Profile
	syntax        terminal.ColorProfile
	addedRow      string
	deletedRow    string
	addedMarker   string
	deletedMarker string
}{
	{"truecolor", "38;5;255", termenv.TrueColor, terminal.ColorTrueColor, "48;2;22;42;32", "48;2;50;31;34", "48;2;0;95;0", "48;2;139;0;0"},
	{"256 colors", "38;5;255", termenv.ANSI256, terminal.ColorANSI256, "48;5;22", "48;5;52", "48;5;28", "48;5;88"},
	// 16 colors have no tint dark enough for syntax colors to stay readable
	// on it, so the row keeps the terminal background and only the marker
	// carries the hue.
	{"16 colors", "97", termenv.ANSI, terminal.ColorBasic, "", "", "42", "41"},
}

// The row tints are chosen per colour depth. True colour keeps the approved
// quiet tints; below it every quantisation of those collapsed to the same
// near-black, so added and deleted rows looked identical.
func TestChangedRowsKeepTheirHueAtEveryColorDepth(t *testing.T) {
	previous := lipgloss.ColorProfile()
	defer lipgloss.SetColorProfile(previous)

	added := model.DiffLine{Kind: model.LineAdded, NewNo: intP(1), Text: "new()"}
	deleted := model.DiffLine{Kind: model.LineDeleted, OldNo: intP(1), Text: "old()"}
	context := model.DiffLine{Kind: model.LineContext, OldNo: intP(1), NewNo: intP(1), Text: "same()"}

	for _, tc := range tintDepths {
		t.Run(tc.name, func(t *testing.T) {
			lipgloss.SetColorProfile(tc.profile)
			render := func(dl model.DiffLine) string {
				return renderDiffLineHL(dl, 16, "", NoSearchMatch(), false, 4, model.LineModeWrap, 0)
			}
			a, d, c := render(added), render(deleted), render(context)

			for _, row := range []struct {
				name, line, text, marker, bg, wantRow string
			}{
				{"added", a, added.Text, "+", tc.addedMarker, tc.addedRow},
				{"deleted", d, deleted.Text, "-", tc.deletedMarker, tc.deletedRow},
			} {
				if got := backgroundAt(row.line, strings.Index(row.line, row.marker)+1); got != row.bg {
					t.Errorf("%s marker background = %q, want %q: %q", row.name, got, row.bg, row.line)
				}
				if seq := lastSequenceBefore(row.line, strings.Index(row.line, row.marker)+1); !hasParams(seq, tc.text) {
					t.Errorf("%s marker should be drawn in %s over its accent: %v", row.name, tc.text, seq)
				}
				if got := backgroundAt(row.line, strings.Index(row.line, row.text)+1); got != row.wantRow {
					t.Errorf("%s row background = %q, want %q: %q", row.name, got, row.wantRow, row.line)
				}
				if got := backgroundAt(row.line, strings.LastIndex(row.line, " ")+1); got != row.wantRow {
					t.Errorf("%s trailing cells background = %q, want %q: %q", row.name, got, row.wantRow, row.line)
				}
			}
			rowAndMarker := func(line, marker, text string) [2]string {
				return [2]string{backgroundAt(line, strings.Index(line, marker)+1), backgroundAt(line, strings.Index(line, text)+1)}
			}
			if rowAndMarker(a, "+", "new") == rowAndMarker(d, "-", "old") {
				t.Errorf("added and deleted rows are indistinguishable:\n%q\n%q", a, d)
			}
			if got := backgroundAt(c, strings.Index(c, "same")+1); got != "" {
				t.Errorf("context rows must keep the terminal background, got %q: %q", got, c)
			}
		})
	}
}

// The word-level change marks must stand out from the row they sit on at every
// color depth, otherwise the intraline diff disappears.
func TestChangedWordsStandOutFromTheirRowAtEveryColorDepth(t *testing.T) {
	previous := lipgloss.ColorProfile()
	defer lipgloss.SetColorProfile(previous)

	patch := model.FilePatch{
		Summary: model.FileSummary{Path: "notes.md", Status: model.StatusModified},
		Hunks: []model.Hunk{{
			OldStart: 1, OldLen: 1, NewStart: 1, NewLen: 1,
			Lines: []model.DiffLine{
				{Kind: model.LineDeleted, OldNo: intP(1), Text: "alpha one middle two omega"},
				{Kind: model.LineAdded, NewNo: intP(1), Text: "alpha ONE middle TWO omega"},
			},
		}},
	}
	for _, tc := range tintDepths {
		t.Run(tc.name, func(t *testing.T) {
			lipgloss.SetColorProfile(tc.profile)
			vp := NewPatchViewport(patch)
			vp.Width, vp.Height, vp.GutterVisible = 40, 3, false
			vp.selectedNoteID = "suppress-cursor"
			lines := strings.Split(vp.Render(), "\n")
			var del, add string
			for _, line := range lines {
				switch {
				case strings.Contains(line, "one"):
					del = line
				case strings.Contains(line, "ONE"):
					add = line
				}
			}
			if del == "" || add == "" {
				t.Fatalf("missing paired lines:\n%q", lines)
			}
			for _, c := range []struct{ line, changed, unchanged string }{
				{del, "one", "middle"}, {del, "two", "middle"}, {add, "ONE", "middle"}, {add, "TWO", "middle"},
			} {
				changed := backgroundAt(c.line, strings.Index(c.line, c.changed)+1)
				unchanged := backgroundAt(c.line, strings.Index(c.line, c.unchanged)+1)
				if changed == "" || changed == unchanged {
					t.Errorf("%q has background %q on a row of %q: %q", c.changed, changed, unchanged, c.line)
				}
			}
			for _, c := range []struct{ line, changed string }{{del, "one"}, {add, "ONE"}} {
				if seq := lastSequenceBefore(c.line, strings.Index(c.line, c.changed)+1); !hasParams(seq, tc.text) {
					t.Errorf("changed word %q should be drawn in %s over its accent: %v", c.changed, tc.text, seq)
				}
			}
			delWord := backgroundAt(del, strings.Index(del, "one")+1)
			addWord := backgroundAt(add, strings.Index(add, "ONE")+1)
			if delWord == addWord {
				t.Errorf("changed words share background %q on both sides", delWord)
			}
		})
	}
}

// Syntax-highlighted bodies are drawn token by token over the row tint, a
// separate path from plain bodies.
func TestHighlightedRowsKeepTheirTintAtEveryColorDepth(t *testing.T) {
	previous := lipgloss.ColorProfile()
	defer lipgloss.SetColorProfile(previous)

	patch := model.FilePatch{
		Summary: model.FileSummary{Path: "main.go", Status: model.StatusModified},
		Hunks: []model.Hunk{{
			OldStart: 1, OldLen: 1, NewStart: 1, NewLen: 1,
			Lines: []model.DiffLine{
				{Kind: model.LineDeleted, OldNo: intP(1), Text: `return "old"`},
				{Kind: model.LineAdded, NewNo: intP(1), Text: `return "new"`},
			},
		}},
	}
	for _, tc := range tintDepths {
		t.Run(tc.name, func(t *testing.T) {
			lipgloss.SetColorProfile(tc.profile)
			vp := NewPatchViewport(patch)
			vp.Width, vp.Height, vp.GutterVisible = 30, 3, false
			vp.selectedNoteID = "suppress-cursor"
			vp.SetSyntaxHighlighter(syntax.NewLineCache("main.go", "", "", tc.syntax))
			var del, add string
			for _, line := range strings.Split(vp.Render(), "\n") {
				switch {
				case strings.Contains(line, "old"):
					del = line
				case strings.Contains(line, "new"):
					add = line
				}
			}
			if del == "" || add == "" {
				t.Fatalf("missing rendered lines:\n%q", vp.Render())
			}
			for _, c := range []struct{ name, line, word, marker, row, mark string }{
				{"added", add, "return", "+", tc.addedRow, tc.addedMarker},
				{"deleted", del, "return", "-", tc.deletedRow, tc.deletedMarker},
			} {
				if got := backgroundAt(c.line, strings.Index(c.line, c.marker)+1); got != c.mark {
					t.Errorf("%s marker background = %q, want %q: %q", c.name, got, c.mark, c.line)
				}
				if got := backgroundAt(c.line, strings.Index(c.line, c.word)+1); got != c.row {
					t.Errorf("%s keyword background = %q, want the row tint %q: %q", c.name, got, c.row, c.line)
				}
				if got := backgroundAt(c.line, strings.LastIndex(c.line, " ")+1); got != c.row {
					t.Errorf("%s trailing cells background = %q, want %q: %q", c.name, got, c.row, c.line)
				}
			}
			// the changed word is drawn over the stronger mark
			if got := backgroundAt(add, strings.Index(add, "new")+1); got != tc.addedMarker {
				t.Errorf("changed word background = %q, want %q: %q", got, tc.addedMarker, add)
			}
		})
	}
}

// The syntax highlighter hands back the body untouched when it has nothing to
// add, for example with colors off. The row must then be drawn from the diff
// styles rather than printed bare.
func TestRowsKeepTheirTintWhenTheHighlighterAddsNothing(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(previous)

	patch := model.FilePatch{
		Summary: model.FileSummary{Path: "main.go", Status: model.StatusModified},
		Hunks: []model.Hunk{{
			OldStart: 1, OldLen: 1, NewStart: 1, NewLen: 2,
			Lines: []model.DiffLine{
				{Kind: model.LineDeleted, OldNo: intP(1), Text: "alpha one middle"},
				{Kind: model.LineAdded, NewNo: intP(1), Text: "alpha ONE middle"},
				{Kind: model.LineAdded, NewNo: intP(2), Text: "extra line"},
			},
		}},
	}
	for name, mode := range map[string]model.PatchDiffMode{
		"unified": model.PatchDiffModeUnified, "side-by-side": model.PatchDiffModeSideBySide,
	} {
		t.Run(name, func(t *testing.T) {
			vp := NewPatchViewport(patch)
			vp.DiffMode, vp.Width, vp.Height, vp.GutterVisible = mode, 60, 6, false
			vp.selectedNoteID = "suppress-cursor"
			vp.SetSyntaxHighlighter(syntax.NewLineCache("main.go", "", "", terminal.ColorNone))
			rows := strings.Split(vp.Render(), "\n")
			find := func(text string) string {
				for _, row := range rows {
					if strings.Contains(row, text) {
						return row
					}
				}
				t.Fatalf("no row with %q:\n%q", text, rows)
				return ""
			}
			// side by side shows both lines on one row: the deleted one first
			check := func(row string, index int, text, want string) {
				t.Helper()
				if got := backgroundAt(row, index+1); got != want {
					t.Errorf("%q has background %q, want %q: %q", text, got, want, row)
				}
			}
			added, deleted := find("ONE"), find("one")
			check(added, strings.LastIndex(added, "alpha"), "added alpha", "48;5;22") // row tint
			check(added, strings.Index(added, "ONE"), "ONE", "48;5;28")               // changed word
			check(added, strings.LastIndex(added, "middle"), "added middle", "48;5;22")
			extra := find("extra")
			check(extra, strings.Index(extra, "extra"), "extra", "48;5;22")
			check(deleted, strings.Index(deleted, "alpha"), "deleted alpha", "48;5;52")
			check(deleted, strings.Index(deleted, "one"), "one", "48;5;88")
			check(deleted, strings.Index(deleted, "middle"), "deleted middle", "48;5;52")
		})
	}
}

// A wrapped line continues on rows whose marker cell is blank; the marker
// accent belongs to the first row only.
func TestWrappedRowsKeepTheMarkerAccentOnTheFirstRow(t *testing.T) {
	previous := lipgloss.ColorProfile()
	defer lipgloss.SetColorProfile(previous)

	patch := model.FilePatch{
		Summary: model.FileSummary{Path: "notes.txt", Status: model.StatusModified},
		Hunks: []model.Hunk{{
			OldStart: 1, OldLen: 0, NewStart: 1, NewLen: 1,
			Lines: []model.DiffLine{{Kind: model.LineAdded, NewNo: intP(1), Text: strings.Repeat("abcdefghij", 10)}},
		}},
	}
	for _, tc := range tintDepths {
		for name, mode := range map[string]model.PatchDiffMode{
			"unified": model.PatchDiffModeUnified, "side-by-side": model.PatchDiffModeSideBySide,
		} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				lipgloss.SetColorProfile(tc.profile)
				vp := NewPatchViewport(patch)
				vp.DiffMode, vp.Width, vp.Height, vp.GutterVisible = mode, 40, 8, false
				vp.selectedNoteID = "suppress-cursor"
				var rows []string
				for _, row := range strings.Split(vp.Render(), "\n") {
					if text := strings.TrimSpace(ansi.Strip(row)); text != "" && !strings.HasPrefix(text, "@@") {
						rows = append(rows, row)
					}
				}
				if len(rows) < 3 {
					t.Fatalf("the line should wrap onto several rows: %q", rows)
				}
				if !backgroundsIn(rows[0])[tc.addedMarker] {
					t.Errorf("the first row lost its marker accent %q: %q", tc.addedMarker, rows[0])
				}
				for _, row := range rows[1:] {
					if backgroundsIn(row)[tc.addedMarker] {
						t.Errorf("a continuation row carries the marker accent %q: %q", tc.addedMarker, row)
					}
				}
			})
		}
	}
}
