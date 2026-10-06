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

func (m *Model) showTab(t headerTab) {
	switch t {
	case changesHeader:
		m.showChanges()
	case unpushedHeader:
		m.showCombined(unpushedCombined)
	case branchHeader:
		m.showCombined(branchCombined)
	default:
		m.showCommits()
	}
}

// currentTab is the header tab showing.
func (m *Model) currentTab() headerTab {
	switch {
	case m.tab == changesTab:
		return changesHeader
	case m.combined == unpushedCombined:
		return unpushedHeader
	case m.combined == branchCombined:
		return branchHeader
	}
	return historyHeader
}

// showCommits shows History's commits, one at a time.
func (m *Model) showCommits() {
	if m.tab == historyTab && !m.combining() {
		return
	}
	m.showHistory()
	m.combined, m.focus, m.fullscreen = noCombined, commitsPane, false
	m.refreshUncommitted()
	m.loadCommit()
}

func (m *Model) showChanges() {
	if m.tab == changesTab {
		return
	}
	m.leaveTab()
	m.combined = noCombined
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
	if m.combined == unpushedCombined {
		m.refreshOutgoing()
	}
	m.refreshUncommitted()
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

// refreshOutgoing re-reads what a push would add.
func (m *Model) refreshOutgoing() {
	o, err := m.repo.Outgoing()
	m.outgoing, m.noOutgoing = o, ""
	var none *git.UnavailableError
	switch {
	case errors.As(err, &none):
		m.noOutgoing = none.Reason
	case err != nil:
		m.setErr(err)
		m.noOutgoing = err.Error()
	}
}

func (m *Model) combining() bool { return m.combined != noCombined }

// shownCommit is what History's files and diff are of: the selected commit,
// or the commits combined.
func (m *Model) shownCommit() *git.Commit {
	if !m.combining() {
		return m.currentCommit()
	}
	return m.combinedCommit()
}

// combinedCommit is the combined diff being shown, as one commit, or nil
// when what it combined is gone.
func (m *Model) combinedCommit() *git.Commit {
	switch {
	case m.combined == branchCombined && m.branchBase != nil && m.uncommittedTree != "":
		c := m.branchBase.Combined
		c.Hash = m.uncommittedTree
		return &c
	case m.combined == branchCombined && m.branchBase != nil:
		return &m.branchBase.Combined
	case m.combined == unpushedCombined && m.outgoing != nil:
		return &m.outgoing.Combined
	}
	return nil
}

// commitKey identifies what a commit's diff is between.
func commitKey(c *git.Commit) string {
	if c == nil {
		return ""
	}
	return c.Hash + " " + strings.Join(c.Parents, " ")
}

// showCombined shows the commits v picks out as one diff, working them out
// afresh, or why there's nothing to show.
func (m *Model) showCombined(v combinedView) {
	switching := m.tab != historyTab || m.combined != v
	m.combined = v
	if m.tab == historyTab {
		m.refreshHistory()
	} else {
		m.showHistory()
	}
	if switching {
		m.focus, m.fullscreen = filesPane, false
		m.loadCommit()
	}
}

// combinedUnavailable is why there's no combined diff to show, if there isn't.
func (m *Model) combinedUnavailable() string {
	switch {
	case m.combined == branchCombined && m.branchBase == nil:
		return m.noBranchBase
	case m.combined == unpushedCombined && m.outgoing == nil:
		return m.noOutgoing
	}
	return ""
}

// tabAvailable reports whether t has anything to show, so the header can dim
// it when it hasn't.
func (m *Model) tabAvailable(t headerTab) bool {
	switch t {
	case unpushedHeader:
		return len(m.unpushed) > 0
	case branchHeader:
		return m.branchBase != nil
	}
	return true
}

func (m *Model) refreshUncommitted() {
	m.uncommittedTree = ""
	if !m.combining() {
		return
	}
	files, err := m.repo.Status()
	m.uncommitted = err == nil && len(files) > 0
	if !m.uncommitted || !m.withUncommitted || m.combined != branchCombined {
		return
	}
	if m.uncommittedTree, err = m.repo.WorkingTree(); err != nil {
		m.setErr(err)
	}
}

// toggleUncommitted includes uncommitted changes in the branch diff, or
// leaves them out again. The unpushed diff never has them: a push doesn't.
func (m *Model) toggleUncommitted() {
	if m.combined != branchCombined {
		m.setErrText("w shows uncommitted changes in the branch diff: press 3 for it.")
		return
	}
	m.withUncommitted = !m.withUncommitted
	m.refreshUncommitted()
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
	if m.combining() {
		m.setErrText("This diff combines several commits: press 4 for History to copy a commit's SHA.")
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
	case c == nil && m.combining(): // the details above say why
		info("")
		return
	case c == nil:
		info("No commits yet.")
		return
	case f == nil && m.combining():
		info("These commits cancel each other out: no files changed.")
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
func (m *Model) commitRows() int { return max((m.bodyHeight()-1)/commitLines, 1) } // below the title

// commitFileRows is how many files fit in the commit's file list.
func (m *Model) commitFileRows() int {
	if m.combining() { // the files take the commits' place, under their title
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
	if m.tab == historyTab && !m.combining() {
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
	row := y - headerLines - 1 // below the list's title
	switch {
	case m.combining() && x < lw:
		if i := m.commitFileOffset + row; row >= 0 && i < len(m.commitFiles) {
			m.focus = filesPane
			m.selectCommitFile(i)
		}
	case x < lw:
		if i := m.commitOffset + row/commitLines; row >= 0 && i < len(m.commits) {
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
	if m.combining() {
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
	title := bar.Render(" Commits")
	if n := len(m.unpushed); n > 0 {
		title += bar.Foreground(muted).Render(" · ") + bar.Foreground(accent).Render(fmt.Sprintf("↑%d not pushed", n))
	}
	lines := []string{fit(title, w, bar)}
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
	if m.combining() {
		return m.combinedDetail(w)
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

// combinedDetail is what the combined diff is compared with, shown above it.
// How many commits it combines is in the files' title.
func (m *Model) combinedDetail(w int) []string {
	name := base.Foreground(expFg).Render
	var meta string
	switch {
	case m.combined == branchCombined && m.branchBase != nil:
		meta = dimStyle.Render(" Compared with where it forked from ") + name(m.branchBase.Name)
	case m.combined == unpushedCombined && m.outgoing != nil:
		o := m.outgoing
		switch {
		case o.Upstream == "":
			meta = dimStyle.Render(" Never pushed: compared with where it forked from ") + name(o.Base)
		case o.Base == "":
			meta = dimStyle.Render(" Compared with ") + name(o.Upstream)
		default:
			meta = dimStyle.Render(" Compared with ") + name(o.Upstream) +
				dimStyle.Render(", leaving out changes from ") + name(o.Base)
		}
	default:
		return []string{fit(dimStyle.Render(" "+m.combinedUnavailable()), w, base), sepStyle.Render(strings.Repeat("─", max(w, 0)))}
	}
	lines := []string{m.withStat(meta, w)}
	switch {
	case m.uncommittedTree != "":
		lines = append(lines, fit(base.Foreground(yellow).Render(" Including uncommitted changes"), w, base))
	case m.uncommitted && m.combined == branchCombined: // a push never includes them
		lines = append(lines, fit(base.Foreground(yellow).Render(" Uncommitted changes not included"), w, base))
	}
	return append(lines, sepStyle.Render(strings.Repeat("─", max(w, 0))))
}

// commitFilesTitle is the first row of the shown commit's files: how many,
// and for a combined diff, how many commits it combines.
func (m *Model) commitFilesTitle() string {
	n := len(m.commitFiles)
	files := fmt.Sprintf("%d file%s", n, plural(n))
	switch {
	case m.combined == branchCombined && m.branchBase != nil:
		return commitCount(len(m.branchBase.Commits), "branch") + " · " + files
	case m.combined == unpushedCombined && m.outgoing != nil:
		return commitCount(len(m.unpushed), "unpushed") + " · " + files
	case m.combined == branchCombined:
		return "No branch diff to view"
	case m.combined == unpushedCombined:
		return "No unpushed changes to view"
	}
	return fmt.Sprintf("%d changed file%s", n, plural(n))
}

func commitCount(n int, kind string) string { return fmt.Sprintf("%d %s commit%s", n, kind, plural(n)) }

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
	if c == nil || m.fullscreen || m.combining() {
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
	lines := []string{listTitle(m.commitFilesTitle(), w)}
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
		switch c := m.currentCommit(); {
		case m.combined == branchCombined:
			t += bar.Foreground(expFg).Render(" branch")
		case m.combined == unpushedCombined:
			t += bar.Foreground(expFg).Render(" unpushed")
		case c != nil:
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
