package browse

import (
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"

	"github.com/paulsturgess/gitcue/internal/diff"
	"github.com/paulsturgess/gitcue/internal/git"
)

// maxDiffLines is the most diff lines the Changes view shows.
const maxDiffLines = 5000

type diffLine struct {
	// Kind is "context", "added", "removed" or "note" (git's "\ No newline").
	Kind string `json:"kind"`
	Old  int    `json:"old,omitempty"`
	New  int    `json:"new,omitempty"`
	HTML string `json:"html"`
}

type diffHunk struct {
	Header  string     `json:"header"`
	Section string     `json:"section,omitempty"`
	Lines   []diffLine `json:"lines"`
}

type fileDiff struct {
	Hunks  []diffHunk `json:"hunks"`
	Binary bool       `json:"binary,omitempty"`
	Cut    bool       `json:"cut,omitempty"`
}

// handleDiff returns a file's changes, highlighted: the uncommitted ones,
// or with ?commit=<hash> the ones that commit made.
func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	o, ok := s.open(w, r)
	if !ok {
		return
	}
	o.Close()
	repo := &git.Repo{Root: o.repo.Path, Env: gitEnv}
	var out string
	var err error
	if hash := r.URL.Query().Get("commit"); hash != "" {
		if !fullHash.MatchString(hash) || hash == uncommitted {
			writeError(w, http.StatusBadRequest, errors.New("not a commit hash"))
			return
		}
		out, err = commitDiff(repo, hash, o.path)
	} else {
		out, err = uncommittedDiff(repo, o.path)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, renderDiff(diff.Parse(out), lexerFor(o.path)))
}

// uncommittedDiff diffs the file against the last commit. An untracked file
// shows as wholly added, and an ignored or unchanged one has no changes.
func uncommittedDiff(repo *git.Repo, p string) (string, error) {
	st, err := gitRun(repo.Root, "status", "--porcelain=v1", "-z", "--", p)
	if err != nil || st == "" {
		return "", err
	}
	return repo.DiffHead(git.File{Path: p, Untracked: strings.HasPrefix(st, "??")})
}

func commitDiff(repo *git.Repo, hash, p string) (string, error) {
	out, err := gitRun(repo.Root, "rev-list", "--parents", "-n", "1", hash)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return "", errors.New("no such commit")
	}
	return repo.CommitDiff(git.Commit{Hash: hash, Parents: fields[1:]}, git.CommitFile{Path: p})
}

// renderDiff highlights each hunk as one piece of code, so a line keeps the
// context of the lines around it, such as being inside a comment.
func renderDiff(f *diff.File, lexer chroma.Lexer) fileDiff {
	d := fileDiff{Hunks: []diffHunk{}, Binary: f.Binary}
	shown := 0
	for _, h := range f.Hunks {
		if shown >= maxDiffLines {
			d.Cut = true
			break
		}
		lines := h.Lines
		if shown+len(lines) > maxDiffLines {
			lines = lines[:maxDiffLines-shown]
			d.Cut = true
		}
		shown += len(lines)
		d.Hunks = append(d.Hunks, diffHunk{Header: h.Header, Section: h.Section, Lines: highlightLines(lines, lexer)})
	}
	return d
}

func highlightLines(lines []diff.Line, lexer chroma.Lexer) []diffLine {
	var code strings.Builder
	for _, l := range lines {
		if l.Kind != diff.NoNewline {
			code.WriteString(l.Text + "\n")
		}
	}
	rendered := tokenLines(lexer, code.String())
	out := make([]diffLine, len(lines))
	next := 0
	for i, l := range lines {
		out[i] = diffLine{Kind: diffKinds[l.Kind], Old: l.Old, New: l.New}
		if l.Kind == diff.NoNewline {
			out[i].HTML = escape(l.Text)
			continue
		}
		if next < len(rendered) {
			out[i].HTML = rendered[next]
		}
		next++
	}
	return out
}

var diffKinds = map[diff.Kind]string{diff.Context: "context", diff.Added: "added", diff.Removed: "removed", diff.NoNewline: "note"}

// tokenLines highlights code and returns each line's HTML, using the same
// classes as highlighted files.
func tokenLines(lexer chroma.Lexer, code string) []string {
	it, err := chroma.Coalesce(lexer).Tokenise(nil, code)
	if err != nil {
		return plainLines(code)
	}
	var out []string
	for _, line := range chroma.SplitTokensIntoLines(it.Tokens()) {
		var b strings.Builder
		for _, t := range line {
			text := strings.TrimSuffix(t.Value, "\n")
			if text == "" {
				continue
			}
			if c := tokenClass(t.Type); c != "" {
				b.WriteString(`<span class="` + c + `">` + escape(text) + `</span>`)
			} else {
				b.WriteString(escape(text))
			}
		}
		out = append(out, b.String())
	}
	return out
}

func plainLines(code string) []string {
	lines := strings.Split(strings.TrimSuffix(code, "\n"), "\n")
	for i, l := range lines {
		lines[i] = escape(l)
	}
	return lines
}

// tokenClass finds the class chroma's stylesheet gives a token type, or its
// nearest ancestor's.
func tokenClass(t chroma.TokenType) string {
	for _, tt := range []chroma.TokenType{t, t.SubCategory(), t.Category()} {
		if c, ok := chroma.StandardTypes[tt]; ok && c != "" {
			return c
		}
	}
	return ""
}

func escape(s string) string { return html.EscapeString(s) }

// handleHistory lists the latest commits that changed a file.
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	o, ok := s.open(w, r)
	if !ok {
		return
	}
	o.Close()
	out, err := gitRun(o.repo.Path, "log", "-n", "50", "--format=%H%x1f%an%x1f%ae%x1f%at%x1f%s%x1e", "--", o.path)
	if err != nil {
		writeJSON(w, map[string]any{"commits": []commit{}})
		return
	}
	me := currentUser(o.repo.Path)
	commits := []commit{}
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimSpace(rec), "\x1f")
		if len(f) != 5 {
			continue
		}
		c := commit{Hash: f[0], Author: f[1], You: me.is(f[1], f[2]), Subject: f[4]}
		c.Time, _ = strconv.ParseInt(f[3], 10, 64)
		commits = append(commits, c)
	}
	writeJSON(w, map[string]any{"commits": commits})
}
