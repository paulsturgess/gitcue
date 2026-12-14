package browse

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
)

const (
	// viewLimit is how much of a file the viewer shows.
	viewLimit = 1 << 20
	// highlightLimit is the largest text chroma highlights; bigger files show
	// as plain text, since highlighting them takes seconds.
	highlightLimit = 256 << 10
)

var imageTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
	".ico":  "image/x-icon",
	".avif": "image/avif",
}

// fileView is a file ready for the viewer.
type fileView struct {
	Path string `json:"path"`
	// Kind is "text", "markdown", "image" or "binary".
	Kind string `json:"kind"`
	Size int64  `json:"size"`
	// HTML is the highlighted source, with line numbers.
	HTML string `json:"html,omitempty"`
	// Preview is a Markdown file rendered.
	Preview string `json:"preview,omitempty"`
	// Cut is "start" when the viewer shows only the end of the file (a log),
	// and "end" when it shows only the start.
	Cut       string `json:"cut,omitempty"`
	FirstLine int    `json:"firstLine"`
}

// handleFile returns a file ready for the viewer. A Markdown file comes
// rendered, or highlighted with ?view=source.
func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	o, ok := s.open(w, r)
	if !ok {
		return
	}
	defer o.Close()
	// Git lists a submodule as a file, though it's a folder holding a repo.
	if o.info.IsDir() {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%s is a submodule, a repo inside this one, which gitcue browse doesn't show", o.path))
		return
	}

	v := fileView{Path: o.path, Size: o.info.Size(), FirstLine: 1}
	if _, ok := imageTypes[strings.ToLower(path.Ext(o.path))]; ok {
		v.Kind = "image"
		writeJSON(w, v)
		return
	}
	linesBefore := func(offset int64) (int, error) {
		return s.logLines.before(filepath.Join(o.repo.Path, o.path), o.file, o.info, offset)
	}
	src, err := readForView(o.file, o.info.Size(), isLog(o.path), linesBefore, &v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	switch {
	case isBinary(src):
		v.Kind = "binary"
	case isMarkdown(o.path) && r.URL.Query().Get("view") != "source":
		v.Kind = "markdown"
		v.Preview, err = renderMarkdown(o.repo.Name, o.path, src)
	default:
		v.Kind = "text"
		if isMarkdown(o.path) {
			v.Kind = "markdown"
		}
		v.HTML, err = highlightSource(o.path, strings.ToValidUTF8(string(src), "\uFFFD"), v.FirstLine)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, v)
}

// readForView reads at most viewLimit bytes, cut at a line break: the start
// of most files, but the end of a log, where the latest lines are. It sets
// v's Cut and FirstLine to say which part it read.
func readForView(f *os.File, size int64, fromEnd bool, linesBefore func(offset int64) (int, error), v *fileView) ([]byte, error) {
	if size <= viewLimit {
		return io.ReadAll(f)
	}
	if !fromEnd {
		buf := make([]byte, viewLimit)
		n, err := io.ReadFull(f, buf)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, err
		}
		buf = buf[:n]
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			buf = buf[:i+1]
		}
		v.Cut = "end"
		return buf, nil
	}

	skip := size - viewLimit
	lines, err := linesBefore(skip)
	if err != nil {
		return nil, err
	}
	rest, err := io.ReadAll(io.NewSectionReader(f, skip, viewLimit))
	if err != nil {
		return nil, err
	}
	// Start at the first whole line.
	if i := bytes.IndexByte(rest, '\n'); i >= 0 {
		rest = rest[i+1:]
		lines++
	}
	v.Cut = "start"
	v.FirstLine = lines + 1
	return rest, nil
}

// lineCounts remembers how many lines come before the part of each log the
// viewer shows, so opening a log that has only grown since counts just the
// lines added, not the gigabytes before them.
type lineCounts struct {
	mu     sync.Mutex
	counts map[string]lineCount
}

type lineCount struct {
	info   os.FileInfo
	offset int64
	lines  int
}

// before counts the lines in f before offset. A count for the same file at a
// smaller size is carried on; a log that was replaced or shrank, as when
// it's rotated, is counted again.
func (c *lineCounts) before(key string, f *os.File, info os.FileInfo, offset int64) (int, error) {
	c.mu.Lock()
	prev, ok := c.counts[key]
	c.mu.Unlock()
	from, lines := int64(0), 0
	if ok && os.SameFile(prev.info, info) && prev.info.Size() <= info.Size() && prev.offset <= offset {
		from, lines = prev.offset, prev.lines
	}
	n, err := countLines(io.NewSectionReader(f, from, offset-from))
	if err != nil {
		return 0, err
	}
	lines += n
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts == nil || len(c.counts) >= 100 {
		c.counts = map[string]lineCount{}
	}
	c.counts[key] = lineCount{info: info, offset: offset, lines: lines}
	return lines, nil
}

func countLines(r io.Reader) (int, error) {
	buf := make([]byte, 256<<10)
	n := 0
	for {
		c, err := r.Read(buf)
		n += bytes.Count(buf[:c], []byte{'\n'})
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

func isBinary(b []byte) bool {
	return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0
}

func isMarkdown(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// lexerFor picks a highlighter from a file's name. Env files such as
// .env.local are shell assignments, which chroma only matches as ".env".
func lexerFor(p string) chroma.Lexer {
	name := path.Base(p)
	if strings.HasPrefix(name, ".env") {
		return lexers.Get("bash")
	}
	if l := lexers.Match(name); l != nil {
		return l
	}
	return lexers.Fallback
}

func formatter(lineNumbers bool, firstLine int) *chromahtml.Formatter {
	return chromahtml.New(
		chromahtml.WithClasses(true),
		chromahtml.TabWidth(4),
		chromahtml.WithLineNumbers(lineNumbers),
		chromahtml.WithLinkableLineNumbers(lineNumbers, "L"),
		chromahtml.BaseLineNumber(firstLine),
	)
}

func highlightSource(p, text string, firstLine int) (string, error) {
	lexer := lexerFor(p)
	if len(text) > highlightLimit {
		lexer = lexers.Fallback
	}
	return highlight(lexer, text, formatter(true, firstLine))
}

func highlight(lexer chroma.Lexer, text string, f *chromahtml.Formatter) (string, error) {
	it, err := chroma.Coalesce(lexer).Tokenise(nil, text)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := f.Format(&buf, styles.Get("github"), it); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// chromaCSS styles highlighted code: GitHub's light colours, or its dark
// ones when the browser prefers dark.
func chromaCSS() ([]byte, error) {
	f := formatter(true, 1)
	var buf bytes.Buffer
	if err := f.WriteCSS(&buf, styles.Get("github")); err != nil {
		return nil, err
	}
	buf.WriteString("@media (prefers-color-scheme: dark) {\n")
	// Undo the light style before the dark one, so tokens the dark style
	// leaves alone don't keep their light colours.
	buf.WriteString(".chroma [class] { color: inherit; background-color: transparent; font-weight: inherit; font-style: inherit; }\n")
	if err := f.WriteCSS(&buf, styles.Get("github-dark")); err != nil {
		return nil, err
	}
	buf.WriteString("}\n")
	return buf.Bytes(), nil
}

// handleRaw serves a file's bytes, for images in rendered Markdown. Anything
// but an image is served as plain text, and the sandbox stops an SVG
// running scripts.
func (s *Server) handleRaw(w http.ResponseWriter, r *http.Request) {
	o, ok := s.open(w, r)
	if !ok {
		return
	}
	defer o.Close()
	// Git lists a submodule as a file, though it's a folder holding a repo.
	if o.info.IsDir() {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%s is a submodule, a repo inside this one, which gitcue browse doesn't show", o.path))
		return
	}
	contentType, ok := imageTypes[strings.ToLower(path.Ext(o.path))]
	if !ok {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'")
	http.ServeContent(w, r, "", o.info.ModTime(), o.file)
}
