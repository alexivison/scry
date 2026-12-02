package markdown

import (
	"bufio"
	"bytes"
	"html"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	goldhtml "github.com/yuin/goldmark/renderer/html"

	"github.com/alexivison/scry/internal/ui/theme"
)

// sty is a bit set describing the style of a run of text. The low three bits
// hold the heading level, so heading styles combine with inline emphasis.
type sty uint16

const (
	headingMask sty = 0b111
	styBold     sty = 1 << (iota + 2)
	styItalic
	styStrike
	styCode
	styLink
	styMuted
	styQuote
	styAdded
	styDeleted
	styRule
)

func (r *renderer) styled(text string, f sty) string {
	if f == 0 || text == "" {
		return text
	}
	s, ok := r.styles[f]
	if !ok {
		s = styleFor(f)
		r.styles[f] = s
	}
	return s.Render(text)
}

func styleFor(f sty) lipgloss.Style {
	s := lipgloss.NewStyle()
	switch f & headingMask {
	case 1, 2:
		s = s.Bold(true).Foreground(theme.BrightText)
	case 3:
		s = s.Bold(true).Foreground(theme.Accent)
	case 4:
		s = s.Bold(true).Foreground(theme.InactiveChrome)
	case 5:
		s = s.Italic(true).Foreground(theme.InactiveChrome)
	case 6:
		s = s.Faint(true).Italic(true).Foreground(theme.InactiveChrome)
	}
	if f&styQuote != 0 {
		s = s.Foreground(theme.Accent)
	}
	if f&styBold != 0 {
		s = s.Bold(true)
	}
	if f&styItalic != 0 {
		s = s.Italic(true)
	}
	if f&styMuted != 0 {
		s = s.Foreground(theme.Muted)
	}
	if f&styStrike != 0 {
		s = s.Strikethrough(true).Foreground(theme.Muted)
	}
	if f&styCode != 0 {
		s = s.Foreground(theme.BrightText).Background(theme.SelectedBg)
	}
	if f&styLink != 0 {
		s = s.Underline(true).Foreground(theme.Link)
	}
	if f&styAdded != 0 {
		s = s.Foreground(theme.Added)
	}
	if f&styDeleted != 0 {
		s = s.Foreground(theme.Deleted)
	}
	if f&styRule != 0 {
		s = s.Foreground(theme.DividerFg)
	}
	return s
}

// span is a run of text in one style. A span holding only "\n" is a line break.
type span struct {
	text string
	sty  sty
}

var lineBreak = span{text: "\n"}

const maxInlineDepth = 24

// inlineSpans flattens the inline content of a block into styled spans.
func (r *renderer) inlineSpans(n ast.Node, base sty) []span {
	var out []span
	r.inlines(n, base, 0, &out)
	return out
}

func (r *renderer) inlines(n ast.Node, f sty, depth int, out *[]span) {
	if depth > maxInlineDepth {
		return
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *ast.Text:
			*out = append(*out, span{r.text(c), f})
			if c.HardLineBreak() || c.SoftLineBreak() {
				// GitHub shows single newlines in a description as line breaks.
				*out = append(*out, lineBreak)
			}
		case *ast.String:
			*out = append(*out, span{clean(string(c.Value)), f})
		case *ast.CodeSpan:
			*out = append(*out, span{clean(strings.ReplaceAll(r.codeSpanText(c), "\n", " ")), f | styCode})
		case *ast.Emphasis:
			flag := styItalic
			if c.Level >= 2 {
				flag = styBold
			}
			r.inlines(c, f|flag, depth+1, out)
		case *east.Strikethrough:
			r.inlines(c, f|styStrike, depth+1, out)
		case *ast.Link:
			start := len(*out)
			r.inlines(c, f|styLink, depth+1, out)
			label := spanText((*out)[start:])
			if dest := r.decoded(c.Destination); urlAddsInfo(label, dest) {
				*out = append(*out, span{" (" + dest + ")", f | styMuted})
			}
		case *ast.AutoLink:
			*out = append(*out, span{clean(string(c.Label(r.src))), f | styLink})
		case *ast.Image:
			var alt []span
			r.inlines(c, 0, depth+1, &alt)
			*out = append(*out, span{imageLabel(spanText(alt)), f | styMuted | styItalic})
		case *ast.RawHTML:
			// a tag or comment may span lines, so its segments are joined first
			var raw strings.Builder
			for i := range c.Segments.Len() {
				seg := c.Segments.At(i)
				raw.Write(seg.Value(r.src))
			}
			*out = append(*out, r.htmlSpans(raw.String(), true)...)
		case *east.TaskCheckBox:
			// shown as the list marker
		default:
			r.inlines(c, f, depth+1, out)
		}
	}
}

func (r *renderer) codeSpanText(n *ast.CodeSpan) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			b.Write(t.Segment.Value(r.src))
		}
	}
	return b.String()
}

func spanText(spans []span) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.text)
	}
	return b.String()
}

func imageLabel(alt string) string {
	alt = strings.TrimSpace(alt)
	if alt == "" {
		return "[image]"
	}
	return "[image: " + alt + "]"
}

// urlAddsInfo reports whether a link destination says more than its label.
func urlAddsInfo(label, dest string) bool {
	if dest == "" || strings.HasPrefix(dest, "#") {
		return false
	}
	return comparableURL(label) != comparableURL(dest)
}

func comparableURL(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "mailto:")
	if i := strings.Index(s, "://"); i >= 0 && i <= 8 {
		s = s[i+3:]
	}
	return strings.TrimSuffix(s, "/")
}

// entityDecoder resolves backslash escapes and entity references with
// goldmark's own writer, so text matches what GitHub would show.
type entityDecoder struct {
	buf bytes.Buffer
	w   *bufio.Writer
}

func (d *entityDecoder) decode(b []byte) string {
	if d.w == nil {
		d.w = bufio.NewWriter(&d.buf)
	}
	d.buf.Reset()
	d.w.Reset(&d.buf)
	goldhtml.DefaultWriter.Write(d.w, b)
	_ = d.w.Flush()
	return html.UnescapeString(d.buf.String())
}

// text returns the visible text of a Text node.
func (r *renderer) text(n *ast.Text) string {
	if n.IsRaw() {
		return clean(string(n.Value(r.src)))
	}
	return r.decoded(n.Value(r.src))
}

// decoded resolves backslash escapes and entity references in b.
func (r *renderer) decoded(b []byte) string {
	if bytes.ContainsAny(b, "\\&\x00") {
		return clean(r.entity.decode(b))
	}
	return clean(string(b))
}

// token is a run of non-space cells: a word, or several styled pieces that
// touch without whitespace, such as **bold**, which must not be split apart.
type token struct {
	lo, hi int // range in the shared fragment slice
	cells  int
	sep    sty // style of the whitespace that follows
}

// wrap breaks spans into lines at most width cells wide, splitting only at
// spaces unless a word is wider than a line.
func (r *renderer) wrap(spans []span, width int) []string {
	w := &wrapper{r: r, width: max(width, 1)}
	var frags []span
	var toks []token
	start := 0
	for i := 0; i <= len(spans); i++ {
		if i < len(spans) && spans[i] != lineBreak {
			continue
		}
		frags, toks = tokenize(spans[start:i], frags[:0], toks[:0])
		w.place(frags, toks)
		start = i + 1
	}
	for len(w.lines) > 0 && w.lines[len(w.lines)-1] == "" {
		w.lines = w.lines[:len(w.lines)-1]
	}
	return w.lines
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' }

// tokenize splits spans into words. Runs of spaces collapse to one separator
// that keeps the style it was written in, so a struck-through or tinted
// phrase stays unbroken.
func tokenize(spans []span, frags []span, toks []token) ([]span, []token) {
	tok := token{lo: len(frags)}
	open := false
	add := func(text string, f sty) {
		frags = append(frags, span{text, f})
		tok.cells += ansi.StringWidth(text)
		open = true
	}
	for _, s := range spans {
		t := s.text
		for len(t) > 0 {
			i := 0
			for i < len(t) && !isSpace(t[i]) {
				i++
			}
			if i > 0 {
				add(t[:i], s.sty)
			}
			j := i
			for j < len(t) && isSpace(t[j]) {
				j++
			}
			if j > i && open {
				tok.hi, tok.sep = len(frags), s.sty
				toks = append(toks, tok)
				tok, open = token{lo: len(frags)}, false
			}
			t = t[j:]
		}
	}
	if open {
		tok.hi = len(frags)
		toks = append(toks, tok)
	}
	return frags, toks
}

type wrapper struct {
	r     *renderer
	width int
	lines []string
	cur   []span
	cells int
	sep   sty
}

// place lays one logical line of tokens into the output.
func (w *wrapper) place(frags []span, toks []token) {
	for _, tok := range toks {
		if w.cells > 0 {
			if w.cells+1+tok.cells <= w.width {
				w.push(" ", w.sep, 1)
			} else {
				w.flush()
			}
		}
		if tok.cells <= w.width {
			for _, f := range frags[tok.lo:tok.hi] {
				w.push(f.text, f.sty, ansi.StringWidth(f.text))
			}
		} else {
			w.split(frags[tok.lo:tok.hi])
		}
		w.sep = tok.sep
	}
	w.flush()
}

// split places a word wider than a line, breaking between grapheme clusters.
func (w *wrapper) split(frags []span) {
	for _, f := range frags {
		text, from, pos, pending := f.text, 0, 0, 0
		emit := func() {
			w.push(text[from:pos], f.sty, pending)
			from, pending = pos, 0
		}
		state := byte(0)
		for pos < len(text) {
			_, cells, n, next := ansi.DecodeSequence(text[pos:], state, nil)
			state = next
			if cells > w.width {
				// a wide character in a one-column line cannot be shown
				emit()
				if w.cells+1 > w.width {
					w.flush()
				}
				w.push("?", f.sty, 1)
				pos += n
				from = pos
				continue
			}
			if w.cells+pending+cells > w.width {
				emit()
				w.flush()
			}
			pending += cells
			pos += n
		}
		emit()
	}
}

func (w *wrapper) push(text string, f sty, cells int) {
	if text == "" {
		return
	}
	if n := len(w.cur); n > 0 && w.cur[n-1].sty == f {
		w.cur[n-1].text += text
	} else {
		w.cur = append(w.cur, span{text, f})
	}
	w.cells += cells
}

func (w *wrapper) flush() {
	var b strings.Builder
	for _, s := range w.cur {
		b.WriteString(w.r.styled(s.text, s.sty))
	}
	w.lines = append(w.lines, b.String())
	w.cur, w.cells = w.cur[:0], 0
}
