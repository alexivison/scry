package markdown

import (
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/alexivison/scry/internal/terminal"
)

func init() {
	// Generous defaults so a loaded machine cannot make the ordinary tests
	// flake; tests of the budgets set their own with withBudgets.
	parseBudget, highlightBlockBudget, highlightTimeBudget = 10*time.Second, 10*time.Second, 20*time.Second
}

// withBudgets sets the time budgets for one test. Tests using it must not run
// in parallel.
func withBudgets(t *testing.T, parse, block, total time.Duration) {
	t.Helper()
	p, b, h := parseBudget, highlightBlockBudget, highlightTimeBudget
	parseBudget, highlightBlockBudget, highlightTimeBudget = parse, block, total
	t.Cleanup(func() { parseBudget, highlightBlockBudget, highlightTimeBudget = p, b, h })
}

func withProductionBudgets(t *testing.T) {
	t.Helper()
	withBudgets(t, defaultParseBudget, defaultHighlightBlockBudget, defaultHighlightTimeBudget)
}

// withHooks installs test hooks and removes them afterwards.
func withHooks(t *testing.T, parseStart func(), lookup func(string), highlight func(string, int)) {
	t.Helper()
	testHooks.parseStart, testHooks.lookup, testHooks.highlight = parseStart, lookup, highlight
	t.Cleanup(func() { testHooks.parseStart, testHooks.lookup, testHooks.highlight = nil, nil, nil })
}

// awaitHighlightIdle waits for highlights abandoned by an earlier test, which
// would otherwise make the highlighter refuse work.
func awaitHighlightIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for highlightRunaways.Load() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("an abandoned highlight is still running")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

var sgr = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// plain renders without colors and returns the text lines.
func plain(src string, width int) []string {
	return Render(src, width, terminal.ColorNone)
}

// styled renders with 256 colors. It switches lipgloss' global profile, so
// tests using it must not run in parallel.
func styled(t *testing.T, src string, width int) []string {
	t.Helper()
	return styledAt(t, src, width, terminal.ColorANSI256)
}

// styledAt is styled for any color profile.
func styledAt(t *testing.T, src string, width int, profile terminal.ColorProfile) []string {
	t.Helper()
	awaitHighlightIdle(t)
	return styledNow(t, src, width, profile)
}

// styledNow is styledAt without waiting for abandoned highlights to finish.
func styledNow(t *testing.T, src string, width int, profile terminal.ColorProfile) []string {
	t.Helper()
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	return Render(src, width, profile)
}

func strip(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = ansi.Strip(line)
	}
	return out
}

func visible(lines []string) string { return strings.Join(strip(lines), "\n") }

// codes returns the SGR parameters of every sequence in s.
func codes(s string) []string {
	var out []string
	for _, m := range sgr.FindAllStringSubmatch(s, -1) {
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(m[0], "\x1b["), "m"))
	}
	return out
}

// lineWith returns the first rendered line whose visible text contains want.
func lineWith(t *testing.T, lines []string, want string) string {
	t.Helper()
	for _, line := range lines {
		if strings.Contains(ansi.Strip(line), want) {
			return line
		}
	}
	t.Fatalf("no line contains %q:\n%s", want, visible(lines))
	return ""
}

// styleOf returns the SGR sequences written directly before the first
// occurrence of word in a rendered line.
func styleOf(t *testing.T, line, word string) string {
	t.Helper()
	i := strings.Index(line, word)
	if i < 0 {
		t.Fatalf("%q not found in %q", word, line)
	}
	tail := sgr.FindAllStringIndex(line[:i], -1)
	var b strings.Builder
	end := i
	for j := len(tail) - 1; j >= 0 && tail[j][1] == end; j-- {
		b.WriteString(line[tail[j][0]:tail[j][1]])
		end = tail[j][0]
	}
	return b.String()
}

func hasCode(style string, want string) bool {
	for _, c := range codes(style) {
		for _, part := range strings.Split(c, ";") {
			if part == want {
				return true
			}
		}
	}
	return false
}

func TestHeadingsDropMarkersAndRankByLevel(t *testing.T) {
	src := "# One\n\n## Two\n\n### Three\n\n#### Four\n\n##### Five\n\n###### Six\n\nbody"
	got := visible(plain(src, 30))
	if strings.Contains(got, "#") {
		t.Fatalf("heading markers leaked:\n%s", got)
	}
	lines := strip(plain(src, 30))
	if lines[0] != "One" || lines[1] != strings.Repeat("─", 30) {
		t.Fatalf("h1 should be underlined across the width: %q", lines[:2])
	}
	if lines[2] != "Two" || lines[3] != "───" {
		t.Fatalf("h2 should be underlined as far as its text: %q", lines[2:4])
	}

	rendered := styled(t, src, 30)
	prefix := map[string]string{}
	for _, name := range []string{"One", "Two", "Three", "Four", "Five", "Six"} {
		prefix[name] = styleOf(t, lineWith(t, rendered, name), name)
		if prefix[name] == "" {
			t.Fatalf("%s heading has no styling", name)
		}
	}
	if !hasCode(prefix["One"], "1") || prefix["One"] != prefix["Two"] {
		t.Fatalf("h1 and h2 should share bold bright text, got %q and %q", prefix["One"], prefix["Two"])
	}
	seen := map[string]string{"One": prefix["One"]}
	for _, name := range []string{"Three", "Four", "Five", "Six"} {
		for other, style := range seen {
			if style == prefix[name] {
				t.Fatalf("%s and %s heading styles are identical: %q", name, other, style)
			}
		}
		seen[name] = prefix[name]
	}
}

func TestInlineStyles(t *testing.T) {
	src := "plain **bold** *italic* ~~xylem~~ `code` ***both***"
	if got := visible(plain(src, 80)); got != "plain bold italic xylem code both" {
		t.Fatalf("markers leaked or text lost: %q", got)
	}
	line := styled(t, src, 80)[0]
	// lipgloss styles struck and underlined text one cell at a time, so look at the first cell
	for word, attr := range map[string]string{"bold": "1", "italic": "3", "x": "9"} {
		if style := styleOf(t, line, word); !hasCode(style, attr) {
			t.Errorf("%q lacks SGR %s: %q", word, attr, style)
		}
	}
	if style := styleOf(t, line, "code"); !hasCode(style, "48") {
		t.Errorf("inline code should carry a background tint: %q", style)
	}
	if style := styleOf(t, line, "both"); !hasCode(style, "1") || !hasCode(style, "3") {
		t.Errorf("nested emphasis should be bold and italic: %q", style)
	}
}

func TestEmphasisStaysWithPunctuationWhenWrapping(t *testing.T) {
	lines := plain("alpha **beta**, gamma", 10)
	if visible(lines) != "alpha\nbeta,\ngamma" {
		t.Fatalf("styled word and its punctuation were split:\n%s", visible(lines))
	}
}

func TestLinks(t *testing.T) {
	cases := map[string]string{
		"[docs](https://example.com/docs)":               "docs (https://example.com/docs)",
		"[https://example.com](https://example.com)":     "https://example.com",
		"[example.com](https://example.com/)":            "example.com",
		"<https://example.com/x>":                        "https://example.com/x",
		"see https://example.com/y now":                  "see https://example.com/y now",
		"[top](#top)":                                    "top",
		"[mail](mailto:dev@example.com)":                 "mail (mailto:dev@example.com)",
		"[https://a.example/one](https://a.example/two)": "https://a.example/one (https://a.example/two)",
		"[ref][r]\n\n[r]: https://example.com/ref":       "ref (https://example.com/ref)",
		"![Alt text](https://img.example.com/a.png)":     "[image: Alt text]",
		"![](https://img.example.com/a.png)":             "[image]",
		"[![Badge](https://img.example.com/b.svg)](/ci)": "[image: Badge] (/ci)",
	}
	for src, want := range cases {
		if got := visible(plain(src, 100)); got != want {
			t.Errorf("%q rendered as %q, want %q", src, got, want)
		}
	}

	line := styled(t, "[quokka](https://example.com/docs)", 80)[0]
	if style := styleOf(t, line, "q"); !hasCode(style, "4") {
		t.Errorf("link text should be underlined: %q", style)
	}
	if style := styleOf(t, line, " (https"); hasCode(style, "4") || style == "" {
		t.Errorf("the URL should be dimmed and not underlined: %q", style)
	}
}

func TestCodeBlocks(t *testing.T) {
	fenced := "```go\nfunc main() {\n\treturn\n}\n```"
	got := plain(fenced, 40)
	if visible(got) != "▏ func main() {\n▏     return\n▏ }" {
		t.Fatalf("fenced block:\n%s", visible(got))
	}

	highlighted := styled(t, fenced, 40)
	unknown := styled(t, strings.Replace(fenced, "```go", "```nosuchlanguage", 1), 40)
	if strings.Count(strings.Join(highlighted, ""), "\x1b") <= strings.Count(strings.Join(unknown, ""), "\x1b") {
		t.Fatalf("a known language should be highlighted:\n%q\n%q", highlighted, unknown)
	}
	if visible(highlighted) != visible(got) {
		t.Fatalf("highlighting changed the text:\n%s", visible(highlighted))
	}

	if got := visible(plain("```\nno language\n  indented\n```", 40)); got != "▏ no language\n▏   indented" {
		t.Fatalf("unlabelled block:\n%s", got)
	}
	if got := visible(plain("text\n\n    indented code\n    more", 40)); got != "text\n\n▏ indented code\n▏ more" {
		t.Fatalf("indented block:\n%s", got)
	}
	if got := visible(plain("```\nnever closed\nstill code", 40)); got != "▏ never closed\n▏ still code" {
		t.Fatalf("unclosed fence:\n%s", got)
	}
	if got := visible(plain("```\nabcdefghijkl\n```", 8)); got != "▏ abcdef\n▏ ghijkl" {
		t.Fatalf("long code line should hard wrap behind the gutter:\n%s", got)
	}
	if got := visible(plain("```diff\n+added\n-removed\n```", 40)); got != "▏ +added\n▏ -removed" {
		t.Fatalf("diff block:\n%s", got)
	}
	diff := styled(t, "```diff\n+added\n-removed\n```", 40)
	if styleOf(t, lineWith(t, diff, "+added"), "+added") == "" ||
		styleOf(t, lineWith(t, diff, "+added"), "+added") == styleOf(t, lineWith(t, diff, "-removed"), "-removed") {
		t.Fatalf("diff additions and deletions should use different colors: %q", diff)
	}
}

func TestLists(t *testing.T) {
	src := "- one\n  - two\n    - three\n- four"
	if got := visible(plain(src, 40)); got != "• one\n  ◦ two\n    ▪ three\n• four" {
		t.Fatalf("nested bullets:\n%s", got)
	}

	if got := visible(plain("8. eight\n9. nine\n10. ten", 40)); got != " 8. eight\n 9. nine\n10. ten" {
		t.Fatalf("ordered numbers should align:\n%s", got)
	}
	if got := visible(plain("3) three\n4) four", 40)); got != "3) three\n4) four" {
		t.Fatalf("ordered list should keep its start and delimiter:\n%s", got)
	}

	wrapped := visible(plain("- a long item that must wrap around\n  - and a nested one that also wraps", 16))
	want := "• a long item\n  that must wrap\n  around\n  ◦ and a nested\n    one that\n    also wraps"
	if wrapped != want {
		t.Fatalf("hanging indent:\n%s\nwant\n%s", wrapped, want)
	}

	tasks := plain("- [x] shipped\n- [ ] pending item that is long enough to wrap\n- plain", 24)
	if visible(tasks) != "[x] shipped\n[ ] pending item that is\n    long enough to wrap\n• plain" {
		t.Fatalf("task list:\n%s", visible(tasks))
	}
	checked := styled(t, "- [x] done\n- [ ] todo", 40)
	if styleOf(t, lineWith(t, checked, "[x]"), "[x]") == styleOf(t, lineWith(t, checked, "[ ]"), "[ ]") {
		t.Fatal("checked and unchecked boxes should look different")
	}

	if got := visible(plain("- a\n\n- b", 40)); got != "• a\n\n• b" {
		t.Fatalf("loose list keeps its spacing:\n%s", got)
	}
	if got := visible(plain("- para\n\n  ```\n  code\n  ```\n- next", 40)); got != "• para\n\n  ▏ code\n\n• next" {
		t.Fatalf("list item with a code block:\n%s", got)
	}
}

func TestBlockQuotesAndRules(t *testing.T) {
	if got := visible(plain("> one\n> two\n>\n> > nested\n\nafter", 30)); got != "│ one\n│ two\n│\n│ │ nested\n\nafter" {
		t.Fatalf("quote:\n%s", got)
	}
	if got := visible(plain("> a long quoted line that wraps", 14)); got != "│ a long\n│ quoted line\n│ that wraps" {
		t.Fatalf("quote wrap:\n%s", got)
	}
	if got := visible(plain("above\n\n---\n\nbelow", 12)); got != "above\n\n"+strings.Repeat("─", 12)+"\n\nbelow" {
		t.Fatalf("thematic break:\n%s", got)
	}
	quote := styled(t, "> quoted", 30)[0]
	if styleOf(t, quote, "│") == "" {
		t.Fatalf("quote rule should be styled: %q", quote)
	}
}

func TestTables(t *testing.T) {
	src := "| Name | Count | Note |\n| :--- | ---: | :---: |\n| alpha | 3 | ok |\n| beta | 12 | later |"
	want := strings.Join([]string{
		"Name   Count  Note",
		"─────  ─────  ─────",
		"alpha      3   ok",
		"beta      12  later",
	}, "\n")
	if got := visible(plain(src, 40)); got != want {
		t.Fatalf("aligned table:\n%s\nwant\n%s", got, want)
	}
	header := styled(t, src, 40)[0]
	if !hasCode(styleOf(t, header, "Name"), "1") {
		t.Fatalf("header cells should be bold: %q", header)
	}

	inline := visible(plain("| a | b |\n|---|---|\n| **x** `y` | [l](https://example.com/z) \\| pipe |", 60))
	if !strings.Contains(inline, "x y  l (https://example.com/z) | pipe") {
		t.Fatalf("inline content in cells:\n%s", inline)
	}

	long := "| Area | Change | Reason |\n|---|---|---|\n| parser | rewrite the tokenizer loop | it allocated on every byte of input |"
	got := strip(plain(long, 40))
	for _, line := range got {
		if ansi.StringWidth(line) > 40 {
			t.Fatalf("table wider than the pane: %q", line)
		}
	}
	if len(got) < 4 || !strings.Contains(got[1], "──") || !strings.HasPrefix(got[2], "parser") {
		t.Fatalf("wide table should wrap inside columns:\n%s", strings.Join(got, "\n"))
	}

	stacked := visible(plain(long, 22))
	for _, w := range []string{"Area", "parser", "Change", "rewrite", "Reason"} {
		if !strings.Contains(stacked, w) {
			t.Fatalf("stacked rows lost %q:\n%s", w, stacked)
		}
	}
	if strings.Contains(stacked, "──") {
		t.Fatalf("narrow tables should stack rows instead of columns:\n%s", stacked)
	}

	for _, odd := range []string{
		"| a |\n|---|",
		"| a | b |\n|---|---|\n| only |",
		"| a | b |\n|---|---|\n| 1 | 2 | 3 |",
		"| | |\n|-|-|\n| | |",
	} {
		for _, w := range []int{1, 3, 10, 40} {
			plain(odd, w)
		}
	}
}

func TestHTMLDegradesToReadableText(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"comment", "<!-- hidden -->\n\nvisible", "visible"},
		{"multiline comment", "before\n\n<!--\nTemplate help\nmore help\n-->\n\nafter", "before\n\nafter"},
		{"inline comment", "a <!-- gone --> b", "a b"},
		{"unterminated comment", "shown\n\n<!-- never closed\nhidden", "shown"},
		{"details", "<details>\n<summary>More</summary>\n\nBody text\n\n</details>", "▸ More\n\nBody text"},
		{"summary on one line", "<details><summary>Logs</summary>\ncontent\n</details>", "▸ Logs\ncontent"},
		{"break", "one<br>two<br/>three", "one\ntwo\nthree"},
		{"paragraph tags", "<p align=\"center\">centered <b>bold</b> text</p>", "centered bold text"},
		{"image", "<img width=\"10\" alt=\"Screenshot of the page\" src=\"x.png\">", "[image: Screenshot of the page]"},
		{"image without alt", "<img src=\"x.png\">", "[image]"},
		{"image with a data-alt attribute", "<img data-alt=\"wrong\" alt=\"right\" src=\"x.png\">", "[image: right]"},
		{"image with only data-alt", "<img data-alt=\"wrong\" src=\"x.png\">", "[image]"},
		{"entities", "<p>fish &amp; chips &lt;3</p>", "fish & chips <3"},
		{"list", "<ul>\n<li>one</li>\n<li>two</li>\n</ul>", "• one\n• two"},
		{"table", "<table>\n<tr><th>Key</th><th>Value</th></tr>\n<tr><td>a</td><td>1</td></tr>\n</table>", "Key │ Value\na │ 1"},
		{"stray angle brackets", "a < b and c > d <3", "a < b and c > d <3"},
		{"unterminated tag", "text <div class=\"x", "text <div class=\"x"},
	}
	for _, c := range cases {
		got := visible(plain(c.src, 60))
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if c.name != "stray angle brackets" && c.name != "unterminated tag" && c.name != "entities" && strings.ContainsAny(got, "<>") {
			t.Errorf("%s: tag soup in %q", c.name, got)
		}
	}
}

func TestSoftLineBreaksAreKept(t *testing.T) {
	if got := visible(plain("first line\nsecond line\n\nnext paragraph", 40)); got != "first line\nsecond line\n\nnext paragraph" {
		t.Fatalf("GitHub shows single newlines in a description as line breaks:\n%s", got)
	}
}

func TestEmptyAndTinyBodies(t *testing.T) {
	for _, src := range []string{"", "\n\n", "   ", "<!-- only a template comment -->"} {
		got := plain(src, 20)
		if len(got) != 1 || ansi.Strip(got[0]) != "No description." {
			t.Errorf("%q rendered as %q", src, got)
		}
	}
	if got := visible(plain("one line", 20)); got != "one line" {
		t.Fatalf("one line: %q", got)
	}
	for _, width := range []int{-5, 0, 1} {
		for _, line := range plain("# Title\n\nwide 日本語 text and a-very-long-unbreakable-word", width) {
			if ansi.StringWidth(line) > 1 {
				t.Fatalf("width %d produced %q", width, line)
			}
		}
	}
}

func TestTerminalEscapesInABodyAreNeutralised(t *testing.T) {
	hostile := strings.Join([]string{
		"# Title \x1b[31mred\x1b[0m \x1b]0;pwned\x07",
		"plain \x1b[2J\x1b[Hscreen wipe and \x9b31m csi and \x1bPdcs\x1b\\ done",
		"entity &#27;[31m &#x1b;]0;t&#7; &#155;31m",
		"[link \x1b[31m](https://example.com/\x1b[31m) ![alt\x1b[1m](x.png)",
		"```\ncode \x1b[31m red \x1b]8;;http://evil\x07link\x1b]8;;\x07\n```",
		"| a\x1b[31m | b |\n|---|---|\n| c\x1b[0m | d\x00 |",
		"bidi \u202eevil\u2069 zero\u0000width\u0085next\u2028line",
		"<b \x1b[31m>raw</b> <img alt=\"\x1b[31mx\">",
	}, "\n\n")
	for _, width := range []int{12, 40, 100} {
		lines := styled(t, hostile, width)
		for _, line := range lines {
			if n, ok := strings.Count(line, "\x1b"), len(sgr.FindAllString(line, -1)); n != ok {
				t.Fatalf("width %d: foreign escape sequence in %q", width, line)
			}
			for _, r := range sgr.ReplaceAllString(line, "") {
				if r < 0x20 || (r >= 0x7f && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || r == 0x2028 || r == 0x2066 || r == 0x2069 {
					t.Fatalf("width %d: control character %U in %q", width, r, line)
				}
			}
		}
	}
	if got := visible(styled(t, "a &#27;[31m b", 40)); got != "a [31m b" {
		t.Fatalf("entity-encoded escape should degrade to inert text: %q", got)
	}
}

func TestOutputNeverExceedsTheWidth(t *testing.T) {
	truncatedBefore := fitTruncations.Load()
	defer func() {
		// fit is only a backstop: the layout itself must keep every line in bounds
		if n := fitTruncations.Load() - truncatedBefore; n != 0 {
			t.Errorf("the final width check had to cut %d lines", n)
		}
	}()
	docs := append([]string{sampleBody}, hostileBodies()...)
	rng := rand.New(rand.NewSource(7))
	for range 40 {
		docs = append(docs, randomMarkdown(rng))
	}
	widths := []int{1, 2, 5, 8, 12, 20, 30, 57, 200}
	for _, profile := range []terminal.ColorProfile{terminal.ColorNone, terminal.ColorANSI256} {
		corpus := docs
		if profile != terminal.ColorNone {
			corpus = docs[:1] // only the sample has code worth highlighting
		}
		for _, doc := range corpus {
			for _, width := range widths {
				lines := Render(doc, width, profile)
				if len(lines) == 0 {
					t.Fatalf("no lines for %.60q at width %d", doc, width)
				}
				for _, line := range lines {
					if w := ansi.StringWidth(line); w > width {
						t.Fatalf("width %d: line is %d cells wide: %q\nbody: %.200q", width, w, ansi.Strip(line), doc)
					}
					if strings.Contains(line, "\n") {
						t.Fatalf("a line contains a newline: %q", line)
					}
				}
			}
		}
	}
}

func hostileBodies() []string {
	return []string{
		strings.Repeat(">", 3000) + " deep quote",
		strings.Repeat("- ", 3000) + "deep list",
		func() string {
			var b strings.Builder
			for i := range 200 {
				b.WriteString(strings.Repeat("  ", i) + "- item\n")
			}
			return b.String()
		}(),
		strings.Repeat("*a ", 4000),
		strings.Repeat("**a_ ", 3000),
		strings.Repeat("[", 5000),
		strings.Repeat("![a", 3000),
		strings.Repeat("`a", 4000),
		strings.Repeat("~~a", 4000),
		strings.Repeat("<", 5000),
		strings.Repeat("<a ", 3000),
		strings.Repeat("<!--", 3000),
		strings.Repeat("x", 20000),
		strings.Repeat("日", 5000),
		"```go\n" + strings.Repeat("let x = \"unterminated\n", 500),
		"|" + strings.Repeat("a|", 3000) + "\n|" + strings.Repeat("-|", 3000) + "\n|" + strings.Repeat("b|", 3000) + "\n",
		"|a|b|\n|-|-|\n" + strings.Repeat("|c|d|\n", 3000),
		strings.Repeat("\x1b[31m\x1b]0;t\x07\x00\x1b", 2000),
		strings.Repeat("&#27;&amp;&bogus;&#x110000;", 2000),
		strings.Repeat("\n", 5000),
		strings.Repeat("# h\n", 3000),
		"\xff\xfe invalid \xc3\x28 utf8",
	}
}

func randomMarkdown(rng *rand.Rand) string {
	pieces := []string{
		"# ", "## ", "- ", "* ", "1. ", "> ", "```", "```go\n", "~~~", "    ", "\t", "|a|b|", "|-|:-:|", "**", "*", "_", "~~",
		"`", "[x](", ")", "![", "]", "<!--", "-->", "<details>", "<summary>", "</details>", "<br>", "<img alt=\"a\">", "<b>", "</b>",
		"- [x] ", "- [ ] ", "---", "\n", "\n", "\n\n", " ", "  ", "word", "日本語", "😀", "&amp;", "https://example.com/long/path", "a-very-long-word-here",
		"é", "\u200d", "\x1b[31m",
	}
	var b strings.Builder
	for range 30 + rng.Intn(150) {
		b.WriteString(pieces[rng.Intn(len(pieces))])
	}
	return b.String()
}

func TestHostileInputsFinishQuickly(t *testing.T) {
	for i, doc := range hostileBodies() {
		start := time.Now()
		lines := plain(doc, 60)
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Errorf("hostile body %d took %v for %d bytes", i, elapsed, len(doc))
		}
		if len(lines) == 0 {
			t.Errorf("hostile body %d rendered nothing", i)
		}
	}
}

func TestPlainFallbackKeepsTheText(t *testing.T) {
	src := "first line\n\n" + strings.Repeat("- ", 3000) + "x\n\tlast [a](b"
	lines := (&renderer{styles: map[sty]lipgloss.Style{}}).plain(src, 12)
	for _, line := range lines {
		if ansi.StringWidth(line) > 12 {
			t.Fatalf("fallback line too wide: %q", line)
		}
	}
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if got, want := squash(strings.Join(lines, "")), squash(src); got != want {
		t.Fatalf("fallback lost text:\n%.80q\n%.80q", got, want)
	}
	if lines[0] != "first line" || lines[1] != "" {
		t.Fatalf("fallback should keep line structure: %q", lines[:2])
	}
}

func TestBodiesBeyondGitHubsLimitAreTruncated(t *testing.T) {
	body := strings.Repeat("word ", 20000) // 100,000 characters
	lines := plain(body, 60)
	if got := ansi.Strip(lines[len(lines)-1]); got != "… description truncated" {
		t.Fatalf("last line = %q", got)
	}
	if n := len(strings.Fields(visible(lines))); n > maxRunes/5+10 {
		t.Fatalf("%d words survived truncation", n)
	}
}

func TestRenderingIsLinearInBodySize(t *testing.T) {
	// Every run gets a distinct final line, so neither the render memo nor the
	// parse memo applies: this measures parsing and rendering together.
	small := strings.Repeat(sampleBody+"\n\n", 4)
	large := strings.Repeat(sampleBody+"\n\n", 16)
	run := 0
	measure := func(src string) time.Duration {
		best := time.Hour
		for range 5 {
			run++
			start := time.Now()
			Render(src+"run "+strconv.Itoa(run), 80, terminal.ColorANSI256)
			best = min(best, time.Since(start))
		}
		return best
	}
	measure(small) // warm lexers and caches
	a, b := measure(small), measure(large)
	// four times the text should cost about four times as much; allow slack for noise
	if b > 12*a+5*time.Millisecond {
		t.Fatalf("4x the body took %v vs %v: rendering is not linear", b, a)
	}
}

func TestRenderIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	for i := range 6 {
		go func() {
			defer func() { done <- struct{}{} }()
			for range 20 {
				plain(sampleBody+strings.Repeat("x", i), 40+i)
			}
		}()
	}
	for range 6 {
		<-done
	}
}

func BenchmarkRender(b *testing.B) {
	big := strings.Repeat(sampleBody+"\n\n", 64*1024/len(sampleBody))
	for name, src := range map[string]string{"sample": sampleBody, "64KiB": big} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				Render(src, 80, terminal.ColorANSI256)
			}
		})
	}
}

const sampleBody = `<!-- Thanks for the pull request! Delete what does not apply. -->

# Add retry with backoff to the sync client

Closes #482. The client gave up on the first ` + "`503`" + ` from **example-app**. See the [design notes](https://docs.example.com/sync/retries).

## Summary

- Retry ` + "`GET`" + ` and ` + "`PUT`" + ` on ` + "`429`, `503`" + `
  - honour ` + "`Retry-After`" + `
- ~~Retry POST~~ left out
- [x] tests
- [ ] soak test

1. First attempt
2. Wait ` + "`base * 2^n`" + `

` + "```go" + `
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	return c.http.Do(req)
}
` + "```" + `

| Status | Retried | Notes |
| :----- | :-----: | ----: |
| 429    | yes     | rate limited |
| 400    | no      | the request is wrong |

> **Note**
> Retries are logged at debug level.

---

![Grafana panel](https://img.example.com/retries.png)

<details>
<summary>Benchmark output</summary>

Overhead is about 2%. 日本語の説明。

</details>
`

// colored lists every profile that reaches the highlighter.
var colored = []terminal.ColorProfile{terminal.ColorBasic, terminal.ColorANSI256, terminal.ColorTrueColor}

func TestHostileFencesStayBoundedWhenHighlighting(t *testing.T) {
	withProductionBudgets(t)
	fence := func(lang, body string) string { return "```" + lang + "\n" + body + "\n```" }
	hostile := map[string]string{
		"yaml dashes":      fence("yaml", strings.Repeat("-", 8000)),
		"yaml brackets":    fence("yaml", strings.Repeat("[", 8000)),
		"makefile":         fence("makefile", strings.Repeat("_", 20000)),
		"markdown columns": fence("markdown", strings.Repeat(strings.Repeat("[", 100)+"\n", 200)),
		"typescript":       fence("typescript", strings.Repeat("1.", 10000)),
		"cpp":              fence("cpp", strings.Repeat("[", 8000)),
		"ruby heredocs":    fence("ruby", strings.Repeat("<<EOF", 4000)),
	}
	for name, src := range hostile {
		for _, profile := range colored {
			start := time.Now()
			lines := styledAt(t, src, 80, profile)
			// The goal is a few hundred milliseconds; this backstop only has to
			// separate it from the multi-second freezes.
			if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
				t.Errorf("%s at profile %d took %v", name, profile, elapsed)
			}
			if got := visible(lines); !strings.Contains(got, "▏ ") {
				t.Errorf("%s lost its code block:\n%.100s", name, got)
			}
		}
	}
}

func TestLongFenceInfoStringsAreNotLookedUp(t *testing.T) {
	withProductionBudgets(t)
	for _, n := range []int{1000, 20000, 60000} {
		src := "```" + strings.Repeat("x", n) + "\ncode\n```"
		start := time.Now()
		lines := styled(t, src, 80)
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Errorf("a %d character info string took %v", n, elapsed)
		}
		if got := visible(lines); got != "▏ code" {
			t.Errorf("code block = %q", got)
		}
	}
}

func TestMultiLineInlineHTMLDegrades(t *testing.T) {
	cases := map[string]string{
		"see <a href=\"https://x.example\"\n  title=\"t\">link</a> done":            "see link done",
		"Screenshot:\n<img width=\"100\"\n  alt=\"Pic of thing\"\n  src=\"a.png\">": "Screenshot:\n[image: Pic of thing]",
		"text <!-- inline\nmulti\nmore --> after":                                   "text after",
		"a <span\n class=\"x\">b</span>\nnext":                                      "a b\nnext",
	}
	for src, want := range cases {
		if got := visible(plain(src, 80)); got != want {
			t.Errorf("%q rendered as %q, want %q", src, got, want)
		}
	}
}

func TestPreBlocksKeepTheirLines(t *testing.T) {
	cases := map[string]string{
		"<pre>\nline 1\n  indented line 2\nline 3\n</pre>":    "▏ line 1\n▏   indented line 2\n▏ line 3",
		"<pre><code>x &lt; y\n  z</code></pre>":               "▏ x < y\n▏   z",
		"before\n\n<pre>\none\ntwo</pre>\n\nafter":            "before\n\n▏ one\n▏ two\n\nafter",
		"<pre class=\"x\">\n<b>tag</b> kept as text?\n</pre>": "▏ tag kept as text?",
	}
	for src, want := range cases {
		if got := visible(plain(src, 80)); got != want {
			t.Errorf("%q rendered as %q, want %q", src, got, want)
		}
	}
}

func TestLinkDestinationsAreDecoded(t *testing.T) {
	src := "[x](https://a.com/?a=1&amp;b=2) [y](https://a.com/a\\_b) [z](https://a.com/\x1b[31m&#27;[0m)"
	got := visible(plain(src, 200))
	want := "x (https://a.com/?a=1&b=2) y (https://a.com/a_b) z (https://a.com/[0m)"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

// chrome removes the markers and spaces that surround wrapped text.
var chrome = strings.NewReplacer("\n", "", " ", "", "│", "", "•", "", "▏", "", "─", "")

func TestLongWordsSurviveWrappingInFull(t *testing.T) {
	url := "https://example.com/" + strings.Repeat("segment/", 12) + "end"
	for _, src := range []string{url, "see " + url + " now", "[label](" + url + ")", "- item " + url, "> " + url, "| a |\n|---|\n| " + url + " |"} {
		for _, width := range []int{7, 10, 24} {
			lines := visible(plain(src, width))
			if got := chrome.Replace(lines); !strings.Contains(got, strings.TrimPrefix(url, "https://")) {
				t.Errorf("width %d: %q lost part of the URL:\n%s", width, src, lines)
			}
		}
	}
	long := strings.Repeat("x", 100)
	if got := strings.Join(strip(plain(long, 10)), ""); got != long {
		t.Fatalf("a long word was truncated: %q", got)
	}
}

func TestUnsafeRunes(t *testing.T) {
	reject := []rune{0x00, 0x01, 0x07, 0x08, 0x0b, 0x0c, 0x0d, 0x1b, 0x1f, 0x7f, 0x80, 0x85, 0x9b, 0x9f,
		0x061c, 0x200e, 0x200f, 0x2028, 0x2029, 0x202a, 0x202b, 0x202c, 0x202d, 0x202e, 0x2066, 0x2067, 0x2068, 0x2069,
		0x206a, 0x206f, 0xfeff, 0xfff9, 0xfffb, 0xe0000, 0xe0041, 0xe007f}
	keep := []rune{'a', ' ', '~', 0xa0, 0xa1, 0xad, 0x200b, 0x200c, 0x200d, 0x2060, 0x2065, 0x3042, 0x65e5, 0x1f600, 0xfffc}
	for _, r := range reject {
		if !unsafeRune(r) {
			t.Errorf("%U should be unsafe", r)
		}
		body := "a" + string(r) + "b"
		if got := clean(body); got != "ab" {
			t.Errorf("clean kept %U: %q", r, got)
		}
		if got, _ := prepare(body); strings.ContainsRune(got, r) {
			t.Errorf("prepare kept %U", r)
		}
		if got := visible(plain(body, 40)); strings.ContainsRune(got, r) {
			t.Errorf("Render kept %U: %q", r, got)
		}
	}
	for _, r := range keep {
		if unsafeRune(r) {
			t.Errorf("%U should be kept", r)
		}
	}
}

// counter counts hook calls and records their arguments.
type counter struct {
	sync.Mutex
	calls []string
}

func (c *counter) add(s string) {
	c.Lock()
	c.calls = append(c.calls, s)
	c.Unlock()
}

func (c *counter) n() int {
	c.Lock()
	defer c.Unlock()
	return len(c.calls)
}

func goFence(code string) string { return "```go\n" + code + "\n```" }

func TestHighlighterOnlySeesOrdinaryBlocks(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"ordinary block", goFence("func main() {}"), 1},
		{"no language", "```\nfunc main() {}\n```", 0},
		{"indented block", "    func main() {}", 0},
		{"block over the size limit", goFence(strings.Repeat("x := 1\n", maxHighlightBlock/7+10)), 0},
		{"line over the length limit", goFence("x := \"" + strings.Repeat("a", maxHighlightLine) + "\""), 0},
		{"block at the size limit", goFence(strings.Repeat("x := 1\n", maxHighlightBlock/7-2)), 1},
		{"diff has its own coloring", "```diff\n+a\n-b\n```", 0},
	}
	for _, c := range cases {
		var seen, looked counter
		withHooks(t, nil, looked.add, func(lang string, size int) { seen.add(lang) })
		got := styled(t, c.src, 80)
		if seen.n() != c.want {
			t.Errorf("%s: highlighter ran %d times, want %d", c.name, seen.n(), c.want)
		}
		if !strings.Contains(visible(got), "▏ ") {
			t.Errorf("%s: code block missing:\n%.200s", c.name, visible(got))
		}
	}
}

func TestHostileFenceNamesAreNeverLookedUp(t *testing.T) {
	names := []string{
		strings.Repeat("x", 33), strings.Repeat("x", 6000), strings.Repeat("x", 60000),
		"[a-z]*", "c*", "a?b", "日本語", "{.go}", "go;rm", "go\"",
	}
	for _, profile := range colored {
		for _, name := range names {
			var looked, seen counter
			withHooks(t, nil, looked.add, func(lang string, size int) { seen.add(lang) })
			lines := styledAt(t, "```"+name+"\ncode\n```", 80, profile)
			if looked.n() != 0 || seen.n() != 0 {
				t.Errorf("%.20q: looked up %d times, highlighted %d times", name, looked.n(), seen.n())
			}
			if got := visible(lines); got != "▏ code" {
				t.Errorf("%.20q: code block = %q", name, got)
			}
		}
	}
}

func TestDistinctFenceLanguagesAreLookedUpUpToTheLimit(t *testing.T) {
	var src strings.Builder
	for i := range 400 {
		src.WriteString("```lang" + strconv.Itoa(i) + "\ncode\n```\n\n")
	}
	var looked counter
	withHooks(t, nil, looked.add, nil)
	got := styled(t, src.String(), 40)
	if looked.n() != maxLanguages {
		t.Fatalf("%d languages looked up, want exactly %d", looked.n(), maxLanguages)
	}
	if strings.Count(visible(got), "▏ code") != 400 {
		t.Fatal("blocks beyond the limit should still be shown as plain code")
	}

	// a repeated language is looked up once however often it appears
	looked.calls = nil
	styled(t, strings.Repeat("```go\nx := 1\n```\n\n", 20), 40)
	if looked.n() != 1 {
		t.Fatalf("a repeated language was looked up %d times", looked.n())
	}
}

func TestSlowHighlightIsAbandonedRememberedAndLimitedToOne(t *testing.T) {
	withBudgets(t, 10*time.Second, 40*time.Millisecond, 10*time.Second)
	release := make(chan struct{})
	var started counter
	withHooks(t, nil, nil, func(lang string, size int) {
		started.add(lang)
		<-release
	})
	released := false
	releaseOnce := func() {
		if !released {
			released = true
			close(release)
		}
	}
	defer releaseOnce()

	slow := goFence("slowBlock := 1")
	start := time.Now()
	got := styledNow(t, slow, 80, terminal.ColorANSI256)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("a stuck highlight blocked the render for %v", elapsed)
	}
	if visible(got) != "▏ slowBlock := 1" || strings.Count(got[0], "\x1b") > 2 { // only the gutter is styled
		t.Fatalf("a block that overran should be shown plain: %q", got)
	}
	if started.n() != 1 || highlightRunaways.Load() != 1 {
		t.Fatalf("started %d, runaways %d", started.n(), highlightRunaways.Load())
	}

	// the same block, at another width, is not retried
	styledNow(t, slow, 70, terminal.ColorANSI256)
	// a different block is refused while the first is still running
	styledNow(t, goFence("otherBlock := 2"), 80, terminal.ColorANSI256)
	if started.n() != 1 {
		t.Fatalf("highlighter started %d times while a run was stuck", started.n())
	}

	releaseOnce()
	awaitHighlightIdle(t)
	// once idle, new blocks are highlighted again, but the slow one stays plain
	withHooks(t, nil, nil, func(lang string, size int) { started.add(lang) })
	styled(t, goFence("otherBlock := 2"), 60)
	styled(t, slow, 60)
	if started.n() != 2 {
		t.Fatalf("after the stuck run ended, highlighter started %d times, want 2", started.n())
	}
}

func TestHighlightingStopsOnceItsTimeBudgetIsSpent(t *testing.T) {
	withBudgets(t, 10*time.Second, 10*time.Second, 30*time.Millisecond)
	var started counter
	withHooks(t, nil, nil, func(lang string, size int) {
		started.add(lang)
		time.Sleep(200 * time.Millisecond)
	})
	src := goFence("budgetOne := 1") + "\n\n" + goFence("budgetTwo := 2") + "\n\n" + goFence("budgetThree := 3")
	start := time.Now()
	got := styled(t, src, 80)
	elapsed := time.Since(start)
	if started.n() != 1 {
		t.Fatalf("%d blocks were highlighted after the budget was spent, want 1", started.n())
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("render took %v with a 30ms highlight budget", elapsed)
	}
	if strings.Count(visible(got), "▏ budget") != 3 {
		t.Fatalf("all blocks should still be shown:\n%s", visible(got))
	}
}

func TestParseTimeoutFallsBackAndLaterRenderPicksUpTheResult(t *testing.T) {
	withBudgets(t, 30*time.Millisecond, time.Second, time.Second)
	release := make(chan struct{})
	var parses counter
	withHooks(t, func() { parses.add("parse"); <-release }, nil, nil)
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()

	body := "# Timeout title\n\nbody text\n\n" + strings.Repeat("y", maxRunes+100)
	start := time.Now()
	lines := plain(body, 40)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("a stuck parse blocked the render for %v", elapsed)
	}
	if got := visible(lines); !strings.HasPrefix(got, "# Timeout title\n\nbody text") {
		t.Fatalf("fallback should show the plain text:\n%.120s", got)
	}
	if last := ansi.Strip(lines[len(lines)-1]); last != "… description truncated" {
		t.Fatalf("the fallback dropped the truncation notice, last line %q", last)
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 40 {
			t.Fatalf("fallback line too wide: %q", line)
		}
	}

	// still parsing: asking again must not start a second parse
	plain(body, 40)
	plain(body, 50)
	if parses.n() != 1 {
		t.Fatalf("%d parses started for one body", parses.n())
	}

	released = true
	close(release)
	deadline := time.Now().Add(10 * time.Second)
	for {
		parseState.Lock()
		ready := parseState.doc != nil
		parseState.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the late parse never published its result")
		}
		time.Sleep(2 * time.Millisecond)
	}
	got := visible(plain(body, 40))
	if !strings.HasPrefix(got, "Timeout title\n"+strings.Repeat("─", 40)+"\n") {
		t.Fatalf("a later render should use the finished parse:\n%.120s", got)
	}
	if parses.n() != 1 {
		t.Fatalf("%d parses for one body", parses.n())
	}
}

func TestLateParseOfAnOlderBodyDoesNotReplaceTheCurrentOne(t *testing.T) {
	withBudgets(t, 30*time.Millisecond, time.Second, time.Second)
	release := make(chan struct{})
	first := true
	var mu sync.Mutex
	withHooks(t, func() {
		mu.Lock()
		wait := first
		first = false
		mu.Unlock()
		if wait {
			<-release
		}
	}, nil, nil)

	plain("# Old body\n\nstuck", 40) // times out, parse still running
	current := visible(plain("# Current body\n\nfine", 40))
	if current != "Current body\n"+strings.Repeat("─", 40)+"\nfine" {
		t.Fatalf("current body = %q", current)
	}
	close(release)
	time.Sleep(50 * time.Millisecond) // let the old parse finish and try to publish
	// a new width bypasses the remembered render and goes back to the parse state
	if got := visible(plain("# Current body\n\nfine", 41)); got != "Current body\n"+strings.Repeat("─", 41)+"\nfine" {
		t.Fatalf("the finished old parse replaced the current one: %q", got)
	}
}

func TestFailedParseFallsBackToPlainText(t *testing.T) {
	withHooks(t, func() { panic("parser failure") }, nil, nil)
	body := "# Panic title\n\ntext"
	for range 2 {
		if got := visible(plain(body, 40)); got != "# Panic title\n\ntext" {
			t.Fatalf("fallback = %q", got)
		}
	}
}

func TestRenderResultsAreRemembered(t *testing.T) {
	var parses counter
	withHooks(t, func() { parses.add("parse") }, nil, nil)
	body := "# Memo title\n\nsome **bold** text " + strconv.Itoa(time.Now().Nanosecond())

	first := plain(body, 40)
	again := plain(body, 40)
	if parses.n() != 1 {
		t.Fatalf("%d parses for two identical renders", parses.n())
	}
	if strings.Join(first, "\n") != strings.Join(again, "\n") {
		t.Fatal("identical renders differ")
	}
	first[0] = "tampered"
	if got := plain(body, 40)[0]; got == "tampered" {
		t.Fatal("callers must not be able to change the remembered result")
	}

	plain(body, 41) // a new width reuses the parse
	if parses.n() != 1 {
		t.Fatalf("a new width parsed again: %d parses", parses.n())
	}
	plain(body+" changed", 41)
	if parses.n() != 2 {
		t.Fatalf("a new body should parse: %d parses", parses.n())
	}
}

func TestRepeatedRenderDoesNotHighlightAgain(t *testing.T) {
	var highlights counter
	withHooks(t, nil, nil, func(lang string, size int) { highlights.add(lang) })
	body := goFence("memoBlock := " + strconv.Itoa(time.Now().Nanosecond()))

	styled(t, body, 60)
	styled(t, body, 60)
	styled(t, body, 60)
	if highlights.n() != 1 {
		t.Fatalf("highlighted %d times for three identical renders", highlights.n())
	}
	styled(t, body, 61) // a new width is a new render
	if highlights.n() != 2 {
		t.Fatalf("highlighted %d times after a width change, want 2", highlights.n())
	}
}

func TestRenderMemoDistinguishesColorProfiles(t *testing.T) {
	body := "some **bold** text " + strconv.Itoa(time.Now().Nanosecond())
	previous := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })

	lipgloss.SetColorProfile(termenv.Ascii)
	off := Render(body, 40, terminal.ColorANSI256)
	lipgloss.SetColorProfile(termenv.ANSI256)
	on := Render(body, 40, terminal.ColorANSI256)
	if strings.Contains(off[0], "\x1b") || !strings.Contains(on[0], "\x1b") {
		t.Fatalf("a changed terminal color profile must not reuse old output:\n%q\n%q", off, on)
	}
	if strings.Join(Render(body, 40, terminal.ColorBasic), "") == "" {
		t.Fatal("unexpected empty render")
	}
}

func TestProductionBudgetsBoundTheWorstRender(t *testing.T) {
	withProductionBudgets(t)
	bodies := append([]string{
		"```jungle\n" + strings.Repeat("-", 250) + "\n```",
		"```yaml\n" + strings.Repeat("-", 250) + "\n```",
	}, hostileBodies()...)
	for i, body := range bodies {
		for _, profile := range []terminal.ColorProfile{terminal.ColorNone, terminal.ColorBasic, terminal.ColorTrueColor} {
			awaitHighlightIdle(t)
			start := time.Now()
			lines := styledAt(t, body, 60, profile)
			elapsed := time.Since(start)
			if elapsed > 1500*time.Millisecond {
				t.Errorf("body %d at profile %d took %v", i, profile, elapsed)
			}
			start = time.Now()
			styledAt(t, body, 60, profile)
			if again := time.Since(start); len(lines) > 0 && again > elapsed/2+50*time.Millisecond && elapsed > 100*time.Millisecond {
				t.Errorf("body %d at profile %d: repeat took %v after %v", i, profile, again, elapsed)
			}
		}
	}
}

// tabBodies has a raw tab in every construct the renderer lays out. A terminal
// jumps a tab to the next 8-column stop while every width calculation counts it
// as zero columns, so one tab in the output corrupts the screen around it.
var tabBodies = map[string]string{
	"nested list":     "- item one\n\t- tab child\n\t\t- deeper\nEnd.",
	"ordered list":    "1.\tone\n2.\ttwo\n\t3.\tnested",
	"task list":       "- [ ]\ttask\twith tab\n- [x]\tdone",
	"paragraph":       "word\twith\ttabs\tin a paragraph\tand trailing\t",
	"hard break":      "line\tone\\\n\tline\ttwo  \n\tline three",
	"fenced code":     "```go\n\tfunc main() {\n\t\treturn\t// tab\n\t}\n```",
	"fenced no lang":  "```\n\tindented\tcode\n```",
	"fence info":      "```go\ttabbed\n\tcode\n```",
	"indented code":   "para\n\n\tindented code\twith tab\n\t\tdeeper",
	"code span":       "a `code\tspan` b",
	"block quote":     ">\tquoted\ttext\n>\n>\t- \tlist\tin quote\n>\t\tindented code in quote",
	"table":           "| a\tb | c\t|\n|---|---|\n| \tx | y\tz |\n| p | `q\tr` |",
	"wide table":      "| a\tb | c\t|\n|---|---|\n| \t" + strings.Repeat("x\t", 30) + " | y\tz |",
	"inline html":     "text <span\tclass=\"x\">tabbed</span>\tafter <img\talt=\"Pic\tof\" src=\"a.png\">",
	"html block":      "<div>\n\tindented\ttext\n</div>",
	"pre block":       "<pre>\n\tcode\twith tab\n</pre>",
	"details":         "<details>\n<summary>Sum\tmary</summary>\n\nbody\ttext\n</details>",
	"html comment":    "a <!-- c\tc --> b\t\n\n<!--\ttab\n-->\ntext",
	"heading":         "#\tHeading\twith tabs\t\n\nSetext\twith\ttab\n===\n",
	"link":            "[link\ttext](https://example.com/a\tb) and <https://example.com/\t> and [ref\ttext][r]\n\n[r]: https://example.com/\tx \"title\twith tab\"",
	"image":           "![alt\ttext](a.png \"t\tt\")",
	"entity":          "a&#9;b &Tab; c &#x09;d",
	"entity in code":  "```\na&#9;b\t&Tab;\n```",
	"entity in table": "| a |\n|---|\n| x&#9;y |",
	"entity in link":  "[x](https://example.com/a&#9;b)",
	"tab only":        "\t",
	"tabs between":    "a\n\t\n\t\t\nb",
}

func hasTab(lines []string) (int, bool) {
	for i, line := range lines {
		if strings.ContainsRune(line, '\t') {
			return i, true
		}
	}
	return 0, false
}

func TestRenderedLinesNeverContainATab(t *testing.T) {
	for name, body := range tabBodies {
		for _, width := range []int{6, 40} {
			for _, profile := range []terminal.ColorProfile{terminal.ColorNone, terminal.ColorANSI256} {
				lines := styledNow(t, body, width, profile)
				if i, bad := hasTab(lines); bad {
					t.Errorf("%s at width %d, profile %v: line %d has a tab: %q", name, width, profile, i, lines[i])
				}
			}
		}
	}
}

func TestPlainFallbackNeverContainsATab(t *testing.T) {
	withHooks(t, func() { panic("parser failure") }, nil, nil)
	for name, body := range tabBodies {
		for _, width := range []int{6, 40} {
			lines := plain(body, width)
			if len(lines) == 0 && strings.TrimSpace(body) != "" {
				t.Errorf("%s: empty fallback", name)
			}
			if i, bad := hasTab(lines); bad {
				t.Errorf("%s at width %d: fallback line %d has a tab: %q", name, width, i, lines[i])
			}
		}
	}
}
