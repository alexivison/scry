// Package syntax turns Chroma tokens into Scry-owned terminal styling.
package syntax

import (
	"sort"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/lipgloss"

	"github.com/alexivison/scry/internal/model"
	"github.com/alexivison/scry/internal/terminal"
	"github.com/alexivison/scry/internal/ui/theme"
)

const sampleLimit = 8192

// Span identifies a raw byte range in a highlighted line body.
type Span struct {
	Start int
	End   int
}

// CacheKey identifies the highlighted line cache for one loaded patch.
type CacheKey struct {
	Path        string
	ContentHash string
}

// Cache owns memoized syntax rendering for loaded patches.
type Cache struct {
	entries    map[CacheKey]*LineCache
	profile    terminal.ColorProfile
	profileSet bool
}

// NewCache creates an empty syntax cache.
func NewCache(profiles ...terminal.ColorProfile) *Cache {
	return &Cache{
		entries:    make(map[CacheKey]*LineCache),
		profile:    colorProfileOrDefault(profiles...),
		profileSet: true,
	}
}

// ForPatch returns the line cache keyed by path and PatchLoadState content hash.
func (c *Cache) ForPatch(patch model.FilePatch, contentHash string) *LineCache {
	if c == nil {
		return NewLineCache(patch.Summary.Path, patch.Summary.OldPath, sampleFromPatch(patch))
	}
	if c.entries == nil {
		c.entries = make(map[CacheKey]*LineCache)
	}

	key := CacheKey{Path: patch.Summary.Path, ContentHash: contentHash}
	if cached, ok := c.entries[key]; ok {
		return cached
	}
	lineCache := NewLineCache(patch.Summary.Path, patch.Summary.OldPath, sampleFromPatch(patch), c.colorProfile())
	c.entries[key] = lineCache
	return lineCache
}

func (c *Cache) colorProfile() terminal.ColorProfile {
	if c == nil || !c.profileSet {
		return terminal.ColorBasic
	}
	return normalizeColorProfile(c.profile)
}

// LineCache memoizes highlighted bodies by logical diff-line index.
type LineCache struct {
	highlighter     *Highlighter
	lines           map[int]string
	backgroundLines map[string]map[int]string
}

// NewLineCache creates a per-patch line highlighter.
func NewLineCache(path, oldPath, sample string, profiles ...terminal.ColorProfile) *LineCache {
	return &LineCache{
		highlighter: NewHighlighter(path, oldPath, sample, profiles...),
		lines:       make(map[int]string),
	}
}

// HighlightLine returns the cached highlighted body for a diff line.
func (lc *LineCache) HighlightLine(line int, body string) string {
	if lc == nil {
		return body
	}
	if highlighted, ok := lc.lines[line]; ok {
		return highlighted
	}
	if lc.highlighter == nil {
		return body
	}
	highlighted := lc.highlighter.Highlight(body)
	lc.lines[line] = highlighted
	return highlighted
}

// HighlightLineBackground returns a cached highlighted line with a background applied to every token.
func (lc *LineCache) HighlightLineBackground(line int, body string, background lipgloss.Color) string {
	if background == "" {
		return lc.HighlightLine(line, body)
	}
	if lc == nil {
		return body
	}
	key := string(background)
	if lc.backgroundLines == nil {
		lc.backgroundLines = make(map[string]map[int]string)
	}
	if lc.backgroundLines[key] == nil {
		lc.backgroundLines[key] = make(map[int]string)
	}
	if highlighted, ok := lc.backgroundLines[key][line]; ok {
		return highlighted
	}
	if lc.highlighter == nil {
		return body
	}
	highlighted := lc.highlighter.HighlightBackground(body, background)
	lc.backgroundLines[key][line] = highlighted
	return highlighted
}

// HighlightLineSpan highlights a transient search span without caching it.
func (lc *LineCache) HighlightLineSpan(line int, body string, start, end int) string {
	if start < 0 || end <= start || end > len(body) {
		return lc.HighlightLine(line, body)
	}
	if lc == nil || lc.highlighter == nil {
		return body
	}
	return lc.highlighter.HighlightSpan(body, start, end)
}

// HighlightLineSpanBackground highlights a transient search span over a background.
func (lc *LineCache) HighlightLineSpanBackground(line int, body string, start, end int, background lipgloss.Color) string {
	if background == "" {
		return lc.HighlightLineSpan(line, body, start, end)
	}
	if start < 0 || end <= start || end > len(body) {
		return lc.HighlightLineBackground(line, body, background)
	}
	if lc == nil || lc.highlighter == nil {
		return body
	}
	return lc.highlighter.HighlightSpanBackground(body, start, end, background)
}

// HighlightLineSpansBackground adds a stronger color to the changed spans of a tinted line.
func (lc *LineCache) HighlightLineSpansBackground(line int, body string, spans []Span, match Span, background, accent lipgloss.Color) string {
	if len(spans) == 0 && (match.Start < 0 || match.End <= match.Start) {
		return lc.HighlightLineBackground(line, body, background)
	}
	if lc == nil || lc.highlighter == nil {
		return body
	}
	return lc.highlighter.highlightSpans(body, spans, match, background, accent)
}

// Highlighter wraps a coalesced Chroma lexer.
type Highlighter struct {
	lexer   chroma.Lexer
	profile terminal.ColorProfile
}

// NewHighlighter creates a highlighter using Scry's lexer detection order.
func NewHighlighter(path, oldPath, sample string, profiles ...terminal.ColorProfile) *Highlighter {
	profile := colorProfileOrDefault(profiles...)
	if profile == terminal.ColorNone {
		return &Highlighter{profile: profile}
	}
	return &Highlighter{lexer: DetectLexer(path, oldPath, sample), profile: profile}
}

// NewLanguageHighlighter creates a highlighter for a language name, alias or file
// extension such as a Markdown fence info string. It returns nil when the
// language is unknown or colors are off; a nil Highlighter returns text unchanged.
func NewLanguageHighlighter(language string, profiles ...terminal.ColorProfile) *Highlighter {
	profile := colorProfileOrDefault(profiles...)
	if profile == terminal.ColorNone || !ValidLanguage(language) {
		return nil
	}
	lexer := languageLexer(language)
	if lexer == nil {
		return nil
	}
	return &Highlighter{lexer: lexer, profile: profile}
}

// neverReturns lists chroma v2.23.1 lexers that loop forever on short inputs
// such as "----------" (Jungle) or a run of backslashes (JSONata). A lexer cannot
// be interrupted, so text taken from a document must never reach them.
var neverReturns = map[string]struct{}{"Jungle": {}, "JSONata": {}}

const (
	languageCacheLimit = 128
	maxLanguageLength  = 32
)

// ValidLanguage reports whether name could be a language name or extension.
// lexers.Get glob-matches the name against every lexer, so its cost grows with
// the length of the name; text from a document must pass this before lookup.
func ValidLanguage(name string) bool {
	if name == "" || len(name) > maxLanguageLength {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_', c == '+', c == '#', c == '.', c == '-':
		default:
			return false
		}
	}
	return true
}

var languageCache = struct {
	sync.Mutex
	lexers map[string]chroma.Lexer
}{lexers: map[string]chroma.Lexer{}}

// languageLexer memoizes lexers.Get, which glob-matches every lexer when the
// name is not a known alias and so costs milliseconds for unknown languages.
func languageLexer(language string) chroma.Lexer {
	languageCache.Lock()
	lexer, ok := languageCache.lexers[language]
	languageCache.Unlock()
	if ok {
		return lexer
	}
	if found := lexers.Get(language); found != nil {
		if _, unsafe := neverReturns[found.Config().Name]; !unsafe {
			lexer = chroma.Coalesce(found)
		}
	}
	languageCache.Lock()
	if len(languageCache.lexers) >= languageCacheLimit {
		clear(languageCache.lexers)
	}
	languageCache.lexers[language] = lexer
	languageCache.Unlock()
	return lexer
}

// DetectLexer selects a lexer by path, old path, content sample, then fallback.
func DetectLexer(path, oldPath, sample string) chroma.Lexer {
	lexer := lexers.Match(path)
	if lexer == nil && oldPath != "" {
		lexer = lexers.Match(oldPath)
	}
	if lexer == nil && sample != "" {
		lexer = lexers.Analyse(sample)
	}
	if lexer == nil {
		lexer = lexers.Fallback
	}
	return chroma.Coalesce(lexer)
}

// HighlightLine highlights one diff body without using a cache.
func HighlightLine(path, oldPath, sample, body string) string {
	return NewHighlighter(path, oldPath, sample).Highlight(body)
}

// Highlight renders body text with Scry-owned styles.
func (h *Highlighter) Highlight(body string) string {
	return h.highlight(body, span{start: -1, end: -1}, "")
}

// HighlightBackground renders body text with a background applied to every token.
func (h *Highlighter) HighlightBackground(body string, background lipgloss.Color) string {
	return h.highlight(body, span{start: -1, end: -1}, background)
}

// HighlightSpan renders body text and reverses the provided raw byte span.
func (h *Highlighter) HighlightSpan(body string, start, end int) string {
	return h.highlight(body, span{start: start, end: end}, "")
}

// HighlightSpanBackground renders a reversed raw byte span over a token background.
func (h *Highlighter) HighlightSpanBackground(body string, start, end int, background lipgloss.Color) string {
	return h.highlight(body, span{start: start, end: end}, background)
}

func (h *Highlighter) highlight(body string, match span, background lipgloss.Color) string {
	if body == "" || h == nil || h.profile == terminal.ColorNone || h.lexer == nil {
		return body
	}

	tokens, ok := h.tokens(body)
	if !ok {
		return body
	}

	var b strings.Builder
	offset := 0
	for _, token := range tokens {
		if token == chroma.EOF || token.Value == "" {
			continue
		}
		style := styleFor(token.Type, h.profile)
		if background != "" {
			style = style.Background(background)
		}
		b.WriteString(renderToken(style, token.Value, offset, match))
		offset += len(token.Value)
	}
	if b.Len() == 0 {
		return body
	}
	return b.String()
}

func (h *Highlighter) highlightSpans(body string, spans []Span, match Span, background, accent lipgloss.Color) string {
	if body == "" || h == nil || h.profile == terminal.ColorNone || h.lexer == nil {
		return body
	}

	tokens, ok := h.tokens(body)
	if !ok {
		return body
	}

	var b strings.Builder
	offset := 0
	for _, token := range tokens {
		if token == chroma.EOF || token.Value == "" {
			continue
		}
		tokenStart := offset
		tokenEnd := tokenStart + len(token.Value)
		style := styleFor(token.Type, h.profile)
		if background != "" {
			style = style.Background(background)
		}
		b.WriteString(renderTokenWithSpans(style, token.Value, tokenStart, spans, match, accent))
		offset = tokenEnd
	}
	if b.Len() == 0 {
		return body
	}
	return b.String()
}

func (h *Highlighter) tokens(body string) (_ []chroma.Token, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	tokens, err := chroma.Tokenise(h.lexer, nil, body)
	if err != nil {
		return nil, false
	}
	return tokens, true
}

type span struct {
	start int
	end   int
}

func (s span) overlaps(start, end int) bool {
	return s.start >= 0 && s.end > s.start && start < s.end && end > s.start
}

func renderToken(style lipgloss.Style, value string, tokenStart int, match span) string {
	tokenEnd := tokenStart + len(value)
	if !match.overlaps(tokenStart, tokenEnd) {
		return style.Render(value)
	}

	overlapStart := max(match.start-tokenStart, 0)
	overlapEnd := min(match.end-tokenStart, len(value))
	return style.Render(value[:overlapStart]) +
		style.Reverse(true).Render(value[overlapStart:overlapEnd]) +
		style.Render(value[overlapEnd:])
}

func renderTokenWithSpans(style lipgloss.Style, value string, tokenStart int, spans []Span, match Span, background lipgloss.Color) string {
	tokenEnd := tokenStart + len(value)
	boundaries := tokenStyleBoundaries(tokenStart, tokenEnd, spans, match)

	var b strings.Builder
	for i := 0; i < len(boundaries)-1; i++ {
		start, end := boundaries[i], boundaries[i+1]
		if start >= end {
			continue
		}
		segmentStyle := style
		if background != "" && spansOverlapRaw(spans, start, end) {
			segmentStyle = segmentStyle.Foreground(theme.DiffLineText).Background(background)
		}
		if spanOverlaps(match, start, end) {
			segmentStyle = segmentStyle.Reverse(true)
		}
		b.WriteString(segmentStyle.Render(value[start-tokenStart : end-tokenStart]))
	}
	return b.String()
}

func tokenStyleBoundaries(tokenStart, tokenEnd int, spans []Span, match Span) []int {
	boundaries := []int{tokenStart, tokenEnd}
	for _, span := range spans {
		start := max(min(span.Start, tokenEnd), tokenStart)
		end := max(min(span.End, tokenEnd), start)
		if start < end {
			boundaries = append(boundaries, start, end)
		}
	}
	if spanOverlaps(match, tokenStart, tokenEnd) {
		boundaries = append(boundaries,
			max(min(match.Start, tokenEnd), tokenStart),
			max(min(match.End, tokenEnd), tokenStart),
		)
	}
	sort.Ints(boundaries)
	return compactInts(boundaries)
}

func compactInts(values []int) []int {
	if len(values) == 0 {
		return values
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}

func spansOverlapRaw(spans []Span, start, end int) bool {
	for _, span := range spans {
		if spanOverlaps(span, start, end) {
			return true
		}
	}
	return false
}

func spanOverlaps(span Span, start, end int) bool {
	return span.Start >= 0 && span.End > span.Start && start < span.End && end > span.Start
}

func styleFor(tokenType chroma.TokenType, profile terminal.ColorProfile) lipgloss.Style {
	palette := paletteFor(profile)
	switch {
	case tokenType == chroma.Error || tokenType == chroma.GenericError:
		return lipgloss.NewStyle().Foreground(palette.error)
	case tokenType.InCategory(chroma.Comment):
		return lipgloss.NewStyle().Foreground(palette.comment).Faint(true)
	case tokenType == chroma.KeywordType ||
		tokenType == chroma.NameClass ||
		tokenType == chroma.NameBuiltin ||
		tokenType == chroma.NameException:
		return lipgloss.NewStyle().Foreground(palette.typeName)
	case tokenType.InCategory(chroma.Keyword):
		return lipgloss.NewStyle().Foreground(palette.keyword).Bold(true)
	case tokenType.InSubCategory(chroma.LiteralString):
		return lipgloss.NewStyle().Foreground(palette.string)
	case tokenType.InSubCategory(chroma.LiteralNumber) ||
		tokenType == chroma.LiteralDate ||
		tokenType == chroma.LiteralOther ||
		tokenType == chroma.NameConstant ||
		tokenType == chroma.KeywordConstant:
		return lipgloss.NewStyle().Foreground(palette.constant)
	case tokenType.InSubCategory(chroma.NameFunction):
		return lipgloss.NewStyle().Foreground(palette.function)
	default:
		return lipgloss.NewStyle()
	}
}

type tokenPalette struct {
	comment  lipgloss.Color
	keyword  lipgloss.Color
	string   lipgloss.Color
	constant lipgloss.Color
	typeName lipgloss.Color
	function lipgloss.Color
	error    lipgloss.Color
}

func paletteFor(profile terminal.ColorProfile) tokenPalette {
	switch normalizeColorProfile(profile) {
	case terminal.ColorANSI256:
		return tokenPalette{
			comment:  lipgloss.Color("244"),
			keyword:  lipgloss.Color("33"),
			string:   lipgloss.Color("114"),
			constant: lipgloss.Color("175"),
			typeName: lipgloss.Color("81"),
			function: lipgloss.Color("81"),
			error:    lipgloss.Color("196"),
		}
	case terminal.ColorTrueColor:
		return tokenPalette{
			comment:  lipgloss.Color("#6A737D"),
			keyword:  lipgloss.Color("#D73A49"),
			string:   lipgloss.Color("#22863A"),
			constant: lipgloss.Color("#B31D87"),
			typeName: lipgloss.Color("#00A4B8"),
			function: lipgloss.Color("#00A4B8"),
			error:    lipgloss.Color("#D1242F"),
		}
	default:
		return tokenPalette{
			comment:  theme.Muted,
			keyword:  theme.Accent,
			string:   lipgloss.Color("2"),
			constant: lipgloss.Color("5"),
			typeName: lipgloss.Color("6"),
			function: lipgloss.Color("6"),
			error:    theme.Error,
		}
	}
}

func colorProfileOrDefault(profiles ...terminal.ColorProfile) terminal.ColorProfile {
	if len(profiles) == 0 {
		return terminal.ColorBasic
	}
	return normalizeColorProfile(profiles[0])
}

func normalizeColorProfile(profile terminal.ColorProfile) terminal.ColorProfile {
	switch profile {
	case terminal.ColorNone, terminal.ColorBasic, terminal.ColorANSI256, terminal.ColorTrueColor:
		return profile
	default:
		return terminal.ColorBasic
	}
}

func sampleFromPatch(patch model.FilePatch) string {
	var b strings.Builder
	for _, hunk := range patch.Hunks {
		for _, line := range hunk.Lines {
			if !Highlightable(line.Kind) || line.Text == "" {
				continue
			}
			if b.Len()+len(line.Text)+1 > sampleLimit {
				return b.String()
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(line.Text)
		}
	}
	return b.String()
}

// Highlightable reports whether syntax highlighting should apply to a diff line.
func Highlightable(kind model.LineKind) bool {
	return kind == model.LineAdded || kind == model.LineDeleted || kind == model.LineContext
}
