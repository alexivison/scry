// Package theme provides semantic color tokens for the scry TUI.
// Colors may use ANSI palette indices or explicit hex values where exact chrome
// matching matters.
package theme

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// Semantic color tokens mapped to UI roles.
var (
	// Diff semantics.
	Added          = lipgloss.Color("2")       // green
	Deleted        = lipgloss.Color("1")       // red
	DiffLineText   = lipgloss.Color("255")     // white text over diff backgrounds
	DiffAddedRow   = lipgloss.Color("#162A20") // true colour only, see DiffTints
	DiffDeletedRow = lipgloss.Color("#321F22")
	DiffAddedBg    = lipgloss.Color("#005F00") // addition marker and changed spans
	DiffDeletedBg  = lipgloss.Color("#8B0000") // deletion marker and changed spans

	// Status semantics.
	Clean = Added               // green — same hue as diff additions
	Dirty = lipgloss.Color("3") // yellow
	Error = lipgloss.Color("1") // red

	// Chrome.
	Accent         = lipgloss.Color("7")       // soft bright gray
	Muted          = lipgloss.Color("8")       // dim / bright-black
	StatusBg       = lipgloss.Color("236")     // medium-dark gray
	StatusFg       = lipgloss.Color("252")     // light gray
	DividerFg      = lipgloss.Color("240")     // medium gray
	BrightText     = lipgloss.Color("255")     // white
	SelectedBg     = lipgloss.Color("237")     // subtle selected-row background
	ChromeFaint    = lipgloss.Color("239")     // lighter separators/borders
	PaneBorder     = lipgloss.Color("#373e47") // tmux pane border / divider chrome
	InactiveChrome = lipgloss.Color("#768390") // ai-party tmux inactive pane chrome
	Link           = lipgloss.Color("6")       // cyan, same hue as syntax type names
)

// DiffTint is the background of one kind of changed diff line. Row covers the
// whole line; Mark covers the leading marker and the changed words. An empty
// Row leaves the line on the terminal background.
type DiffTint struct {
	Row, Mark lipgloss.Color
}

// DiffTints returns the added and deleted line tints for a color depth.
//
// The quiet true-colour row tints cannot be quantised: both land on the same
// near-black in the 256-color palette and in the 16 ANSI colors, which made
// added and deleted rows identical. The 256-color cube has no hued step darker
// than 0x5f, so rows take its dimmest green and red (22, 52) and the marker and
// changed words one step up (28, 88) to stand out from them. The 16 colors have
// nothing dark enough for syntax colors to stay readable on (their green string
// color would vanish on a green row), so the rows keep the terminal background
// and the marker alone carries the hue.
func DiffTints(profile termenv.Profile) (added, deleted DiffTint) {
	switch profile {
	case termenv.ANSI256:
		return DiffTint{Row: "22", Mark: "28"}, DiffTint{Row: "52", Mark: "88"}
	case termenv.ANSI:
		return DiffTint{Mark: "2"}, DiffTint{Mark: "1"}
	}
	// With no color at all nothing is drawn, so the true colour tokens keep
	// the line layout identical.
	return DiffTint{Row: DiffAddedRow, Mark: DiffAddedBg}, DiffTint{Row: DiffDeletedRow, Mark: DiffDeletedBg}
}
