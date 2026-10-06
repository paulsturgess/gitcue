package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/paulsturgess/gitcue/internal/diff"
)

// commitAll stages a.txt and commits it through the commit form.
func commitAll(m *Model, title, body string) {
	key(m, "s")
	key(m, "c")
	m.title.SetValue(title)
	m.body.SetValue(body)
	m.doCommit()
}

func TestCommitOpensHistory(t *testing.T) {
	m, dir := setup(t)
	commitAll(m, "Second", "A description\nover two lines.")
	if m.tab != historyTab || m.focus != commitsPane || m.commitSel != 0 || len(m.commits) != 2 {
		t.Fatalf("committing should show the new commit in History (tab %v, sel %d, %d commits)", m.tab, m.commitSel, len(m.commits))
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"Second", "A description", "over two lines.", "1 changed file", "a.txt", "+2 -2"} {
		if !strings.Contains(view, want) {
			t.Errorf("History should show %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "not pushed") {
		t.Error("a repository without remotes has nothing to push")
	}
	if !m.rows[rowOf(t, m, diff.Added, "CHANGED")].staged {
		t.Fatal("committed lines are shown in full colour")
	}

	key(m, " ")
	if !m.msgErr || cached(t, dir) != "" {
		t.Fatal("space in History should explain it's read-only and stage nothing")
	}
	dx, dy, _ := m.diffRect()
	click(m, dx+1, dy+1+rowOf(t, m, diff.Added, "CHANGED")-m.offset)
	if m.dragging || cached(t, dir) != "" {
		t.Fatal("clicking a line number in History shouldn't stage it")
	}
}

func TestCopyCommitHash(t *testing.T) {
	m, _ := setup(t)
	key(m, "y")
	if !m.msgErr || copied != "" {
		t.Fatal("y in Changes should explain it's for History and copy nothing")
	}
	commitAll(m, "Second", "")
	key(m, "f")
	key(m, "y")
	if want := m.commits[0].Hash; copied != want || len(want) != 40 {
		t.Fatalf("y should copy the selected commit's full SHA %q, copied %q", want, copied)
	}

	key(m, "f")
	m.selectCommit(1)
	c := m.commits[1]
	_, dy, _ := m.diffRect()
	x := m.leftWidth() + 1 + ansi.StringWidth(shaPrefix(&c))
	click(m, x-1, dy-2)
	if copied == c.Hash {
		t.Fatal("clicking just before the SHA shouldn't copy it")
	}
	click(m, x, dy-2)
	if copied != c.Hash {
		t.Fatalf("clicking the short SHA should copy %q, copied %q", c.Hash, copied)
	}
	if !strings.Contains(ansi.Strip(m.View()), c.Short) {
		t.Fatal("the details should show the short SHA")
	}
}

func TestHistoryNavigation(t *testing.T) {
	m, _ := setup(t)
	commitAll(m, "Second", "")

	key(m, "j")
	if m.commitSel != 1 || m.commits[1].Subject != "init" || !m.fd.NewFile {
		t.Fatal("down should select the first commit, a new a.txt")
	}
	for _, want := range []pane{filesPane, diffPane, diffPane} {
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.focus != want {
			t.Fatalf("enter should move right to %v, focus is %v", want, m.focus)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.focus != commitsPane {
		t.Fatal("tab from the diff should wrap round to the commits")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.focus != filesPane {
		t.Fatal("esc from the diff should go back to the files")
	}

	// Each tab keeps its own diff.
	key(m, "1")
	if m.tab != changesTab || m.focus != filesPane || m.rows[0].text != "No changes. Working tree clean." {
		t.Fatal("1 should show Changes")
	}
	key(m, "4")
	if m.tab != historyTab || m.commitSel != 1 || !m.fd.NewFile {
		t.Fatal("4 should return to History with the same commit selected")
	}

	// Mouse: the first commit is at the top of the list.
	click(m, 3, headerLines+1) // below the list's title
	if m.commitSel != 0 || m.focus != commitsPane {
		t.Fatalf("clicking the first commit should select it, selected %d", m.commitSel)
	}
	click(m, 3, headerLines+1+commitLines+1)
	if m.commitSel != 1 {
		t.Fatalf("clicking the second commit's author line should select it, selected %d", m.commitSel)
	}
	click(m, 2, 0)
	if m.tab != changesTab {
		t.Fatal("clicking the Changes tab should show it")
	}
	click(m, tabX(m, historyHeader), 0)
	if m.currentTab() != historyHeader {
		t.Fatal("clicking the History tab should show it")
	}
	click(m, tabX(m, branchHeader), 0)
	if m.currentTab() != branchHeader {
		t.Fatal("clicking the Branch tab should show it, even with nothing to show")
	}
}

// tabX is the x of a header tab's label.
func tabX(m *Model, want headerTab) int {
	for x := range m.width {
		if t, ok := m.tabAt(x); ok && t == want {
			return x
		}
	}
	return -1
}

func TestHistoryDragCopies(t *testing.T) {
	m, _ := setup(t)
	commitAll(m, "Second", "")
	_, dy, _ := m.diffRect()
	y := dy + 1 + rowOf(t, m, diff.Added, "CHANGED") - m.offset
	dragTo(m, m.diffTextX(), y, m.diffTextX()+3, y)
	if copied != "CHAN" {
		t.Fatalf("copied %q", copied)
	}
}

func TestHistoryShowsUnpushed(t *testing.T) {
	m, dir := setup(t)
	remote := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "--bare", remote}, {"-C", dir, "remote", "add", "origin", remote}, {"-C", dir, "push", "-q", "-u", "origin", "main"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	commitAll(m, "Second", "")
	if !m.unpushed[m.commits[0].Hash] || m.unpushed[m.commits[1].Hash] {
		t.Fatalf("only the new commit is unpushed: %v", m.unpushed)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "↑1 not pushed") || !strings.Contains(view, "↑ Test") {
		t.Fatalf("History should mark the unpushed commit:\n%s", view)
	}

	if out, err := exec.Command("git", "-C", dir, "push", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	m.Update(tea.FocusMsg{})
	if len(m.unpushed) != 0 {
		t.Fatal("pushing elsewhere should clear the mark on refresh")
	}
}

func TestAgo(t *testing.T) {
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{10 * time.Second, "just now"},
		{time.Minute, "1 minute ago"},
		{2 * time.Hour, "2 hours ago"},
		{3 * 24 * time.Hour, "3 days ago"},
		{65 * 24 * time.Hour, "2 months ago"},
		{800 * 24 * time.Hour, "2 years ago"},
	} {
		if got := ago(now.Add(-c.d), now); got != c.want {
			t.Errorf("ago(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// commitFile commits content as name, outside gitcue.
func commitFile(t *testing.T, dir, name, content, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", name)
	gitIn(t, dir, "commit", "-qm", msg)
}

func TestHistoryMarksBranchCommits(t *testing.T) {
	m, dir := setup(t)
	commitAll(m, "Second", "")
	if m.branchBase != nil {
		t.Fatal("main has no branch commits of its own")
	}

	gitIn(t, dir, "switch", "-qc", "feature")
	commitFile(t, dir, "b.txt", "b\n", "Feature")
	m.Update(tea.FocusMsg{})
	if m.branchBase == nil || m.branchBase.Name != "main" || len(m.branchBase.Commits) != 1 ||
		!m.branchBase.Commits[m.commits[0].Hash] {
		t.Fatalf("only the newest commit is on the branch: %+v", m.branchBase)
	}
}

func TestBranchDiff(t *testing.T) {
	m, dir := setup(t)
	commitAll(m, "Second", "")
	key(m, "3")
	if view := ansi.Strip(m.View()); m.combined != branchCombined || !strings.Contains(view, "No branch diff to view") ||
		!strings.Contains(view, "default branch") {
		t.Fatalf("main has no branch diff, and the Branch tab should say why:\n%s", view)
	}

	// Two commits on the branch change the same line.
	gitIn(t, dir, "switch", "-qc", "feature")
	commitFile(t, dir, "b.txt", "one\n", "First")
	commitFile(t, dir, "b.txt", "two\n", "Second edit")
	commitFile(t, dir, "c.txt", "c\n", "Third")
	key(m, "1")
	key(m, "3")
	if m.tab != historyTab || !m.combining() || m.focus != filesPane {
		t.Fatalf("3 should show the branch diff in History (tab %v, focus %v)", m.tab, m.focus)
	}
	if len(m.commitFiles) != 2 || m.commitFiles[0].Path != "b.txt" || !m.fd.NewFile {
		t.Fatalf("the branch adds b.txt and c.txt: %+v", m.commitFiles)
	}
	if rowOf(t, m, diff.Added, "two"); len(m.fd.Hunks) != 1 || len(m.fd.Hunks[0].Lines) != 1 {
		t.Fatal("b.txt should be added as it ends up, not edited twice")
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"3 branch commits · 2 files", "forked from main", "c.txt"} {
		if !strings.Contains(view, want) {
			t.Errorf("the branch diff should show %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Second edit") {
		t.Error("the commit list should give way to the branch's files")
	}

	click(m, 3, headerLines+2) // the second file, below the files' title
	if m.commitFileSel != 1 || m.diffPath != "c.txt" {
		t.Fatalf("clicking c.txt should show it, showing %q", m.diffPath)
	}
	key(m, "y")
	if !m.msgErr || copied != "" {
		t.Fatal("y shouldn't copy a SHA from the branch diff")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.combined != branchCombined || m.focus != filesPane {
		t.Fatal("esc shouldn't leave the Branch tab")
	}
	key(m, "4")
	if m.combining() || m.focus != commitsPane || m.currentCommit().Subject != "Second" || m.commitFiles[0].Path != "a.txt" {
		t.Fatal("4 should go back to the selected commit, still Second")
	}

	// Leaving the branch for main leaves the Branch tab with nothing to show.
	key(m, "3")
	gitIn(t, dir, "switch", "-q", "main")
	m.Update(tea.FocusMsg{})
	if m.combined != branchCombined || len(m.commitFiles) != 0 || !strings.Contains(ansi.Strip(m.View()), "default branch") {
		t.Fatal("switching to main should say there's no branch diff")
	}
}

func TestBranchDiffTab(t *testing.T) {
	m, dir := setup(t)
	commitAll(m, "Second", "")
	gitIn(t, dir, "switch", "-qc", "feature")
	commitFile(t, dir, "b.txt", "b\n", "Feature")
	gitIn(t, dir, "rm", "-q", "b.txt")
	m.Update(tea.FocusMsg{})
	key(m, "3")
	header := ansi.Strip(m.viewHeader())
	for _, want := range []string{"Changes", "Unpushed", "Branch", "History"} {
		if !strings.Contains(header, want) {
			t.Errorf("the header should show %q: %q", want, header)
		}
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Uncommitted changes not included") {
		t.Errorf("the staged removal of b.txt isn't in the branch diff, so it should say so:\n%s", view)
	}

	if !strings.Contains(ansi.Strip(m.viewKeys()), "w include uncommitted") {
		t.Errorf("w should be offered while there are uncommitted changes: %q", ansi.Strip(m.viewKeys()))
	}
	key(m, "w")
	if len(m.commitFiles) != 0 || !strings.Contains(ansi.Strip(m.View()), "Including uncommitted changes") {
		t.Fatalf("with the removal included, the branch adds nothing: %+v", m.commitFiles)
	}
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "c.txt")
	gitIn(t, dir, "commit", "-qm", "Another", "--", "c.txt") // leaving b.txt's removal staged
	m.Update(tea.FocusMsg{})
	if len(m.commitFiles) != 1 || m.commitFiles[0].Path != "c.txt" {
		t.Fatalf("a refresh should keep including uncommitted changes: %+v", m.commitFiles)
	}
	key(m, "w")
	if len(m.commitFiles) != 2 || m.commitFiles[0].Path != "b.txt" {
		t.Fatalf("w again should leave the removal out: %+v", m.commitFiles)
	}

	click(m, tabX(m, historyHeader), 0)
	if m.tab != historyTab || m.combining() {
		t.Fatal("clicking the History tab should go back to the commits")
	}
}

func TestUnavailableTabsDimmed(t *testing.T) {
	m, dir := setup(t)
	commitAll(m, "Second", "")
	key(m, "1")
	if m.tabAvailable(branchHeader) || m.tabAvailable(unpushedHeader) {
		t.Fatal("main has no branch diff, and nothing to push")
	}
	if !strings.Contains(m.viewHeader(), m.tabStyle(branchHeader).Render("Branch")) {
		t.Fatal("the Branch tab should be dimmed")
	}
	gitIn(t, dir, "switch", "-qc", "feature")
	commitFile(t, dir, "b.txt", "b\n", "Feature")
	m.Update(tea.FocusMsg{})
	if !m.tabAvailable(branchHeader) {
		t.Fatal("Changes should notice the branch diff on a refresh")
	}
}

func TestUnpushedDiff(t *testing.T) {
	m, dir := setup(t)
	commitAll(m, "Second", "")
	key(m, "2")
	if !strings.Contains(ansi.Strip(m.View()), "No unpushed changes to view") {
		t.Fatal("with no remote there's no unpushed diff")
	}
	remote := t.TempDir()
	gitIn(t, remote, "init", "-q", "--bare")
	gitIn(t, dir, "remote", "add", "origin", remote)
	gitIn(t, dir, "push", "-q", "-u", "origin", "main")
	gitIn(t, dir, "switch", "-qc", "feature")
	commitFile(t, dir, "b.txt", "b\n", "Pushed")
	gitIn(t, dir, "push", "-q", "-u", "origin", "feature")
	commitFile(t, dir, "c.txt", "c\n", "Not pushed")
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})

	key(m, "2")
	if m.combined != unpushedCombined || m.focus != filesPane || len(m.commitFiles) != 1 || m.commitFiles[0].Path != "c.txt" {
		t.Fatalf("u should show only the unpushed c.txt: %+v", m.commitFiles)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"1 unpushed commit · 1 file", "Compared with origin/feature, leaving out changes from main"} {
		if !strings.Contains(view, want) {
			t.Errorf("the unpushed diff should show %q:\n%s", want, view)
		}
	}

	key(m, "3")
	if m.combined != branchCombined || len(m.commitFiles) != 2 {
		t.Fatalf("3 should switch to the whole branch: %+v", m.commitFiles)
	}

	key(m, "2")
	gitIn(t, dir, "push", "-q")
	m.Update(tea.FocusMsg{})
	if m.combined != unpushedCombined || len(m.unpushed) != 0 || len(m.commitFiles) != 0 {
		t.Fatal("pushing elsewhere should leave nothing to show")
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "No unpushed changes to view") {
		t.Fatalf("the Unpushed tab should say there's nothing to push:\n%s", view)
	}
}

func TestSelectedCommitStaysMarked(t *testing.T) {
	m, _ := setup(t)
	commitAll(m, "Second", "")
	key(m, "enter") // into the commit's files
	if m.focus != filesPane {
		t.Fatalf("focus should be on the files, is %v", m.focus)
	}
	_, idle := listRow(true, false)
	if !strings.Contains(m.viewCommits(m.leftWidth(), m.bodyHeight())[1], idle) {
		t.Error("the selected commit should keep its marker while its files have focus")
	}
}
