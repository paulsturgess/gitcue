package git

import (
	"errors"
	"strings"
)

// Outgoing is what a push would add to the remote branch.
type Outgoing struct {
	Upstream string // e.g. origin/feature-b, or "" when the branch has never been pushed
	Base     string // the branch's base, whose changes are left out, or "" without one
	Combined Commit // the changes as one commit, compared with a tree rather than a parent commit
}

// Outgoing works out what a push would add to the upstream, leaving out what
// came from the branch's base. After rebasing onto a newer base, what was
// pushed is replayed onto the new fork point first, so the base's changes
// cancel out. A branch that's never been pushed is all outgoing.
func (r *Repo) Outgoing() (*Outgoing, error) {
	if !r.hasHead() {
		return nil, &UnavailableError{"There are no commits to push."}
	}
	if remotes, err := r.git("", "remote"); err != nil || strings.TrimSpace(remotes) == "" {
		return nil, &UnavailableError{"There's no remote to push to."}
	}
	base, err := r.BranchBase()
	var unavailable *UnavailableError
	if err != nil && !errors.As(err, &unavailable) {
		return nil, err
	}
	out, err := r.git("", "rev-parse", "--symbolic-full-name", "-q", "@{upstream}")
	upstream := strings.TrimSpace(out)
	if err != nil || upstream == "" {
		if base == nil {
			return nil, &UnavailableError{"There's no upstream branch to compare with."}
		}
		return &Outgoing{Base: base.Name, Combined: base.Combined}, nil
	}

	o := &Outgoing{Upstream: strings.TrimPrefix(strings.TrimPrefix(upstream, "refs/remotes/"), "refs/heads/")}
	var from string
	if base != nil {
		o.Base = base.Name
		from, err = r.replay(base, upstream)
	} else {
		from, err = r.git("", "merge-base", upstream, "HEAD")
	}
	if err != nil {
		return nil, err
	}
	from = strings.TrimSpace(from)
	trees, err := r.git("", "rev-parse", from+"^{tree}", "HEAD^{tree}")
	if err != nil {
		return nil, err
	}
	if t := strings.Fields(trees); len(t) == 2 && t[0] == t[1] {
		return nil, &UnavailableError{"Nothing to push: " + o.Upstream + " already has these changes."}
	}
	short, err := r.git("", "rev-parse", "--short", "HEAD")
	if err != nil {
		return nil, err
	}
	o.Combined = Commit{Hash: r.Head(), Short: strings.TrimSpace(short), Parents: []string{from}}
	return o, nil
}

// replay returns the tree upstream would have if it had been rebased onto
// where HEAD forks from base.
func (r *Repo) replay(base *BranchBase, upstream string) (string, error) {
	oldFork, err := r.git("", "merge-base", base.ref, upstream)
	if err != nil {
		return "", err
	}
	out, err := r.git("", "merge-tree", "--write-tree", "--merge-base="+strings.TrimSpace(oldFork),
		base.Combined.Parents[0], upstream)
	if exitCode(err) == 1 {
		return "", &UnavailableError{"What you've pushed conflicts with " + base.Name + ", so its changes can't be left out."}
	}
	if err != nil {
		return "", err
	}
	tree, _, _ := strings.Cut(out, "\n")
	return tree, nil
}
