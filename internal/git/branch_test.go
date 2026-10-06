package git

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func commit(t *testing.T, r *Repo, name, content, msg string) string {
	t.Helper()
	write(t, r, name, content)
	r.mustGit(t, "add", ".")
	r.mustGit(t, "commit", "-qm", msg)
	return r.Head()
}

func noBase(t *testing.T, r *Repo, why string) {
	t.Helper()
	b, err := r.BranchBase()
	var nb *UnavailableError
	if !errors.As(err, &nb) {
		t.Fatalf("%s: want a UnavailableError, got %+v %v", why, b, err)
	}
}

func TestBranchBase(t *testing.T) {
	r := newRepo(t)
	noBase(t, r, "no commits")
	commit(t, r, "a.txt", "one\n", "init")
	noBase(t, r, "on the default branch")
	r.mustGit(t, "switch", "-qc", "lonely")
	r.mustGit(t, "branch", "-qD", "main")
	noBase(t, r, "no other branch")
	r.mustGit(t, "switch", "-qc", "main")
	r.mustGit(t, "branch", "-qD", "lonely")

	r.mustGit(t, "branch", "-q", "other") // same commit as main: a tie
	r.mustGit(t, "switch", "-qc", "feature-a")
	noBase(t, r, "no commits of its own")
	a1 := commit(t, r, "a.txt", "two\n", "a1")
	b, err := r.BranchBase()
	if err != nil || b.Name != "main" || len(b.Commits) != 1 || !b.Commits[a1] {
		t.Fatalf("feature-a should be one commit on main, preferred over other: %+v %v", b, err)
	}

	// A branch made from feature-a, whose two commits edit the same line.
	r.mustGit(t, "switch", "-qc", "feature-b")
	b1 := commit(t, r, "a.txt", "three\n", "b1")
	b2 := commit(t, r, "a.txt", "four\n", "b2")
	r.mustGit(t, "switch", "-q", "main")
	commit(t, r, "main.txt", "moved on\n", "main moves on")
	r.mustGit(t, "switch", "-qc", "feature-c", "feature-b") // made from feature-b, so ahead of it
	commit(t, r, "c.txt", "c\n", "c1")
	r.mustGit(t, "switch", "-q", "feature-b")

	b, err = r.BranchBase()
	if err != nil || b.Name != "feature-a" || len(b.Commits) != 2 || !b.Commits[b1] || !b.Commits[b2] {
		t.Fatalf("feature-b should be two commits on feature-a: %+v %v", b, err)
	}
	if b.Combined.Hash != b2 || b.Combined.Parents[0] != a1 || !strings.HasPrefix(b2, b.Combined.Short) {
		t.Fatalf("combined should run from feature-a to HEAD: %+v", b.Combined)
	}
	files, err := r.CommitFiles(b.Combined)
	if err != nil || len(files) != 1 || files[0].Path != "a.txt" {
		t.Fatalf("combined files = %+v %v", files, err)
	}
	raw, err := r.CommitDiff(b.Combined, files[0])
	if err != nil || !strings.Contains(raw, "-two\n+four\n") || strings.Contains(raw, "three") {
		t.Fatalf("the combined diff should go straight from feature-a to the last commit:\n%s", raw)
	}

	// Its own pushed copy isn't a base, even when behind it.
	remote := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r.mustGit(t, "remote", "add", "origin", remote)
	r.mustGit(t, "push", "-q", "-u", "origin", "feature-b")
	commit(t, r, "b.txt", "b\n", "b3")
	if b, err := r.BranchBase(); err != nil || b.Name != "feature-a" {
		t.Fatalf("origin/feature-b shouldn't count as a base: %+v %v", b, err)
	}

	r.mustGit(t, "switch", "-q", "--detach")
	noBase(t, r, "detached HEAD")
}

func TestBranchBaseCached(t *testing.T) {
	r := newRepo(t)
	commit(t, r, "a.txt", "one\n", "init")
	r.mustGit(t, "switch", "-qc", "feature")
	commit(t, r, "a.txt", "two\n", "f1")
	first, err := r.BranchBase()
	if again, _ := r.BranchBase(); err != nil || again != first {
		t.Fatal("nothing moved, so the base should be reused")
	}
	commit(t, r, "a.txt", "three\n", "f2")
	if b, _ := r.BranchBase(); b == first || len(b.Commits) != 2 {
		t.Fatalf("a new commit should be counted: %+v", b)
	}
	r.mustGit(t, "switch", "-q", "main")
	noBase(t, r, "switching to main, with no branch moving")
}

func TestWorkingTree(t *testing.T) {
	r := newRepo(t)
	commit(t, r, "a.txt", "one\n", "init")
	commit(t, r, "gone.txt", "gone\n", "add gone")
	r.mustGit(t, "switch", "-qc", "feature")
	commit(t, r, "b.txt", "b\n", "b")
	write(t, r, "a.txt", "two\n")     // unstaged
	r.mustGit(t, "rm", "-q", "b.txt") // staged
	write(t, r, "new.txt", "new\n")   // untracked
	write(t, r, ".gitignore", "ignored.txt\n")
	write(t, r, "ignored.txt", "ignored\n")
	before := r.mustGit(t, "status", "--porcelain")

	tree, err := r.WorkingTree()
	if err != nil {
		t.Fatal(err)
	}
	files, err := r.CommitFiles(Commit{Hash: tree, Parents: []string{"main"}})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, f := range files {
		got = append(got, string(f.Status)+" "+f.Path)
	}
	if want := "A .gitignore,M a.txt,A new.txt"; strings.Join(got, ",") != want {
		t.Errorf("the working tree against main should be %s, got %s", want, strings.Join(got, ","))
	}
	if after := r.mustGit(t, "status", "--porcelain"); after != before {
		t.Errorf("the real index shouldn't change:\n%s\nbecame\n%s", before, after)
	}
}
