package browse

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/paulsturgess/gitcue/internal/git"
)

// Repo is one working tree shown in the repo picker: a repo directly under
// the root, or one of its worktrees.
type Repo struct {
	Name   string `json:"name"`
	Path   string `json:"-"`
	Branch string `json:"branch"`
	// WorktreeOf names the main repo when this working tree is a linked
	// worktree.
	WorktreeOf string `json:"worktreeOf,omitempty"`
	// CommitTime (Unix seconds) and CommitSubject describe the tree's
	// latest commit, for the repo picker.
	CommitTime    int64  `json:"commitTime,omitempty"`
	CommitSubject string `json:"commitSubject,omitempty"`
}

// gitEnv keeps the read-only server from taking index.lock while you
// commit, and makes git read a file called a* as only that file.
var gitEnv = []string{"GIT_OPTIONAL_LOCKS=0", "GIT_LITERAL_PATHSPECS=1"}

func gitRun(dir string, args ...string) (string, error) {
	return git.RunEnv(dir, gitEnv, args...)
}

// findRepos lists every git repo directly under root, each followed by its
// linked worktrees.
func findRepos(root string) ([]Repo, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var repos []Repo
	seen := map[string]bool{}
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		trees, err := worktrees(dir)
		if err != nil || len(trees) == 0 || seen[trees[0].path] {
			continue
		}
		main := repoName(root, trees[0].path, e.Name())
		for i, t := range trees {
			seen[t.path] = true
			r := Repo{Name: repoName(root, t.path, main), Path: t.path, Branch: t.branch}
			if i > 0 {
				r.WorktreeOf = main
			}
			repos = append(repos, r)
		}
	}
	addLastCommits(repos)
	return repos, nil
}

// addLastCommits fills in each tree's latest commit, asking git for every
// tree at once. A tree with no commits yet is left without one.
func addLastCommits(repos []Repo) {
	var wg sync.WaitGroup
	for i := range repos {
		wg.Go(func() {
			out, err := gitRun(repos[i].Path, "log", "-1", "--format=%ct%x00%s")
			if err != nil {
				return
			}
			when, subject, _ := strings.Cut(strings.TrimSpace(out), "\x00")
			repos[i].CommitTime, _ = strconv.ParseInt(when, 10, 64)
			repos[i].CommitSubject = subject
		})
	}
	wg.Wait()
}

type worktree struct {
	path   string
	branch string
}

// worktrees lists the working trees of the repo at dir, the main one first,
// leaving out bare entries and ones git would prune.
func worktrees(dir string) ([]worktree, error) {
	out, err := gitRun(dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var trees []worktree
	for _, block := range strings.Split(out, "\n\n") {
		var t worktree
		skip := false
		for _, line := range strings.Split(block, "\n") {
			key, value, _ := strings.Cut(line, " ")
			switch key {
			case "worktree":
				t.path = value
			case "branch":
				t.branch = strings.TrimPrefix(value, "refs/heads/")
			case "detached":
				t.branch = "(detached)"
			case "bare", "prunable":
				skip = true
			}
		}
		if t.path == "" || skip {
			continue
		}
		if _, err := os.Stat(t.path); err != nil {
			continue
		}
		trees = append(trees, t)
	}
	return trees, nil
}

// repoName is the repo's name in URLs: its path under root, or, for a
// working tree kept elsewhere, the main repo's name and the tree's folder.
func repoName(root, path, mainName string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return mainName + "@" + filepath.Base(path)
}

// fileList is a repo's browsable files, as git lists them.
type fileList struct {
	Files []string `json:"files"`
	// Ignored and IgnoredDirs hold the files git ignores, with each wholly
	// ignored folder listed once in IgnoredDirs. Empty unless --ignored is on.
	Ignored     []string `json:"ignored"`
	IgnoredDirs []string `json:"ignoredDirs"`

	listed      map[string]bool
	ignoredDirs map[string]bool
}

func listFiles(dir string, withIgnored bool) (*fileList, error) {
	out, err := gitRun(dir, "-c", "core.quotePath=false", "ls-files", "-z", "--deduplicate", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	deleted, err := gitRun(dir, "-c", "core.quotePath=false", "ls-files", "-z", "--deleted")
	if err != nil {
		return nil, err
	}
	gone := splitNUL(deleted)
	// A nested repo git doesn't track shows as its folder, ending in a slash.
	files := slices.DeleteFunc(splitNUL(out), func(p string) bool {
		_, found := slices.BinarySearch(gone, p)
		return found || strings.HasSuffix(p, "/")
	})
	l := &fileList{Files: files, Ignored: []string{}, IgnoredDirs: []string{}}
	if withIgnored {
		out, err := gitRun(dir, "-c", "core.quotePath=false", "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
		if err != nil {
			return nil, err
		}
		for _, p := range splitNUL(out) {
			if d, ok := strings.CutSuffix(p, "/"); ok {
				l.IgnoredDirs = append(l.IgnoredDirs, d)
			} else {
				l.Ignored = append(l.Ignored, p)
			}
		}
	}
	l.listed = map[string]bool{}
	for _, p := range slices.Concat(l.Files, l.Ignored) {
		l.listed[p] = true
	}
	l.ignoredDirs = map[string]bool{}
	for _, d := range l.IgnoredDirs {
		l.ignoredDirs[d] = true
	}
	return l, nil
}

// splitNUL splits git's NUL-separated paths, sorted.
func splitNUL(out string) []string {
	paths := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(paths) == 1 && paths[0] == "" {
		return []string{}
	}
	slices.Sort(paths)
	return paths
}

// allows reports whether path may be opened: a listed file, a wholly
// ignored folder, or anything inside one.
func (l *fileList) allows(path string) bool {
	if !isCleanPath(path) {
		return false
	}
	if l.listed[path] {
		return true
	}
	for dir := path; dir != "."; dir = filepath.Dir(dir) {
		if l.ignoredDirs[dir] {
			return true
		}
	}
	return false
}

// isCleanPath reports whether path is relative with no empty, "." or ".."
// segments, so a path can't name a file by a route outside its folder.
func isCleanPath(path string) bool {
	if path == "" {
		return false
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// searchable lists the files search reads: listed files, never what's
// inside ignored folders, and never logs.
func (l *fileList) searchable() []string {
	var paths []string
	for _, p := range slices.Concat(l.Files, l.Ignored) {
		if !isLog(p) {
			paths = append(paths, p)
		}
	}
	return paths
}

// isLog reports whether path is a log file: one search skips and the viewer
// shows from the end.
func isLog(path string) bool {
	return strings.HasSuffix(path, ".log") || strings.HasPrefix(path, "log/") || strings.Contains(path, "/log/")
}
