package git

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// BranchBase is the branch the current one was made from.
type BranchBase struct {
	Name     string          // e.g. main, feature-a or origin/main
	ref      string          // its full name, e.g. refs/heads/main
	Commits  map[string]bool // the current branch's own commits, by hash
	Combined Commit          // those commits as one: from where the branch forked to HEAD
}

// UnavailableError explains why there's nothing to compare: the current
// branch has no base, say, or nothing to push.
type UnavailableError struct{ Reason string }

func (e *UnavailableError) Error() string { return e.Reason }

// branchBaseCache is the last BranchBase result, reused until a branch
// moves: checking that is much quicker than the guess.
type branchBaseCache struct {
	refs string // the branches it was worked out from
	base *BranchBase
	err  error
}

// BranchBase guesses the branch the current one was made from, as git doesn't
// record it: the other branch HEAD is fewest commits ahead of, skipping ones
// made from this one. Ties go to the default branch, then to local branches.
func (r *Repo) BranchBase() (*BranchBase, error) {
	refs, err := r.git("", "for-each-ref", "--format=%(HEAD)%(objectname) %(refname) %(symref) %(upstream)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	if r.baseCache.refs == refs && refs != "" {
		return r.baseCache.base, r.baseCache.err
	}
	b, err := r.findBranchBase()
	var none *UnavailableError
	if err == nil || errors.As(err, &none) {
		r.baseCache = branchBaseCache{refs, b, err}
	}
	return b, err
}

func (r *Repo) findBranchBase() (*BranchBase, error) {
	out, err := r.git("", "branch", "--show-current")
	cur := strings.TrimSpace(out)
	if err != nil || cur == "" || !r.hasHead() {
		return nil, &UnavailableError{"HEAD isn't on a branch with commits, so there are no branch commits to combine."}
	}
	def := r.defaultBranch()
	if cur == def {
		return nil, &UnavailableError{cur + " is the default branch: the branch diff is for branches made from it."}
	}
	// ahead-behind counts for every branch in one walk: one git command per
	// branch is far too slow in a repository with a long history and many.
	refs, err := r.git("", "for-each-ref", "--format=%(refname)%00%(refname:short)%00%(symref)%00%(ahead-behind:HEAD)", "refs/heads", "refs/remotes")
	if err != nil {
		if strings.Contains(err.Error(), "ahead-behind") {
			return nil, &UnavailableError{"The branch diff needs git 2.41 or later."}
		}
		return nil, err
	}
	upstream, _ := r.git("", "rev-parse", "--symbolic-full-name", "-q", "@{upstream}")
	upstream = strings.TrimSpace(upstream)

	var cands []baseCandidate
	others := false
	for _, line := range strings.Split(strings.TrimSpace(refs), "\n") {
		p := strings.Split(line, "\x00")
		if len(p) != 4 || p[2] != "" || p[0] == "refs/heads/"+cur || p[0] == upstream {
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
		counts := strings.Fields(p[3]) // its commits HEAD lacks, then HEAD's it lacks
		if len(counts) != 2 {
			continue
		}
		ahead, _ := strconv.Atoi(counts[1])
		if ahead == 0 { // HEAD is already on it, so it can't be where HEAD came from
			continue
		}
		rank := 0
		if name != def {
			rank = 1
		}
		if remote {
			rank += 2
		}
		cands = append(cands, baseCandidate{p[0], p[1], ahead, rank})
	}
	switch {
	case !others:
		return nil, &UnavailableError{"There's no other branch to compare " + cur + " with."}
	case len(cands) == 0:
		return nil, &UnavailableError{cur + " has no commits that aren't on another branch."}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		return a.ahead < b.ahead || a.ahead == b.ahead && a.rank < b.rank
	})

	pastTips := r.pastTips(cur)
	firstFork := ""
	for _, c := range cands {
		fork, err := r.git("", "merge-base", c.ref, "HEAD")
		if err != nil {
			return nil, err
		}
		fork = strings.TrimSpace(fork)
		if !pastTips[fork] {
			return r.branchBase(c, fork)
		}
		if firstFork == "" {
			firstFork = fork
		}
	}
	// Every candidate looks made from this branch: the reflog may be
	// misleading, after a reset say, so ignore it.
	return r.branchBase(cands[0], firstFork)
}

type baseCandidate struct {
	ref, name string
	ahead     int // commits HEAD is ahead of it
	rank      int // lower wins a tie
}

// pastTips are the commits a branch has pointed at since it was made, from
// its reflog. A branch forking at one was made from this one, so isn't its
// base. The commit it was made at isn't one: that's where its base is.
func (r *Repo) pastTips(branch string) map[string]bool {
	out, _ := r.git("", "reflog", "show", "--format=%H", "refs/heads/"+branch, "--")
	hashes := strings.Fields(out)
	tips := map[string]bool{}
	for _, h := range hashes[:max(len(hashes)-1, 0)] {
		tips[h] = true
	}
	return tips
}

func (r *Repo) branchBase(c baseCandidate, fork string) (*BranchBase, error) {
	hashes, err := r.git("", "rev-list", c.ref+"..HEAD")
	if err != nil {
		return nil, err
	}
	short, err := r.git("", "rev-parse", "--short", "HEAD")
	if err != nil {
		return nil, err
	}
	b := &BranchBase{Name: c.name, ref: c.ref, Commits: map[string]bool{}}
	for _, h := range strings.Fields(hashes) {
		b.Commits[h] = true
	}
	b.Combined = Commit{Hash: r.Head(), Short: strings.TrimSpace(short), Parents: []string{fork}}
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

// WorkingTree writes a tree of the working tree as committing everything
// would leave it, untracked files included, so the branch diff can show
// uncommitted changes. A copy of the index takes the add, not the real one.
func (r *Repo) WorkingTree() (string, error) {
	index, err := r.git("", "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "gitcue-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "index")
	// Starting from the real index lets git skip files it knows are unchanged.
	if data, err := os.ReadFile(strings.TrimSpace(index)); err == nil {
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return "", err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + tmp}
	if _, err := runEnv(r.Root, "", env, "add", "-A"); err != nil {
		return "", err
	}
	tree, err := runEnv(r.Root, "", env, "write-tree")
	return strings.TrimSpace(tree), err
}
