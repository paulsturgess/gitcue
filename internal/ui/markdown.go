package ui

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/glamour"
	glamouransi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// codeStyle is the panel fenced code blocks are drawn on in the preview.
var codeStyle = lipgloss.NewStyle().Background(codeBg).Foreground(fg)

// renderMarkdown renders Markdown for a pane w cells wide, one string per
// line. It uses a fixed dark style: asking the terminal for its background,
// as glamour's auto style does, doesn't work inside a running UI.
//
// glamour draws fenced code blocks as bare indented text, so they're taken
// out first, replaced by placeholders, and drawn afterwards as panels.
func renderMarkdown(text string, w int) []string {
	text, blocks := extractCodeBlocks(text)
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(markdownStyle()),
		glamour.WithColorProfile(lipgloss.ColorProfile()),
		glamour.WithWordWrap(max(w-4, 20)), // leave room for the document margin
	)
	if err == nil {
		var out string
		if out, err = r.Render(text); err == nil {
			lines := strings.Split(strings.TrimRight(out, "\n "), "\n")
			return insertCodePanels(lines, blocks, w)
		}
	}
	return []string{base.Foreground(errFg).Render("  Couldn't render this file: " + err.Error())}
}

// codeBlock is a fenced code block taken out of a Markdown document.
type codeBlock struct {
	lang   string
	indent int // of the fence, which places the block inside a list
	lines  []string
}

// codeToken marks where a code block was, as a paragraph glamour will
// render as plain text: codeToken followed by the block's index.
const codeToken = "GITCUECODEBLOCK"

var (
	fenceOpen   = regexp.MustCompile("^( {0,3})(`{3,}|~{3,})(.*)$")
	codeTokenRe = regexp.MustCompile(codeToken + `(\d+)`)
)

// extractCodeBlocks replaces each fenced code block in text with a
// placeholder paragraph at the same indent, returning the blocks. Fences
// indented more than three spaces (deep in a list, say) are left for
// glamour to draw.
func extractCodeBlocks(text string) (string, []codeBlock) {
	var out []string
	var blocks []codeBlock
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		m := fenceOpen.FindStringSubmatch(lines[i])
		if m == nil || (m[2][0] == '`' && strings.Contains(m[3], "`")) {
			out = append(out, lines[i])
			continue
		}
		indent, fence := m[1], m[2]
		b := codeBlock{indent: len(indent)}
		if f := strings.Fields(m[3]); len(f) > 0 {
			b.lang = f[0]
		}
		for i++; i < len(lines); i++ { // an unclosed fence runs to the end
			if isFenceClose(lines[i], fence) {
				break
			}
			// Content loses up to as much indent as the opening fence had.
			l := lines[i]
			for j := 0; j < len(indent) && strings.HasPrefix(l, " "); j++ {
				l = l[1:]
			}
			b.lines = append(b.lines, l)
		}
		out = append(out, "", indent+codeToken+strconv.Itoa(len(blocks)), "")
		blocks = append(blocks, b)
	}
	return strings.Join(out, "\n"), blocks
}

// isFenceClose reports whether line closes a block opened with fence: the
// same character, at least as many times, and nothing else.
func isFenceClose(line, fence string) bool {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 {
		return false
	}
	t = strings.TrimRight(t, " \t")
	return len(t) >= len(fence) && strings.Trim(t, fence[:1]) == ""
}

// insertCodePanels swaps each placeholder in glamour's output for its code
// block. glamour can join a list item's paragraphs into one line, so any
// text sharing the placeholder's line is kept on lines of its own.
func insertCodePanels(lines []string, blocks []codeBlock, w int) []string {
	if len(blocks) == 0 {
		return lines
	}
	var out []string
	for _, l := range lines {
		plain := ansi.Strip(l)
		loc := codeTokenRe.FindStringSubmatchIndex(plain)
		n := -1
		if loc != nil {
			n, _ = strconv.Atoi(plain[loc[2]:loc[3]])
		}
		if n < 0 || n >= len(blocks) {
			out = append(out, l)
			continue
		}
		start, end := ansi.StringWidth(plain[:loc[0]]), ansi.StringWidth(plain[:loc[1]])
		col := 2 + blocks[n].indent // the document margin, plus the fence's indent
		lead := base.Render(strings.Repeat(" ", col))
		if strings.TrimSpace(plain[:loc[0]]) != "" {
			out = append(out, ansi.Truncate(l, start, ""), "")
		}
		for _, row := range renderCodePanel(blocks[n], max(w-2-col, 12)) {
			out = append(out, lead+row)
		}
		after := ansi.TruncateLeft(l, end, "")
		switch {
		case strings.TrimSpace(ansi.Strip(after)) != "":
			out = append(out, "", lead+strings.TrimLeft(after, " "))
		case strings.TrimSpace(plain[:loc[0]]) != "":
			out = append(out, "") // in a list item: space it from the next one
		}
	}
	return out
}

// renderCodePanel draws a code block w cells wide on its own background,
// highlighted for its language, with long lines wrapped.
func renderCodePanel(b codeBlock, w int) []string {
	lexer := lexers.Get(b.lang)
	if lexer == nil {
		lexer = lexers.Fallback
	}
	pad := codeStyle.Render("  ")
	blank := codeStyle.Render(strings.Repeat(" ", w))
	rows := []string{blank}
	for _, segs := range highlight(b.lines, lexer, codeStyle) {
		wrapped, _ := wrapSegments(segs, w-4, codeStyle)
		for _, row := range wrapped {
			rows = append(rows, pad+row+pad)
		}
	}
	return append(rows, blank)
}

// renderSource lays out source lines for a pane w cells wide: syntax
// highlighted, numbered like the diff, and wrapped rather than cut off, since
// a whole Markdown paragraph is often one long line. src gives the source
// line and column each rendered line starts at.
func renderSource(lines []string, lexer chroma.Lexer, w int) (out []string, src []textPos) {
	numW := sourceGutter(len(lines)) - 3
	textW := max(w-numW-4, 10) // " 123  text "
	numSt := base.Foreground(faint)

	for i, segs := range highlight(lines, lexer, base) {
		num := fmt.Sprintf(" %*d  ", numW, i+1)
		rows, starts := wrapSegments(segs, textW, base)
		for j, row := range rows {
			out = append(out, numSt.Render(num)+row)
			src = append(src, textPos{i, starts[j]})
			num = strings.Repeat(" ", numW+3)
		}
	}
	return out, src
}

// sourceGutter is the width of the line numbers in the source view of a
// file with n lines.
func sourceGutter(n int) int {
	return max(len(strconv.Itoa(n)), 3) + 3
}

// lexerFor picks a syntax highlighter from a file's name.
func lexerFor(path string) chroma.Lexer {
	if l := lexers.Match(filepath.Base(path)); l != nil {
		return l
	}
	return lexers.Fallback
}

// segment is a run of text drawn in one style.
type segment struct {
	st   lipgloss.Style
	text string
}

// highlight splits source into styled segments on the st background, one
// slice per line. Tokens can span lines (a Markdown code block, say), so
// each is cut at its newlines.
func highlight(src []string, lexer chroma.Lexer, st lipgloss.Style) [][]segment {
	lines := make([]string, len(src))
	for i, l := range src {
		lines[i] = cleanText(l)
	}
	out := make([][]segment, len(lines))
	tokens, err := lexer.Tokenise(nil, strings.Join(lines, "\n"))
	if err != nil {
		for i, l := range lines {
			out[i] = []segment{{st, l}}
		}
		return out
	}
	style := chromastyles.Get("github-dark")
	n := 0
	for _, tok := range tokens.Tokens() {
		e := style.Get(tok.Type)
		tst := st
		if e.Colour.IsSet() {
			tst = tst.Foreground(lipgloss.Color(e.Colour.String()))
		}
		tst = tst.Bold(e.Bold == chroma.Yes).Italic(e.Italic == chroma.Yes).Underline(e.Underline == chroma.Yes)
		for j, part := range strings.Split(tok.Value, "\n") {
			if j > 0 {
				n++
			}
			if part != "" && n < len(out) {
				out[n] = append(out[n], segment{tst, part})
			}
		}
	}
	return out
}

// wrapSegments breaks a line of segments into rows of at most w cells,
// each padded to w with pad, and returns the column each row starts at.
func wrapSegments(segs []segment, w int, pad lipgloss.Style) (rows []string, starts []int) {
	var plain strings.Builder
	for _, s := range segs {
		plain.WriteString(s.text)
	}
	starts = wrapStarts(plain.String(), w)
	rows = make([]string, len(starts))
	var b strings.Builder
	row, col := 0, 0
	for _, s := range segs {
		var run strings.Builder
		for _, r := range s.text {
			rw := ansi.StringWidth(string(r))
			if rw > 0 && row+1 < len(starts) && col >= starts[row+1] {
				b.WriteString(s.st.Render(run.String()))
				rows[row] = fit(b.String(), w, pad)
				b.Reset()
				run.Reset()
				row++
			}
			run.WriteRune(r)
			col += rw
		}
		b.WriteString(s.st.Render(run.String()))
	}
	rows[row] = fit(b.String(), w, pad)
	return rows, starts
}

// wrapStarts is the column each row of text starts at when it's wrapped at
// w cells. Rows break after a space where a word fits on the next row, and
// spaces at a break hang past the edge rather than starting the next row.
func wrapStarts(text string, w int) []int {
	starts := []int{0}
	start, brk, col := 0, 0, 0 // brk is just after the row's last space that follows a word
	word := false
	for _, r := range text {
		rw := ansi.StringWidth(string(r))
		if r != ' ' && rw > 0 && col > start && col+rw-start > w {
			if brk > start && col+rw-brk <= w {
				start = brk
			} else {
				start, word = col, false
			}
			starts = append(starts, start)
		}
		col += rw
		switch {
		case r != ' ':
			word = true
		case word:
			brk = col
		}
	}
	return starts
}

// markdownStyle is glamour's dark style with headings restyled in the app's
// colours. glamour marks headings below the first level with "## " and so on,
// which reads like unrendered Markdown, so each level gets its own look
// instead.
func markdownStyle() glamouransi.StyleConfig {
	c := styles.DarkStyleConfig
	heading := func(color lipgloss.Color, bg string, underline bool) glamouransi.StyleBlock {
		b := glamouransi.StyleBlock{StylePrimitive: glamouransi.StylePrimitive{
			Color: ptr(string(color)), Bold: ptr(true), Underline: ptr(underline),
		}}
		if bg != "" {
			b.Prefix, b.Suffix, b.BackgroundColor = " ", " ", ptr(bg)
		}
		return b
	}
	c.H1 = heading(white, string(cursorBg), false)
	c.H2 = heading(accent, "", true)
	c.H3 = heading(accent, "", false)
	c.H4 = heading(fg, "", false)
	c.H5 = heading(muted, "", false)
	c.H6 = heading(muted, "", false)
	return c
}

func ptr[T any](v T) *T { return &v }
