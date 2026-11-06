// Package ui is the Bubble Tea interface: a file list on the left and the
// selected file's diff on the right.
//
// Like GitHub Desktop, each file shows a single diff of everything changed
// since the last commit, and each change is marked staged or not. Staging
// still happens in git's index, so other git tools see the same thing.
package ui

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/paulsturgess/gitcue/internal/diff"
	"github.com/paulsturgess/gitcue/internal/git"
)

// expandStep is how many hidden lines one expand reveals.
const expandStep = 20

type pane int

const (
	filesPane pane = iota // the Changes tab's files, or the selected commit's
	diffPane
	commitsPane
)

type tab int

// headerTab is a tab in the header. Unpushed and Branch are History's commits
// combined, so they're shown with tab set to historyTab.
type headerTab int

const (
	changesHeader headerTab = iota
	unpushedHeader
	branchHeader
	historyHeader
)

const (
	changesTab tab = iota
	historyTab
)

// combinedView is which commits History shows as one diff, if any.
type combinedView int

const (
	noCombined       combinedView = iota
	branchCombined                // every commit on the branch
	unpushedCombined              // what a push would add
)

// logPage is how many commits of history are loaded at a time.
const logPage = 200

// commitField is what has focus in the commit form; tab cycles through them.
type commitField int

const (
	summaryField commitField = iota
	descriptionField
	commitButton
)

type rowKind int

const (
	codeRow rowKind = iota
	expanderRow
	infoRow
)

// row is one rendered line of the diff pane.
type row struct {
	kind   rowKind
	line   diff.Line
	staged bool // for +/- lines: whether this change is in the index
	hunk   int  // hunk index, -1 for lines outside any hunk
	gap    int  // for expanderRow
	hidden int  // for expanderRow
	text   string
}

// reveal records how much of a gap has been expanded, from each end.
type reveal struct{ top, bottom int }

// diffState is a diff as shown in the diff pane. Each tab has its own, so
// switching tabs keeps the place in each.
type diffState struct {
	diffPath string
	diffRaw  string
	fd       *diff.File  // what's displayed: in Changes, last commit -> working tree
	sfd      *diff.File  // last commit -> index: what's staged (Changes only)
	ufd      *diff.File  // index -> working tree: what isn't (Changes only)
	newLines []string    // full new-side file, nil when unavailable
	oldHl    [][]segment // each side syntax highlighted, indexed by line number - 1
	newHl    [][]segment
	reveals  map[int]reveal
	rows     []row
	cursor   int
	offset   int
}

type Model struct {
	repo          *git.Repo
	width, height int
	tab           tab
	focus         pane

	branch     string
	files      []git.File
	sel        int // index into files, -1 when there are none
	listOffset int

	*diffState               // the current tab's: changesDiff or historyDiff
	changesDiff, historyDiff diffState

	// The History tab: the current branch's commits, newest first, and the
	// files of the selected one.
	historyLoaded    bool
	logHead          string // HEAD when commits was loaded
	commits          []git.Commit
	moreCommits      bool // commits is a full page, so there may be more
	unpushed         map[string]bool
	branchBase       *git.BranchBase // nil when HEAD has no branch commits of its own
	noBranchBase     string          // why branchBase is nil
	combined         combinedView
	uncommitted      bool          // the working tree has changes to commit
	withUncommitted  bool          // the branch diff includes them
	uncommittedTree  string        // the working tree as a tree, when the branch diff includes it
	outgoing         *git.Outgoing // what a push would add, loaded for the unpushed diff
	noOutgoing       string        // why outgoing is nil
	shownKey         string        // commitKey of what commitFiles were loaded from
	commitSel        int           // index into commits, -1 when there are none
	commitOffset     int           // first commit shown in the list
	commitFiles      []git.CommitFile
	commitFileSel    int
	commitFileOffset int
	commitAdds       int
	commitDels       int

	fullscreen bool // diff uses the whole width, file list hidden

	// A full-screen preview of the file's working-tree version, replacing
	// the diff until it's closed: Markdown rendered (m flips it to the raw
	// source and back), anything else as highlighted source.
	previewing     bool
	previewRaw     bool      // showing the source rather than the rendered view
	previewLines   []string  // rendered, nil until needed
	previewSrc     []textPos // in the source view, where each rendered line starts in the source
	previewWidth   int       // width previewLines was rendered at
	previewOffset  int
	prevFullscreen bool // state to restore when the preview closes
	prevFocus      pane

	// A mouse drag over line numbers, from row dragFrom to row dragTo.
	dragging         bool
	dragFrom, dragTo int

	// A mouse drag over text, selecting from selFrom to selTo (inclusive) to
	// copy. It only counts once the pointer moves, so a plain click selects
	// nothing, and stays highlighted until the next key or click.
	selecting, selMoved bool
	selFrom, selTo      textPos

	committing  bool
	title       textinput.Model
	body        textarea.Model
	commitErr   string
	commitField commitField

	confirmQuit bool // q was pressed with a draft commit message

	msg    string
	msgErr bool
}

// New creates the UI for repo.
func New(repo *git.Repo) *Model {
	ti := textinput.New()
	ti.Placeholder = "Summary (required)"
	ti.Prompt = ""
	ti.TextStyle, ti.PromptStyle, ti.PlaceholderStyle = base, base, dimStyle
	ti.Cursor.Style, ti.Cursor.TextStyle = base, base

	ta := textarea.New()
	ta.Placeholder = "Optional"
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	taStyle := textarea.Style{
		Base: base, CursorLine: base, CursorLineNumber: dimStyle, EndOfBuffer: dimStyle,
		LineNumber: dimStyle, Placeholder: dimStyle, Prompt: base, Text: base,
	}
	ta.FocusedStyle, ta.BlurredStyle = taStyle, taStyle
	ta.Cursor.Style, ta.Cursor.TextStyle = base, base
	ta.Blur()

	m := &Model{repo: repo, sel: -1, commitSel: -1, title: ti, body: ta, withUncommitted: true}
	m.changesDiff.reveals, m.historyDiff.reveals = map[int]reveal{}, map[int]reveal{}
	m.diffState = &m.changesDiff
	m.refresh()
	m.refreshUnpushed()
	m.refreshBranchBase()
	return m
}

func (m *Model) Init() tea.Cmd { return nil }

func (m *Model) current() *git.File {
	if m.sel < 0 || m.sel >= len(m.files) {
		return nil
	}
	return &m.files[m.sel]
}

func (m *Model) setMsg(s string)     { m.msg, m.msgErr = s, false }
func (m *Model) setErr(err error)    { m.msg, m.msgErr = err.Error(), true }
func (m *Model) setErrText(s string) { m.msg, m.msgErr = s, true }

// stagedCount is the number of files with anything staged.
func (m *Model) stagedCount() int {
	n := 0
	for _, f := range m.files {
		if f.State() != git.NotStaged {
			n++
		}
	}
	return n
}

// notFullyStagedCount is the number of files with changes left out of the index.
func (m *Model) notFullyStagedCount() int {
	n := 0
	for _, f := range m.files {
		if f.State() != git.FullyStaged {
			n++
		}
	}
	return n
}

// refresh re-reads git status and the selected file's diff, keeping the
// selection on the same file (or the same position in the list).
func (m *Model) refresh() {
	m.branch = m.repo.Branch()
	files, err := m.repo.Status()
	if err != nil {
		m.setErr(err)
		return
	}

	prevPath, prevPos := "", m.sel
	if f := m.current(); f != nil {
		prevPath = f.Path
	}
	m.files = files

	m.sel = -1
	for i, f := range m.files {
		if f.Path == prevPath {
			m.sel = i
		}
	}
	if m.sel < 0 && len(m.files) > 0 {
		m.sel = min(max(prevPos, 0), len(m.files)-1)
	}
	m.ensureListVisible()
	m.loadDiff()
}

// loadDiff loads the selected file's diffs and rebuilds the diff rows.
func (m *Model) loadDiff() {
	f := m.current()
	info := func(text string) {
		m.diffRaw, m.fd, m.sfd, m.ufd, m.newLines = "", nil, nil, nil, nil
		m.rows = []row{{kind: infoRow, text: text}}
		m.cursor, m.offset = 0, 0
	}
	if f == nil {
		m.diffPath = ""
		m.closePreview()
		info("No changes. Working tree clean.")
		return
	}
	changedFile := f.Path != m.diffPath
	m.diffPath = f.Path
	defer m.syncPreview(changedFile)
	if f.Unmerged {
		info("This file has merge conflicts. Resolve them in your editor, then stage it with s.")
		return
	}

	raw, err := m.repo.DiffHead(*f)
	if err != nil {
		info(err.Error())
		return
	}
	if changedFile || raw != m.diffRaw {
		m.reveals = map[int]reveal{}
	}
	changedDiff := raw != m.diffRaw
	m.diffRaw = raw
	m.fd = diff.Parse(raw)

	// The staged and unstaged halves, used to mark each line and to stage it.
	m.sfd, m.ufd = &diff.File{}, m.fd
	if !f.Untracked {
		s, errS := m.repo.Diff(*f, true)
		u, errU := m.repo.Diff(*f, false)
		if err := errors.Join(errS, errU); err != nil {
			info(err.Error())
			return
		}
		m.sfd, m.ufd = diff.Parse(s), diff.Parse(u)
	}

	m.newLines = nil
	if !m.fd.Binary && !m.fd.Deleted {
		if text, ok := m.repo.NewSideText(*f, false); ok {
			m.newLines = splitLines(text)
		}
	}
	if changedFile || changedDiff {
		m.highlightDiff()
	}
	m.buildRows()

	if changedFile {
		m.cursor, m.offset = 0, 0
		if starts := m.hunkStarts(); len(starts) > 0 {
			m.cursor = starts[0]
			m.offset = max(0, m.cursor-3)
		}
	} else if changedDiff {
		m.cursor = m.nearestChangeRow(m.cursor)
	}
	m.clampCursor()
}

// maxHighlightLines is the longest file highlightDiff highlights in full.
// Past it, only the lines the diff shows are highlighted.
const maxHighlightLines = 3000

// highlightDiff highlights each side of the diff as a whole file, so a line
// inside something that starts earlier, like a block comment, is coloured
// as part of it.
func (m *Model) highlightDiff() {
	lexer := lexerFor(m.diffPath)
	whole := m.newLines
	if len(whole) > maxHighlightLines { // too slow to redo on every refresh
		whole = nil
	}
	old, new := m.fd.Sides(whole)
	m.oldHl = highlight(old, lexer, lipgloss.NewStyle())
	m.newHl = highlight(new, lexer, lipgloss.NewStyle())
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return []string{}
	}
	return strings.Split(s, "\n")
}

// isStaged reports whether a +/- line of the full diff is in the index.
// History has no index to compare with, so is shown as committed in full.
func (m *Model) isStaged(l diff.Line) bool {
	if m.tab == historyTab {
		return true
	}
	switch l.Kind {
	case diff.Removed:
		_, _, ok := m.sfd.Find(diff.Removed, l.Old)
		return ok
	case diff.Added:
		_, _, ok := m.ufd.Find(diff.Added, l.New)
		return !ok
	}
	return false
}

// buildRows lays out the diff: each hunk, with the unchanged lines between
// hunks collapsed into expander rows unless they've been revealed.
func (m *Model) buildRows() {
	m.clearSelection()
	m.rows = m.rows[:0]
	fd := m.fd
	switch {
	case fd.Binary:
		m.rows = append(m.rows, row{kind: infoRow, text: "Binary file changed."})
		return
	case len(fd.Hunks) == 0:
		m.rows = append(m.rows, row{kind: infoRow, text: "No content changes (file mode or metadata only)."})
		return
	}

	total := len(m.newLines)
	for i, g := range fd.Gaps(total) {
		if size := g.Size(); m.newLines != nil && size > 0 {
			rv := m.reveals[i]
			top := min(rv.top, size)
			bottom := min(rv.bottom, size-top)
			for n := g.Start; n < g.Start+top; n++ {
				m.rows = append(m.rows, m.gapLine(g, n))
			}
			if hidden := size - top - bottom; hidden > 0 {
				m.rows = append(m.rows, row{kind: expanderRow, hunk: -1, gap: i, hidden: hidden})
			}
			for n := g.End - bottom + 1; n <= g.End; n++ {
				m.rows = append(m.rows, m.gapLine(g, n))
			}
		}
		if i < len(fd.Hunks) {
			for _, l := range fd.Hunks[i].Lines {
				m.rows = append(m.rows, row{kind: codeRow, line: l, hunk: i, staged: m.isStaged(l)})
			}
		}
	}
}

func (m *Model) gapLine(g diff.Gap, n int) row {
	text := ""
	if n-1 < len(m.newLines) {
		text = m.newLines[n-1]
	}
	return row{kind: codeRow, hunk: -1, line: diff.Line{Kind: diff.Context, Text: text, Old: n + g.Offset, New: n}}
}

// hunkStarts returns the row index of each hunk's first added/removed line.
func (m *Model) hunkStarts() []int {
	var starts []int
	last := -1
	for i, r := range m.rows {
		if isChange(r) && r.hunk != last {
			starts = append(starts, i)
			last = r.hunk
		}
	}
	return starts
}

func (m *Model) expand(gap int, all bool) {
	if m.fd == nil {
		return
	}
	gaps := m.fd.Gaps(len(m.newLines))
	if gap < 0 || gap >= len(gaps) {
		return
	}
	size := gaps[gap].Size()
	step := expandStep
	if all {
		step = size
	}
	rv := m.reveals[gap]
	if gap == len(m.fd.Hunks) {
		// Below the last hunk: reveal downwards.
		rv.top = min(rv.top+step, size)
	} else {
		// Above a hunk: reveal upwards from the hunk, since the code just
		// above a change is the context you usually want.
		rv.bottom = min(rv.bottom+step, size)
	}
	m.reveals[gap] = rv
	m.buildRows()
	m.clampCursor()
}

// expandAtCursor expands the expander under the cursor, or the gap directly
// above the hunk the cursor is in.
func (m *Model) expandAtCursor(all bool) {
	if m.cursor >= len(m.rows) {
		return
	}
	r := m.rows[m.cursor]
	switch {
	case r.kind == expanderRow:
		m.expand(r.gap, all)
	case r.hunk >= 0:
		m.expand(r.hunk, all)
	}
}

// headerLines is how many lines the header takes: the tabs, with a line of
// half blocks above and below making the one showing look taller.
const headerLines = 3

// Diff pane dimensions.
func (m *Model) bodyHeight() int {
	return max(1, m.height-headerLines-1-max(len(m.msgLines()), 1)) // minus the keys and status
}
func (m *Model) diffHeight() int {
	_, _, h := m.diffRect()
	return max(1, h-1)
}

// diffRect is where the diff pane is on screen: its left edge, its title
// line and its height including the title.
func (m *Model) diffRect() (x, y, h int) {
	switch {
	case m.fullscreen:
		return 0, headerLines, m.bodyHeight()
	case m.tab == historyTab:
		dh := len(m.commitDetail(m.historyRightWidth()))
		x := m.leftWidth() + 1
		if !m.combining() {
			x += m.commitFilesWidth() + 1
		}
		return x, headerLines + dh, max(m.bodyHeight()-dh, 0)
	}
	return m.leftWidth() + 1, headerLines, m.bodyHeight()
}
func (m *Model) leftWidth() int {
	if m.fullscreen {
		return 0
	}
	return m.sideWidth()
}

// sideWidth is the width of the list on the left when it's shown.
func (m *Model) sideWidth() int {
	if m.width < 60 {
		return m.width / 3
	}
	return min(max(m.width*30/100, 24), 50)
}

// diffWidth is the width of the diff pane.
func (m *Model) diffWidth() int {
	dx, _, _ := m.diffRect()
	return m.width - dx
}

// rowStarts is the column each screen line of diff row i starts at, for
// code wrapped at w cells. Other rows take one line.
func (m *Model) rowStarts(i, w int) []int {
	r := m.rows[i]
	if r.kind != codeRow || r.line.Kind == diff.NoNewline {
		return []int{0}
	}
	return wrapStarts(cleanText(r.line.Text), w)
}

func (m *Model) rowHeight(i, w int) int { return len(m.rowStarts(i, w)) }

// lastOffset is the offset that shows the end of the diff at the bottom of
// a pane h lines tall.
func (m *Model) lastOffset(h, w int) int {
	i, used := len(m.rows), 0
	for i > 0 && used+m.rowHeight(i-1, w) <= h {
		i--
		used += m.rowHeight(i, w)
	}
	return max(min(i, len(m.rows)-1), 0)
}

// lastShownRow is the last row the pane shows in full.
func (m *Model) lastShownRow(h, w int) int {
	last, used := m.offset, m.rowHeight(m.offset, w)
	for last+1 < len(m.rows) && used+m.rowHeight(last+1, w) <= h {
		last++
		used += m.rowHeight(last, w)
	}
	return last
}

func (m *Model) clampCursor() {
	m.cursor = min(max(m.cursor, 0), max(len(m.rows)-1, 0))
	if len(m.rows) == 0 {
		m.offset = 0
		return
	}
	h, w := m.diffHeight(), codeWidth(m.diffWidth(), m.numberWidth())
	m.offset = min(m.offset, m.cursor)
	for m.offset < m.cursor && m.lastShownRow(h, w) < m.cursor {
		m.offset++
	}
	m.offset = min(max(m.offset, 0), m.lastOffset(h, w))
}

func (m *Model) moveCursor(d int) {
	m.cursor += d
	m.clampCursor()
}

func (m *Model) scrollDiff(d int) {
	if len(m.rows) == 0 {
		return
	}
	h, w := m.diffHeight(), codeWidth(m.diffWidth(), m.numberWidth())
	m.offset = min(max(m.offset+d, 0), m.lastOffset(h, w))
	m.cursor = min(max(m.cursor, m.offset), m.lastShownRow(h, w))
}

// rowAt is the diff row on screen line y, and which of the row's screen
// lines y is. ok is false when y is outside the pane or below the last row,
// and rowAt gives the nearest row shown instead.
func (m *Model) rowAt(y int) (i, sub int, ok bool) {
	_, dy, _ := m.diffRect()
	k := y - dy - 1 // line dy is the diff title
	h, w := m.diffHeight(), codeWidth(m.diffWidth(), m.numberWidth())
	ok = k >= 0 && k < h
	k = min(max(k, 0), h-1)
	for i = m.offset; i < len(m.rows); i++ {
		n := m.rowHeight(i, w)
		if k < n {
			return i, k, ok
		}
		k -= n
	}
	i = max(len(m.rows)-1, 0)
	if len(m.rows) == 0 {
		return 0, 0, false
	}
	return i, m.rowHeight(i, w) - 1, false
}

// diffPos is the text position at screen x on screen line sub of row i.
// Past the end of a wrapped line is its last cell, not the next line's.
func (m *Model) diffPos(i, sub, x int) textPos {
	starts := m.rowStarts(i, codeWidth(m.diffWidth(), m.numberWidth()))
	col := starts[sub] + x - m.diffTextX()
	if sub > 0 {
		col = max(col, starts[sub]-1)
	}
	if sub+1 < len(starts) {
		col = min(col, starts[sub+1]-1)
	}
	return textPos{i, col}
}

func (m *Model) jumpHunk(forward bool) {
	starts := m.hunkStarts()
	if forward {
		for _, s := range starts {
			if s > m.cursor {
				m.cursor = s
				break
			}
		}
	} else {
		for i := len(starts) - 1; i >= 0; i-- {
			if starts[i] < m.cursor {
				m.cursor = starts[i]
				break
			}
		}
	}
	// Show a little context above the change.
	if m.cursor-3 < m.offset {
		m.offset = max(0, m.cursor-3)
	}
	m.clampCursor()
}

func (m *Model) selectEntry(i int) {
	if i < 0 || i >= len(m.files) || i == m.sel {
		return
	}
	m.sel = i
	m.ensureListVisible()
	m.loadDiff()
}

// fileListRows is how many files fit in Changes' list, below its title.
func (m *Model) fileListRows() int { return max(m.bodyHeight()-1, 1) }

func (m *Model) ensureListVisible() {
	h := m.fileListRows()
	if m.sel < m.listOffset {
		m.listOffset = m.sel
	}
	if m.sel >= m.listOffset+h {
		m.listOffset = m.sel - h + 1
	}
	m.listOffset = min(max(m.listOffset, 0), max(len(m.files)-h, 0))
}

// --- actions ---

// toggleFile stages the whole selected file, or unstages it if it's already
// fully staged. A partly staged file gets fully staged, as in GitHub Desktop.
func (m *Model) toggleFile() {
	f := m.current()
	if f == nil {
		return
	}
	var err error
	if f.State() == git.FullyStaged {
		err = m.repo.UnstageFile(*f)
	} else {
		err = m.repo.StageFile(*f)
	}
	if err != nil {
		m.setErr(err)
	}
	m.refresh()
}

// toggleAll stages every file, or unstages them all if they're all already
// fully staged.
func (m *Model) toggleAll() {
	if len(m.files) == 0 {
		return
	}
	unstage := m.notFullyStagedCount() == 0
	for _, f := range m.files {
		if !unstage && f.State() == git.FullyStaged { // git can't add a staged deletion again
			continue
		}
		var err error
		if unstage {
			err = m.repo.UnstageFile(f)
		} else {
			err = m.repo.StageFile(f)
		}
		if err != nil {
			m.setErr(err)
			break
		}
	}
	m.refresh()
}

func isChange(r row) bool {
	return r.kind == codeRow && r.hunk >= 0 && (r.line.Kind == diff.Added || r.line.Kind == diff.Removed)
}

// nearestChangeRow returns the first +/- row at or after i, or failing that
// the last one before it.
func (m *Model) nearestChangeRow(i int) int {
	for k := max(i, 0); k < len(m.rows); k++ {
		if isChange(m.rows[k]) {
			return k
		}
	}
	for k := min(i, len(m.rows)-1); k >= 0; k-- {
		if isChange(m.rows[k]) {
			return k
		}
	}
	return i
}

// canStagePartially reports whether single changes or lines of the current
// file can be staged, setting an explanation when they can't.
func (m *Model) canStagePartially() bool {
	f := m.current()
	if f == nil || m.fd == nil {
		return false
	}
	if m.fd.Binary || m.fd.Deleted || m.fd.Renamed || m.sfd.Renamed {
		m.setErrText("Binary, deleted and renamed files can only be staged as a whole: press s in the file list.")
		return false
	}
	return true
}

// inDrag reports whether row i is a +/- line inside the current drag.
func (m *Model) inDrag(i int) bool {
	lo, hi := min(m.dragFrom, m.dragTo), max(m.dragFrom, m.dragTo)
	return m.dragging && i >= lo && i <= hi && isChange(m.rows[i])
}

// shownRow is row i as drawn. Lines being dragged over already show as they
// will once the drag is released, since toggling them waits for the release.
func (m *Model) shownRow(i int) row {
	r := m.rows[i]
	if m.inDrag(i) {
		r.staged = !m.rows[m.dragFrom].staged
	}
	return r
}

// toggleRange toggles the +/- lines between rows from and to. The line the
// drag started on decides the direction: if it was unstaged, the whole range
// gets staged, and vice versa.
func (m *Model) toggleRange(from, to int) {
	if from < 0 || from >= len(m.rows) || !isChange(m.rows[from]) {
		return
	}
	if !m.canStagePartially() {
		return
	}
	stage := !m.rows[from].staged
	var rows []int
	for i := min(from, to); i <= max(from, to) && i < len(m.rows); i++ {
		if isChange(m.rows[i]) && m.rows[i].staged != stage {
			rows = append(rows, i)
		}
	}
	if len(rows) > 0 {
		m.cursor = to
		m.setLinesStaged(rows, stage)
	}
}

// toggleLine stages the +/- line at row i, or unstages it if it's staged.
func (m *Model) toggleLine(i int) {
	if i < 0 || i >= len(m.rows) {
		return
	}
	if !isChange(m.rows[i]) {
		m.setErrText("Move onto an added (+) or removed (-) line to stage it.")
		return
	}
	if !m.canStagePartially() {
		return
	}
	m.cursor = i
	m.setLinesStaged([]int{i}, !m.rows[i].staged)
}

var errLocate = errors.New("couldn't match this line up with git's index. Press r to refresh and try again")

// setLinesStaged stages (or unstages) the given rows of the full diff. Each
// row is found in the unstaged diff (to stage) or the staged diff (to
// unstage), and one patch with just those lines is applied to the index.
func (m *Model) setLinesStaged(rows []int, stage bool) {
	f := m.current()
	if f == nil {
		return
	}
	if stage && f.Untracked {
		// Give the index an empty version of the file first; after that its
		// lines stage like any other change. The diff's layout is unchanged,
		// so the row indexes stay valid.
		if err := m.repo.StageEmpty(*f); err != nil {
			m.setErr(err)
			return
		}
		m.refresh()
		if f = m.current(); f == nil {
			return
		}
	}

	src := m.sfd // unstage: reverse-apply lines of last commit -> index
	if stage {
		src = m.ufd // stage: apply lines of index -> working tree
	}
	sel := map[int]map[int]bool{}
	for _, ri := range rows {
		l := m.rows[ri].line
		kind, num := l.Kind, l.New
		if kind == diff.Removed {
			num = l.Old
		}
		// Translate to the numbering src uses: removed lines are numbered by
		// the index when staging, added lines by the index when unstaging.
		var ok bool
		switch {
		case stage && kind == diff.Removed:
			num, ok = m.sfd.OldToNew(num)
		case !stage && kind == diff.Added:
			num, ok = m.ufd.NewToOld(num)
		default:
			ok = true
		}
		h, j, found := src.Find(kind, num)
		if !ok || !found {
			m.setErr(errLocate)
			return
		}
		if sel[h] == nil {
			sel[h] = map[int]bool{}
		}
		sel[h][j] = true
	}
	patch, err := src.Patch(sel, !stage)
	if err != nil {
		m.setErr(err)
		return
	}
	if err := m.repo.ApplyToIndex(patch, !stage); err != nil {
		m.setErr(err)
	}
	if !stage && f.X == 'A' && m.repo.IsEmptyInIndex(f.Path) && len(m.newLines) > 0 {
		// Every line of a new file has been unstaged: drop the empty
		// placeholder so the file is simply untracked again.
		if err := m.repo.UnstageFile(*f); err != nil {
			m.setErr(err)
		}
	}
	m.refresh()
}

func (m *Model) startCommit() tea.Cmd {
	if m.stagedCount() == 0 {
		m.setErrText("Nothing staged. Press s to stage a file (in the list) or a line (in the diff).")
		return nil
	}
	m.committing = true
	m.commitErr = ""
	m.clearSelection()
	return m.focusCommitField(summaryField)
}

// canCommit reports whether the commit button is enabled: a summary is
// required.
func (m *Model) canCommit() bool {
	return strings.TrimSpace(m.title.Value()) != ""
}

// hasDraft reports whether a commit message has been typed but not committed.
func (m *Model) hasDraft() bool {
	return strings.TrimSpace(m.title.Value()) != "" || strings.TrimSpace(m.body.Value()) != ""
}

func (m *Model) doCommit() {
	title := strings.TrimSpace(m.title.Value())
	if title == "" {
		m.commitErr = "A summary is required."
		return
	}
	hash, err := m.repo.Commit(title, m.body.Value())
	if err != nil {
		m.commitErr = err.Error()
		return
	}
	m.committing = false
	m.clearSelection()
	m.title.Reset()
	m.body.Reset()
	m.setMsg("Committed " + hash + " " + title)
	m.refresh()
	// Show the new commit, and that it's waiting to be pushed.
	m.showHistory()
	m.selectCommit(0)
}

// stagedLines counts staged and total +/- lines in the current diff.
func (m *Model) stagedLines() (staged, total int) {
	for _, r := range m.rows {
		if isChange(r) {
			total++
			if r.staged {
				staged++
			}
		}
	}
	return staged, total
}

// isMarkdown reports whether path looks like a Markdown file.
func isMarkdown(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// canPreview reports whether the current file can be previewed: it has
// text in the working tree.
func (m *Model) canPreview() bool {
	return m.current() != nil && m.newLines != nil
}

// previewSource reports whether the preview shows source rather than
// rendered Markdown.
func (m *Model) previewSource() bool {
	return m.previewRaw || !isMarkdown(m.diffPath)
}

// openPreview shows the current file full screen.
func (m *Model) openPreview() {
	if !m.canPreview() {
		m.setErrText("Nothing to preview: this file has no text in the working tree.")
		return
	}
	m.clearSelection()
	m.previewing = true
	m.prevFullscreen, m.prevFocus = m.fullscreen, m.focus
	m.fullscreen, m.focus = true, diffPane
	m.previewLines, m.previewOffset, m.previewRaw = nil, 0, false
}

// closePreview returns to whatever the preview replaced.
func (m *Model) closePreview() {
	if !m.previewing {
		return
	}
	m.previewing, m.previewLines = false, nil
	m.clearSelection()
	m.fullscreen, m.focus = m.prevFullscreen, m.prevFocus
	m.clampCursor()
}

// syncPreview keeps an open preview in step with the file it shows: it's
// re-rendered when the file changes, follows [ and ] to other files, and
// closes on one it can't preview.
func (m *Model) syncPreview(changedFile bool) {
	if !m.previewing {
		return
	}
	if !m.canPreview() {
		m.closePreview()
		m.focus = diffPane
		return
	}
	m.previewLines = nil
	if changedFile {
		m.previewOffset = 0
	}
}

// preview returns the rendered lines of the preview, rendering them for the
// current width if needed.
func (m *Model) preview() []string {
	if m.previewLines == nil || m.previewWidth != m.width {
		m.previewWidth = m.width
		m.clearSelection()
		if m.previewSource() {
			m.previewLines, m.previewSrc = renderSource(m.newLines, lexerFor(m.diffPath), m.width)
		} else {
			m.previewLines, m.previewSrc = renderMarkdown(strings.Join(m.newLines, "\n"), m.width), nil
		}
	}
	return m.previewLines
}

func (m *Model) scrollPreview(d int) {
	h := m.diffHeight()
	m.previewOffset = min(max(m.previewOffset+d, 0), max(len(m.preview())-h, 0))
}

// togglePreviewRaw flips between the rendered preview and the source,
// keeping the same relative position in the file: their lines don't match
// one to one, so this is as close as it gets.
func (m *Model) togglePreviewRaw() {
	h := m.diffHeight()
	frac := 0.0
	if maxOff := len(m.preview()) - h; maxOff > 0 {
		frac = float64(m.previewOffset) / float64(maxOff)
	}
	m.previewRaw, m.previewLines = !m.previewRaw, nil
	m.previewOffset = int(frac*float64(max(len(m.preview())-h, 0)) + 0.5)
	m.scrollPreview(0)
}
