package git

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/paulsturgess/gitcue/internal/diff"
)

func TestLogAndCommitFiles(t *testing.T) {
	r := newRepo(t)
	if commits, err := r.Log(0, 10); err != nil || commits != nil || r.Head() != "" {
		t.Fatalf("a branch with no commits has no history: %v %v", commits, err)
	}

	write(t, r, "a.txt", strings.Join(numbered(10), "\n")+"\n")
	write(t, r, "gone.txt", "bye\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "init")
	r.mustGit(t, "mv", "a.txt", "b.txt")
	r.mustGit(t, "rm", "-q", "gone.txt")
	write(t, r, "new.txt", "one\ntwo\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "Second\n\nWith a description.\nOver two lines.")

	commits, err := r.Log(0, 10)
	if err != nil || len(commits) != 2 {
		t.Fatalf("log: %+v %v", commits, err)
	}
	c := commits[0]
	if c.Subject != "Second" || c.Body != "With a description.\nOver two lines." || c.Author != "Test" ||
		c.Hash != r.Head() || !strings.HasPrefix(c.Hash, c.Short) || len(c.Parents) != 1 || c.Time.IsZero() {
		t.Fatalf("newest commit = %+v", c)
	}
	if more, _ := r.Log(1, 10); len(more) != 1 || more[0].Subject != "init" {
		t.Fatalf("skipping one should leave the first commit: %+v", more)
	}

	files, err := r.CommitFiles(c)
	if err != nil {
		t.Fatal(err)
	}
	want := []CommitFile{{Path: "b.txt", OrigPath: "a.txt", Status: 'R'}, {Path: "gone.txt", Status: 'D'}, {Path: "new.txt", Status: 'A'}}
	if len(files) != len(want) {
		t.Fatalf("files = %+v", files)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Fatalf("file %d = %+v, want %+v", i, files[i], want[i])
		}
	}
	if adds, dels, err := r.CommitStat(c); err != nil || adds != 2 || dels != 1 {
		t.Fatalf("stat = +%d -%d %v", adds, dels, err)
	}
	raw, err := r.CommitDiff(c, files[0])
	if err != nil || !diff.Parse(raw).Renamed {
		t.Fatalf("rename diff: %v\n%s", err, raw)
	}
	if text, ok := r.FileAt(c.Hash, "new.txt"); !ok || text != "one\ntwo\n" {
		t.Fatalf("new.txt at the commit = %q", text)
	}

	// The root commit is shown against an empty tree.
	root := commits[1]
	files, err = r.CommitFiles(root)
	if err != nil || len(files) != 2 || files[0].Status != 'A' {
		t.Fatalf("root commit files = %+v %v", files, err)
	}
	if raw, err := r.CommitDiff(root, files[0]); err != nil || !diff.Parse(raw).NewFile {
		t.Fatalf("root diff: %v\n%s", err, raw)
	}
}

func TestUnpushed(t *testing.T) {
	r := newRepo(t)
	write(t, r, "a.txt", "a\n")
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", "one")
	if hashes, err := r.Unpushed(); err != nil || len(hashes) != 0 {
		t.Fatalf("without a remote nothing counts as unpushed: %v %v", hashes, err)
	}

	remote := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r.mustGit(t, "remote", "add", "origin", remote)
	if hashes, _ := r.Unpushed(); !hashes[r.Head()] {
		t.Fatal("a commit on no remote branch is unpushed")
	}
	r.mustGit(t, "push", "-q", "-u", "origin", "main")
	if hashes, _ := r.Unpushed(); len(hashes) != 0 {
		t.Fatalf("everything is pushed: %v", hashes)
	}

	write(t, r, "a.txt", "b\n")
	r.mustGit(t, "commit", "-qam", "two")
	if hashes, _ := r.Unpushed(); len(hashes) != 1 || !hashes[r.Head()] {
		t.Fatalf("only the new commit is ahead of the upstream: %v", hashes)
	}
}

// withRemote adds an empty bare repository as origin.
func withRemote(t *testing.T, r *Repo) {
	t.Helper()
	remote := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r.mustGit(t, "remote", "add", "origin", remote)
}

func TestUnpushedAfterRebase(t *testing.T) {
	r := newRepo(t)
	withRemote(t, r)
	commit(t, r, "a.txt", "a\n", "init")
	r.mustGit(t, "push", "-q", "-u", "origin", "main")
	r.mustGit(t, "switch", "-qc", "feature")
	commit(t, r, "f.txt", "f1\n", "f1")
	r.mustGit(t, "push", "-q", "-u", "origin", "feature")

	r.mustGit(t, "switch", "-q", "main")
	commit(t, r, "m.txt", "m\n", "main moves on")
	r.mustGit(t, "push", "-q")
	r.mustGit(t, "switch", "-q", "feature")
	r.mustGit(t, "rebase", "-q", "main")
	if hashes, err := r.Unpushed(); err != nil || len(hashes) != 0 {
		t.Fatalf("rebasing brings in main's commits and copies of pushed ones, none new: %v %v", hashes, err)
	}
	f2 := commit(t, r, "g.txt", "f2\n", "f2")
	if hashes, _ := r.Unpushed(); len(hashes) != 1 || !hashes[f2] {
		t.Fatalf("only the new commit is unpushed: %v", hashes)
	}

	// Never pushed: the branch's own commits, not main's.
	r.mustGit(t, "switch", "-q", "main")
	commit(t, r, "m.txt", "m2\n", "main, not pushed")
	r.mustGit(t, "switch", "-qc", "other")
	o1 := commit(t, r, "o.txt", "o\n", "o1")
	if hashes, _ := r.Unpushed(); len(hashes) != 1 || !hashes[o1] {
		t.Fatalf("only other's own commit is unpushed: %v", hashes)
	}
}
