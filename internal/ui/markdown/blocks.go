package markdown

import (
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"

	"github.com/alexivison/scry/internal/terminal"
	"github.com/alexivison/scry/internal/ui/syntax"
)

type renderer struct {
	src     []byte
	profile terminal.ColorProfile
	styles  map[sty]lipgloss.Style
	hlLeft  int           // bytes still allowed through the highlighter
	hlSpent time.Duration // time spent looking up languages and highlighting
	langs   map[string]*syntax.Highlighter
	entity  entityDecoder
}

// env carries the layout state of the block being rendered.
type env struct {
	width int // columns available to the block
	depth int // container nesting
	lists int // list nesting, selects the bullet glyph
	base  sty // inherited text style, e.g. block quote tone
}

func (e env) inner(prefix int) env {
	e.width -= prefix
	e.depth++
	return e
}

// blocks renders the children of a container. Blocks are separated by a blank
// line unless the container is a tight list item or the previous block is a
// heading, which labels what follows.
func (r *renderer) blocks(parent ast.Node, e env, tight bool) []string {
	var out []string
	afterHeading := false
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		lines := r.block(c, e)
		if len(lines) == 0 {
			continue
		}
		if len(out) > 0 && !tight && !afterHeading {
			out = append(out, "")
		}
		out = append(out, lines...)
		_, afterHeading = c.(*ast.Heading)
	}
	return out
}

func (r *renderer) block(n ast.Node, e env) []string {
	if e.depth > maxDepth {
		return []string{r.styled("…", styMuted)}
	}
	switch n := n.(type) {
	case *ast.Heading:
		return r.heading(n, e)
	case *ast.Paragraph, *ast.TextBlock:
		return r.wrap(r.inlineSpans(n, e.base), e.width)
	case *ast.ThematicBreak:
		return []string{r.rule(e.width)}
	case *ast.FencedCodeBlock:
		return r.code(n, string(n.Language(r.src)), e.width)
	case *ast.CodeBlock:
		return r.code(n, "", e.width)
	case *ast.Blockquote:
		return r.quote(n, e)
	case *ast.List:
		return r.list(n, e)
	case *ast.HTMLBlock:
		raw := r.rawLines(n)
		if lines, ok := r.preBlock(raw, e.width); ok {
			return lines
		}
		return r.wrap(r.htmlSpans(raw, false), e.width)
	case *east.Table:
		return r.table(n, e)
	}
	if n.HasChildren() {
		return r.blocks(n, e, false)
	}
	return nil
}

func (r *renderer) rule(width int) string {
	return r.styled(strings.Repeat("─", width), styRule)
}

// heading styles by level and underlines levels 1 and 2 with a thin rule: the
// first across the width, the second only as far as its text.
func (r *renderer) heading(n *ast.Heading, e env) []string {
	lines := r.wrap(r.inlineSpans(n, sty(min(max(n.Level, 1), 6))), e.width)
	switch n.Level {
	case 1:
		lines = append(lines, r.rule(e.width))
	case 2:
		widest := 0
		for _, line := range lines {
			widest = max(widest, ansi.StringWidth(line))
		}
		lines = append(lines, r.rule(widest))
	}
	return lines
}

func (r *renderer) quote(n *ast.Blockquote, e env) []string {
	const prefix = 2
	if e.width-prefix < minInner {
		return r.blocks(n, e.inner(0), false)
	}
	inner := e.inner(prefix)
	inner.base = styQuote
	rule := r.styled("│", styRule)
	lines := r.blocks(n, inner, false)
	for i, line := range lines {
		if line == "" {
			lines[i] = rule
		} else {
			lines[i] = rule + " " + line
		}
	}
	return lines
}

func (r *renderer) list(l *ast.List, e env) []string {
	var items []ast.Node
	for c := l.FirstChild(); c != nil; c = c.NextSibling() {
		items = append(items, c)
	}
	labelWidth := 0
	labels := make([]string, len(items))
	if l.IsOrdered() {
		for i := range items {
			labels[i] = strconv.Itoa(l.Start+i) + string(l.Marker)
			labelWidth = max(labelWidth, len(labels[i]))
		}
	}

	var out []string
	inner := e
	inner.lists++
	for i, item := range items {
		marker, markerStyle := r.bullet(e.lists), styMuted
		task, checked := taskState(item)
		switch {
		case task && checked:
			marker, markerStyle = "[x]", styAdded
		case task:
			marker = "[ ]"
		case l.IsOrdered():
			marker = strings.Repeat(" ", labelWidth-len(labels[i])) + labels[i]
		}

		prefix := ansi.StringWidth(marker) + 1
		var lines []string
		if e.width-prefix < minInner {
			lines = r.blocks(item, inner.inner(0), l.IsTight)
		} else {
			lines = r.blocks(item, inner.inner(prefix), l.IsTight)
			if len(lines) == 0 {
				lines = []string{""}
			}
			lead := r.styled(marker, markerStyle) + " "
			indent := strings.Repeat(" ", prefix)
			for j, line := range lines {
				switch {
				case j == 0:
					lines[j] = lead + line
				case line != "":
					lines[j] = indent + line
				}
			}
		}
		if len(lines) == 0 {
			continue
		}
		if len(out) > 0 && !l.IsTight {
			out = append(out, "")
		}
		out = append(out, lines...)
	}
	return out
}

func (r *renderer) bullet(level int) string {
	switch level {
	case 0:
		return "•"
	case 1:
		return "◦"
	}
	return "▪"
}

// taskState reports a GFM task list item and whether it is checked.
func taskState(item ast.Node) (task, checked bool) {
	first := item.FirstChild()
	if first == nil {
		return false, false
	}
	box, ok := first.FirstChild().(*east.TaskCheckBox)
	if !ok {
		return false, false
	}
	return true, box.IsChecked
}

// code renders a code block behind a thin gutter. Known languages are
// highlighted as one document so multi-line strings and comments stay intact.
func (r *renderer) code(n ast.Node, language string, width int) []string {
	var lines []string
	segments := n.Lines()
	for i := range segments.Len() {
		seg := segments.At(i)
		lines = append(lines, string(seg.Value(r.src)))
	}
	return r.codeLines(lines, language, width)
}

func (r *renderer) codeLines(lines []string, language string, width int) []string {
	for i, line := range lines {
		lines[i] = clean(strings.ReplaceAll(strings.TrimRight(line, "\r\n"), "\t", "    "))
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}

	inner := width
	gutter := ""
	if width >= 2*minInner {
		inner = width - 2
		gutter = r.styled("▏", styRule) + " "
	}
	rendered := r.highlight(lines, language)

	var out []string
	for i, line := range lines {
		if ansi.StringWidth(line) <= inner {
			out = append(out, strings.TrimRight(gutter+rendered[i], " "))
			continue
		}
		for _, part := range cutCells(line, inner) {
			out = append(out, gutter+part)
		}
	}
	return out
}

// cutCells splits text into pieces of at most width cells, between grapheme
// clusters. A cluster wider than width is replaced by "?".
func cutCells(text string, width int) []string {
	var parts []string
	from, cells, state := 0, 0, byte(0)
	for pos := 0; pos < len(text); {
		_, w, n, next := ansi.DecodeSequence(text[pos:], state, nil)
		state = next
		if w > width {
			if pos > from {
				parts = append(parts, text[from:pos])
			}
			parts = append(parts, "?")
			pos += n
			from, cells = pos, 0
			continue
		}
		if cells+w > width {
			parts = append(parts, text[from:pos])
			from, cells = pos, 0
		}
		cells += w
		pos += n
	}
	if from < len(text) || len(parts) == 0 {
		parts = append(parts, text[from:])
	}
	return parts
}

// highlight returns one styled line per source line. Blocks that are large,
// have long lines, or run past their time budget are returned as plain text.
func (r *renderer) highlight(lines []string, language string) []string {
	plain := append([]string(nil), lines...)
	switch strings.ToLower(language) {
	case "diff", "patch":
		for i, line := range plain {
			switch {
			case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
				plain[i] = r.styled(line, styAdded)
			case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
				plain[i] = r.styled(line, styDeleted)
			case strings.HasPrefix(line, "@@"):
				plain[i] = r.styled(line, styMuted)
			}
		}
		return plain
	}
	if language == "" || !r.mayHighlight(lines) {
		return plain
	}

	started := time.Now()
	defer func() { r.hlSpent += time.Since(started) }()
	h := r.highlighter(strings.TrimSpace(language))
	if h == nil {
		return plain
	}
	body := strings.Join(lines, "\n")
	r.hlLeft -= len(body)
	budget := min(highlightBlockBudget, highlightTimeBudget-r.hlSpent-time.Since(started))
	if budget <= 0 {
		return plain
	}
	highlighted, ok := highlightWithin(h, language, body, budget)
	if !ok {
		return plain
	}
	out := strings.Split(highlighted, "\n")
	if len(out) == len(lines)+1 && ansi.Strip(out[len(out)-1]) == "" {
		out = out[:len(out)-1] // some lexers append a final newline
	}
	if len(out) != len(lines) {
		return plain
	}
	return out
}

// mayHighlight applies the deterministic limits: block size, line length, the
// bytes left in this render and the time already spent.
func (r *renderer) mayHighlight(lines []string) bool {
	if r.hlSpent >= highlightTimeBudget {
		return false
	}
	total := 0
	for _, line := range lines {
		if len(line) > maxHighlightLine {
			return false
		}
		total += len(line) + 1
	}
	return total <= maxHighlightBlock && total <= r.hlLeft
}

// highlighter looks up a language once per render. Names that cannot be
// languages are never looked up, and new languages are refused after
// maxLanguages, so a body of distinct or hostile fence labels cannot make
// every render slow.
func (r *renderer) highlighter(language string) *syntax.Highlighter {
	if !syntax.ValidLanguage(language) {
		return nil
	}
	if h, ok := r.langs[language]; ok {
		return h
	}
	if len(r.langs) >= maxLanguages {
		return nil
	}
	if r.langs == nil {
		r.langs = map[string]*syntax.Highlighter{}
	}
	if hook := testHooks.lookup; hook != nil {
		hook(language)
	}
	h := syntax.NewLanguageHighlighter(language, r.profile)
	r.langs[language] = h
	return h
}

var (
	// highlightRunaways counts highlights that overran their deadline and are
	// still running in the background. While one is, nothing else is highlighted.
	highlightRunaways atomic.Int32

	slowBlocks = struct {
		sync.Mutex
		keys map[uint64]struct{}
	}{keys: map[uint64]struct{}{}}
)

const maxSlowBlocks = 256

// highlightWithin runs the highlighter under a deadline, since a lexer cannot
// be interrupted. A block that overruns is remembered so it is not retried on
// the next render, and at most one overrun is left running at a time.
func highlightWithin(h *syntax.Highlighter, language, body string, budget time.Duration) (string, bool) {
	hash := fnv.New64a()
	hash.Write([]byte(language + "\x00" + body))
	key := hash.Sum64()
	slowBlocks.Lock()
	_, slow := slowBlocks.keys[key]
	slowBlocks.Unlock()
	if slow || highlightRunaways.Load() > 0 {
		return "", false
	}

	var state atomic.Int32 // 0 running, 1 abandoned by the caller, 2 delivered
	done := make(chan string, 1)
	go func() {
		if hook := testHooks.highlight; hook != nil {
			hook(language, len(body))
		}
		out := h.Highlight(body)
		if state.CompareAndSwap(0, 2) {
			done <- out
		} else {
			highlightRunaways.Add(-1)
		}
	}()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case out := <-done:
		return out, true
	case <-timer.C:
	}
	highlightRunaways.Add(1)
	if !state.CompareAndSwap(0, 1) {
		highlightRunaways.Add(-1) // it finished just as the timer fired
		return <-done, true
	}
	slowBlocks.Lock()
	if len(slowBlocks.keys) >= maxSlowBlocks {
		clear(slowBlocks.keys)
	}
	slowBlocks.keys[key] = struct{}{}
	slowBlocks.Unlock()
	return "", false
}

// rawLines returns the source text of a block that goldmark did not interpret.
func (r *renderer) rawLines(n ast.Node) string {
	var b strings.Builder
	segments := n.Lines()
	for i := range segments.Len() {
		seg := segments.At(i)
		b.Write(seg.Value(r.src))
	}
	if h, ok := n.(*ast.HTMLBlock); ok && h.HasClosure() {
		b.Write(h.ClosureLine.Value(r.src))
	}
	return b.String()
}
