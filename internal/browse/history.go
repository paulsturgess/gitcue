package browse

import (
	"bytes"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// uncommitted is the hash git blame gives lines that aren't committed yet.
const uncommitted = "0000000000000000000000000000000000000000"

var fullHash = regexp.MustCompile(`^[0-9a-f]{40}$`)

// commit is what the viewer shows of a commit: on a blamed line, in the
// file's header and in the card that opens over either.
type commit struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	You     bool   `json:"you"`
	Time    int64  `json:"time"`
	Subject string `json:"subject"`
	// Body is the rest of the message, rendered as Markdown. Only the
	// commit endpoint fills it in.
	Body string `json:"body,omitempty"`
}

// repoStatus is what the viewer needs about a repo besides its files.
type repoStatus struct {
	// GitHub is the repo's page on GitHub, when origin is there.
	GitHub string `json:"github,omitempty"`
	// Ref is the branch GitHub links point at: this tree's branch when
	// origin has it, otherwise origin's default branch.
	Ref string `json:"ref,omitempty"`
	// Changes maps each changed path to M (modified), A (added) or U
	// (untracked).
	Changes map[string]string `json:"changes"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repo(r.URL.Query().Get("repo"))
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("no such repo"))
		return
	}
	out, err := gitRun(repo.Path, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	st := repoStatus{Changes: parseStatus(out), GitHub: gitHubURL(repo.Path)}
	if st.GitHub != "" {
		st.Ref = remoteRef(repo.Path, repo.Branch)
	}
	writeJSON(w, st)
}

// handleUncommitted counts a tree's uncommitted changes for the repo list,
// deleted files included, since those are uncommitted work too.
func (s *Server) handleUncommitted(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repo(r.URL.Query().Get("repo"))
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("no such repo"))
		return
	}
	out, err := gitRun(repo.Path, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, struct {
		Count int `json:"count"`
	}{strings.Count(out, "\x00")})
}

// parseStatus reads git status --porcelain=v1 -z. Deleted files aren't in
// the file tree, so they're left out.
func parseStatus(out string) map[string]string {
	changes := map[string]string{}
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) < 4 {
			continue
		}
		xy, p := entry[:2], entry[3:]
		switch {
		case xy == "??":
			changes[p] = "U"
		case strings.Contains(xy, "D"):
		case xy[0] == 'A':
			changes[p] = "A"
		default:
			changes[p] = "M"
		}
	}
	return changes
}

var gitHubRemote = regexp.MustCompile(`^(?:https://|ssh://git@|git@)github\.com[:/]([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

// gitHubURL returns origin's page on GitHub, or "" when origin is elsewhere.
func gitHubURL(repoPath string) string {
	out, err := gitRun(repoPath, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	m := gitHubRemote.FindStringSubmatch(strings.TrimSpace(out))
	if m == nil {
		return ""
	}
	return "https://github.com/" + m[1]
}

func remoteRef(repoPath, branch string) string {
	if branch != "" {
		if _, err := gitRun(repoPath, "rev-parse", "--verify", "-q", "refs/remotes/origin/"+branch); err == nil {
			return branch
		}
	}
	out, err := gitRun(repoPath, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "origin/")
}

// blame is a file's lines, each the index of the commit that last changed
// it, with those commits. Committed is false when git can't blame the
// file, as for one that was never committed.
type blame struct {
	Committed bool     `json:"committed"`
	Commits   []commit `json:"commits"`
	Lines     []int    `json:"lines"`
}

func (s *Server) handleBlame(w http.ResponseWriter, r *http.Request) {
	o, ok := s.open(w, r)
	if !ok {
		return
	}
	o.Close()
	out, err := gitRun(o.repo.Path, "blame", "--porcelain", "--", o.path)
	if err != nil {
		writeJSON(w, blame{Commits: []commit{}, Lines: []int{}})
		return
	}
	writeJSON(w, parseBlame(out, currentUser(o.repo.Path)))
}

// parseBlame reads git blame --porcelain, which describes each commit only
// the first time one of its lines appears.
func parseBlame(out string, me user) blame {
	b := blame{Committed: true, Commits: []commit{}, Lines: []int{}}
	index := map[string]int{}
	current, line := -1, 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "\t") {
			if current >= 0 && line > 0 {
				for len(b.Lines) < line {
					b.Lines = append(b.Lines, -1)
				}
				b.Lines[line-1] = current
			}
			continue
		}
		key, value, _ := strings.Cut(l, " ")
		if fullHash.MatchString(key) {
			fields := strings.Fields(value)
			line = 0
			if len(fields) >= 2 {
				line, _ = strconv.Atoi(fields[1])
			}
			i, seen := index[key]
			if !seen {
				i = len(b.Commits)
				index[key] = i
				b.Commits = append(b.Commits, commit{Hash: key})
			}
			current = i
			continue
		}
		if current < 0 {
			continue
		}
		c := &b.Commits[current]
		switch key {
		case "author":
			c.Author = value
			c.You = c.You || me.is(value, "")
		case "author-mail":
			c.You = c.You || me.is("", strings.Trim(value, "<>"))
		case "author-time":
			c.Time, _ = strconv.ParseInt(value, 10, 64)
		case "summary":
			c.Subject = value
		}
	}
	for i := range b.Commits {
		if b.Commits[i].Hash == uncommitted {
			b.Commits[i].You = true
		}
	}
	return b
}

// user is the repo's configured git user, whose commits show as "You".
type user struct{ name, email string }

func currentUser(repoPath string) user {
	name, _ := gitRun(repoPath, "config", "user.name")
	email, _ := gitRun(repoPath, "config", "user.email")
	return user{strings.TrimSpace(name), strings.TrimSpace(email)}
}

// is matches on either the name or the email, as GitLens does, since
// people's older commits often use another email.
func (u user) is(name, email string) bool {
	return (u.name != "" && name == u.name) || (u.email != "" && strings.EqualFold(email, u.email))
}

// handleCommit returns one commit, with its message's body rendered.
func (s *Server) handleCommit(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repo(r.URL.Query().Get("repo"))
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("no such repo"))
		return
	}
	hash := r.URL.Query().Get("hash")
	if !fullHash.MatchString(hash) || hash == uncommitted {
		writeError(w, http.StatusBadRequest, errors.New("not a commit hash"))
		return
	}
	c, body, err := logOne(repo.Path, hash)
	if err != nil || c == nil {
		writeError(w, http.StatusNotFound, errors.New("no such commit"))
		return
	}
	c.Body, err = renderCommitBody(body, gitHubURL(repo.Path))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, c)
}

// handleLastCommit returns the commit that last changed a file, or null
// when none has.
func (s *Server) handleLastCommit(w http.ResponseWriter, r *http.Request) {
	o, ok := s.open(w, r)
	if !ok {
		return
	}
	o.Close()
	c, _, err := logOne(o.repo.Path, "HEAD", "--", o.path)
	if err != nil {
		c = nil
	}
	writeJSON(w, map[string]any{"commit": c})
}

// logOne describes the first commit git log lists for args, returning the
// message's body separately. It returns nil when git lists none.
func logOne(repoPath string, args ...string) (*commit, string, error) {
	out, err := gitRun(repoPath, append([]string{"log", "-1", "--format=%H%x00%an%x00%ae%x00%at%x00%s%x00%b"}, args...)...)
	if err != nil {
		return nil, "", err
	}
	f := strings.SplitN(out, "\x00", 6)
	if len(f) < 6 {
		return nil, "", nil
	}
	c := &commit{Hash: f[0], Author: f[1], You: currentUser(repoPath).is(f[1], f[2]), Subject: f[4]}
	c.Time, _ = strconv.ParseInt(f[3], 10, 64)
	return c, strings.TrimSpace(f[5]), nil
}

// renderCommitBody renders a commit message's body as GitHub does: as
// Markdown, with #123 linking to that issue or pull request.
func renderCommitBody(body, gitHub string) (string, error) {
	if body == "" {
		return "", nil
	}
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(parser.WithASTTransformers(
			util.Prioritized(issueLinker{gitHub: gitHub}, 100),
			util.Prioritized(plainAutoLinks{}, 200),
		)),
		goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(codeBlockRenderer{}, 100))),
	)
	var buf bytes.Buffer
	if err := md.Convert([]byte(body), &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

var issueRef = regexp.MustCompile(`(?:^|[^\w&/#])(#(\d+))\b`)

// issueLinker turns each #123 outside code and links into a link to the
// repo's issue 123, which GitHub redirects to a pull request when it is one.
type issueLinker struct{ gitHub string }

func (t issueLinker) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	if t.gitHub == "" {
		return
	}
	src := reader.Source()
	var texts []*ast.Text
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.CodeSpan, *ast.Link, *ast.AutoLink, *ast.CodeBlock, *ast.FencedCodeBlock:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			texts = append(texts, n)
		}
		return ast.WalkContinue, nil
	})
	for _, n := range texts {
		t.link(n, src)
	}
}

// link splits a text node around each issue reference in it.
func (t issueLinker) link(n *ast.Text, src []byte) {
	parent := n.Parent()
	seg := n.Segment
	for {
		m := issueRef.FindSubmatchIndex(seg.Value(src))
		if m == nil {
			break
		}
		refStart, refStop := seg.Start+m[2], seg.Start+m[3]
		if refStart > seg.Start {
			parent.InsertBefore(parent, n, ast.NewTextSegment(text.NewSegment(seg.Start, refStart)))
		}
		link := ast.NewLink()
		link.Destination = []byte(t.gitHub + "/issues/" + string(src[seg.Start+m[4]:seg.Start+m[5]]))
		link.AppendChild(link, ast.NewTextSegment(text.NewSegment(refStart, refStop)))
		parent.InsertBefore(parent, n, link)
		seg = text.NewSegment(refStop, seg.Stop)
	}
	n.Segment = seg
}
