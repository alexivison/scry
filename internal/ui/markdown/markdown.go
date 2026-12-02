// Package markdown renders GitHub-flavoured Markdown as styled terminal lines.
//
// Render parses with goldmark, walks the AST and emits lines that are never
// wider than the requested width. All text from the document is stripped of
// terminal control sequences, so a pull request body cannot inject escapes.
package markdown

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"

	"github.com/alexivison/scry/internal/terminal"
)

const (
	// maxRunes is GitHub's own limit for a pull request body.
	maxRunes = 65536
	// maxDepth bounds container nesting (quotes and list items).
	maxDepth = 12
	// maxHighlightBlock and maxHighlightLine bound the code sent to the syntax
	// highlighter. Chroma lexers are super-linear on adversarial input, so only
	// blocks of ordinary size are highlighted; others are shown plain.
	maxHighlightBlock = 4096
	maxHighlightLine  = 256
	// highlightBudget bounds the bytes highlighted in one render.
	highlightBudget = 16 * 1024
	// maxLanguages bounds distinct code fence languages looked up per render.
	maxLanguages = 8
	// minInner is the narrowest content column a container will indent into.
	minInner = 4
)

const (
	defaultParseBudget          = 150 * time.Millisecond
	defaultHighlightBlockBudget = 50 * time.Millisecond
	defaultHighlightTimeBudget  = 100 * time.Millisecond
)

var (
	// parseBudget bounds goldmark, which is super-linear on a few adversarial
	// inputs such as tens of thousands of unmatched "[a](". A parse that
	// overruns is finished in the background and picked up by a later render.
	parseBudget = defaultParseBudget
	// highlightBlockBudget is the deadline for one block; a block that overruns
	// is shown plain. highlightTimeBudget caps all highlighting in one render.
	highlightBlockBudget = defaultHighlightBlockBudget
	highlightTimeBudget  = defaultHighlightTimeBudget
)

// testHooks lets tests observe work that must not happen. All nil in production.
var testHooks struct {
	parseStart func()                          // start of a background parse
	lookup     func(language string)           // before a language is looked up
	highlight  func(language string, size int) // in the goroutine that highlights a block
}

// fitTruncations counts lines the final width check had to cut. Layout is
// meant to make that never happen, so tests assert it does not.
var fitTruncations atomic.Int64

type renderKey struct {
	src     string
	width   int
	profile terminal.ColorProfile
	color   termenv.Profile
}

var lastRender struct {
	sync.Mutex
	key   renderKey
	lines []string
	set   bool
}

// Render converts src to styled terminal lines at most width cells wide.
// profile selects syntax highlighting colors for code blocks. The most recent
// result is reused, because every key press re-renders the same body; the
// caller owns the returned slice.
func Render(src string, width int, profile terminal.ColorProfile) []string {
	width = max(width, 1)
	key := renderKey{src, width, profile, lipgloss.ColorProfile()}
	lastRender.Lock()
	if lastRender.set && lastRender.key == key {
		lines := slices.Clone(lastRender.lines)
		lastRender.Unlock()
		return lines
	}
	lastRender.Unlock()

	lines, final := render(src, width, profile)
	if final {
		lastRender.Lock()
		lastRender.key, lastRender.lines, lastRender.set = key, slices.Clone(lines), true
		lastRender.Unlock()
	}
	return lines
}

// render reports final=false for a plain-text fallback, which must not be
// remembered because a later parse may succeed.
func render(src string, width int, profile terminal.ColorProfile) (lines []string, final bool) {
	body, truncated := prepare(src)
	r := &renderer{profile: profile, styles: map[sty]lipgloss.Style{}, hlLeft: highlightBudget}
	defer func() {
		if recover() != nil {
			lines, final = r.finish(r.plain(body, width), width, truncated), false
		}
	}()

	doc, source, ok := parse(body)
	if !ok {
		return r.finish(r.plain(body, width), width, truncated), false
	}
	r.src = source
	return r.finish(r.blocks(doc, env{width: width}, false), width, truncated), true
}

// finish adds the truncation notice, trims blank edges and applies the final
// width guarantee.
func (r *renderer) finish(lines []string, width int, truncated bool) []string {
	if truncated {
		lines = append(lines, "", r.styled("… description truncated", styMuted|styItalic))
	}
	lines = trimBlank(lines)
	if len(lines) == 0 {
		lines = r.wrap([]span{{"No description.", styMuted | styItalic}}, width)
	}
	return fit(lines, width)
}

// prepare caps the body at GitHub's limit, normalises newlines and removes
// terminal escape sequences and control characters.
func prepare(src string) (string, bool) {
	truncated := false
	if len(src) > maxRunes && utf8.RuneCountInString(src) > maxRunes {
		cut := 0
		for range maxRunes {
			_, size := utf8.DecodeRuneInString(src[cut:])
			cut += size
		}
		src, truncated = src[:cut], true
	}
	src = strings.ToValidUTF8(src, "�")
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	if strings.ContainsRune(src, '\x1b') {
		src = ansi.Strip(src)
	}
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unsafeRune(r) {
			return -1
		}
		return r
	}, src), truncated
}

// clean makes text taken from the document safe to print on one line.
func clean(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return strings.Map(func(r rune) rune {
				switch {
				case r == '\t':
					return ' '
				case unsafeRune(r):
					return -1
				}
				return r
			}, strings.ToValidUTF8(s, "�"))
		}
	}
	return s
}

// unsafeRune reports control and bidirectional-override characters. Entity
// references can produce them after the source has already been stripped.
func unsafeRune(r rune) bool {
	switch {
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r == 0x061c, r == 0x200e, r == 0x200f, r == 0x2028, r == 0x2029, r == 0xfeff:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x206f:
		return true
	case r >= 0xfff9 && r <= 0xfffb, r >= 0xe0000 && r <= 0xe007f:
		return true // interlinear annotation and invisible tag characters
	}
	return false
}

var parseState struct {
	sync.Mutex
	set    bool
	gen    uint64
	src    string
	source []byte
	doc    ast.Node // nil while parsing, or if parsing failed
}

// parse returns the goldmark AST for src. The latest result is kept, because
// the body is re-rendered on every width change and key press. A parse that
// overruns parseBudget is left running; the caller falls back to plain text
// meanwhile, and the finished AST is picked up by the next call.
func parse(src string) (ast.Node, []byte, bool) {
	parseState.Lock()
	if parseState.set && parseState.src == src {
		doc, source := parseState.doc, parseState.source
		parseState.Unlock()
		return doc, source, doc != nil
	}
	parseState.gen++
	gen := parseState.gen
	source := []byte(src)
	parseState.set, parseState.src, parseState.source, parseState.doc = true, src, source, nil
	parseState.Unlock()

	done := make(chan ast.Node, 1)
	go func() {
		var doc ast.Node
		defer func() {
			_ = recover() // a failed parse leaves doc nil
			parseState.Lock()
			if parseState.gen == gen {
				parseState.doc = doc
			}
			parseState.Unlock()
			done <- doc
		}()
		if hook := testHooks.parseStart; hook != nil {
			hook()
		}
		doc = goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser().Parse(text.NewReader(source))
	}()
	timer := time.NewTimer(parseBudget)
	defer timer.Stop()
	var doc ast.Node
	select {
	case doc = <-done:
	case <-timer.C:
	}
	return doc, source, doc != nil
}

// plain is the fallback for bodies that cannot be rendered as Markdown:
// the text, wrapped, with its line structure kept.
func (r *renderer) plain(src string, width int) []string {
	var spans []span
	for _, line := range strings.Split(strings.TrimRight(src, "\n"), "\n") {
		spans = append(spans, span{clean(line), 0}, lineBreak)
	}
	return r.wrap(spans, width)
}

// fit is the final guarantee that no line is wider than width or spans lines.
func fit(lines []string, width int) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		for _, part := range strings.Split(line, "\n") {
			if ansi.StringWidth(part) > width {
				fitTruncations.Add(1)
				part = ansi.Truncate(part, width, "") + "\x1b[0m"
			}
			out = append(out, part)
		}
	}
	return out
}

func trimBlank(lines []string) []string {
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
