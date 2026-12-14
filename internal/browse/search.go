package browse

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// searchFileLimit is the largest file search reads.
	searchFileLimit = 1 << 20
	maxMatches      = 1000
	maxFileMatches  = 100
	// maxLineText is how much of a long line a match shows.
	maxLineText = 300
)

type searchMatch struct {
	Line   int      `json:"line"`
	Text   string   `json:"text"`
	Ranges [][2]int `json:"ranges"`
}

type searchResult struct {
	Path    string        `json:"path"`
	Matches []searchMatch `json:"matches"`
}

// handleSearch streams matches as NDJSON, one line per file with matches,
// then a last line saying the search is done. Closing the request, as the
// browser does on the next keystroke, stops the search.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	re, err := searchPattern(q.Get("q"), q.Get("regex") == "1", q.Get("case") == "1")
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	include, err := globList(q.Get("include"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	exclude, err := globList(q.Get("exclude"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	repo, l, ok := s.repoFiles(w, r, false)
	if !ok {
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	var paths []string
	for _, p := range l.searchable() {
		if (len(include) == 0 || matchesAny(include, p)) && !matchesAny(exclude, p) && searchableLink(repo.Path, p, l) {
			paths = append(paths, p)
		}
	}
	results := searchFiles(ctx, repo.Path, paths, matcher{re: re, wholeWord: q.Get("word") == "1"})

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	total := 0
	limited := false
	for res := range results {
		if limited {
			continue
		}
		if total+len(res.Matches) > maxMatches {
			res.Matches = res.Matches[:maxMatches-total]
			limited = true
			cancel()
		}
		if len(res.Matches) == 0 {
			continue
		}
		total += len(res.Matches)
		if err := enc.Encode(res); err != nil {
			cancel()
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	if ctx.Err() != nil && !limited {
		return
	}
	enc.Encode(map[string]any{"done": true, "limited": limited})
}

func searchPattern(q string, isRegex, caseSensitive bool) (*regexp.Regexp, error) {
	if q == "" {
		return nil, errors.New("empty search")
	}
	if !isRegex {
		q = regexp.QuoteMeta(q)
	}
	flags := "(?m)"
	if !caseSensitive {
		flags = "(?mi)"
	}
	return regexp.Compile(flags + q)
}

// searchFiles searches paths in parallel, sending each file with matches as
// it's found. The channel closes once every file is done or ctx ends.
// searchableLink reports whether search may read p: anything but a symlink
// that leads to a file the list doesn't allow, as opening the file refuses.
func searchableLink(repoPath, p string, l *fileList) bool {
	fi, err := os.Lstat(filepath.Join(repoPath, p))
	if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return err == nil
	}
	return linksWithinList(repoPath, p, l)
}

// matcher finds matches in a line. With wholeWord, a match that starts or
// ends with a letter, digit or _ must not continue a word on that side, so
// "café" and "@user" work as VS Code's whole-word search does.
type matcher struct {
	re        *regexp.Regexp
	wholeWord bool
}

func (m matcher) find(line []byte) [][]int {
	locs := m.re.FindAllIndex(line, 20)
	if !m.wholeWord {
		return locs
	}
	return slices.DeleteFunc(locs, func(loc []int) bool { return !atWordEdges(line, loc[0], loc[1]) })
}

func atWordEdges(line []byte, a, b int) bool {
	if a == b {
		return false
	}
	if first, _ := utf8.DecodeRune(line[a:]); isWordRune(first) && a > 0 {
		if prev, _ := utf8.DecodeLastRune(line[:a]); isWordRune(prev) {
			return false
		}
	}
	if last, _ := utf8.DecodeLastRune(line[a:b]); isWordRune(last) && b < len(line) {
		if next, _ := utf8.DecodeRune(line[b:]); isWordRune(next) {
			return false
		}
	}
	return true
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func searchFiles(ctx context.Context, dir string, paths []string, m matcher) <-chan searchResult {
	results := make(chan searchResult)
	jobs := make(chan string)
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			root, err := os.OpenRoot(dir)
			if err != nil {
				return
			}
			defer root.Close()
			for p := range jobs {
				res, ok := searchFile(root, p, m)
				if !ok {
					continue
				}
				select {
				case results <- res:
				case <-ctx.Done():
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, p := range paths {
			select {
			case jobs <- p:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()
	return results
}

func searchFile(root *os.Root, p string, m matcher) (searchResult, bool) {
	f, err := root.Open(p)
	if err != nil {
		return searchResult{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() || fi.Size() > searchFileLimit {
		return searchResult{}, false
	}
	src, err := io.ReadAll(f)
	if err != nil || isBinary(src) || !m.re.Match(src) {
		return searchResult{}, false
	}
	res := searchResult{Path: p}
	sc := bufio.NewScanner(bytes.NewReader(src))
	sc.Buffer(make([]byte, 64<<10), searchFileLimit+1)
	for n := 1; sc.Scan() && len(res.Matches) < maxFileMatches; n++ {
		line := sc.Bytes()
		locs := m.find(line)
		if len(locs) == 0 {
			continue
		}
		res.Matches = append(res.Matches, matchLine(n, line, locs))
	}
	return res, len(res.Matches) > 0
}

// matchLine keeps up to maxLineText bytes of a line, starting a little
// before the first match so the match stays in view.
func matchLine(n int, line []byte, locs [][]int) searchMatch {
	start := 0
	if len(line) > maxLineText {
		start = max(0, locs[0][0]-60)
		for start > 0 && !utf8.RuneStart(line[start]) {
			start--
		}
	}
	end := min(len(line), start+maxLineText)
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	text := string(line[start:end])
	m := searchMatch{Line: n, Text: strings.ToValidUTF8(text, "\uFFFD")}
	if m.Text != text {
		return m
	}
	for _, loc := range locs {
		if loc[0] < start || loc[1] > end {
			continue
		}
		a, b := loc[0]-start, loc[1]-start
		m.Ranges = append(m.Ranges, [2]int{utf16Len(text[:a]), utf16Len(text[:b])})
	}
	return m
}

// utf16Len is s's length in UTF-16 code units, the unit JavaScript strings
// index by.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// globList reads a comma-separated list of globs, as VS Code's "files to
// include" box takes: ** for any folders, * and ? within a name. A glob
// without a slash matches a name anywhere, one starting with / matches from
// the repo's top folder, and a folder matches everything in it.
func globList(list string) ([]*regexp.Regexp, error) {
	var globs []*regexp.Regexp
	for _, g := range strings.Split(list, ",") {
		g = strings.TrimSpace(g)
		if strings.ContainsAny(g, "{}[]") {
			return nil, fmt.Errorf("%s: write each pattern separately, with commas between them, instead of {} or []", g)
		}
		anchored := strings.HasPrefix(g, "/")
		g = strings.Trim(g, "/")
		if g == "" {
			continue
		}
		if !anchored && !strings.Contains(g, "/") {
			g = "**/" + g
		}
		var b strings.Builder
		b.WriteString("^")
		for i := 0; i < len(g); i++ {
			switch {
			case strings.HasPrefix(g[i:], "**/"):
				b.WriteString("(?:.*/)?")
				i += 2
			case strings.HasPrefix(g[i:], "**"):
				b.WriteString(".*")
				i++
			case g[i] == '*':
				b.WriteString("[^/]*")
			case g[i] == '?':
				b.WriteString("[^/]")
			default:
				b.WriteString(regexp.QuoteMeta(g[i : i+1]))
			}
		}
		b.WriteString("(?:/.*)?$")
		re, err := regexp.Compile(b.String())
		if err != nil {
			return nil, err
		}
		globs = append(globs, re)
	}
	return globs, nil
}

func matchesAny(globs []*regexp.Regexp, p string) bool {
	for _, g := range globs {
		if g.MatchString(p) {
			return true
		}
	}
	return false
}
