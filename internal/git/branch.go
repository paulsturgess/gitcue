package git

import (
	"strconv"
	"strings"
)

// BranchBase is the branch the current one was made from.
type BranchBase struct {
	Name     string          // e.g. main, feature-a or origin/main
	Commits  map[string]bool // the current branch's own commits, by hash
	Combined Commit          // those commits as one: from where the branch forked to HEAD
}

// NoBaseError explains why the current branch has no base to compare with.
type NoBaseError struct{ Reason string }

func (e *NoBaseError) Error() string { return e.Reason }

// BranchBase guesses which branch the current one was made from, since git
// doesn't record it: the other branch, local or remote, that HEAD is fewest
// commits ahead of, leaving out branches made from this one. Ties go to the
// default branch, then to local branches.
func (r *Repo) BranchBase() (*BranchBase, error) {
	out, err := r.git("", "branch", "--show-current")
	cur := strings.TrimSpace(out)
	if err != nil || cur == "" || !r.hasHead() {
		return nil, &NoBaseError{"HEAD isn't on a branch with commits, so there are no branch commits to combine."}
	}
	def := r.defaultBranch()
	if cur == def {
		return nil, &NoBaseError{cur + " is the default branch: the branch diff is for branches made from it."}
	}
	refs, err := r.git("", "for-each-ref", "--format=%(refname)%00%(refname:short)%00%(symref)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	upstream, _ := r.git("", "rev-parse", "--symbolic-full-name", "-q", "@{upstream}")
	upstream = strings.TrimSpace(upstream)
	pastTips := r.pastTips(cur)

	var cands []baseCandidate
	others := false
	for _, line := range strings.Split(strings.TrimSpace(refs), "\n") {
		p := strings.Split(line, "\x00")
		if len(p) != 3 || p[2] != "" || p[0] == "refs/heads/"+cur || p[0] == upstream {
			continue
		}
		name, remote := p[1], strings.HasPrefix(p[0], "refs/remotes/")
		if remote {
			_, name, _ = strings.Cut(p[1], "/")
		}
		if name == cur { // the branch itself, pushed somewhere
			continue
		}
		others = true
		out, err := r.git("", "rev-list", "--count", p[0]+"..HEAD")
		if err != nil {
			return nil, err
		}
		ahead, _ := strconv.Atoi(strings.TrimSpace(out))
		if ahead == 0 { // HEAD is already on it, so it can't be where HEAD came from
			continue
		}
		fork, err := r.git("", "merge-base", p[0], "HEAD")
		if err != nil {
			return nil, err
		}
		rank := 0
		if name != def {
			rank = 1
		}
		if remote {
			rank += 2
		}
		cands = append(cands, baseCandidate{p[1], ahead, rank, pastTips[strings.TrimSpace(fork)]})
	}
	best := pickBase(cands, false)
	if best == "" {
		// Every candidate looks made from this branch: the reflog may be
		// misleading, after a reset say, so ignore it.
		best = pickBase(cands, true)
	}
	switch {
	case !others:
		return nil, &NoBaseError{"There's no other branch to compare " + cur + " with."}
	case best == "":
		return nil, &NoBaseError{cur + " has no commits that aren't on another branch."}
	}
	return r.branchBase(best)
}

type baseCandidate struct {
	name  string
	ahead int  // commits HEAD is ahead of it
	rank  int  // lower wins a tie
	child bool // it forks from a commit this branch was once at, so was made from it
}

func pickBase(cands []baseCandidate, withChildren bool) string {
	var best *baseCandidate
	for i, c := range cands {
		if c.child && !withChildren {
			continue
		}
		if best == nil || c.ahead < best.ahead || c.ahead == best.ahead && c.rank < best.rank {
			best = &cands[i]
		}
	}
	if best == nil {
		return ""
	}
	return best.name
}

// pastTips are the commits a branch has pointed at since it was made, from
// its reflog. The commit it was made at isn't one: that's where its base is.
func (r *Repo) pastTips(branch string) map[string]bool {
	out, _ := r.git("", "reflog", "show", "--format=%H", "refs/heads/"+branch, "--")
	hashes := strings.Fields(out)
	tips := map[string]bool{}
	for _, h := range hashes[:max(len(hashes)-1, 0)] {
		tips[h] = true
	}
	return tips
}

func (r *Repo) branchBase(name string) (*BranchBase, error) {
	fork, err := r.git("", "merge-base", name, "HEAD")
	if err != nil {
		return nil, err
	}
	hashes, err := r.git("", "rev-list", name+"..HEAD")
	if err != nil {
		return nil, err
	}
	short, err := r.git("", "rev-parse", "--short", "HEAD")
	if err != nil {
		return nil, err
	}
	b := &BranchBase{Name: name, Commits: map[string]bool{}}
	for _, h := range strings.Fields(hashes) {
		b.Commits[h] = true
	}
	b.Combined = Commit{Hash: r.Head(), Short: strings.TrimSpace(short), Parents: []string{strings.TrimSpace(fork)}}
	return b, nil
}

// defaultBranch is the branch others are usually made from: the one origin's
// HEAD points at, else main or master.
func (r *Repo) defaultBranch() string {
	if out, err := r.git("", "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if _, name, ok := strings.Cut(strings.TrimSpace(out), "/"); ok {
			return name
		}
	}
	for _, name := range []string{"main", "master"} {
		for _, ref := range []string{"refs/heads/" + name, "refs/remotes/origin/" + name} {
			if _, err := r.git("", "rev-parse", "--verify", "-q", ref); err == nil {
				return name
			}
		}
	}
	return ""
}
