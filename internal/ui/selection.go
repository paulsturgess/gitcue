package ui

import (
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/paulsturgess/gitcue/internal/diff"
)

// copyToClipboard puts text on the clipboard. Over SSH the local clipboard
// belongs to the wrong machine, so the terminal is asked to set it (OSC 52).
var copyToClipboard = func(text string) {
	if os.Getenv("SSH_TTY") == "" && os.Getenv("SSH_CONNECTION") == "" && clipboard.WriteAll(text) == nil {
		return
	}
	termenv.DefaultOutput().Copy(text)
}

// renderedMargin is the document margin glamour puts left of rendered
// Markdown.
const renderedMargin = 2

// textPos is a place in the selectable text: a line and a display column in
// it. Lines are diff rows or, while previewing, source lines or rendered
// lines.
type textPos struct{ line, col int }

func (p textPos) before(q textPos) bool {
	return p.line < q.line || p.line == q.line && p.col < q.col
}

// span is the cells from up to (not including) to; empty when to <= from.
type span struct{ from, to int }

func (s span) empty() bool { return s.to <= s.from }

func (m *Model) startSelection(p textPos) {
	m.selecting, m.selMoved, m.selFrom, m.selTo = true, false, p, p
}

func (m *Model) clearSelection() {
	m.selecting, m.selMoved = false, false
}

// selBounds returns the selection's ends in reading order.
func (m *Model) selBounds() (lo, hi textPos) {
	if m.selTo.before(m.selFrom) {
		return m.selTo, m.selFrom
	}
	return m.selFrom, m.selTo
}

// selText is the raw text of selectable line n, and false for lines that
// aren't text, such as expanders.
func (m *Model) selText(n int) (string, bool) {
	switch {
	case n < 0:
		return "", false
	case !m.previewing:
		if n >= len(m.rows) {
			return "", false
		}
		r := m.rows[n]
		return r.line.Text, r.kind == codeRow && r.line.Kind != diff.NoNewline
	case m.previewSource():
		if n >= len(m.newLines) {
			return "", false
		}
		return m.newLines[n], true
	}
	lines := m.preview()
	if n >= len(lines) {
		return "", false
	}
	return strings.TrimRight(ansi.TruncateLeft(ansi.Strip(lines[n]), renderedMargin, ""), " "), true
}

// selSpan is the selected columns of line n, whose text is text. A line the
// selection runs on past gets one more cell, for its line break.
func (m *Model) selSpan(n int, text string) span {
	lo, hi := m.selBounds()
	if !m.selMoved || n < lo.line || n > hi.line {
		return span{}
	}
	w := ansi.StringWidth(cleanText(text))
	s := span{0, w + 1}
	if n == lo.line {
		s.from = max(lo.col, 0)
	}
	if n == hi.line {
		s.to = min(hi.col+1, w)
	}
	return s
}

// cutCols returns the part of raw drawn in columns s (as cleanText lays it
// out), keeping tabs and wide characters whole. Combining marks go with the
// character before them.
func cutCols(raw string, s span) string {
	var b strings.Builder
	col, in := 0, false
	for _, r := range raw {
		w := runeCells(r, col)
		switch {
		case w > 0:
			in = col < s.to && col+w > s.from
		case r < 0x20 || r == 0x7f:
			continue
		}
		if in {
			b.WriteRune(r)
		}
		col += w
	}
	return b.String()
}

// runeCells is how many cells cleanText draws r in, at column col.
func runeCells(r rune, col int) int {
	switch {
	case r == '\t':
		return 4 - col%4
	case r < 0x20 || r == 0x7f:
		return 0
	}
	return ansi.StringWidth(string(r))
}

// diffTextX is the screen x where the diff's code starts, after the line
// numbers and the +/- sign.
func (m *Model) diffTextX() int {
	dx, _, _ := m.diffRect()
	return dx + m.gutterWidth() + 3
}

// diffSelectPos is the text position under the pointer at screen (x, y)
// while selecting in the diff. Dragging past the top or bottom of the pane
// scrolls it.
func (m *Model) diffSelectPos(x, y int) textPos {
	_, dy, _ := m.diffRect()
	switch i := y - dy - 1; {
	case i < 0:
		m.scrollDiff(-1)
	case i >= m.diffHeight():
		m.scrollDiff(1)
	}
	return textPos{m.dragRow(y), x - m.diffTextX()}
}

// previewSelectPos is diffSelectPos for the preview.
func (m *Model) previewSelectPos(x, body int) textPos {
	h := m.diffHeight()
	switch i := body - 1; {
	case i < 0:
		m.scrollPreview(-1)
	case i >= h:
		m.scrollPreview(1)
	}
	last := min(m.previewOffset+h, len(m.preview())) - 1
	return m.previewPos(x, min(max(m.previewOffset+body-1, m.previewOffset), last))
}

// previewPos is the text position at screen x on preview line v.
func (m *Model) previewPos(x, v int) textPos {
	if !m.previewSource() {
		return textPos{v, x - renderedMargin}
	}
	start := m.previewSrc[v]
	col := start.col + x - sourceGutter(len(m.newLines))
	// Past the end of a wrapped row is its last cell, not the next row's.
	end := 1 << 30
	if v+1 < len(m.previewSrc) && m.previewSrc[v+1].line == start.line {
		end = m.previewSrc[v+1].col
	}
	return textPos{start.line, min(max(col, start.col-1), end-1)}
}

// previewSelCells is the screen cells selected on preview line v.
func (m *Model) previewSelCells(v int) span {
	if !m.previewSource() {
		text, _ := m.selText(v)
		s := m.selSpan(v, text)
		return span{s.from + renderedMargin, s.to + renderedMargin}
	}
	start := m.previewSrc[v]
	s := m.selSpan(start.line, m.newLines[start.line])
	if v+1 < len(m.previewSrc) && m.previewSrc[v+1].line == start.line {
		s.to = min(s.to, m.previewSrc[v+1].col)
	}
	x := sourceGutter(len(m.newLines)) - start.col
	return span{max(s.from, start.col) + x, s.to + x}
}

// highlightCells draws cells s of the styled string str as selected,
// padding past its end.
func highlightCells(str string, s span) string {
	if s.empty() {
		return str
	}
	mid := ansi.Strip(ansi.Cut(str, s.from, s.to))
	mid += strings.Repeat(" ", max(s.to-s.from-ansi.StringWidth(mid), 0))
	return ansi.Truncate(str, s.from, "") + selectSt.Render(mid) + ansi.TruncateLeft(str, s.to, "")
}

// copySelection copies the selected text. From the diff that's just code,
// without line numbers or +/- signs; from the source view, whole source
// lines rather than their wrapped rows.
func (m *Model) copySelection() {
	lo, hi := m.selBounds()
	var parts []string
	for n := lo.line; n <= hi.line; n++ {
		if text, ok := m.selText(n); ok {
			parts = append(parts, cutCols(text, m.selSpan(n, text)))
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" {
		return
	}
	copyToClipboard(text)
	n := utf8.RuneCountInString(text)
	m.setMsg(fmt.Sprintf("Copied %d character%s.", n, plural(n)))
}
