// Package git is a thin wrapper around the git command line.
//
// Everything shells out to the real git binary so behaviour (hooks, config,
// the index) matches what you'd get typing the commands yourself.
package git

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Repo is a git working tree.
type Repo struct {
	Root string
	// Env is added to the environment of every git command run for the repo.
	Env []string

	baseCache branchBaseCache
}

// Error is a failed git command. Msg is git's own error output.
type Error struct {
	Args []string
	Msg  string
	Err  error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

// Open finds the repository containing dir.
func Open(dir string) (*Repo, error) {
	out, err := run(dir, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	return &Repo{Root: strings.TrimSpace(out)}, nil
}

// diffConfig overrides user settings that would change diff output in ways
// that break parsing it or feeding it back to `git apply`.
var diffConfig = []string{
	"-c", "diff.noprefix=false",
	"-c", "diff.mnemonicPrefix=false",
	"-c", "diff.relative=false",
	"-c", "diff.suppressBlankEmpty=false",
	"-c", "core.quotePath=false",
}

// Run runs git in dir and returns its standard output.
func Run(dir string, args ...string) (string, error) {
	return run(dir, "", args...)
}

// RunEnv is Run with env added to git's environment.
func RunEnv(dir string, env []string, args ...string) (string, error) {
	return runEnv(dir, "", env, args...)
}

func run(dir, stdin string, args ...string) (string, error) {
	return runEnv(dir, stdin, nil, args...)
}

// runEnv is run with env added to git's environment.
func runEnv(dir, stdin string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), &Error{Args: args, Msg: msg, Err: err}
	}
	return stdout.String(), nil
}

func (r *Repo) git(stdin string, args ...string) (string, error) {
	return runEnv(r.Root, stdin, r.Env, args...)
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// Branch returns the current branch name, or a description of a detached HEAD.
func (r *Repo) Branch() string {
	if out, err := r.git("", "branch", "--show-current"); err == nil {
		if b := strings.TrimSpace(out); b != "" {
			return b
		}
	}
	if out, err := r.git("", "rev-parse", "--short", "HEAD"); err == nil {
		return "detached at " + strings.TrimSpace(out)
	}
	return "unknown"
}

func (r *Repo) hasHead() bool {
	_, err := r.git("", "rev-parse", "--verify", "-q", "HEAD")
	return err == nil
}

// File is one entry from `git status`.
type File struct {
	Path      string
	OrigPath  string // previous path for renames and copies
	X, Y      byte   // index and worktree status codes; '.' means unchanged
	Untracked bool
	Unmerged  bool
}

// Staged reports whether the file has changes in the index.
func (f File) Staged() bool { return !f.Untracked && !f.Unmerged && f.X != '.' }

// Unstaged reports whether the file has changes in the working tree.
func (f File) Unstaged() bool { return f.Untracked || f.Unmerged || f.Y != '.' }

// Status lists changed files, sorted by path.
func (r *Repo) Status() ([]File, error) {
	out, err := r.git("", "--no-optional-locks", "status", "--porcelain=v2", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	files := parseStatus(out)
	// git lists tracked files before untracked ones, so staging a new file
	// would move it. A single path order keeps the list stable.
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func parseStatus(out string) []File {
	var files []File
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		rec := fields[i]
		if len(rec) < 2 {
			continue
		}
		switch rec[0] {
		case '1': // 1 XY sub mH mI mW hH hI path
			p := strings.SplitN(rec, " ", 9)
			if len(p) == 9 {
				files = append(files, File{Path: p[8], X: p[1][0], Y: p[1][1]})
			}
		case '2': // 2 XY sub mH mI mW hH hI Xscore path NUL origPath
			p := strings.SplitN(rec, " ", 10)
			if len(p) == 10 {
				f := File{Path: p[9], X: p[1][0], Y: p[1][1]}
				if i+1 < len(fields) {
					f.OrigPath = fields[i+1]
					i++
				}
				files = append(files, f)
			}
		case 'u': // u XY sub m1 m2 m3 mW h1 h2 h3 path
			p := strings.SplitN(rec, " ", 11)
			if len(p) == 11 {
				files = append(files, File{Path: p[10], X: 'U', Y: 'U', Unmerged: true})
			}
		case '?':
			files = append(files, File{Path: rec[2:], X: '?', Y: '?', Untracked: true})
		}
	}
	return files
}

// Diff returns the unified diff for one file: index vs HEAD when staged,
// working tree vs index otherwise.
func (r *Repo) Diff(f File, staged bool) (string, error) {
	args := append([]string{}, diffConfig...)
	if f.Untracked {
		args = append(args, "diff", "--no-index", "--no-color", "--no-ext-diff", "--", os.DevNull, f.Path)
		out, err := r.git("", args...)
		if exitCode(err) == 1 { // --no-index exits 1 when the files differ
			err = nil
		}
		return out, err
	}
	args = append(args, "diff", "--no-color", "--no-ext-diff", "-U3")
	if staged {
		args = append(args, "--cached", "-M", "--", f.Path)
		if f.OrigPath != "" {
			args = append(args, f.OrigPath)
		}
	} else {
		args = append(args, "--", f.Path)
	}
	return r.git("", args...)
}

// DiffHead returns the diff from the last commit to the working tree: every
// change, staged or not. Before the first commit it diffs against an empty tree.
func (r *Repo) DiffHead(f File) (string, error) {
	if f.Untracked {
		return r.Diff(f, false)
	}
	base := "HEAD"
	if !r.hasHead() {
		tree, err := r.emptyTree()
		if err != nil {
			return "", err
		}
		base = tree
	}
	args := append(append([]string{}, diffConfig...), "diff", "--no-color", "--no-ext-diff", "-U3", "-M", base, "--", f.Path)
	if f.OrigPath != "" {
		args = append(args, f.OrigPath)
	}
	return r.git("", args...)
}

// emptyTree returns the hash of the empty tree, to diff against when there's
// no commit to compare with.
func (r *Repo) emptyTree() (string, error) {
	out, err := r.git("", "hash-object", "-t", "tree", os.DevNull)
	return strings.TrimSpace(out), err
}

// StageState says how much of a file's change is staged.
type StageState int

const (
	NotStaged StageState = iota
	PartlyStaged
	FullyStaged
)

// State reports how much of the file's change is staged.
func (f File) State() StageState {
	switch {
	case !f.Staged():
		return NotStaged
	case f.Y == '.':
		return FullyStaged
	}
	return PartlyStaged
}

// NewSideText returns the full content of the "after" side of Diff, used to
// show unchanged lines between hunks. ok is false when there is no such file.
func (r *Repo) NewSideText(f File, staged bool) (text string, ok bool) {
	if staged {
		out, err := r.git("", "cat-file", "blob", ":"+f.Path)
		return out, err == nil
	}
	b, err := os.ReadFile(filepath.Join(r.Root, f.Path))
	return string(b), err == nil
}

// StageFile adds all of a file's changes (including deletion) to the index.
func (r *Repo) StageFile(f File) error {
	_, err := r.git("", "add", "-A", "--", f.Path)
	return err
}

// StageEmpty adds an untracked file to the index with empty content, so that
// its lines can then be staged one at a time like any other change.
func (r *Repo) StageEmpty(f File) error {
	info, err := os.Lstat(filepath.Join(r.Root, f.Path))
	if err != nil {
		return err
	}
	blob, err := r.git("", "hash-object", "-w", "--stdin")
	if err != nil {
		return err
	}
	mode := "100644"
	if info.Mode()&0o111 != 0 {
		mode = "100755"
	}
	_, err = r.git("", "update-index", "--add", "--cacheinfo", mode+","+strings.TrimSpace(blob)+","+f.Path)
	return err
}

// IsEmptyInIndex reports whether a file's staged content is empty.
func (r *Repo) IsEmptyInIndex(path string) bool {
	out, err := r.git("", "cat-file", "-s", ":"+path)
	return err == nil && strings.TrimSpace(out) == "0"
}

// UnstageFile removes all of a file's changes from the index.
func (r *Repo) UnstageFile(f File) error {
	paths := []string{f.Path}
	if f.OrigPath != "" {
		paths = append(paths, f.OrigPath)
	}
	var err error
	if r.hasHead() {
		_, err = r.git("", append([]string{"restore", "--staged", "--"}, paths...)...)
	} else {
		// No commits yet, so nothing to restore from: drop it from the index.
		// -f with --cached only touches the index, never the working file.
		_, err = r.git("", append([]string{"rm", "--cached", "-f", "-q", "-r", "--"}, paths...)...)
	}
	return err
}

// ApplyToIndex applies a patch to the index only, leaving the working tree
// alone. With reverse, the patch is un-applied (used to unstage).
func (r *Repo) ApplyToIndex(patch string, reverse bool) error {
	args := []string{"apply", "--cached", "--whitespace=nowarn"}
	if reverse {
		args = append(args, "--reverse")
	}
	_, err := r.git(patch, append(args, "-")...)
	return err
}

// Commit commits the index and returns the new commit's short hash.
func (r *Repo) Commit(title, body string) (string, error) {
	msg := strings.TrimSpace(title)
	if b := strings.TrimSpace(body); b != "" {
		msg += "\n\n" + b
	}
	if _, err := r.git(msg+"\n", "commit", "-F", "-"); err != nil {
		return "", err
	}
	out, err := r.git("", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(out), err
}
