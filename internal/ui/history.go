package ui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/paulsturgess/gitcue/internal/diff"
	"github.com/paulsturgess/gitcue/internal/git"
)

// maxDescLines caps how much of a commit's description is shown above its
// files, so the diff keeps most of the screen.
const maxDescLines = 6

func (m *Model) showTab(t tab) {
	if t == historyTab {
		m.showHistory()
	} else {
		m.showChanges()
	}
}

func (m *Model) showChanges() {
	if m.tab == changesTab {
		return
	}
	m.leaveTab()
	m.tab, m.diffState, m.focus = changesTab, &m.changesDiff, filesPane
	m.refresh()
	m.clampCursor()
}

func (m *Model) showHistory() {
	if m.tab == historyTab {
		return
	}
	m.closePreview()
	m.leaveTab()
	m.tab, m.diffState, m.focus = historyTab, &m.historyDiff, commitsPane
	m.refreshHistory()
	m.clampCursor()
}

func (m *Model) leaveTab() {
	m.dragging = false
	m.clearSelection()
	m.fullscreen = false
}

// refreshTab re-reads whatever the current tab shows, and the unpushed
// commits counted in the History tab's title.
func (m *Model) refreshTab() {
	if m.tab == historyTab {
		m.refreshHistory()
		return
	}
	m.refresh()
	m.refreshUnpushed()
	m.refreshBranchBase()
}

// refreshUnpushed re-reads which commits are unpushed. A push elsewhere
// changes that without moving HEAD.
func (m *Model) refreshUnpushed() {
	unpushed, err := m.repo.Unpushed()
	if err != nil {
		m.setErr(err)
	}
	m.unpushed = unpushed
}

// refreshBranchBase re-reads which branch the current one was made from.
// A fetch or a commit on another branch can change that without moving HEAD.
func (m *Model) refreshBranchBase() {
	b, err := m.repo.BranchBase()
	m.branchBase, m.noBranchBase = b, ""
	var none *git.UnavailableError
	switch {
	case errors.As(err, &none):
		m.noBranchBase = none.Reason
	case err != nil:
		m.setErr(err)
		m.noBranchBase = err.Error()
	}
}

// refreshHistory reloads the history when HEAD has moved, keeping the
// selection on the same commit.
func (m *Model) refreshHistory() {
	m.branch = m.repo.Branch()
	m.refreshUnpushed()
	m.refreshBranchBase()
	if m.branchBase == nil && m.branchView {
		m.branchView, m.focus, m.fullscreen = false, commitsPane, false
	}
	head := m.repo.Head()
	if m.historyLoaded && head == m.logHead {
		if commitKey(m.shownCommit()) != m.shownKey {
			m.loadCommit()
		}
		return
	}
	commits, err := m.repo.Log(0, logPage)
	if err != nil {
		m.setErr(err)
		return
	}
	prev := ""
	if c := m.currentCommit(); c != nil {
		prev = c.Hash
	}
	m.historyLoaded, m.logHead = true, head
	m.commits, m.moreCommits = commits, len(commits) == logPage
	m.commitSel = -1
	for i, c := range m.commits {
		if c.Hash == prev {
			m.commitSel = i
		}
	}
	if m.commitSel < 0 && len(m.commits) > 0 {
		m.commitSel = 0
	}
	m.ensureCommitVisible()
	m.loadCommit()
}

func (m *Model) loadMoreCommits() {
	more, err := m.repo.Log(len(m.commits), logPage)
	if err != nil {
		m.setErr(err)
		m.moreCommits = false
		return
	}
	m.commits = append(m.commits, more...)
	m.moreCommits = len(more) == logPage
}

func (m *Model) currentCommit() *git.Commit {
	if m.commitSel < 0 || m.commitSel >= len(m.commits) {
		return nil
	}
	return &m.commits[m.commitSel]
}

// shownCommit is what History's files and diff are of: the selected commit,
// or in the branch diff, the branch's commits combined.
func (m *Model) shownCommit() *git.Commit {
	switch {
	case !m.branchView:
		return m.currentCommit()
	case m.branchBase == nil: // gone since the branch diff was shown
		return nil
	}
	return &m.branchBase.Combined
}

// commitKey identifies what a commit's diff is between.
func commitKey(c *git.Commit) string {
	if c == nil {
		return ""
	}
	return c.Hash + " " + strings.Join(c.Parents, " ")
}

// toggleBranchView switches History between one commit at a time and the
// branch's commits combined, working out the branch's base afresh.
func (m *Model) toggleBranchView() {
	if m.tab == historyTab && m.branchView {
		m.leaveBranchView()
		return
	}
	if m.tab == historyTab {
		m.refreshHistory()
	} else {
		m.refreshBranchBase()
	}
	if m.branchBase == nil {
		m.setErrText(m.noBranchBase)
		return
	}
	m.showHistory()
	m.branchView, m.focus, m.fullscreen = true, filesPane, false
	m.loadCommit()
}

func (m *Model) leaveBranchView() {
	m.branchView, m.focus, m.fullscreen = false, commitsPane, false
	m.loadCommit()
}

func (m *Model) currentCommitFile() *git.CommitFile {
	if m.commitFileSel < 0 || m.commitFileSel >= len(m.commitFiles) {
		return nil
	}
	return &m.commitFiles[m.commitFileSel]
}

func (m *Model) selectCommit(i int) {
	i = min(max(i, 0), len(m.commits)-1)
	if i < 0 || i == m.commitSel {
		return
	}
	m.commitSel = i
	m.ensureCommitVisible()
	m.loadCommit()
}

func (m *Model) selectCommitFile(i int) {
	i = min(max(i, 0), len(m.commitFiles)-1)
	if i < 0 || i == m.commitFileSel {
		return
	}
	m.commitFileSel = i
	m.ensureCommitFileVisible()
	m.loadCommitDiff()
}

func (m *Model) copyCommitHash() {
	if m.branchView {
		m.setErrText("The branch diff combines several commits: press b to pick one and copy its SHA.")
		return
	}
	c := m.currentCommit()
	if c == nil {
		m.setErrText("No commit to copy.")
		return
	}
	copyToClipboard(c.Hash)
	m.setMsg("Copied " + c.Hash + ".")
}

// loadCommit loads the shown commit's files and the first one's diff.
func (m *Model) loadCommit() {
	m.commitFiles, m.commitFileSel, m.commitFileOffset = nil, 0, 0
	m.commitAdds, m.commitDels = 0, 0
	m.shownKey = commitKey(m.shownCommit())
	if c := m.shownCommit(); c != nil {
		files, err := m.repo.CommitFiles(*c)
		if err != nil {
			m.setErr(err)
		}
		adds, dels, err := m.repo.CommitStat(*c)
		if err != nil {
			m.setErr(err)
		}
		m.commitFiles, m.commitAdds, m.commitDels = files, adds, dels
	}
	m.loadCommitDiff()
}

// loadCommitDiff loads the selected file's diff in the shown commit.
func (m *Model) loadCommitDiff() {
	m.reveals, m.newLines, m.cursor, m.offset = map[int]reveal{}, nil, 0, 0
	info := func(text string) {
		m.diffPath, m.diffRaw, m.fd = "", "", nil
		m.rows = []row{{kind: infoRow, text: text}}
	}
	c, f := m.shownCommit(), m.currentCommitFile()
	switch {
	case c == nil:
		info("No commits yet.")
		return
	case f == nil && m.branchView:
		info("The branch's commits cancel each other out: no files changed.")
		return
	case f == nil:
		info("This commit doesn't change any files.")
		return
	}
	raw, err := m.repo.CommitDiff(*c, *f)
	if err != nil {
		info(err.Error())
		return
	}
	m.diffPath, m.diffRaw, m.fd = f.Path, raw, diff.Parse(raw)
	if !m.fd.Binary && !m.fd.Deleted {
		if text, ok := m.repo.FileAt(c.Hash, f.Path); ok {
			m.newLines = splitLines(text)
		}
	}
	m.buildRows()
	if starts := m.hunkStarts(); len(starts) > 0 {
		m.cursor = starts[0]
		m.offset = max(0, m.cursor-3)
	}
	m.clampCursor()
}

// commitLines is how many lines each commit takes in the list: subject,
// then author and time.
const commitLines = 2

// commitRows is how many commits fit in the list.
func (m *Model) commitRows() int { return max(m.bodyHeight()/commitLines, 1) }

// commitFileRows is how many files fit in the commit's file list.
func (m *Model) commitFileRows() int {
	if m.branchView { // the files take the commits' place, under their title
		return max(m.bodyHeight()-1, 1)
	}
	_, _, h := m.diffRect()
	return max(h-1, 1)
}

func (m *Model) ensureCommitVisible() {
	n := m.commitRows()
	if m.moreCommits && m.commitSel >= len(m.commits)-n {
		m.loadMoreCommits()
	}
	if m.commitSel < m.commitOffset {
		m.commitOffset = m.commitSel
	}
	if m.commitSel >= m.commitOffset+n {
		m.commitOffset = m.commitSel - n + 1
	}
	m.commitOffset = min(max(m.commitOffset, 0), max(len(m.commits)-n, 0))
}

func (m *Model) ensureCommitFileVisible() {
	n := m.commitFileRows()
	if m.commitFileSel < m.commitFileOffset {
		m.commitFileOffset = m.commitFileSel
	}
	if m.commitFileSel >= m.commitFileOffset+n {
		m.commitFileOffset = m.commitFileSel - n + 1
	}
	m.commitFileOffset = min(max(m.commitFileOffset, 0), max(len(m.commitFiles)-n, 0))
}

func (m *Model) scrollCommits(d int) {
	n := m.commitRows()
	if m.moreCommits && m.commitOffset+d+n >= len(m.commits) {
		m.loadMoreCommits()
	}
	m.commitOffset = min(max(m.commitOffset+d, 0), max(len(m.commits)-n, 0))
}

func (m *Model) scrollCommitFiles(d int) {
	m.commitFileOffset = min(max(m.commitFileOffset+d, 0), max(len(m.commitFiles)-m.commitFileRows(), 0))
}

// historyRightWidth is the width right of the commit list: the commit's
// details, and its files and diff below them.
func (m *Model) historyRightWidth() int { return m.width - m.leftWidth() - 1 }

func (m *Model) commitFilesWidth() int {
	return min(max(m.historyRightWidth()*25/100, 20), 45)
}

// panes lists the current tab's panes, left to right.
func (m *Model) panes() []pane {
	if m.tab == historyTab && !m.branchView {
		return []pane{commitsPane, filesPane, diffPane}
	}
	return []pane{filesPane, diffPane}
}

// focusStep moves focus d panes to the right, wrapping round or stopping at
// the ends. Leaving the diff leaves full screen too, so the pane is visible.
func (m *Model) focusStep(d int, wrap bool) {
	ps := m.panes()
	i := 0
	for k, p := range ps {
		if p == m.focus {
			i = k
		}
	}
	if wrap {
		i = (i + d + len(ps)) % len(ps)
	} else {
		i = min(max(i+d, 0), len(ps)-1)
	}
	m.focus = ps[i]
	if m.focus != diffPane {
		m.fullscreen = false
	}
}

// clickHistoryList selects the commit or file under a click, reporting
// whether the click was anywhere outside the diff.
func (m *Model) clickHistoryList(x, y int) bool {
	if m.fullscreen {
		return false
	}
	lw := m.leftWidth()
	dx, dy, _ := m.diffRect()
	switch {
	case m.branchView && x < lw:
		if i := m.commitFileOffset + y - 2; y > 1 && i < len(m.commitFiles) { // below the files' title
			m.focus = filesPane
			m.selectCommitFile(i)
		}
	case x < lw:
		if i := m.commitOffset + (y-1)/commitLines; i < len(m.commits) {
			m.focus = commitsPane
			m.selectCommit(i)
		}
	case m.onCommitSha(x, y):
		m.copyCommitHash()
	case x < dx-1 && y > dy:
		if i := m.commitFileOffset + y - dy - 1; i < len(m.commitFiles) {
			m.focus = filesPane
			m.selectCommitFile(i)
		}
	case x < dx || y < dy:
	default:
		return false
	}
	return true
}

func (m *Model) viewHistory() []string {
	bh := m.bodyHeight()
	if m.fullscreen {
		return m.viewDiff(m.width, bh)
	}
	lw, rw := m.leftWidth(), m.historyRightWidth()
	right := m.commitDetail(rw)
	below := max(bh-len(right), 0)
	sep := sepStyle.Render("│")
	var left []string
	if m.branchView {
		left = m.viewCommitFiles(lw, bh)
		right = append(right, m.viewDiff(rw, below)...)
	} else {
		left = m.viewCommits(lw, bh)
		fw := m.commitFilesWidth()
		files, d := m.viewCommitFiles(fw, below), m.viewDiff(rw-fw-1, below)
		for i := range below {
			right = append(right, files[i]+sep+d[i])
		}
	}
	lines := make([]string, bh)
	for i := range lines {
		lines[i] = left[i] + sep + right[i]
	}
	return lines
}

func (m *Model) viewCommits(w, h int) []string {
	var lines []string
	if len(m.commits) == 0 {
		lines = append(lines, fit(dimStyle.Render(" No commits yet"), w, base))
	}
	now := time.Now()
	end := min(m.commitOffset+m.commitRows(), len(m.commits))
	for i := m.commitOffset; i < end; i++ {
		c := m.commits[i]
		rowSt, marker := base, " "
		switch {
		case i == m.commitSel && m.focus == commitsPane:
			rowSt, marker = base.Background(selBg), "▌"
		case i == m.commitSel:
			rowSt = base.Background(selDimBg)
		case i%2 == 1: // striped, so each commit's two lines read as one
			rowSt = base.Background(stripeBg)
		}
		subjectSt, infoSt := rowSt.Bold(true), rowSt.Foreground(muted)
		if m.branchBase != nil && !m.branchBase.Commits[c.Hash] { // dimmed so the branch's own stand out
			subjectSt, infoSt = rowSt.Foreground(muted), rowSt.Foreground(faint)
		}
		mk := rowSt.Foreground(accent).Render(marker)
		info := infoSt.Render(cleanText(c.Author) + " · " + ago(c.Time, now))
		if m.unpushed[c.Hash] {
			info = rowSt.Foreground(accent).Render("↑ ") + info
		}
		lines = append(lines,
			fit(mk+rowSt.Render(" ")+subjectSt.Render(cleanText(c.Subject)), w, rowSt),
			fit(mk+rowSt.Render(" ")+info, w, rowSt))
	}
	return fill(lines, w, h)
}

// commitDetail is the selected commit's subject, description and details,
// shown above its files.
func (m *Model) commitDetail(w int) []string {
	if m.branchView {
		return m.branchDetail(w)
	}
	c := m.currentCommit()
	if c == nil {
		return nil
	}
	lines := []string{fit(base.Bold(true).Render(" "+cleanText(c.Subject)), w, base)}
	var desc []string
	if c.Body != "" {
		for _, l := range strings.Split(c.Body, "\n") {
			desc = append(desc, strings.Split(ansi.Wrap(cleanText(l), max(w-2, 10), ""), "\n")...)
		}
	}
	if limit := min(maxDescLines, max(m.bodyHeight()-8, 0)); len(desc) > limit {
		desc = desc[:limit]
		if limit > 0 {
			desc[limit-1] = ansi.Truncate(desc[limit-1], max(w-3, 1), "") + "…"
		}
	}
	for _, l := range desc {
		lines = append(lines, fit(base.Render(" "+l), w, base))
	}

	meta := dimStyle.Render(shaPrefix(c)) + base.Foreground(expFg).Render(c.Short) +
		dimStyle.Render(" · "+c.Time.Format("2 Jan 2006 15:04"))
	if c.Merge() {
		meta += dimStyle.Render(" · merge, compared with its first parent")
	}
	if m.unpushed[c.Hash] {
		meta += dimStyle.Render(" · ") + base.Foreground(accent).Render("↑ not pushed")
	}
	return append(lines, m.withStat(meta, w), sepStyle.Render(strings.Repeat("─", max(w, 0))))
}

// branchDetail is what the branch diff is of, shown above it.
func (m *Model) branchDetail(w int) []string {
	n := len(m.branchBase.Commits)
	title := base.Bold(true).Render(fmt.Sprintf(" %d commit%s on ", n, plural(n))) +
		base.Bold(true).Foreground(expFg).Render(m.branch) + base.Bold(true).Render(" combined")
	meta := dimStyle.Render(" Compared with where it forked from ") + base.Foreground(expFg).Render(m.branchBase.Name)
	return []string{fit(title, w, base), m.withStat(meta, w), sepStyle.Render(strings.Repeat("─", max(w, 0)))}
}

// withStat right-aligns the shown commit's added and removed line counts
// after a details line.
func (m *Model) withStat(meta string, w int) string {
	stat := base.Foreground(green).Render(fmt.Sprintf("+%d", m.commitAdds)) +
		base.Foreground(red).Render(fmt.Sprintf(" -%d ", m.commitDels))
	if gap := w - ansi.StringWidth(meta) - ansi.StringWidth(stat); gap > 0 {
		meta += base.Render(strings.Repeat(" ", gap)) + stat
	}
	return fit(meta, w, base)
}

// shaPrefix is what comes before the short SHA on the commit's details line.
func shaPrefix(c *git.Commit) string { return " " + cleanText(c.Author) + " · " }

// onCommitSha reports whether (x, y) is over the short SHA in the commit's
// details.
func (m *Model) onCommitSha(x, y int) bool {
	c := m.currentCommit()
	if c == nil || m.fullscreen || m.branchView {
		return false
	}
	_, dy, _ := m.diffRect()
	from := m.leftWidth() + 1 + ansi.StringWidth(shaPrefix(c))
	return y == dy-2 && x >= from && x < from+ansi.StringWidth(c.Short)
}

func (m *Model) viewCommitFiles(w, h int) []string {
	if h <= 0 {
		return nil
	}
	n := len(m.commitFiles)
	lines := []string{fit(bar.Render(fmt.Sprintf(" %d changed file%s", n, plural(n))), w, bar)}
	end := min(m.commitFileOffset+h-1, n)
	for i := m.commitFileOffset; i < end; i++ {
		f := m.commitFiles[i]
		rowSt, marker := base, " "
		if i == m.commitFileSel {
			rowSt = base.Background(selDimBg)
			if m.focus == filesPane {
				rowSt, marker = base.Background(selBg), "▌"
			}
		}
		line := rowSt.Foreground(accent).Render(marker) + rowSt.Render(" ") +
			rowSt.Foreground(statusColors[f.Status]).Bold(true).Render(string(f.Status)) +
			rowSt.Render(" "+shortenPath(f.Path, w-5))
		lines = append(lines, fit(line, w, rowSt))
	}
	return fill(lines, w, h)
}

// commitFileTitle is the diff title in History.
func (m *Model) commitFileTitle(w int) string {
	f := m.currentCommitFile()
	if f == nil {
		return fit("", w, bar)
	}
	t := ""
	if m.fullscreen { // the lists are hidden, so show where we are
		t = bar.Foreground(muted).Render(fmt.Sprintf(" %d/%d", m.commitFileSel+1, len(m.commitFiles)))
		if m.branchView {
			t += bar.Foreground(expFg).Render(" since " + m.branchBase.Name)
		} else if c := m.currentCommit(); c != nil {
			t += bar.Foreground(expFg).Render(" " + c.Short)
		}
	}
	t += bar.Bold(true).Render(" " + f.Path)
	if f.OrigPath != "" {
		t += bar.Foreground(muted).Render(" ← " + f.OrigPath)
	}
	return fit(t+m.diffCounts(), w, bar)
}

// ago describes how long before now t was, roughly.
func ago(t, now time.Time) string {
	d := now.Sub(t)
	unit := func(n int, name string) string {
		return fmt.Sprintf("%d %s%s ago", n, name, plural(n))
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return unit(int(d/time.Minute), "minute")
	case d < 24*time.Hour:
		return unit(int(d/time.Hour), "hour")
	case d < 30*24*time.Hour:
		return unit(int(d/(24*time.Hour)), "day")
	case d < 365*24*time.Hour:
		return unit(int(d/(30*24*time.Hour)), "month")
	}
	return unit(int(d/(365*24*time.Hour)), "year")
}
