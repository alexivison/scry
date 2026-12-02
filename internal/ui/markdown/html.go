package markdown

import (
	"html"
	"regexp"
	"strings"
)

var altAttr = regexp.MustCompile(`(?i)(?:^|\s)alt\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>"']+))`)

// htmlSpans turns raw HTML into readable text. Tags are dropped, comments are
// hidden, images show their alt text, <summary> becomes a heading line, and
// line-level elements such as <br>, <p>, <li> and <tr> become line breaks.
// inline is set for a single tag found inside a paragraph.
func (r *renderer) htmlSpans(raw string, inline bool) []span {
	var out []span
	var flags sty
	lineStart := !inline
	cellSep := false

	breakLine := func() {
		if !lineStart {
			out = append(out, lineBreak)
			lineStart = true
		}
		cellSep = false
	}
	emit := func(text string, f sty) {
		if cellSep {
			out = append(out, span{" │ ", styMuted})
			cellSep = false
		}
		out = append(out, span{text, f})
		lineStart = false
	}
	text := func(s string) {
		s = clean(strings.ReplaceAll(html.UnescapeString(s), "\n", " "))
		switch {
		case strings.TrimSpace(s) != "":
			emit(s, flags)
		case s != "" && !lineStart:
			out = append(out, span{" ", flags})
		}
	}

	for raw != "" {
		i := strings.IndexByte(raw, '<')
		if i < 0 {
			text(raw)
			break
		}
		if i > 0 {
			text(raw[:i])
			raw = raw[i:]
		}
		if strings.HasPrefix(raw, "<!--") {
			end := strings.Index(raw[4:], "-->")
			if end < 0 {
				break // an unterminated comment hides the rest, as on GitHub
			}
			raw = raw[4+end+3:]
			continue
		}
		if len(raw) < 2 || !(isLetter(raw[1]) || raw[1] == '/' || raw[1] == '!' || raw[1] == '?') {
			text("<")
			raw = raw[1:]
			continue
		}
		gt := strings.IndexByte(raw, '>')
		if gt < 0 {
			text(raw)
			break
		}
		tag := raw[1:gt]
		raw = raw[gt+1:]

		closing := strings.HasPrefix(tag, "/")
		name := tagName(strings.TrimPrefix(tag, "/"))
		toggle := func(f sty) {
			if closing {
				flags &^= f
			} else {
				flags |= f
			}
		}
		switch name {
		case "br":
			if inline {
				out = append(out, lineBreak)
			} else {
				breakLine()
			}
		case "img":
			alt := ""
			if m := altAttr.FindStringSubmatch(tag); m != nil {
				alt = m[1] + m[2] + m[3]
			}
			emit(imageLabel(clean(html.UnescapeString(alt))), flags|styMuted|styItalic)
		case "summary":
			breakLine()
			if !closing {
				emit("▸ ", styMuted)
			}
			toggle(styBold)
		case "li":
			breakLine()
			if !closing {
				emit("• ", styMuted)
			}
		case "td", "th":
			if name == "th" {
				toggle(styBold)
			}
			if closing && !lineStart {
				cellSep = true
			}
		case "b", "strong":
			toggle(styBold)
		case "i", "em":
			toggle(styItalic)
		case "code", "kbd", "tt":
			toggle(styCode)
		case "s", "del", "strike":
			toggle(styStrike)
		case "h1", "h2", "h3", "h4", "h5", "h6":
			breakLine()
			toggle(styBold)
		case "p", "div", "tr", "ul", "ol", "table", "thead", "tbody", "details", "blockquote",
			"pre", "hr", "section", "center", "header", "footer", "article", "aside", "figure",
			"figcaption", "dl", "dt", "dd":
			breakLine()
		}
	}
	return out
}

func isLetter(b byte) bool { return b|0x20 >= 'a' && b|0x20 <= 'z' }

// tagName returns the lowercase element name at the start of a tag body.
func tagName(tag string) string {
	end := 0
	for end < len(tag) && (isLetter(tag[end]) || tag[end] >= '0' && tag[end] <= '9') {
		end++
	}
	return strings.ToLower(tag[:end])
}

// preBlock renders an HTML <pre> block like a code block: its lines and
// indentation are kept, tags inside are dropped and entities are decoded.
func (r *renderer) preBlock(raw string, width int) ([]string, bool) {
	rest := strings.TrimLeft(raw, " ")
	if !hasPrefixFold(rest, "<pre") || len(rest) < 5 || !(rest[4] == '>' || rest[4] == ' ' || rest[4] == '\t' || rest[4] == '\n') {
		return nil, false
	}
	gt := strings.IndexByte(rest, '>')
	if gt < 0 {
		return nil, false
	}
	rest = strings.TrimPrefix(rest[gt+1:], "\n") // a newline right after <pre> is not shown
	tail := ""
	if end := indexFold(rest, "</pre"); end >= 0 {
		rest, tail = rest[:end], rest[end:]
		if g := strings.IndexByte(tail, '>'); g >= 0 {
			tail = tail[g+1:]
		} else {
			tail = ""
		}
	}
	lines := strings.Split(html.UnescapeString(stripTags(rest)), "\n")
	out := r.codeLines(lines, "", width)
	if strings.TrimSpace(tail) != "" {
		out = append(append(out, ""), r.wrap(r.htmlSpans(tail, false), width)...)
	}
	return out, true
}

// stripTags removes HTML tags from s and keeps the text between them.
func stripTags(s string) string {
	var b strings.Builder
	for s != "" {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:i])
		s = s[i:]
		gt := strings.IndexByte(s, '>')
		if len(s) < 2 || !(isLetter(s[1]) || s[1] == '/' || s[1] == '!') || gt < 0 {
			b.WriteByte('<')
			s = s[1:]
			continue
		}
		s = s[gt+1:]
	}
	return b.String()
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// indexFold finds an ASCII lowercase needle in s, ignoring case.
func indexFold(s, needle string) int {
	for i := 0; i+len(needle) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}
