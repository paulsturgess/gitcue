package git

import (
	"strconv"
	"strings"
	"time"
)

// Commit is one entry in the current branch's history.
type Commit struct {
	Hash, Short string
	Author      string
	Time        time.Time
	Parents     []string
	Subject     string
	Body        string // the description after the subject, if any
}

// Merge reports whether the commit has more than one parent.
func (c Commit) Merge() bool { return len(c.Parents) > 1 }

// CommitFile is a file changed by a commit.
type CommitFile struct {
	Path     string
	OrigPath string // previous path for renames and copies
	Status   byte   // as in `git diff --name-status`: 'M', 'A', 'D', 'R', ...
}

// Fields and records are separated by ASCII unit and record separators,
// which don't turn up in commit messages.
const logFormat = "%H%x1f%h%x1f%an%x1f%at%x1f%P%x1f%s%x1f%b%x1e"

// Log returns up to n commits reachable from HEAD, newest first, after
// skipping the first skip of them. A branch with no commits has none.
func (r *Repo) Log(skip, n int) ([]Commit, error) {
	if !r.hasHead() {
		return nil, nil
	}
	out, err := r.git("", "-c", "log.showSignature=false", "log", "--no-color",
		"--format="+logFormat, "--skip="+strconv.Itoa(skip), "-n", strconv.Itoa(n), "HEAD", "--")
	if err != nil {
		return nil, err
	}
	return parseLog(out), nil
}

func parseLog(out string) []Commit {
	var commits []Commit
	for _, rec := range strings.Split(out, "\x1e") {
		p := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(p) != 7 {
			continue
		}
		secs, _ := strconv.ParseInt(p[3], 10, 64)
		commits = append(commits, Commit{
			Hash: p[0], Short: p[1], Author: p[2], Time: time.Unix(secs, 0),
			Parents: strings.Fields(p[4]), Subject: p[5], Body: strings.TrimSpace(p[6]),
		})
	}
	return commits
}

// Head returns the hash HEAD points at, or "" before the first commit.
func (r *Repo) Head() string {
	out, err := r.git("", "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// Unpushed returns the hashes of commits on HEAD that haven't been pushed:
// those not on the branch's upstream or, without one, not on any remote
// branch. A repository with no remotes has nowhere to push, so has none.
//
// Commits from the branch's base don't count, nor do ones whose changes the
// upstream already has, so after rebasing onto a newer base only what's
// really new is unpushed.
func (r *Repo) Unpushed() (map[string]bool, error) {
	if !r.hasHead() {
		return nil, nil
	}
	remotes, err := r.git("", "remote")
	if err != nil || strings.TrimSpace(remotes) == "" {
		return nil, err
	}
	args := []string{"rev-list"}
	if b, _ := r.BranchBase(); b != nil {
		args = append(args, "^"+b.ref)
	}
	if _, err := r.git("", "rev-parse", "--verify", "-q", "@{upstream}"); err == nil {
		args = append(args, "--cherry-pick", "--right-only", "@{upstream}...HEAD")
	} else {
		args = append(args, "HEAD", "--not", "--remotes")
	}
	out, err := r.git("", args...)
	if err != nil {
		return nil, err
	}
	hashes := map[string]bool{}
	for _, h := range strings.Fields(out) {
		hashes[h] = true
	}
	return hashes, nil
}

// base is what a commit's changes are shown against: its first parent, or
// the empty tree for a root commit.
func (r *Repo) base(c Commit) (string, error) {
	if len(c.Parents) > 0 {
		return c.Parents[0], nil
	}
	return r.emptyTree()
}

// CommitFiles lists the files a commit changed, in path order.
func (r *Repo) CommitFiles(c Commit) ([]CommitFile, error) {
	base, err := r.base(c)
	if err != nil {
		return nil, err
	}
	out, err := r.git("", append(append([]string{}, diffConfig...), "diff", "--no-color", "--no-ext-diff", "-M", "--name-status", "-z", base, c.Hash, "--")...)
	if err != nil {
		return nil, err
	}
	return parseNameStatus(out), nil
}

func parseNameStatus(out string) []CommitFile {
	var files []CommitFile
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		status := fields[i]
		if status == "" {
			continue
		}
		f := CommitFile{Status: status[0], Path: fields[i+1]}
		if (f.Status == 'R' || f.Status == 'C') && i+2 < len(fields) {
			f.OrigPath, f.Path = f.Path, fields[i+2]
			i++
		}
		files = append(files, f)
	}
	return files
}

// CommitStat returns the number of lines a commit added and removed.
// Binary files don't count.
func (r *Repo) CommitStat(c Commit) (adds, dels int, err error) {
	base, err := r.base(c)
	if err != nil {
		return 0, 0, err
	}
	out, err := r.git("", append(append([]string{}, diffConfig...), "diff", "--no-color", "--no-ext-diff", "-M", "--numstat", base, c.Hash, "--")...)
	if err != nil {
		return 0, 0, err
	}
	for _, l := range strings.Split(out, "\n") {
		p := strings.SplitN(l, "\t", 3)
		if len(p) < 3 {
			continue
		}
		a, errA := strconv.Atoi(p[0])
		d, errD := strconv.Atoi(p[1])
		if errA == nil && errD == nil {
			adds, dels = adds+a, dels+d
		}
	}
	return adds, dels, nil
}

// CommitDiff returns the diff of one file in a commit.
func (r *Repo) CommitDiff(c Commit, f CommitFile) (string, error) {
	base, err := r.base(c)
	if err != nil {
		return "", err
	}
	args := append(append([]string{}, diffConfig...), "diff", "--no-color", "--no-ext-diff", "-U3", "-M", base, c.Hash, "--", f.Path)
	if f.OrigPath != "" {
		args = append(args, f.OrigPath)
	}
	return r.git("", args...)
}

// FileAt returns a file's content at a commit. ok is false when the commit
// has no such file.
func (r *Repo) FileAt(hash, path string) (text string, ok bool) {
	out, err := r.git("", "cat-file", "blob", hash+":"+path)
	return out, err == nil
}
