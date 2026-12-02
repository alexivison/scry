package markdown

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	east "github.com/yuin/goldmark/extension/ast"
)

const (
	colGap = 2 // spaces between columns
	minCol = 8 // narrowest a column is squeezed to before rows are stacked
)

// table lays out a GFM table as aligned columns under a thin header rule.
// When the columns cannot fit the width even at minCol, each row is stacked as
// "label  value" lines instead.
func (r *renderer) table(t *east.Table, e env) []string {
	var rows [][][]span
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		var cells [][]span
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, singleLine(r.inlineSpans(cell, e.base)))
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 || len(rows[0]) == 0 {
		return nil
	}
	ncols := len(rows[0])

	natural := make([]int, ncols)
	for _, row := range rows {
		for i := 0; i < ncols && i < len(row); i++ {
			natural[i] = max(natural[i], naturalWidth(row[i]), 1)
		}
	}
	gaps := colGap * (ncols - 1)
	widths := columnWidths(natural, e.width-gaps)
	if widths == nil {
		return r.stacked(rows, e)
	}

	var out []string
	for ri, row := range rows {
		cells := make([][]string, ncols)
		height := 1
		for i := range ncols {
			var cell []span
			if i < len(row) {
				cell = row[i]
			}
			if ri == 0 {
				cell = withStyle(cell, styBold)
			}
			cells[i] = r.wrap(cell, widths[i])
			height = max(height, len(cells[i]))
		}
		for k := range height {
			var b strings.Builder
			for i := range ncols {
				if i > 0 {
					b.WriteString(strings.Repeat(" ", colGap))
				}
				line := ""
				if k < len(cells[i]) {
					line = cells[i][k]
				}
				b.WriteString(align(line, widths[i], alignmentOf(t, i)))
			}
			out = append(out, strings.TrimRight(b.String(), " "))
		}
		if ri == 0 {
			rule := make([]string, ncols)
			for i := range rule {
				rule[i] = strings.Repeat("─", widths[i])
			}
			out = append(out, r.styled(strings.Join(rule, strings.Repeat(" ", colGap)), styRule))
		}
	}
	return out
}

// columnWidths shares width between columns, giving narrow columns their full
// natural width first and splitting the rest evenly among the wider ones. It
// returns nil when even minCol per column does not fit.
func columnWidths(natural []int, width int) []int {
	widths := make([]int, len(natural))
	used, total := 0, 0
	for i, n := range natural {
		widths[i] = min(n, minCol)
		used += widths[i]
		total += n
	}
	if total <= width {
		return natural
	}
	if used > width {
		return nil
	}
	for budget := width - used; budget > 0; {
		hungry := 0
		for i, n := range natural {
			if widths[i] < n {
				hungry++
			}
		}
		if hungry == 0 {
			break
		}
		share := max(budget/hungry, 1)
		for i, n := range natural {
			if widths[i] < n && budget > 0 {
				add := min(share, n-widths[i], budget)
				widths[i] += add
				budget -= add
			}
		}
	}
	return widths
}

func alignmentOf(t *east.Table, i int) east.Alignment {
	if i < len(t.Alignments) {
		return t.Alignments[i]
	}
	return east.AlignNone
}

func align(line string, width int, a east.Alignment) string {
	pad := max(width-ansi.StringWidth(line), 0)
	switch a {
	case east.AlignRight:
		return strings.Repeat(" ", pad) + line
	case east.AlignCenter:
		return strings.Repeat(" ", pad/2) + line + strings.Repeat(" ", pad-pad/2)
	}
	return line + strings.Repeat(" ", pad)
}

// stacked shows each body row as label/value pairs, used for tables too wide
// for columns.
func (r *renderer) stacked(rows [][][]span, e env) []string {
	header := rows[0]
	labels := make([]string, len(header))
	labelW := 0
	for i, h := range header {
		labels[i] = strings.TrimSpace(spanText(h))
		if labels[i] == "" {
			labels[i] = "#" + strconv.Itoa(i+1)
		}
		labelW = max(labelW, ansi.StringWidth(labels[i]))
	}
	labelW = min(labelW, max(e.width/3, minInner))
	valueW := e.width - labelW - 1
	if valueW < minInner {
		labelW = 0
	}

	var out []string
	if len(rows) == 1 {
		return r.wrap([]span{{strings.Join(labels, " · "), styBold}}, e.width)
	}
	for ri, row := range rows[1:] {
		if ri > 0 {
			out = append(out, "")
		}
		for i, label := range labels {
			if i >= len(row) || len(row[i]) == 0 {
				continue
			}
			if labelW == 0 {
				out = append(out, r.wrap(append([]span{{label + ": ", styMuted}}, row[i]...), e.width)...)
				continue
			}
			label = ansi.Truncate(label, labelW, "…")
			lead := r.styled(label, styMuted) + strings.Repeat(" ", labelW-ansi.StringWidth(label)+1)
			indent := strings.Repeat(" ", labelW+1)
			for k, line := range r.wrap(row[i], valueW) {
				if k == 0 {
					out = append(out, lead+line)
				} else {
					out = append(out, indent+line)
				}
			}
		}
	}
	return out
}

// singleLine turns line breaks inside a cell into spaces.
func singleLine(spans []span) []span {
	out := make([]span, len(spans))
	for i, s := range spans {
		if s == lineBreak {
			s = span{" ", 0}
		}
		out[i] = s
	}
	return out
}

func withStyle(spans []span, f sty) []span {
	out := make([]span, len(spans))
	for i, s := range spans {
		out[i] = span{s.text, s.sty | f}
	}
	return out
}

// naturalWidth is the width of spans on one unwrapped line.
func naturalWidth(spans []span) int {
	_, toks := tokenize(spans, nil, nil)
	width := max(len(toks)-1, 0)
	for _, t := range toks {
		width += t.cells
	}
	return width
}
