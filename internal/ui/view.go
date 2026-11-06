package ui

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/paulsturgess/gitcue/internal/diff"
	"github.com/paulsturgess/gitcue/internal/git"
)

func (m *Model) View() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	lines := make([]string, 0, m.height)
	lines = append(lines, m.viewHeader())
	if m.tab == historyTab {
		lines = append(lines, m.viewHistory()...)
	} else {
		lines = append(lines, m.viewChanges()...)
	}
	lines = append(lines, m.viewStatus(), m.viewKeys())
	return strings.Join(lines, "\n")
}

func (m *Model) viewChanges() []string {
	lw := m.leftWidth()
	dw := m.width
	bh := m.bodyHeight()
	if !m.fullscreen {
		dw -= lw + 1
	}

	var right []string
	switch {
	case m.committing:
		right = m.viewCommit(dw, bh)
	case m.previewing:
		right = m.viewPreview(dw, bh)
	default:
		right = m.viewDiff(dw, bh)
	}

	if m.fullscreen {
		return right
	}
	lines := make([]string, 0, bh)
	left := m.viewFiles(lw, bh)
	sep := sepStyle.Render("│")
	for i := 0; i < bh; i++ {
		lines = append(lines, left[i]+sep+right[i])
	}
	return lines
}

// fit truncates or pads a (possibly styled) string to exactly w cells,
// painting any padding with st so no cell is left unstyled.
func fit(s string, w int, st lipgloss.Style) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "")
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += st.Render(strings.Repeat(" ", pad))
	}
	return s
}

// fill pads lines out to h rows of width w.
func fill(lines []string, w, h int) []string {
	blank := base.Render(strings.Repeat(" ", max(w, 0)))
	for len(lines) < h {
		lines = append(lines, blank)
	}
	return lines[:h]
}

// tabLabels are the header's tabs, in tab order. What's in each is on the
// first row of its list.
func (m *Model) tabLabels() []string { return []string{"Changes", "Unpushed", "Branch", "History"} }

// listTitle is the first row of the list on the left, saying what's in it.
func listTitle(s string, w int) string { return fit(bar.Render(" "+s), w, bar) }

// tabStyle draws a header tab: highlighted when it's showing, and dimmed
// when it has nothing to show.
func (m *Model) tabStyle(t headerTab) lipgloss.Style {
	st := topBar.Padding(0, 3)
	switch {
	case t == m.currentTab():
		return st.Background(selBg).Foreground(white).Bold(true)
	case !m.tabAvailable(t):
		return st.Foreground(faint)
	}
	return st.Foreground(muted)
}

// tabAt returns the tab whose header label is at x.
func (m *Model) tabAt(x int) (headerTab, bool) {
	pos := 0
	for i, l := range m.tabLabels() {
		w := lipgloss.Width(m.tabStyle(headerTab(i)).Render(l))
		if x >= pos && x < pos+w {
			return headerTab(i), true
		}
		pos += w
	}
	return 0, false
}

func (m *Model) viewHeader() string {
	var above, left, below string
	for i, l := range m.tabLabels() {
		tab := m.tabStyle(headerTab(i)).Render(l)
		w := ansi.StringWidth(tab)
		up, down := strings.Repeat(" ", w), strings.Repeat(" ", w)
		if headerTab(i) == m.currentTab() {
			up, down = strings.Repeat("▄", w), strings.Repeat("▀", w)
		}
		edge := topBar.Foreground(selBg)
		above, left, below = above+edge.Render(up), left+tab, below+edge.Render(down)
	}
	right := topBar.Bold(true).Render(filepath.Base(m.repo.Root)) +
		topBar.Foreground(muted).Render(" on ") + branchSt.Render(m.branch) + topBar.Render(" ")
	if gap := m.width - ansi.StringWidth(left) - ansi.StringWidth(right); gap >= 1 { // else the tabs matter more
		left += topBar.Render(strings.Repeat(" ", gap)) + right
	}
	return fit(above, m.width, topBar) + "\n" + fit(left, m.width, topBar) + "\n" + fit(below, m.width, topBar)
}

func (m *Model) viewStatus() string {
	if m.confirmQuit {
		return fit(statusBar.Foreground(yellow).Bold(true).Render(" You have an unfinished commit message. Quit anyway?"), m.width, statusBar)
	}
	lines := m.msgLines()
	if len(lines) == 0 {
		return fit("", m.width, statusBar)
	}
	style := okStyle
	if m.msgErr {
		style = errStyle
	}
	for i, l := range lines {
		lines[i] = fit(style.Render(" "+l), m.width, statusBar)
	}
	return strings.Join(lines, "\n")
}

// viewKeys is the key hints: those for the current view on the left, and
// those that leave it or act beyond it on the right, in their own colour.
func (m *Model) viewKeys() string {
	local, global := m.keyHints()
	render := func(keys [][2]string, keySt lipgloss.Style) string {
		var b strings.Builder
		for i, k := range keys {
			if i > 0 {
				b.WriteString(bar.Foreground(faint).Render(" · "))
			}
			b.WriteString(keySt.Render(k[0]) + bar.Foreground(muted).Render(" "+k[1]))
		}
		return b.String()
	}
	left := bar.Render(" ") + render(local, bar.Bold(true))
	right := render(global, globalKeySt) + bar.Render(" ")
	gap := max(m.width-ansi.StringWidth(left)-ansi.StringWidth(right), 3)
	return fit(left+bar.Render(strings.Repeat(" ", gap))+right, m.width, bar)
}

// keyHints are the hints for the keys that act on the current view, and
// for those that go elsewhere: another view, a commit, or out of gitcue.
func (m *Model) keyHints() (local, global [][2]string) {
	switch {
	case m.confirmQuit:
		return [][2]string{{"y", "quit"}, {"c", "back to message"}, {"n", "stay"}}, nil
	case m.committing:
		return [][2]string{{"tab", "next field"}, {"enter", "commit (on the button)"}, {"esc", "cancel"}}, nil
	case m.previewing:
		local = [][2]string{{"↑↓", "scroll"}}
		if isMarkdown(m.diffPath) {
			mode := [2]string{"m", "source"}
			if m.previewRaw {
				mode = [2]string{"m", "preview"}
			}
			local = append(local, mode)
		}
		local = append(local, [][2]string{{"drag", "copy"}, {"o/esc", "close preview"}, {"[ ]", "prev/next file"}}...)
		return local, nil
	case m.tab == historyTab && m.focus == diffPane:
		local = append([][2]string{{"↑↓", "move"}, {"n/p", "next/prev change"}, {"e/E", "expand"}, m.fullscreenKey(), {"[ ]", "prev/next file"}},
			m.shownCommitKeys()...)
		if !m.fullscreen {
			local = append(local, [2]string{"esc", "files"})
		}
		global = [][2]string{tabKey}
		if !m.fullscreen {
			global = append(global, [2]string{"q", "quit"})
		}
	case m.tab == historyTab && m.combining():
		local = append([][2]string{{"↑↓", "select file"}, {"f", "full screen"}}, m.shownCommitKeys()...)
		global = [][2]string{tabKey, {"r", "refresh"}, {"q", "quit"}}
	case m.tab == historyTab && m.focus == filesPane:
		local = [][2]string{{"↑↓", "select file"}, {"esc", "commit list"}, {"f", "full screen"}, {"y", "copy sha"}}
		global = [][2]string{tabKey, {"q", "quit"}}
	case m.tab == historyTab:
		local = [][2]string{{"↑↓", "select commit"}, {"tab", "next pane"}, {"f", "full screen"}, {"y", "copy sha"}}
		global = [][2]string{tabKey, {"r", "refresh"}, {"q", "quit"}}
	case m.focus == diffPane:
		local = [][2]string{{"↑↓", "move"}, {"n/p", "next/prev change"}, {"space", stageLabel(m.cursorStaged(), "line")},
			{"e/E", "expand"}, m.fullscreenKey(), {"[ ]", "prev/next file"}}
		global = [][2]string{tabKey, {"c", "commit"}}
		if !m.fullscreen {
			global = append(global, [2]string{"q", "quit"})
		}
	default:
		f := m.current()
		local = [][2]string{{"↑↓", "select"}, {"space", stageLabel(f != nil && f.State() == git.FullyStaged, "file")},
			{"a", stageLabel(len(m.files) > 0 && m.notFullyStagedCount() == 0, "all")}}
		if m.canPreview() {
			local = append(local, [2]string{"o", "open"})
		}
		local = append(local, [2]string{"f", "full screen"})
		global = [][2]string{tabKey, {"c", "commit"}, {"r", "refresh"}, {"q", "quit"}}
	}
	return local, global
}

func (m *Model) fullscreenKey() [2]string {
	if m.fullscreen {
		return [2]string{"f/esc", "exit full screen"}
	}
	return [2]string{"f", "full screen"}
}

// stageLabel is the hint for a key that stages what, or unstages it if
// it's already staged.
func stageLabel(staged bool, what string) string {
	if staged {
		return "unstage " + what
	}
	return "stage " + what
}

// cursorStaged reports whether the change under the diff's cursor is staged.
func (m *Model) cursorStaged() bool {
	return m.cursor < len(m.rows) && isChange(m.rows[m.cursor]) && m.rows[m.cursor].staged
}

// tabKey is the hint for switching tab.
var tabKey = [2]string{"1-4", "tabs"}

// shownCommitKeys are the hints for what History is showing: copying a
// commit's SHA, or including uncommitted changes in the branch diff.
func (m *Model) shownCommitKeys() [][2]string {
	switch {
	case !m.combining():
		return [][2]string{{"y", "copy sha"}}
	case m.combined != branchCombined || !m.uncommitted || m.branchBase == nil:
		return nil
	case m.withUncommitted:
		return [][2]string{{"w", "committed only"}}
	}
	return [][2]string{{"w", "include uncommitted"}}
}

func (m *Model) viewFiles(w, h int) []string {
	title := "No changes"
	if n := len(m.files); n > 0 {
		title = fmt.Sprintf("%d changed file%s · %d staged", n, plural(n), m.stagedCount())
	}
	lines := []string{listTitle(title, w)}
	end := min(m.listOffset+h-1, len(m.files))
	for i := m.listOffset; i < end; i++ {
		f := m.files[i]
		code := f.X
		if f.Untracked || code == '.' {
			code = f.Y
		}
		rowSt, marker := listRow(i == m.sel, m.focus == filesPane)
		check := rowSt.Foreground(faint).Render("·")
		switch f.State() {
		case git.FullyStaged:
			check = rowSt.Foreground(green).Bold(true).Render("✓")
		case git.PartlyStaged:
			check = rowSt.Foreground(yellow).Bold(true).Render("~")
		}
		line := marker + rowSt.Render(" ") + check + rowSt.Render(" ") +
			rowSt.Foreground(statusColors[code]).Bold(true).Render(string(code)) +
			rowSt.Render(" "+shortenPath(f.Path, w-7))
		lines = append(lines, fit(line, w, rowSt))
	}
	return fill(lines, w, h)
}

// listRow is the style of a row in a list, and its marker: bright when it's
// selected in the focused list, and still clearly marked when focus is
// elsewhere, so it's plain what the rest of the screen shows.
func listRow(selected, focused bool) (lipgloss.Style, string) {
	switch {
	case selected && focused:
		st := base.Background(selBg)
		return st, st.Foreground(accent).Render("▌")
	case selected:
		st := base.Background(idleSelBg)
		return st, st.Foreground(idleMark).Render("▌")
	}
	return base, base.Render(" ")
}

// shortenPath trims a path from the left so the file name stays visible.
func shortenPath(p string, w int) string {
	if w <= 1 || ansi.StringWidth(p) <= w {
		return p
	}
	r := []rune(p)
	for len(r) > 0 && ansi.StringWidth(string(r)) > w-1 {
		r = r[1:]
	}
	return "…" + string(r)
}

func (m *Model) viewDiff(w, h int) []string {
	lines := []string{m.diffTitle(w)}
	numW := m.numberWidth()
	curHunk := -1
	if m.focus == diffPane && m.cursor < len(m.rows) {
		curHunk = m.rows[m.cursor].hunk
	}
	for i := m.offset; i < len(m.rows) && len(lines) < h; i++ {
		highlight := i == m.cursor && m.focus == diffPane
		text, _ := m.selText(i)
		lines = append(lines, m.renderRow(m.shownRow(i), w, numW, highlight, m.selSpan(i, text), curHunk)...)
	}
	return fill(lines, w, h)
}

func (m *Model) viewPreview(w, h int) []string {
	mode := "Preview"
	if m.previewSource() {
		mode = "Source"
	}
	t := bar.Foreground(muted).Render(fmt.Sprintf(" %d/%d", m.sel+1, len(m.files))) +
		bar.Bold(true).Render(" "+m.diffPath) + bar.Foreground(muted).Render("  "+mode+" (working tree)")
	lines := []string{fit(t, w, bar)}
	rendered := m.preview()
	m.scrollPreview(0) // re-rendering at a new width or after an edit can shorten it
	end := min(m.previewOffset+h-1, len(rendered))
	for i := m.previewOffset; i < end; i++ {
		lines = append(lines, paint(highlightCells(rendered[i], m.previewSelCells(i)), w))
	}
	return fill(lines, w, h)
}

func (m *Model) diffTitle(w int) string {
	if m.tab == historyTab {
		return m.commitFileTitle(w)
	}
	e := m.current()
	if e == nil {
		return fit("", w, bar)
	}
	state := "not staged"
	switch e.State() {
	case git.FullyStaged:
		state = "staged"
	case git.PartlyStaged:
		state = "partly staged"
	}
	if staged, total := m.stagedLines(); e.State() == git.PartlyStaged && total > 0 {
		state = fmt.Sprintf("%d of %d lines staged", staged, total)
	}
	t := ""
	if m.fullscreen { // the file list is hidden, so show where we are in it
		t = bar.Foreground(muted).Render(fmt.Sprintf(" %d/%d", m.sel+1, len(m.files)))
	}
	t += bar.Bold(true).Render(" " + e.Path)
	if e.OrigPath != "" {
		t += bar.Foreground(muted).Render(" ← " + e.OrigPath)
	}
	if e.Untracked {
		t += bar.Foreground(muted).Render("  new file")
	}
	t += bar.Foreground(muted).Render("  " + state)
	return fit(t+m.diffCounts(), w, bar)
}

// diffCounts is the diff title's count of added and removed lines.
func (m *Model) diffCounts() string {
	if m.fd == nil {
		return ""
	}
	var adds, dels int
	for _, h := range m.fd.Hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case diff.Added:
				adds++
			case diff.Removed:
				dels++
			}
		}
	}
	return bar.Foreground(green).Render(fmt.Sprintf("  +%d", adds)) + bar.Foreground(red).Render(fmt.Sprintf(" -%d", dels))
}

func (m *Model) numberWidth() int {
	hi := len(m.newLines)
	for _, r := range m.rows {
		hi = max(hi, r.line.Old, r.line.New)
	}
	return max(len(strconv.Itoa(hi)), 3)
}

// renderRow draws a diff row as one or more screen lines, with the cells sel
// of its code selected. Code wraps at the pane's edge, so long lines such as
// Markdown paragraphs can be read in full.
func (m *Model) renderRow(r row, w, numW int, isCursor bool, sel span, curHunk int) []string {
	gutterW := 1 + numW + 2 + numW + 1 // " old  new "
	switch r.kind {
	case infoRow:
		return []string{fit(dimStyle.Render("  "+r.text), w, base)}
	case expanderRow:
		numSt := lipgloss.NewStyle().Background(expNumBg).Foreground(expFg)
		if isCursor {
			numSt = numSt.Background(cursorBg).Foreground(white)
		}
		icon := "↕"
		if m.fd != nil && r.gap == len(m.fd.Hunks) {
			icon = "↓"
		} else if r.gap == 0 {
			icon = "↑"
		}
		gutter := numSt.Render(fit(strings.Repeat(" ", (gutterW+1)/2)+icon, gutterW+1, numSt))
		expSt := lipgloss.NewStyle().Background(expBg).Foreground(expFg)
		label := fmt.Sprintf("  %d unchanged line%s", r.hidden, plural(r.hidden))
		if m.fd != nil && r.gap < len(m.fd.Hunks) && m.fd.Hunks[r.gap].Section != "" {
			label += expSt.Foreground(muted).Render("   " + m.fd.Hunks[r.gap].Section)
		}
		if isCursor {
			label += expSt.Foreground(muted).Render("   e: show 20 · E: show all")
		}
		return []string{gutter + fit(expSt.Render(label), w-gutterW-1, expSt)}
	}

	l := r.line
	num := func(n int) string {
		if n == 0 {
			return strings.Repeat(" ", numW)
		}
		return fmt.Sprintf("%*d", numW, n)
	}
	gutter := " " + num(l.Old) + "  " + num(l.New) + " "
	sign := " "
	numSt := base.Foreground(faint)
	codeSt := base
	signSt := base
	staged := r.staged && m.tab == changesTab // other tabs have no index to stage into
	switch l.Kind {
	case diff.Added:
		sign = "+"
		numSt = lipgloss.NewStyle().Background(addNumBg).Foreground(white)
		codeSt = base.Background(addBg)
		if staged {
			codeSt = base.Background(addStagedBg)
		}
		signSt = codeSt.Foreground(green)
	case diff.Removed:
		sign = "-"
		numSt = lipgloss.NewStyle().Background(delNumBg).Foreground(white)
		codeSt = base.Background(delBg)
		if staged {
			codeSt = base.Background(delStagedBg)
		}
		signSt = codeSt.Foreground(red)
	case diff.NoNewline:
		return []string{numSt.Render(" "+gutter) + fit(dimStyle.Render("  ⏎ "+l.Text), w-gutterW-1, base)}
	}
	if isChange(r) && !staged && m.tab == changesTab {
		numSt = lipgloss.NewStyle().Background(offNumBg).Foreground(muted)
	}
	// The cursor leaves the gutter's colour alone: it says whether the line is staged.
	marker := numSt.Render(" ")
	switch {
	case isCursor:
		numSt = numSt.Foreground(white).Bold(true)
		marker = numSt.Render("▌")
	case r.hunk >= 0 && r.hunk == curHunk:
		marker = numSt.Foreground(accent).Render("▌")
	}
	wrapped, starts := wrapSegments(m.codeSegments(r, codeSt), codeWidth(w, numW), codeSt)
	lines := make([]string, len(wrapped))
	for j, code := range wrapped {
		from, to := starts[j], 1<<30
		if j+1 < len(starts) {
			to = starts[j+1]
		}
		code = signSt.Render(" "+sign+" ") + code
		code = highlightCells(code, span{max(sel.from, from) - from + 3, min(sel.to, to) - from + 3})
		lines[j] = marker + numSt.Render(gutter) + fit(code, w-gutterW-1, codeSt)
		gutter, sign = strings.Repeat(" ", len(gutter)), " "
	}
	return lines
}

// codeWidth is how many cells of a diff line's code fit on each screen line
// of a pane w cells wide, beside the line numbers and the +/- sign.
func codeWidth(w, numW int) int {
	return max(w-gutterWidth(numW)-3, 1)
}

// codeSegments is a diff line's text on st, syntax highlighted.
func (m *Model) codeSegments(r row, st lipgloss.Style) []segment {
	text := cleanText(r.line.Text)
	hl, n := m.newHl, r.line.New
	if r.line.Kind == diff.Removed {
		hl, n = m.oldHl, r.line.Old
	}
	if n < 1 || n > len(hl) {
		return []segment{{st, text}}
	}
	segs := make([]segment, len(hl[n-1]))
	var plain strings.Builder
	for i, seg := range hl[n-1] {
		segs[i] = segment{seg.st.Inherit(st), seg.text}
		plain.WriteString(seg.text)
	}
	if plain.String() != text { // the file on disk doesn't match the diff
		return []segment{{st, text}}
	}
	return segs
}

// cleanText makes a source line safe to draw: tabs become spaces, and
// carriage returns and other control characters are dropped.
func cleanText(s string) string {
	var b strings.Builder
	col := 0
	for _, r := range s {
		n := runeCells(r, col)
		switch {
		case r == '\t':
			b.WriteString(strings.Repeat(" ", n))
		case r >= 0x20 && r != 0x7f:
			b.WriteRune(r)
		}
		col += n
	}
	return b.String()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func (m *Model) viewCommit(w, h int) []string {
	var errLines []string
	if m.commitErr != "" {
		errLines = strings.Split(m.commitErr, "\n")
	}
	iw := max(w-6, 10)
	m.title.Width = iw - 3 // the input draws one extra cell for the cursor
	m.body.SetWidth(iw - 2)
	// Leave room for everything else in the form, including any error.
	m.body.SetHeight(max(h-16-len(errLines), 3))

	box := base.Border(lipgloss.RoundedBorder()).BorderForeground(boxBorder).BorderBackground(bg).Padding(0, 1).Width(iw)
	titleBox, bodyBox := box, box
	switch m.commitField {
	case summaryField:
		titleBox = box.BorderForeground(accent)
	case descriptionField:
		bodyBox = box.BorderForeground(accent)
	}

	lines := []string{
		fit("", w, base),
		fit(base.Bold(true).Render("  Commit")+dimStyle.Render(fmt.Sprintf(" %d staged file%s to ", m.stagedCount(), plural(m.stagedCount())))+branchSt.Render(m.branch), w, base),
		fit("", w, base),
	}
	add := func(block string) {
		for _, l := range strings.Split(block, "\n") {
			lines = append(lines, fit(base.Render("  ")+l, w, base))
		}
	}
	add(dimStyle.Render("Summary"))
	add(titleBox.Render(paint(m.title.View(), iw-2)))
	add(dimStyle.Render("Description"))
	add(bodyBox.Render(paint(m.body.View(), iw-2)))
	lines = append(lines, fit("", w, base))
	for n := commitTitleTop + 1; n <= commitBodyTop+m.body.Height(); n++ {
		s := m.commitSelSpan(n)
		lines[n] = highlightCells(lines[n], span{s.from + commitTextX, s.to + commitTextX})
	}

	// The button: three lines tall, right-aligned with the boxes above, and
	// greyed out until there's a summary.
	button := lipgloss.NewStyle().Background(selDimBg).Foreground(fg)
	switch {
	case !m.canCommit():
		button = lipgloss.NewStyle().Background(selDimBg).Foreground(faint)
	case m.commitField == commitButton:
		button = lipgloss.NewStyle().Background(cursorBg).Foreground(white).Bold(true)
	}
	left, bw := m.commitButtonX(w)
	pad := strings.Repeat(" ", bw)
	for i, l := range []string{pad, m.commitButtonLabel(), pad} {
		lead := base.Render(strings.Repeat(" ", left))
		if i == 1 {
			lead = m.unstagedWarning(left)
		}
		lines = append(lines, fit(lead+button.Render(l), w, base))
	}

	if len(errLines) > 0 {
		lines = append(lines, fit("", w, base))
		for _, l := range errLines {
			lines = append(lines, fit(base.Foreground(errFg).Render("  "+l), w, base))
		}
	}
	return fill(lines, w, h)
}

// unstagedWarning fills the w cells left of the commit button, flagging
// files that won't be fully committed so one isn't missed by accident.
func (m *Model) unstagedWarning(w int) string {
	n := m.notFullyStagedCount()
	text := fmt.Sprintf("⚠ %d file%s not fully staged  ", n, plural(n))
	if n == 0 || ansi.StringWidth(text)+2 > w {
		return base.Render(strings.Repeat(" ", w))
	}
	return base.Render(strings.Repeat(" ", w-ansi.StringWidth(text))) + base.Foreground(yellow).Render(text)
}

func (m *Model) commitButtonLabel() string {
	return "  Commit to " + m.branch + "  "
}

// commitButtonLine is the line index within the commit form of the button's
// top: after the description box (its text plus two borders) and a blank
// line. The button is three lines tall.
func (m *Model) commitButtonLine() int {
	return commitBodyTop + m.body.Height() + 3
}

// commitButtonX returns the button's left offset and width within a commit
// form of width w, lining its right edge up with the boxes' right edge.
func (m *Model) commitButtonX(w int) (left, width int) {
	width = ansi.StringWidth(m.commitButtonLabel())
	boxRight := 2 + max(w-6, 10) + 2 // indent + box (content + padding) + borders
	return max(boxRight-width, 2), width
}

// gutterWidth is the width of the hunk marker plus the two line-number columns.
func (m *Model) gutterWidth() int { return gutterWidth(m.numberWidth()) }

func gutterWidth(numW int) int { return 1 + 1 + numW + 2 + numW + 1 }

// msgLines is the status message wrapped to the screen width, so long errors
// (git's are often several lines) can be read in full. It's capped at a
// third of the screen.
func (m *Model) msgLines() []string {
	if m.msg == "" {
		return nil
	}
	w := max(m.width-2, 10)
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(m.msg), "\n") {
		if l = strings.TrimRight(cleanText(l), " "); l == "" {
			continue
		}
		lines = append(lines, strings.Split(ansi.Wrap(l, w, "/-"), "\n")...)
	}
	if limit := max(m.height/3, 1); len(lines) > limit {
		lines = lines[:limit]
		lines[limit-1] = ansi.Truncate(lines[limit-1], w-1, "") + "…"
	}
	return lines
}

// paint makes every cell of an input's view use the theme background. The
// inputs reset colours after their text and pad with unstyled spaces, which
// would show the terminal's own background, so the background is re-applied
// after every reset and the line padded to width w.
func paint(view string, w int) string {
	bgSeq := termenv.CSI + lipgloss.ColorProfile().Color(string(bg)).Sequence(true) + "m"
	lines := strings.Split(view, "\n")
	for i, l := range lines {
		l = strings.NewReplacer("\x1b[0m", "\x1b[0m"+bgSeq, "\x1b[m", "\x1b[m"+bgSeq, "\x1b[49m", bgSeq).Replace(l)
		lines[i] = fit(bgSeq+l, w, base)
	}
	return strings.Join(lines, "\n")
}
