package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulsturgess/gitcue/internal/diff"
)

// newRepo creates a throwaway repository isolated from the user's git config.
func newRepo(t *testing.T) *Repo {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *Repo) mustGit(t *testing.T, args ...string) string {
	t.Helper()
	out, err := r.git("", args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func write(t *testing.T, r *Repo, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.Root, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func numbered(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = "line " + string(rune('a'+i%26)) + strings.Repeat("x", i/26)
	}
	return lines
}

func find(t *testing.T, r *Repo, path string) File {
	t.Helper()
	files, err := r.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("%s not in status", path)
	return File{}
}

// Two separate edits give two hunks; staging the second must leave the first
// unstaged, and unstaging it again must restore the original state.
func TestStageAndUnstageOneHunk(t *testing.T) {
	r := newRepo(t)
	lines := numbered(40)
	write(t, r, "f.txt", strings.Join(lines, "\n")+"\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")

	lines[2] = "EDIT ONE"
	lines[35] = "EDIT TWO"
	write(t, r, "f.txt", strings.Join(lines, "\n")+"\n")

	f := find(t, r, "f.txt")
	raw, err := r.Diff(f, false)
	if err != nil {
		t.Fatal(err)
	}
	fd := diff.Parse(raw)
	if len(fd.Hunks) != 2 {
		t.Fatalf("want 2 hunks, got %d", len(fd.Hunks))
	}
	if err := r.ApplyToIndex(fd.HunkPatch(1), false); err != nil {
		t.Fatal(err)
	}

	staged := r.mustGit(t, "diff", "--cached")
	unstaged := r.mustGit(t, "diff")
	if !strings.Contains(staged, "+EDIT TWO") || strings.Contains(staged, "EDIT ONE") {
		t.Fatalf("staged diff wrong:\n%s", staged)
	}
	if !strings.Contains(unstaged, "+EDIT ONE") || strings.Contains(unstaged, "EDIT TWO") {
		t.Fatalf("unstaged diff wrong:\n%s", unstaged)
	}

	// Unstage it again via the staged diff.
	f = find(t, r, "f.txt")
	raw, err = r.Diff(f, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ApplyToIndex(diff.Parse(raw).HunkPatch(0), true); err != nil {
		t.Fatal(err)
	}
	if s := r.mustGit(t, "diff", "--cached"); s != "" {
		t.Fatalf("expected nothing staged, got:\n%s", s)
	}
}

func TestStageHunkNoTrailingNewline(t *testing.T) {
	r := newRepo(t)
	write(t, r, "f.txt", strings.Join(numbered(20), "\n")+"\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")

	lines := numbered(20)
	lines[0] = "TOP"
	write(t, r, "f.txt", strings.Join(lines, "\n")+"\nno newline at end")

	fd := diff.Parse(mustDiff(t, r, "f.txt", false))
	if len(fd.Hunks) != 2 {
		t.Fatalf("want 2 hunks, got %d", len(fd.Hunks))
	}
	if err := r.ApplyToIndex(fd.HunkPatch(1), false); err != nil {
		t.Fatal(err)
	}
	if s := r.mustGit(t, "diff", "--cached"); !strings.Contains(s, "No newline at end of file") || strings.Contains(s, "TOP") {
		t.Fatalf("staged diff wrong:\n%s", s)
	}
}

func TestStageHunkCRLF(t *testing.T) {
	r := newRepo(t)
	crlf := func(ls []string) string { return strings.Join(ls, "\r\n") + "\r\n" }
	lines := numbered(30)
	write(t, r, "f.txt", crlf(lines))
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")

	lines[1] = "A"
	lines[25] = "B"
	write(t, r, "f.txt", crlf(lines))
	fd := diff.Parse(mustDiff(t, r, "f.txt", false))
	if err := r.ApplyToIndex(fd.HunkPatch(0), false); err != nil {
		t.Fatal(err)
	}
	if s := r.mustGit(t, "diff", "--cached"); !strings.Contains(s, "+A\r") || strings.Contains(s, "+B") {
		t.Fatalf("staged diff wrong:\n%q", s)
	}
}

func TestUntrackedAndDeletedFiles(t *testing.T) {
	r := newRepo(t)
	write(t, r, "old.txt", "bye\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")

	write(t, r, "new.txt", "hello\nworld\n")
	os.Remove(filepath.Join(r.Root, "old.txt"))

	nf := find(t, r, "new.txt")
	if !nf.Untracked {
		t.Fatalf("new.txt should be untracked: %+v", nf)
	}
	fd := diff.Parse(mustDiff(t, r, "new.txt", false))
	if !fd.NewFile || len(fd.Hunks) != 1 || fd.Hunks[0].Lines[1].Text != "world" {
		t.Fatalf("bad untracked diff: %+v", fd)
	}

	df := find(t, r, "old.txt")
	if err := r.StageFile(df); err != nil {
		t.Fatal(err)
	}
	if f := find(t, r, "old.txt"); f.X != 'D' {
		t.Fatalf("old.txt deletion not staged: %+v", f)
	}
	if err := r.UnstageFile(find(t, r, "old.txt")); err != nil {
		t.Fatal(err)
	}
	if f := find(t, r, "old.txt"); f.X != '.' || f.Y != 'D' {
		t.Fatalf("old.txt deletion not unstaged: %+v", f)
	}
}

func TestRenameStatus(t *testing.T) {
	r := newRepo(t)
	write(t, r, "a.txt", strings.Join(numbered(10), "\n")+"\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")
	r.mustGit(t, "mv", "a.txt", "b.txt")

	f := find(t, r, "b.txt")
	if f.X != 'R' || f.OrigPath != "a.txt" {
		t.Fatalf("rename not detected: %+v", f)
	}
	if !diff.Parse(mustDiff(t, r, "b.txt", true)).Renamed {
		t.Fatal("staged diff should be a rename")
	}
	if err := r.UnstageFile(f); err != nil {
		t.Fatal(err)
	}
	if s := r.mustGit(t, "diff", "--cached"); s != "" {
		t.Fatalf("rename not fully unstaged:\n%s", s)
	}
}

func TestCommitAndUnbornBranch(t *testing.T) {
	r := newRepo(t)
	if b := r.Branch(); b != "main" {
		t.Fatalf("branch on empty repo = %q", b)
	}
	write(t, r, "f.txt", "x\n")
	f := find(t, r, "f.txt")
	if err := r.StageFile(f); err != nil {
		t.Fatal(err)
	}
	// Unstaging before the first commit has no HEAD to restore from.
	if err := r.UnstageFile(find(t, r, "f.txt")); err != nil {
		t.Fatal(err)
	}
	if err := r.StageFile(find(t, r, "f.txt")); err != nil {
		t.Fatal(err)
	}
	hash, err := r.Commit("  Add f  ", "Some detail.\n")
	if err != nil || hash == "" {
		t.Fatalf("commit: %q %v", hash, err)
	}
	if msg := r.mustGit(t, "log", "-1", "--format=%B"); msg != "Add f\n\nSome detail.\n\n" {
		t.Fatalf("commit message = %q", msg)
	}
}

func mustDiff(t *testing.T, r *Repo, path string, staged bool) string {
	t.Helper()
	out, err := r.Diff(find(t, r, path), staged)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// lineIndex finds the hunk line with the given kind and text.
func lineIndex(t *testing.T, h diff.Hunk, kind diff.Kind, text string) int {
	t.Helper()
	for j, l := range h.Lines {
		if l.Kind == kind && l.Text == text {
			return j
		}
	}
	t.Fatalf("line %q not found", text)
	return -1
}

// One hunk that replaces two lines with three; stage a single added line, a
// single removed line, then unstage one of them again.
func TestStageAndUnstageSingleLines(t *testing.T) {
	r := newRepo(t)
	lines := numbered(20)
	write(t, r, "f.txt", strings.Join(lines, "\n")+"\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")

	edited := append([]string{}, lines[:5]...)
	edited = append(edited, "NEW 1", "NEW 2", "NEW 3")
	edited = append(edited, lines[7:]...) // lines[5] and lines[6] removed
	write(t, r, "f.txt", strings.Join(edited, "\n")+"\n")

	unstaged := func() *diff.File { return diff.Parse(mustDiff(t, r, "f.txt", false)) }
	staged := func() *diff.File { return diff.Parse(mustDiff(t, r, "f.txt", true)) }

	// Stage only "NEW 2".
	fd := unstaged()
	if err := r.ApplyToIndex(linePatch(t, fd, 0, lineIndex(t, fd.Hunks[0], diff.Added, "NEW 2"), false), false); err != nil {
		t.Fatal(err)
	}
	s := r.mustGit(t, "diff", "--cached")
	if !strings.Contains(s, "+NEW 2") || strings.Contains(s, "NEW 1") || strings.Contains(s, "NEW 3") || strings.Contains(s, "\n-line") {
		t.Fatalf("after staging NEW 2, staged diff wrong:\n%s", s)
	}

	// Stage only the removal of lines[6].
	fd = unstaged()
	if err := r.ApplyToIndex(linePatch(t, fd, 0, lineIndex(t, fd.Hunks[0], diff.Removed, lines[6]), false), false); err != nil {
		t.Fatal(err)
	}
	s = r.mustGit(t, "diff", "--cached")
	if !strings.Contains(s, "-"+lines[6]) || strings.Contains(s, "-"+lines[5]) {
		t.Fatalf("after staging a removal, staged diff wrong:\n%s", s)
	}

	// Unstage "NEW 2" again, leaving the removal staged.
	fd = staged()
	if err := r.ApplyToIndex(linePatch(t, fd, 0, lineIndex(t, fd.Hunks[0], diff.Added, "NEW 2"), true), true); err != nil {
		t.Fatal(err)
	}
	s = r.mustGit(t, "diff", "--cached")
	if strings.Contains(s, "NEW 2") || !strings.Contains(s, "-"+lines[6]) {
		t.Fatalf("after unstaging NEW 2, staged diff wrong:\n%s", s)
	}

	// Unstage the removal too: nothing staged, working tree untouched.
	fd = staged()
	if err := r.ApplyToIndex(linePatch(t, fd, 0, lineIndex(t, fd.Hunks[0], diff.Removed, lines[6]), true), true); err != nil {
		t.Fatal(err)
	}
	if s := r.mustGit(t, "diff", "--cached"); s != "" {
		t.Fatalf("expected nothing staged, got:\n%s", s)
	}
	if b, _ := os.ReadFile(filepath.Join(r.Root, "f.txt")); string(b) != strings.Join(edited, "\n")+"\n" {
		t.Fatal("working tree was modified")
	}
}

// Staging lines one at a time, in any order, must add up to the whole change.
func TestStageEveryLineOneByOne(t *testing.T) {
	r := newRepo(t)
	lines := numbered(12)
	write(t, r, "f.txt", strings.Join(lines, "\n")+"\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")
	edited := []string{lines[0], "A", lines[1], lines[3], "B", "C", lines[4], lines[5], lines[7]}
	edited = append(edited, lines[8:]...)
	write(t, r, "f.txt", strings.Join(edited, "\n")+"\n")
	want := r.mustGit(t, "diff")

	for n := 0; ; n++ {
		fd := diff.Parse(mustDiff(t, r, "f.txt", false))
		if len(fd.Hunks) == 0 {
			break
		}
		// Always take the last change line, to exercise shifting positions.
		h := fd.Hunks[len(fd.Hunks)-1]
		j := len(h.Lines) - 1
		for h.Lines[j].Kind != diff.Added && h.Lines[j].Kind != diff.Removed {
			j--
		}
		if err := r.ApplyToIndex(linePatch(t, fd, len(fd.Hunks)-1, j, false), false); err != nil {
			t.Fatalf("step %d: %v", n, err)
		}
		if n > 20 {
			t.Fatal("not converging")
		}
	}
	if got := r.mustGit(t, "diff", "--cached"); got != want {
		t.Fatalf("staged line by line:\n%s\nwant:\n%s", got, want)
	}
}

func linePatch(t *testing.T, fd *diff.File, i, j int, reverse bool) string {
	t.Helper()
	p, err := fd.LinePatch(i, j, reverse)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Neither side ends in a newline: single lines stage normally.
func TestStageLineNoTrailingNewline(t *testing.T) {
	r := newRepo(t)
	write(t, r, "f.txt", "a\nb\nc")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")
	write(t, r, "f.txt", "a\nB\nc")

	for _, l := range []struct {
		kind diff.Kind
		text string
	}{{diff.Added, "B"}, {diff.Removed, "b"}} {
		fd := diff.Parse(mustDiff(t, r, "f.txt", false))
		if err := r.ApplyToIndex(linePatch(t, fd, 0, lineIndex(t, fd.Hunks[0], l.kind, l.text), false), false); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.mustGit(t, "show", ":f.txt"); got != "a\nB\nc" {
		t.Fatalf("index content = %q", got)
	}
}

// Adding lines after a last line that had no newline: staging just one added
// line can't be expressed, so it must be refused rather than corrupt the file.
func TestStageLineRefusedAfterMissingNewline(t *testing.T) {
	r := newRepo(t)
	write(t, r, "f.txt", "a\nc")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")
	write(t, r, "f.txt", "a\nB\nc\nd")

	fd := diff.Parse(mustDiff(t, r, "f.txt", false))
	if _, err := fd.LinePatch(0, lineIndex(t, fd.Hunks[0], diff.Added, "B"), false); err != diff.ErrNoNewline {
		t.Fatalf("want ErrNoNewline, got %v", err)
	}
	// Staging the whole change still works.
	if err := r.ApplyToIndex(fd.HunkPatch(0), false); err != nil {
		t.Fatal(err)
	}
	if got := r.mustGit(t, "show", ":f.txt"); got != "a\nB\nc\nd" {
		t.Fatalf("index content = %q", got)
	}
}

// Before the first commit, unstaging a partly staged file used to fail with
// "staged content different from both the file and the HEAD".
func TestUnstagePartlyStagedFileBeforeFirstCommit(t *testing.T) {
	r := newRepo(t)
	write(t, r, "f.txt", "one\n")
	r.mustGit(t, "add", "f.txt")
	write(t, r, "f.txt", "one\ntwo\n")
	if err := r.UnstageFile(find(t, r, "f.txt")); err != nil {
		t.Fatal(err)
	}
	if f := find(t, r, "f.txt"); !f.Untracked {
		t.Fatalf("f.txt should be untracked again: %+v", f)
	}
	if b, _ := os.ReadFile(filepath.Join(r.Root, "f.txt")); string(b) != "one\ntwo\n" {
		t.Fatal("working file was modified")
	}
}
