package git

import (
	"errors"
	"testing"
)

func outgoingFiles(t *testing.T, r *Repo) (*Outgoing, []string) {
	t.Helper()
	o, err := r.Outgoing()
	if err != nil {
		t.Fatal(err)
	}
	files, err := r.CommitFiles(o.Combined)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	return o, paths
}

func unavailable(t *testing.T, r *Repo, why string) {
	t.Helper()
	o, err := r.Outgoing()
	var u *UnavailableError
	if !errors.As(err, &u) {
		t.Fatalf("%s: want an UnavailableError, got %+v %v", why, o, err)
	}
}

func TestOutgoing(t *testing.T) {
	r := newRepo(t)
	commit(t, r, "a.txt", "a\n", "init")
	unavailable(t, r, "no remote")
	withRemote(t, r)
	r.mustGit(t, "push", "-q", "-u", "origin", "main")
	unavailable(t, r, "nothing to push")

	// On main, it's what's ahead of origin/main.
	commit(t, r, "a.txt", "b\n", "main ahead")
	if o, files := outgoingFiles(t, r); o.Upstream != "origin/main" || o.Base != "" || len(files) != 1 || files[0] != "a.txt" {
		t.Fatalf("main's outgoing = %+v %v", o, files)
	}
	r.mustGit(t, "push", "-q")

	// Never pushed: the whole branch.
	r.mustGit(t, "switch", "-qc", "feature")
	commit(t, r, "f.txt", "f1\n", "f1")
	if o, files := outgoingFiles(t, r); o.Upstream != "" || o.Base != "main" || len(files) != 1 || files[0] != "f.txt" {
		t.Fatalf("an unpushed branch's outgoing = %+v %v", o, files)
	}
	r.mustGit(t, "push", "-q", "-u", "origin", "feature")
	unavailable(t, r, "feature pushed")

	// Rebased onto a newer main, with one new commit: main's change is left out.
	r.mustGit(t, "switch", "-q", "main")
	commit(t, r, "m.txt", "m\n", "main moves on")
	r.mustGit(t, "push", "-q")
	r.mustGit(t, "switch", "-q", "feature")
	r.mustGit(t, "rebase", "-q", "main")
	unavailable(t, r, "rebased, nothing new")
	commit(t, r, "g.txt", "f2\n", "f2")
	if o, files := outgoingFiles(t, r); o.Upstream != "origin/feature" || o.Base != "main" || len(files) != 1 || files[0] != "g.txt" {
		t.Fatalf("after a rebase, only the new commit is outgoing: %+v %v", o, files)
	}
	raw, err := r.CommitDiff(r.mustOutgoing(t).Combined, CommitFile{Path: "g.txt", Status: 'A'})
	if err != nil || raw == "" {
		t.Fatalf("diff against the replayed tree: %v %q", err, raw)
	}

	// A rebase that had to resolve a conflict with main can't be untangled.
	r.mustGit(t, "push", "-q", "-f")
	r.mustGit(t, "switch", "-q", "main")
	commit(t, r, "f.txt", "main's f\n", "main edits f")
	r.mustGit(t, "switch", "-q", "feature")
	if _, err := r.git("", "rebase", "-q", "main"); err == nil {
		t.Fatal("the rebase should stop at the conflict")
	}
	write(t, r, "f.txt", "resolved\n")
	r.mustGit(t, "add", "f.txt")
	r.mustGit(t, "-c", "core.editor=true", "rebase", "--continue")
	unavailable(t, r, "conflicts with main")
}

func (r *Repo) mustOutgoing(t *testing.T) *Outgoing {
	t.Helper()
	o, err := r.Outgoing()
	if err != nil {
		t.Fatal(err)
	}
	return o
}
