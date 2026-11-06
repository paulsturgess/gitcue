package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/paulsturgess/gitcue/internal/diff"
	"github.com/paulsturgess/gitcue/internal/git"
)

// setup makes a repo with an 80-line a.txt, then edits it in three places:
// "EXTRA" inserted after line 10, line 40 replaced by "CHANGED", and line 60
// deleted. Each edit is far enough from the others to be its own change.
func setup(t *testing.T) (*Model, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "Test")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "test@example.com")
	}
	dir := t.TempDir()
	var lines []string
	for i := 1; i <= 80; i++ {
		lines = append(lines, "line "+strings.Repeat("x", i%7)+" "+string(rune('a'+i%26)))
	}
	write := func(ls []string) {
		os.WriteFile(filepath.Join(dir, "a.txt"), []byte(strings.Join(ls, "\n")+"\n"), 0o644)
	}
	write(lines)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	var edited []string
	for i, l := range lines {
		switch i + 1 {
		case 40:
			edited = append(edited, "CHANGED")
		case 60:
			// deleted
		default:
			edited = append(edited, l)
		}
		if i+1 == 10 {
			edited = append(edited, "EXTRA")
		}
	}
	write(edited)

	repo, err := git.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	prevCopy := copyToClipboard
	copyToClipboard = func(s string) { copied = s }
	t.Cleanup(func() { copyToClipboard, copied = prevCopy, "" })
	m := New(repo)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 60})
	return m, dir
}

// copied is what the last copy put on the clipboard.
var copied string

func click(m *Model, x, y int) {
	drag(m, x, y, y)
}

// drag presses at (x, fromY), moves to toY, and releases there.
func drag(m *Model, x, fromY, toY int) {
	m.Update(tea.MouseMsg{X: x, Y: fromY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	step := 1
	if toY < fromY {
		step = -1
	}
	for y := fromY; y != toY; y += step {
		m.Update(tea.MouseMsg{X: x, Y: y + step, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	}
	m.Update(tea.MouseMsg{X: x, Y: toY, Button: tea.MouseButtonNone, Action: tea.MouseActionRelease})
}

func key(m *Model, s string) {
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func cached(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "diff", "--cached").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// rowOf returns the diff row index of the +/- line whose text starts with text.
func rowOf(t *testing.T, m *Model, kind diff.Kind, text string) int {
	t.Helper()
	for i, r := range m.rows {
		if r.kind == codeRow && r.line.Kind == kind && strings.HasPrefix(r.line.Text, text) {
			return i
		}
	}
	t.Fatalf("no %v row %q", kind, text)
	return -1
}

func TestClickExpander(t *testing.T) {
	m, _ := setup(t)
	if m.rows[0].kind != expanderRow || m.rows[0].hidden != 7 {
		t.Fatalf("expected a 7-line expander above the first change, got %+v", m.rows[0])
	}
	// Row 0 of the diff sits below the header (y=0) and the diff title (y=1).
	click(m, m.leftWidth()+20, headerLines+1)
	if m.focus != diffPane || m.rows[0].kind == expanderRow {
		t.Fatalf("click should reveal the 7 hidden lines, row 0 is %+v", m.rows[0])
	}
	if r := m.rows[0]; r.line.New != 1 || r.line.Old != 1 {
		t.Fatalf("first revealed line numbered %d/%d, want 1/1", r.line.Old, r.line.New)
	}
}

// Staging the first change shifts line numbers between the index and the
// working tree; toggling later lines must still find the right ones.
func TestToggleLinesAcrossShiftedNumbers(t *testing.T) {
	m, dir := setup(t)
	m.focus = diffPane
	m.toggleLine(rowOf(t, m, diff.Added, "EXTRA"))
	m.toggleLine(rowOf(t, m, diff.Removed, "line "+strings.Repeat("x", 60%7)+" "+string(rune('a'+60%26))))
	m.toggleLine(rowOf(t, m, diff.Added, "CHANGED"))
	s := cached(t, dir)
	if !strings.Contains(s, "+EXTRA") || !strings.Contains(s, "+CHANGED") || strings.Count(s, "\n-line") != 1 {
		t.Fatalf("expected EXTRA, CHANGED and the line-60 deletion staged, and the line-40 removal not:\n%s", s)
	}

	// Now unstage just CHANGED (its index line number is shifted by EXTRA).
	m.toggleLine(rowOf(t, m, diff.Added, "CHANGED"))
	s = cached(t, dir)
	if strings.Contains(s, "CHANGED") || !strings.Contains(s, "+EXTRA") || strings.Count(s, "\n-line") != 1 {
		t.Fatalf("unstaging CHANGED touched other lines:\n%s", s)
	}
	if m.rows[rowOf(t, m, diff.Added, "CHANGED")].staged {
		t.Fatal("CHANGED should be marked unstaged")
	}
}

func TestClickLineNumberToggles(t *testing.T) {
	m, dir := setup(t)
	i := rowOf(t, m, diff.Added, "CHANGED")
	m.offset = 0
	click(m, m.leftWidth()+3, headerLines+1+i)
	if s := cached(t, dir); !strings.Contains(s, "+CHANGED") || strings.Contains(s, "\n-line") {
		t.Fatalf("clicking the line number should stage just that line:\n%s", s)
	}
	click(m, m.leftWidth()+3, headerLines+1+i)
	if s := cached(t, dir); s != "" {
		t.Fatalf("clicking again should unstage it:\n%s", s)
	}
}

func TestToggleFile(t *testing.T) {
	m, dir := setup(t)
	key(m, "s") // file list has focus
	if m.current().State() != git.FullyStaged {
		t.Fatal("s in the file list should stage the whole file")
	}
	key(m, "s")
	if s := cached(t, dir); s != "" {
		t.Fatalf("s again should unstage it:\n%s", s)
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if m.current().State() != git.FullyStaged {
		t.Fatal("space should stage the file like s")
	}
}

func TestToggleAll(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644)
	m.refresh()
	key(m, "enter") // works from the diff too
	m.cursor = rowOf(t, m, diff.Added, "CHANGED")
	key(m, "s") // a partly staged file still counts as not staged
	key(m, "a")
	if n := m.notFullyStagedCount(); n != 0 || len(m.files) != 2 {
		t.Fatalf("a should stage every file, %d of %d left", n, len(m.files))
	}
	key(m, "a")
	if s := cached(t, dir); s != "" {
		t.Fatalf("a again should unstage everything:\n%s", s)
	}
}

func TestToggleAllWithStagedDeletion(t *testing.T) {
	m, dir := setup(t)
	commitFile(t, dir, "b.txt", "b\n", "add b")
	gitIn(t, dir, "rm", "-q", "b.txt")
	m.refresh()
	key(m, "a")
	if m.msgErr || m.notFullyStagedCount() != 0 {
		t.Fatalf("a should stage the rest alongside the staged deletion: %q", m.msg)
	}
}

func TestFullscreen(t *testing.T) {
	m, _ := setup(t)
	key(m, "f")
	if !m.fullscreen || m.leftWidth() != 0 {
		t.Fatal("f should hide the file list")
	}
	// With no file list, a click on the diff lands on the expander row.
	click(m, 20, headerLines+1)
	if m.rows[0].kind == expanderRow {
		t.Fatal("click in full screen should expand")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.fullscreen || m.focus != filesPane {
		t.Fatal("esc should leave full screen and return to the file list")
	}
}

func TestNextFileInFullscreen(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644)
	m.refresh()
	key(m, "f")
	key(m, "]")
	if f := m.current(); f == nil || f.Path != "b.txt" || !m.fullscreen || m.focus != diffPane {
		t.Fatalf("] should move to b.txt and stay in full screen, got %+v", f)
	}
	key(m, "]") // already on the last file
	if m.current().Path != "b.txt" {
		t.Fatal("] on the last file should stay put")
	}
	key(m, "[")
	if m.current().Path != "a.txt" {
		t.Fatal("[ should move back to a.txt")
	}
}

func TestNewFileLines(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "new.txt"), []byte("one\ntwo\nthree\n"), 0o644)
	m.refresh()
	key(m, "]") // new.txt sorts after a.txt
	if f := m.current(); f == nil || f.Path != "new.txt" || !f.Untracked {
		t.Fatalf("expected untracked new.txt selected, got %+v", f)
	}
	index := func() string {
		out, err := exec.Command("git", "-C", dir, "show", ":new.txt").CombinedOutput()
		if err != nil {
			return "(not in index)"
		}
		return string(out)
	}

	m.toggleLine(rowOf(t, m, diff.Added, "two"))
	if got := index(); got != "two\n" {
		t.Fatalf("after staging line two, index has %q", got)
	}
	if m.current().State() != git.PartlyStaged || !m.rows[rowOf(t, m, diff.Added, "two")].staged ||
		m.rows[rowOf(t, m, diff.Added, "one")].staged {
		t.Fatal("only line two should show as staged")
	}

	m.toggleLine(rowOf(t, m, diff.Added, "one"))
	if got := index(); got != "one\ntwo\n" {
		t.Fatalf("after staging line one too, index has %q", got)
	}

	// Unstage both: with nothing left, the file should be untracked again.
	m.toggleLine(rowOf(t, m, diff.Added, "two"))
	if got := index(); got != "one\n" {
		t.Fatalf("after unstaging line two, index has %q", got)
	}
	m.toggleLine(rowOf(t, m, diff.Added, "one"))
	if got := index(); got != "(not in index)" || !m.current().Untracked {
		t.Fatalf("unstaging every line should leave new.txt untracked, index has %q", got)
	}
	if s := cached(t, dir); s != "" {
		t.Fatalf("nothing should be staged:\n%s", s)
	}
}

// Staging a file must not move it in the list: git status puts untracked
// files after tracked ones, so a naive list would reorder.
func TestFileOrderStableWhenStaging(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "0-new.txt"), []byte("x\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "z-new.txt"), []byte("y\n"), 0o644)
	m.refresh()
	order := func() string {
		var ps []string
		for _, f := range m.files {
			ps = append(ps, f.Path)
		}
		return strings.Join(ps, " ")
	}
	want := "0-new.txt a.txt z-new.txt"
	if got := order(); got != want {
		t.Fatalf("order = %q, want %q", got, want)
	}
	m.selectEntry(0)
	key(m, "s") // stage the untracked 0-new.txt
	if got := order(); got != want || m.current().Path != "0-new.txt" {
		t.Fatalf("after staging, order = %q (selected %s), want %q", got, m.current().Path, want)
	}
}

func TestSTogglesLineInDiff(t *testing.T) {
	m, dir := setup(t)
	key(m, "enter")
	m.cursor = rowOf(t, m, diff.Added, "CHANGED")
	key(m, "s")
	if s := cached(t, dir); !strings.Contains(s, "+CHANGED") || strings.Contains(s, "\n-line") {
		t.Fatalf("s in the diff should stage just the line under the cursor:\n%s", s)
	}
	key(m, "s")
	if s := cached(t, dir); s != "" {
		t.Fatalf("s again should unstage it:\n%s", s)
	}
}

// Toggled lines stay in the diff, just marked, so they can be toggled back.
func TestToggledLineStaysVisible(t *testing.T) {
	m, _ := setup(t)
	nRows := len(m.rows)
	m.focus = diffPane
	m.toggleLine(rowOf(t, m, diff.Added, "EXTRA"))
	if len(m.rows) != nRows || !m.rows[rowOf(t, m, diff.Added, "EXTRA")].staged {
		t.Fatal("the staged line should still be shown, marked staged")
	}
	if m.current().State() != git.PartlyStaged {
		t.Fatalf("file should be partly staged, is %v", m.current().State())
	}
}

func TestDragTogglesRange(t *testing.T) {
	m, dir := setup(t)
	m.offset = 0
	x := m.leftWidth() + 3 // on the line numbers
	yOf := func(kind diff.Kind, text string) int { return headerLines + 1 + rowOf(t, m, kind, text) - m.offset }
	removed40 := "line " + strings.Repeat("x", 40%7) + " " + string(rune('a'+40%26))

	// Drag from the removed line 40 down to its replacement: both staged.
	drag(m, x, yOf(diff.Removed, removed40), yOf(diff.Added, "CHANGED"))
	s := cached(t, dir)
	if !strings.Contains(s, "+CHANGED") || !strings.Contains(s, "-"+removed40) || strings.Contains(s, "EXTRA") {
		t.Fatalf("drag should stage exactly the two lines dragged over:\n%s", s)
	}
	if m.dragging {
		t.Fatal("drag should end on release")
	}

	// Drag back up over the same (now staged) lines: both unstaged.
	drag(m, x, yOf(diff.Added, "CHANGED"), yOf(diff.Removed, removed40))
	if s := cached(t, dir); s != "" {
		t.Fatalf("dragging from a staged line should unstage the range:\n%s", s)
	}
}

// Pressing a line number shows the line toggled straight away, though it's
// only staged on release.
func TestPressShowsToggleBeforeRelease(t *testing.T) {
	m, dir := setup(t)
	m.offset = 0
	i := rowOf(t, m, diff.Added, "CHANGED")
	m.Update(tea.MouseMsg{X: m.leftWidth() + 3, Y: headerLines + 1 + i - m.offset, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !m.shownRow(i).staged || m.rows[i].staged {
		t.Fatal("the pressed line should show as staged before it is")
	}
	if s := cached(t, dir); s != "" {
		t.Fatalf("nothing should be staged until release:\n%s", s)
	}
}

// A mixed range follows the line the drag started on.
func TestDragMixedRangeFollowsFirstLine(t *testing.T) {
	m, dir := setup(t)
	m.offset = 0
	m.toggleLine(rowOf(t, m, diff.Added, "CHANGED")) // stage one line of the pair
	x := m.leftWidth() + 3
	removed40 := "line " + strings.Repeat("x", 40%7) + " " + string(rune('a'+40%26))
	from := headerLines + 1 + rowOf(t, m, diff.Removed, removed40) - m.offset // unstaged
	to := headerLines + 1 + rowOf(t, m, diff.Added, "CHANGED") - m.offset     // staged
	drag(m, x, from, to)
	s := cached(t, dir)
	if !strings.Contains(s, "+CHANGED") || !strings.Contains(s, "-"+removed40) {
		t.Fatalf("starting on an unstaged line should stage the whole range:\n%s", s)
	}
}

func TestLongErrorWraps(t *testing.T) {
	m, _ := setup(t)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	m.setErrText("error: the following file has staged content different from both the\nfile and the HEAD:\n    some/deeply/nested/path/to/a/file.txt\n(use -f to force removal)")
	view := m.View()
	if n := strings.Count(view, "\n") + 1; n != 30 {
		t.Fatalf("view should fill exactly the screen height, has %d lines", n)
	}
	for _, want := range []string{"staged content", "file and the HEAD", "file.txt", "use -f to force removal"} {
		if !strings.Contains(view, want) {
			t.Errorf("wrapped error is missing %q", want)
		}
	}
	key(m, "j") // any key dismisses it
	if m.msg != "" || m.bodyHeight() != 25 {
		t.Fatal("a key press should clear the message and restore the layout")
	}
}

func TestQuitWithDraftAsks(t *testing.T) {
	m, _ := setup(t)
	isQuit := func(cmd tea.Cmd) bool {
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}
	press := func(s string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
		return cmd
	}

	press("f")
	if isQuit(press("q")) {
		t.Fatal("q in full screen should not quit")
	}
	press("f")

	// No draft: q quits straight away.
	if !isQuit(press("q")) {
		t.Fatal("q without a draft should quit")
	}

	press("s") // stage a.txt so the commit dialog can open
	m.title.SetValue("Half-written message")
	if isQuit(press("q")) || !m.confirmQuit || !strings.Contains(m.View(), "Quit anyway?") {
		t.Fatal("q with a draft should ask first")
	}
	if isQuit(press("n")) || m.confirmQuit {
		t.Fatal("n should cancel and stay")
	}
	press("q")
	press("c")
	if !m.committing || m.title.Value() != "Half-written message" {
		t.Fatal("c should reopen the commit dialog with the draft intact")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	press("q")
	if !isQuit(press("y")) {
		t.Fatal("y should quit anyway")
	}
}

func TestClickCommitFields(t *testing.T) {
	m, _ := setup(t)
	key(m, "s") // stage a.txt so the commit form opens
	key(m, "c")
	if !m.committing || !m.title.Focused() {
		t.Fatal("commit form should open with the summary focused")
	}
	x := m.leftWidth() + 10
	click(m, x, headerLines+commitBodyTop+2) // inside the description box
	if !m.body.Focused() || m.title.Focused() {
		t.Fatal("clicking the description should focus it")
	}
	m.title.SetValue("hello world")
	click(m, m.leftWidth()+1+4+5, headerLines+commitTitleTop+1) // on the summary text, 5 chars in
	if !m.title.Focused() || m.body.Focused() || m.title.Position() != 5 {
		t.Fatalf("clicking the summary should focus it at the click (pos %d)", m.title.Position())
	}
	// The boxes really are where the click handler thinks they are.
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	if !strings.Contains(lines[headerLines+commitTitleTop+1], "hello world") || !strings.Contains(lines[headerLines+commitBodyTop-1], "Description") {
		t.Fatal("commit form layout doesn't match the click positions")
	}
}

func TestCommitButton(t *testing.T) {
	m, dir := setup(t)
	press := func(k tea.KeyMsg) { m.Update(k) }
	key(m, "s") // stage a.txt
	key(m, "c")
	for _, r := range "Add things" {
		press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	press(tea.KeyMsg{Type: tea.KeyEnter}) // enter in the summary moves on
	if m.commitField != descriptionField {
		t.Fatal("enter in the summary should move to the description")
	}
	press(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !m.committing {
		t.Fatal("ctrl+s should no longer commit")
	}
	press(tea.KeyMsg{Type: tea.KeyTab})
	if m.commitField != commitButton || !strings.Contains(ansi.Strip(m.View()), "Commit to main") {
		t.Fatal("tab should move onto the Commit button")
	}
	press(tea.KeyMsg{Type: tea.KeyShiftTab})
	press(tea.KeyMsg{Type: tea.KeyTab})
	press(tea.KeyMsg{Type: tea.KeyEnter})
	if m.committing {
		t.Fatalf("enter on the button should commit (error: %s)", m.commitErr)
	}
	out, _ := exec.Command("git", "-C", dir, "log", "-1", "--format=%s").Output()
	if strings.TrimSpace(string(out)) != "Add things" {
		t.Fatalf("latest commit is %q", out)
	}
}

func TestClickCommitButton(t *testing.T) {
	m, dir := setup(t)
	key(m, "s")
	key(m, "c")
	m.title.SetValue("Clicked")
	m.View() // lay the form out
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	y := headerLines + m.commitButtonLine() + 1 // the label is on the button's middle line
	if !strings.Contains(lines[y], "Commit to main") {
		t.Fatalf("button isn't on line %d: %q", y, lines[y])
	}
	// Clicking the far left of the pane, away from the button, does nothing.
	click(m, m.leftWidth()+1+3, y)
	if !m.committing {
		t.Fatal("a click left of the button shouldn't commit")
	}
	col := ansi.StringWidth(lines[y][:strings.Index(lines[y], "Commit to main")])
	click(m, col, y-1) // the top padding row counts too
	out, _ := exec.Command("git", "-C", dir, "log", "-1", "--format=%s").Output()
	if m.committing || strings.TrimSpace(string(out)) != "Clicked" {
		t.Fatalf("clicking the button should commit; latest commit is %q (error: %s)", out, m.commitErr)
	}
}

func TestUnstagedWarning(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644)
	m.refresh()
	m.Update(tea.KeyMsg{Type: tea.KeySpace}) // stage a.txt, leaving b.txt out
	key(m, "c")
	if !strings.Contains(ansi.Strip(m.View()), "1 file not fully staged") {
		t.Fatal("the commit form should warn about b.txt")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	key(m, "]")
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	key(m, "c")
	if strings.Contains(ansi.Strip(m.View()), "not fully staged") {
		t.Fatal("no warning once everything is staged")
	}
}

func TestLeaveCommitForFileList(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644)
	m.refresh()
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	key(m, "c")
	m.title.SetValue("Draft")
	m.View()
	for i, f := range m.files {
		if f.Path == "b.txt" {
			click(m, 2, headerLines+1+i-m.listOffset) // below the list's title
		}
	}
	if m.committing || m.focus != filesPane || m.files[m.sel].Path != "b.txt" {
		t.Fatalf("clicking a file should show its diff (committing %v, focus %v)", m.committing, m.focus)
	}
	if !strings.Contains(ansi.Strip(m.View()), "new") {
		t.Fatal("the diff should be back")
	}

	key(m, "c")
	if m.title.Value() != "Draft" {
		t.Fatalf("the draft should be kept, got %q", m.title.Value())
	}
	m.focus = diffPane
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.committing || m.focus != filesPane {
		t.Fatal("esc should return to the file list")
	}
}

func TestCommitButtonDisabledWithoutSummary(t *testing.T) {
	m, dir := setup(t)
	press := func(k tea.KeyMsg) { m.Update(k) }
	key(m, "s")
	key(m, "c")
	press(tea.KeyMsg{Type: tea.KeyTab}) // to the description
	press(tea.KeyMsg{Type: tea.KeyTab}) // the button is skipped: back to the summary
	if m.commitField != summaryField {
		t.Fatalf("tab should skip the disabled button, focus is %v", m.commitField)
	}
	// Force focus onto it anyway: enter and clicks must still do nothing.
	m.focusCommitField(commitButton)
	press(tea.KeyMsg{Type: tea.KeyEnter})
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	y := headerLines + m.commitButtonLine() + 1
	click(m, ansi.StringWidth(lines[y][:strings.Index(lines[y], "Commit to main")]), y)
	out, _ := exec.Command("git", "-C", dir, "log", "--oneline").Output()
	if !m.committing || strings.Count(string(out), "\n") != 1 {
		t.Fatalf("nothing should be committed without a summary:\n%s", out)
	}
}

func TestMarkdownPreview(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "doc.md"), []byte("# Big Title\n\nSome **bold** text.\n\n## Sub Heading\n\n#### Deep Heading\n"), 0o644)
	m.refresh()
	space := tea.KeyMsg{Type: tea.KeySpace}
	open := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")}

	m.msg = ""
	if !strings.Contains(ansi.Strip(m.viewKeys()), "o open") {
		t.Fatal("the file list should hint at the preview for any text file")
	}
	m.Update(open) // a.txt
	view := ansi.Strip(m.View())
	if !m.previewing || !strings.Contains(view, "a.txt  Source (working tree)") || !strings.Contains(view, "  11  EXTRA") {
		t.Fatalf("o on a non-Markdown file should preview its source:\n%s", view)
	}
	key(m, "m")
	if m.previewRaw || strings.Contains(ansi.Strip(m.viewKeys()), "m source") {
		t.Fatal("m only applies to Markdown files")
	}
	m.Update(space)

	m.selectEntry(2)
	if m.current().Path != "doc.md" {
		t.Fatalf("expected doc.md selected, got %s", m.current().Path)
	}
	m.msg = ""
	if !strings.Contains(ansi.Strip(m.viewKeys()), "o open") {
		t.Fatal("the file list should hint at the preview for a Markdown file")
	}
	m.Update(open)
	if !m.previewing || !m.fullscreen {
		t.Fatal("o on a Markdown file should open a full-screen preview")
	}
	view = ansi.Strip(m.View())
	if !strings.Contains(view, "Big Title") || !strings.Contains(view, "Deep Heading") ||
		strings.Contains(view, "#") || strings.Contains(view, "**bold**") {
		t.Fatalf("expected rendered Markdown:\n%s", view)
	}

	key(m, "s") // ignored while previewing
	if s := cached(t, dir); s != "" {
		t.Fatalf("s should do nothing in the preview:\n%s", s)
	}

	m.Update(open)
	if m.previewing || m.fullscreen || m.focus != filesPane {
		t.Fatal("o again should close the preview and restore the previous layout")
	}

	// [ to another text file previews that; [ to a binary file drops back
	// to its diff.
	m.Update(open)
	key(m, "[")
	if !m.previewing || m.current().Path != "b.txt" || !strings.Contains(ansi.Strip(m.View()), "  1  new") {
		t.Fatal("[ onto b.txt should preview it")
	}
	os.WriteFile(filepath.Join(dir, "a.bin"), []byte{0, 1, 2, 0}, 0o644)
	m.refresh()
	m.selectEntry(0)
	if m.previewing || m.current().Path != "a.bin" || m.focus != diffPane || m.fullscreen {
		t.Fatalf("moving onto a.bin should close the preview, got previewing=%v fullscreen=%v", m.previewing, m.fullscreen)
	}
	m.Update(open)
	if m.previewing || !m.msgErr {
		t.Fatal("o on a binary file should explain, not preview")
	}
}

// dragTo presses at (fromX, fromY), moves to (toX, toY) and releases there.
func dragTo(m *Model, fromX, fromY, toX, toY int) {
	m.Update(tea.MouseMsg{X: fromX, Y: fromY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m.Update(tea.MouseMsg{X: toX, Y: toY, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	m.Update(tea.MouseMsg{X: toX, Y: toY, Button: tea.MouseButtonNone, Action: tea.MouseActionRelease})
}

func TestDragOverCodeCopiesText(t *testing.T) {
	m, dir := setup(t)
	m.offset = 0
	x := m.diffTextX()
	extra := rowOf(t, m, diff.Added, "EXTRA")
	y := headerLines + 1 + extra
	line10 := m.rows[extra-1].line.Text

	dragTo(m, x+2, y-1, x+1, y) // from line 10's third character to EXTRA's second
	want := line10[2:] + "\nEX"
	if copied != want || m.msg != fmt.Sprintf("Copied %d characters.", len(want)) {
		t.Fatalf("copied %q (%q), want %q", copied, m.msg, want)
	}
	if s := cached(t, dir); s != "" {
		t.Fatalf("selecting code shouldn't stage anything:\n%s", s)
	}
	if !strings.Contains(m.View(), selectSt.Render("EX")) {
		t.Fatal("the selection should stay highlighted after copying")
	}
	key(m, "j")
	if m.selMoved {
		t.Fatal("a key should clear the selection")
	}

	for _, c := range []struct {
		name         string
		fromX, fromY int
		toX, toY     int
		want         string
	}{
		{"backwards", x + 1, y, x + 2, y - 1, line10[2:] + "\nEX"},
		{"part of a line", x + 1, y, x + 3, y, "XTR"},
		{"past the end of the line", x + 1, y, x + 60, y, "XTRA"},
		{"from the +/- sign", x - 2, y, x, y, "E"},
	} {
		copied = ""
		dragTo(m, c.fromX, c.fromY, c.toX, c.toY)
		if copied != c.want {
			t.Errorf("%s: copied %q, want %q", c.name, copied, c.want)
		}
	}

	copied = ""
	click(m, x+1, y)
	if copied != "" || m.cursor != extra {
		t.Fatalf("a plain click should move the cursor and copy nothing, copied %q", copied)
	}
}

func TestCutCols(t *testing.T) {
	for _, c := range []struct {
		raw  string
		s    span
		want string
	}{
		{"\tfoo", span{2, 5}, "\tf"}, // the tab covers columns 0 to 3
		{"a世b", span{2, 3}, "世"},
		{"e\u0301x", span{0, 1}, "e\u0301"},
		{"a\rb", span{0, 2}, "ab"},
	} {
		if got := cutCols(c.raw, c.s); got != c.want {
			t.Errorf("cutCols(%q, %v) = %q, want %q", c.raw, c.s, got, c.want)
		}
	}
}

// Dragging past the bottom of the diff scrolls it, extending the selection.
func TestDragSelectionScrolls(t *testing.T) {
	m, _ := setup(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 10})
	m.offset = 0
	x, bottom := m.diffTextX(), headerLines+m.diffHeight()
	m.Update(tea.MouseMsg{X: x, Y: headerLines + 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}) // row 0 is an expander
	for range 3 {
		m.Update(tea.MouseMsg{X: x, Y: bottom + 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	}
	m.Update(tea.MouseMsg{X: x, Y: bottom + 1, Button: tea.MouseButtonNone, Action: tea.MouseActionRelease})
	if m.offset != 3 || m.selTo.line != m.offset+m.diffHeight()-1 {
		t.Fatalf("offset %d, selection to row %d", m.offset, m.selTo.line)
	}
}

func TestPreviewDragCopiesSource(t *testing.T) {
	m, dir := setup(t)
	long := "// " + strings.Repeat("word ", 25)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\n"+long+"\n"), 0o644)
	m.refresh()
	m.selectEntry(1)
	key(m, "o")
	if m.current().Path != "main.go" || len(m.preview()) != 4 {
		t.Fatalf("expected main.go's 3 lines, the last wrapped onto 2 rows, got %d", len(m.preview()))
	}
	x := sourceGutter(3)
	textW := 100 - x - 1 // what the second row starts at

	for _, c := range []struct {
		name         string
		fromX, fromY int
		toX, toY     int
		want         string
	}{
		{"a wrapped line", x, headerLines + 3, 99, headerLines + 4, long},
		{"across the wrap", x + 3, headerLines + 3, x + 1, headerLines + 4, long[3 : textW+2]},
		{"past the end of a wrapped row", x + 3, headerLines + 3, 99, headerLines + 3, long[3:textW]},
		{"every line", x, headerLines + 1, 99, headerLines + 4, "package main\n\n" + long},
	} {
		copied = ""
		dragTo(m, c.fromX, c.fromY, c.toX, c.toY)
		if copied != c.want {
			t.Errorf("%s: copied %q, want %q", c.name, copied, c.want)
		}
	}
}

func TestPreviewDragCopiesRenderedText(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "doc.md"), []byte("Some **bold** text.\n\n- item\n"), 0o644)
	m.refresh()
	m.selectEntry(1)
	key(m, "o")
	var first, last int
	for i, l := range m.preview() {
		switch plain := ansi.Strip(l); {
		case strings.Contains(plain, "Some bold text."):
			first = i
		case strings.Contains(plain, "• item"):
			last = i
		}
	}
	dragTo(m, renderedMargin, headerLines+1+first, 99, headerLines+1+last)
	if !strings.HasPrefix(copied, "Some bold text.\n") || !strings.HasSuffix(copied, "• item") {
		t.Fatalf("copied %q, want the rendered text without the margin", copied)
	}
	dragTo(m, renderedMargin+5, headerLines+1+first, renderedMargin+8, headerLines+1+first)
	if copied != "bold" {
		t.Fatalf("copied %q, want bold", copied)
	}
}

func TestPreviewScrollSurvivesResize(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "doc.md"), []byte(strings.Repeat("A long paragraph of words that wraps. ", 200)+"\n"), 0o644)
	m.refresh()
	m.selectEntry(1)
	key(m, "o")
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 20})
	key(m, "G")
	m.Update(tea.WindowSizeMsg{Width: 300, Height: 20})
	m.View() // must not panic now the rendered text is shorter
	if m.previewOffset > max(len(m.preview())-m.diffHeight(), 0) {
		t.Fatal("offset should be clamped after a resize")
	}
}

func TestPreviewSourceToggle(t *testing.T) {
	m, dir := setup(t)
	long := strings.Repeat("word ", 60)
	os.WriteFile(filepath.Join(dir, "doc.md"), []byte("# Big Title\n\n"+long+"\n\n## Sub Heading\n"), 0o644)
	m.refresh()
	m.selectEntry(1)
	key(m, "o")

	key(m, "m")
	view := ansi.Strip(m.View())
	if !m.previewRaw || !strings.Contains(view, "Source (working tree)") ||
		!strings.Contains(view, "# Big Title") || !strings.Contains(view, "## Sub Heading") {
		t.Fatalf("m should show the raw source:\n%s", view)
	}
	for _, l := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(l); w > 100 {
			t.Fatalf("long source lines should wrap to the screen, got width %d", w)
		}
	}
	if !strings.Contains(view, "  5  ## Sub Heading") {
		t.Fatalf("source lines should be numbered, with wrapped rows unnumbered:\n%s", view)
	}

	key(m, "m")
	if m.previewRaw || strings.Contains(ansi.Strip(m.View()), "# Big Title") {
		t.Fatal("m again should go back to the rendered preview")
	}

	key(m, "m")
	key(m, "o")
	key(m, "o")
	if m.previewRaw {
		t.Fatal("reopening the preview should start on the rendered view")
	}
}

func TestPreviewCodeBlocks(t *testing.T) {
	md := strings.Join([]string{
		"Intro.",
		"```go",
		"func main() {}",
		"",
		"x := 1",
		"```",
		"- item",
		"",
		"  ~~~",
		"  in a list",
		"  ~~~",
		"",
		"````md",
		"```",
		"inner fence",
		"```",
		"````",
		"Outro.",
	}, "\n")
	lines := renderMarkdown(md, 60)
	out := ansi.Strip(strings.Join(lines, "\n"))
	for _, want := range []string{"Intro.", "• item", "func main() {}", "x := 1", "in a list", "```", "inner fence", "Outro."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, codeToken) || strings.Contains(out, "```go") || strings.Contains(out, "~~~") {
		t.Fatalf("fences and placeholders shouldn't show:\n%s", out)
	}
	// The blank line inside the Go block is part of the panel, so it keeps
	// the code background all the way across.
	bgSeq := "48;2;13;17;23"
	defer lipgloss.SetColorProfile(lipgloss.ColorProfile())
	lipgloss.SetColorProfile(termenv.TrueColor)
	lines = renderMarkdown(md, 60)
	var inBlock int
	for _, l := range lines {
		if strings.Contains(l, bgSeq) {
			inBlock++
		}
	}
	if inBlock < 5+1+4 { // Go panel (padding, 3 lines, padding), list panel, nested
		t.Fatalf("expected the code blocks drawn on the code background, got %d rows", inBlock)
	}
}

func TestMessageKeepsKeyHints(t *testing.T) {
	m, _ := setup(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.setMsg("Copied 3 characters.")
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	status, keys := lines[len(lines)-2], lines[len(lines)-1]
	if !strings.Contains(status, "Copied 3 characters.") {
		t.Errorf("the message should be on the status line: %q", status)
	}
	if !strings.Contains(keys, "space stage file") || !strings.HasSuffix(strings.TrimRight(keys, " "), "q quit") {
		t.Errorf("the key hints should stay, with quit on the right: %q", keys)
	}
}

func TestStageHintsFollowState(t *testing.T) {
	m, _ := setup(t)
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 30}) // so no hints are cut off
	hints := func() string { return ansi.Strip(m.viewKeys()) }
	if !strings.Contains(hints(), "space stage file") || !strings.Contains(hints(), "a stage all") {
		t.Fatalf("nothing is staged yet: %q", hints())
	}
	key(m, "a")
	if !strings.Contains(hints(), "space unstage file") || !strings.Contains(hints(), "a unstage all") {
		t.Fatalf("everything is staged: %q", hints())
	}
	key(m, "enter")
	m.cursor = rowOf(t, m, diff.Added, "CHANGED")
	if !strings.Contains(hints(), "space unstage line") {
		t.Fatalf("the line under the cursor is staged: %q", hints())
	}
	key(m, "s")
	if !strings.Contains(hints(), "space stage line") {
		t.Fatalf("the line under the cursor was just unstaged: %q", hints())
	}
}

// Each side of a diff is highlighted as a whole, so a line inside a block
// comment that opens above it is still coloured as a comment.
func TestDiffHighlighting(t *testing.T) {
	m, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "b.go"), []byte("package b\n\n/*\nfunc x() {}\n*/\nfunc y() {}\n"), 0o644)
	m.refresh()
	key(m, "]")
	colour := func(text string) lipgloss.TerminalColor {
		r := m.rows[rowOf(t, m, diff.Added, text)]
		return m.newHl[r.line.New-1][0].st.GetForeground()
	}
	if colour("func x() {}") == colour("func y() {}") {
		t.Error("func in a comment should be coloured differently from a func keyword")
	}
	r := m.rows[rowOf(t, m, diff.Added, "func y() {}")]
	var got strings.Builder
	for _, seg := range m.codeSegments(r, base) {
		got.WriteString(seg.text)
	}
	if got.String() != "func y() {}" {
		t.Errorf("rendered code = %q", got.String())
	}
}

func TestCopyFromCommitFields(t *testing.T) {
	m, _ := setup(t)
	key(m, "s")
	key(m, "c")
	m.title.SetValue("Fix the thing")
	x := m.commitFormX() + commitTextX
	y := headerLines + commitTitleTop + 1
	m.Update(tea.MouseMsg{X: x + 4, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m.Update(tea.MouseMsg{X: x + 6, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	m.Update(tea.MouseMsg{X: x + 6, Y: y, Action: tea.MouseActionRelease})
	if copied != "the" {
		t.Fatalf("dragging over the summary copied %q", copied)
	}

	// A long line wraps on screen, but copies with its real line breaks.
	long := strings.Repeat("word ", m.commitTextWidth()/5+3) + "end"
	m.body.SetValue(long + "\nsecond line")
	y = headerLines + commitBodyTop + 1
	m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m.Update(tea.MouseMsg{X: x + 200, Y: y + 5, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	m.Update(tea.MouseMsg{X: x + 200, Y: y + 5, Action: tea.MouseActionRelease})
	if copied != long+"\nsecond line" {
		t.Fatalf("dragging over the description copied %q", copied)
	}
	if !m.body.Focused() {
		t.Fatal("pressing in the description should still focus it")
	}

	// The placeholder isn't text to copy.
	copied = ""
	m.title.SetValue("")
	y = headerLines + commitTitleTop + 1
	m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m.Update(tea.MouseMsg{X: x + 6, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	m.Update(tea.MouseMsg{X: x + 6, Y: y, Action: tea.MouseActionRelease})
	if copied != "" {
		t.Fatalf("dragging over the placeholder copied %q", copied)
	}
}

// A line too long for the pane wraps onto more screen lines rather than
// being cut off, and clicks and drags on those lines land in its text.
func TestLongLinesWrap(t *testing.T) {
	m, dir := setup(t)
	var words []string
	for n := range 60 {
		words = append(words, fmt.Sprintf("w%03d", n))
	}
	long := "CHANGED " + strings.Join(words, " ")
	path := filepath.Join(dir, "a.txt")
	src, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(src), "CHANGED", long, 1)), 0o644)
	m.refresh()

	i := rowOf(t, m, diff.Added, "CHANGED")
	m.focus, m.cursor = diffPane, i
	m.clampCursor()
	w := codeWidth(m.diffWidth(), m.numberWidth())
	starts := m.rowStarts(i, w)
	if len(starts) < 3 {
		t.Fatalf("a %d-cell line should wrap at %d cells, starts %v", len(long), w, starts)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "w059") {
		t.Fatalf("the end of the long line should be shown:\n%s", view)
	}

	y := headerLines + 1
	for k := m.offset; k < i; k++ {
		y += m.rowHeight(k, w)
	}
	x := m.diffTextX()
	dragTo(m, x, y+1, x+4, y+1) // the long line's second screen line
	if want := long[starts[1] : starts[1]+5]; copied != want {
		t.Fatalf("copied %q, want %q", copied, want)
	}

	// The cursor's whole row stays on screen in a short pane.
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	m.cursor = i + 1
	m.clampCursor()
	if view := ansi.Strip(m.View()); !strings.Contains(view, m.rows[i+1].line.Text) {
		t.Fatalf("the cursor's line should be shown:\n%s", view)
	}
	m.scrollDiff(-1)
	if m.offset != i || m.cursor != i {
		t.Fatalf("scrolling up should show the long line and move the cursor onto it, offset %d cursor %d", m.offset, m.cursor)
	}
}

func TestWrapStarts(t *testing.T) {
	for _, c := range []struct {
		text string
		w    int
		want []int
	}{
		{"", 10, []int{0}},
		{"short", 10, []int{0}},
		{"aaaa bbbb cccc", 10, []int{0, 10}},         // breaks after a space
		{"aaaa bbbb  cccc", 9, []int{0, 11}},         // spaces at the break hang
		{"abcdefghijkl", 5, []int{0, 5, 10}},         // no space: cut at the edge
		{"    abcdefghij", 8, []int{0, 8}},           // indentation isn't a break
		{"a bcdefghijklmnop", 6, []int{0, 2, 8, 14}}, // a long word starts a row and is cut
		{"日本語の文章", 5, []int{0, 4, 8}},                // wide characters stay whole
	} {
		if got := wrapStarts(c.text, c.w); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("wrapStarts(%q, %d) = %v, want %v", c.text, c.w, got, c.want)
		}
	}
}
