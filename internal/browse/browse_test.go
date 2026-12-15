package browse

import (
	"bufio"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulsturgess/gitcue/internal/git"
)

var fixtureSrc string

// TestMain builds the fixture once, with the same script browser checks use.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gitcue-browse-fixture-")
	if err != nil {
		panic(err)
	}
	out, err := exec.Command("testdata/make-fixture", dir).CombinedOutput()
	if err != nil {
		os.RemoveAll(dir)
		panic("make-fixture: " + err.Error() + "\n" + string(out))
	}
	fixtureSrc = filepath.Join(dir, "src")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

const testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func newServer(t *testing.T, withIgnored bool) http.Handler {
	t.Helper()
	s, err := New(fixtureSrc, withIgnored, testToken)
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler()
}

// request sends a GET for target with the Host header and bearer token
// given; an empty token sends none.
func request(h http.Handler, target, host, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", target, nil)
	req.Host = host
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// get requests target as a page holding the token would.
func get(h http.Handler, target string) *httptest.ResponseRecorder {
	return request(h, target, "localhost:7070", testToken)
}

// view fetches one of alpha's files for the viewer.
func view(t *testing.T, h http.Handler, path string, params ...string) fileView {
	t.Helper()
	rec := get(h, apiURL("file", append([]string{"repo", "alpha", "path", path}, params...)...))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: got %d: %s", path, rec.Code, rec.Body)
	}
	return decode[fileView](t, rec)
}

func apiURL(endpoint string, params ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(params); i += 2 {
		q.Set(params[i], params[i+1])
	}
	return "/_/api/" + endpoint + "?" + q.Encode()
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decoding %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestRefusesOtherHosts(t *testing.T) {
	h := newServer(t, false)
	for _, host := range []string{"evil.example", "evil.example:7070", "localhost.evil.example", "172.17.0.1:7070"} {
		if rec := request(h, "/", host, testToken); rec.Code != http.StatusMisdirectedRequest {
			t.Errorf("Host %s: got %d, want 421", host, rec.Code)
		}
	}
	for _, host := range []string{"localhost", "localhost:7070", "127.0.0.1", "127.0.0.1:9999"} {
		if rec := request(h, "/", host, testToken); rec.Code != http.StatusOK {
			t.Errorf("Host %s: got %d, want 200", host, rec.Code)
		}
	}
}

func TestNeedsToken(t *testing.T) {
	h := newServer(t, false)
	send := func(target, token string) int {
		return request(h, target, "localhost:7070", token).Code
	}

	for _, page := range []string{"/", "/alpha/-/README.md", "/_/static/app.js", "/_/static/favicon.svg", "/_/chroma.css"} {
		if code := send(page, ""); code != http.StatusOK {
			t.Errorf("page shell %s without a token: got %d, want 200", page, code)
		}
	}
	for _, token := range []string{"", strings.Repeat("f", 64), "wrong"} {
		if code := send(apiURL("repos"), token); code != http.StatusUnauthorized {
			t.Errorf("API with token %q: got %d, want 401", token, code)
		}
	}
	req := httptest.NewRequest("GET", apiURL("repos"), nil)
	req.Host = "localhost:7070"
	req.AddCookie(&http.Cookie{Name: "gitcue_browse_token", Value: testToken})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("API with the token as a cookie: got %d, want 401", rec.Code)
	}
	if code := send(apiURL("repos"), testToken); code != http.StatusOK {
		t.Errorf("API with the token: got %d, want 200", code)
	}
}

func TestRepos(t *testing.T) {
	rec := get(newServer(t, false), apiURL("repos"))
	body := decode[struct{ Repos []Repo }](t, rec)
	var names []string
	for _, r := range body.Repos {
		names = append(names, r.Name+"|"+r.Branch+"|"+r.WorktreeOf+"|"+r.CommitSubject)
		if r.CommitTime == 0 {
			t.Errorf("%s has no commit time", r.Name)
		}
	}
	latest := "feat(user): say goodbye (#34)"
	want := []string{"alpha|main||" + latest, "worktrees/alpha/feature|feature|alpha|" + latest, "beta|main||beta"}
	if !slices.Equal(names, want) {
		t.Errorf("repos %v, want %v", names, want)
	}
}

func TestFileLists(t *testing.T) {
	type list struct{ Files, Ignored, IgnoredDirs []string }

	plain := decode[list](t, get(newServer(t, false), apiURL("files", "repo", "alpha")))
	for _, want := range []string{"README.md", "new.txt", "log/.keep", "escape.txt"} {
		if !slices.Contains(plain.Files, want) {
			t.Errorf("files lack %s", want)
		}
	}
	if slices.Contains(plain.Files, "deleted.txt") {
		t.Errorf("files include deleted.txt, which was deleted from the working tree")
	}
	if slices.Contains(plain.Files, ".env.local") || len(plain.Ignored)+len(plain.IgnoredDirs) != 0 {
		t.Errorf("without --ignored, got ignored files: %v %v", plain.Ignored, plain.IgnoredDirs)
	}

	withIgnored := decode[list](t, get(newServer(t, true), apiURL("files", "repo", "alpha")))
	want := []string{".env.local", ".env.test.local", "log/development.log", "log/server.out"}
	if !slices.Equal(withIgnored.Ignored, want) {
		t.Errorf("ignored %v, want %v", withIgnored.Ignored, want)
	}
	if want := []string{"node_modules", "tmp"}; !slices.Equal(withIgnored.IgnoredDirs, want) {
		t.Errorf("ignored folders %v, want %v", withIgnored.IgnoredDirs, want)
	}
}

func TestRefusesPathsOutsideTheList(t *testing.T) {
	cases := []struct {
		path        string
		withIgnored bool
	}{
		{"../../outside.txt", true},
		{"/etc/passwd", true},
		{"app/../README.md", true},
		{"./README.md", true},
		{"node_modules/../README.md", true},
		{"node_modules/../../../outside.txt", true},
		{"escape.txt", true},
		{"not-a-file.txt", true},
		{".git/config", true},
		{".env.local", false},
		{"node_modules/pkg/lib/index.js", false},
		{"env-link", false},
		{"git-config-link", true},
	}
	for _, c := range cases {
		h := newServer(t, c.withIgnored)
		for _, endpoint := range []string{"file", "raw", "blame", "diff", "history", "last-commit"} {
			rec := get(h, apiURL(endpoint, "repo", "alpha", "path", c.path))
			if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "secret outside") {
				t.Errorf("%s %s (ignored=%v): got %d, want a refusal", endpoint, c.path, c.withIgnored, rec.Code)
			}
		}
	}
}

func TestSearchRefusesLinksOutsideTheList(t *testing.T) {
	for _, c := range []struct {
		q           string
		withIgnored bool
		want        []string
	}{
		{"repositoryformatversion", true, nil},
		{"SECRET_KEY_BASE", false, nil},
		{"SECRET_KEY_BASE", true, []string{".env.local", "env-link"}},
	} {
		if paths, _ := search(t, newServer(t, c.withIgnored), "q", c.q); !slices.Equal(paths, c.want) {
			t.Errorf("%s (ignored=%v): found %v, want %v", c.q, c.withIgnored, paths, c.want)
		}
	}
}

func TestServesIgnoredFilesWithFlag(t *testing.T) {
	h := newServer(t, true)
	for _, path := range []string{".env.local", "env-link", "readme-link.md", "node_modules/pkg/lib/index.js", "tmp/cache/entry.txt"} {
		if rec := get(h, apiURL("file", "repo", "alpha", "path", path)); rec.Code != http.StatusOK {
			t.Errorf("%s: got %d: %s", path, rec.Code, rec.Body)
		}
	}
	rec := get(h, apiURL("dir", "repo", "alpha", "path", "node_modules"))
	entries := decode[struct{ Entries []dirEntry }](t, rec).Entries
	if len(entries) != 1 || entries[0] != (dirEntry{Name: "pkg", Dir: true}) {
		t.Errorf("node_modules/ entries %v, want just the pkg folder", entries)
	}
	if rec := get(h, apiURL("dir", "repo", "alpha", "path", "app")); rec.Code == http.StatusOK {
		t.Errorf("listing a tracked folder: got 200, want a refusal")
	}
}

func TestFileViews(t *testing.T) {
	h := newServer(t, true)
	if v := view(t, h, "app/models/user.rb"); v.Kind != "text" || !strings.Contains(v.HTML, `id="L3"`) || v.Cut != "" {
		t.Errorf("user.rb: kind %s, cut %q", v.Kind, v.Cut)
	}
	if v := view(t, h, ".env.local"); !strings.Contains(v.HTML, `class="nv"`) {
		t.Errorf(".env.local isn't highlighted as shell: %s", v.HTML)
	}
	if v := view(t, h, "app/blob.bin"); v.Kind != "binary" || v.HTML != "" {
		t.Errorf("blob.bin: kind %s", v.Kind)
	}
	if v := view(t, h, "docs/logo.png"); v.Kind != "image" {
		t.Errorf("logo.png: kind %s", v.Kind)
	}
	if v := view(t, h, "big.txt"); v.Cut != "end" || v.FirstLine != 1 || !strings.Contains(v.HTML, `id="L1"`) {
		t.Errorf("big.txt: cut %q, first line %d", v.Cut, v.FirstLine)
	}
	v := view(t, h, "log/development.log")
	if v.Cut != "start" || v.FirstLine <= 1 || !strings.Contains(v.HTML, `id="L30000"`) || strings.Contains(v.HTML, `id="L1"`) {
		t.Errorf("development.log: cut %q, first line %d", v.Cut, v.FirstLine)
	}
	if !strings.Contains(v.HTML, `id="L`+strconv.Itoa(v.FirstLine)+`"`) || !strings.Contains(v.HTML, "/needle/"+strconv.Itoa(v.FirstLine)+" ") {
		t.Errorf("development.log: line numbers don't match the lines from line %d", v.FirstLine)
	}
}

func TestMarkdown(t *testing.T) {
	h := newServer(t, false)
	v := view(t, h, "README.md")
	if v.Kind != "markdown" || v.Preview == "" || v.HTML != "" {
		t.Fatalf("README.md: kind %s, want only the preview", v.Kind)
	}
	if source := view(t, h, "README.md", "view", "source"); source.Kind != "markdown" || source.HTML == "" || source.Preview != "" {
		t.Errorf("README.md source: kind %s, want only the highlighted source", source.Kind)
	}
	for _, want := range []string{
		`href="/alpha/-/docs/guide.md#md-setup"`,
		`id="md-finder"`,
		`href="#md-finder"`,
		`href="/alpha/-/app/models/user.rb#L3"`,
		`href="/alpha/-/app/models/user.rb"`,
		`src="/_/api/raw?path=docs%2Flogo.png&amp;repo=alpha"`,
		`href="https://example.com"`,
		"<table>",
		`type="checkbox"`,
		`<pre class="chroma">`,
		`class="kn"`,
	} {
		if !strings.Contains(v.Preview, want) {
			t.Errorf("preview lacks %s:\n%s", want, v.Preview)
		}
	}
	if strings.Contains(v.Preview, `href="javascript:`) || !strings.Contains(v.Preview, "javascript:alert(1)") {
		t.Errorf("preview should show the javascript: autolink as text:\n%s", v.Preview)
	}
	if strings.Contains(v.Preview, "<script") {
		t.Errorf("preview kept raw HTML:\n%s", v.Preview)
	}

	if guide := view(t, h, "docs/guide.md"); !strings.Contains(guide.Preview, `href="/alpha/-/README.md"`) {
		t.Errorf("guide's ../README.md link not resolved:\n%s", guide.Preview)
	}
}

func TestRaw(t *testing.T) {
	h := newServer(t, false)
	rec := get(h, apiURL("raw", "repo", "alpha", "path", "docs/logo.png"))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("logo.png: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = get(h, apiURL("raw", "repo", "alpha", "path", "README.md"))
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("README.md raw: %s, CSP %s", rec.Header().Get("Content-Type"), rec.Header().Get("Content-Security-Policy"))
	}
}

func search(t *testing.T, h http.Handler, params ...string) (paths []string, done map[string]any) {
	t.Helper()
	rec := get(h, apiURL("search", append([]string{"repo", "alpha"}, params...)...))
	if rec.Code != http.StatusOK {
		t.Fatalf("search: %d %s", rec.Code, rec.Body)
	}
	sc := bufio.NewScanner(rec.Body)
	for sc.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			t.Fatal(err)
		}
		if msg["done"] == true {
			done = msg
			continue
		}
		paths = append(paths, msg["path"].(string))
	}
	slices.Sort(paths)
	return paths, done
}

func TestSearch(t *testing.T) {
	paths, done := search(t, newServer(t, true), "q", "NEEDLE")
	want := []string{"app/models/user.rb", "new.txt"}
	if !slices.Equal(paths, want) {
		t.Errorf("search for needle found %v, want %v (no logs, nothing in ignored folders)", paths, want)
	}
	if done == nil || done["limited"] != false {
		t.Errorf("last line %v, want done and not limited", done)
	}

	if paths, _ := search(t, newServer(t, true), "q", "NEEDLE", "case", "1"); len(paths) != 0 {
		t.Errorf("case-sensitive search found %v", paths)
	}
	if paths, _ := search(t, newServer(t, true), "q", `needle in a (hay|cache)`, "regex", "1"); !slices.Equal(paths, []string{"app/models/user.rb"}) {
		t.Errorf("regex search found %v", paths)
	}
	if paths, _ := search(t, newServer(t, true), "q", `^  def greeting$`, "regex", "1"); !slices.Equal(paths, []string{"app/models/user.rb"}) {
		t.Errorf("anchored regex search found %v", paths)
	}
	if rec := get(newServer(t, true), apiURL("search", "repo", "alpha", "q", "(", "regex", "1")); rec.Code != http.StatusBadRequest {
		t.Errorf("bad regex: got %d, want 400", rec.Code)
	}
}

func TestMatchLineRangesAreUTF16(t *testing.T) {
	line := []byte("😀 needle")
	m := matchLine(1, line, [][]int{{5, 11}})
	if m.Ranges[0] != [2]int{3, 9} {
		t.Errorf("range %v, want [3 9] in UTF-16 units", m.Ranges[0])
	}
}

func TestLoadToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gitcue", "browse-token")
	first, err := LoadToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if !validToken(first) {
		t.Errorf("token %q isn't 32 hex-encoded bytes", first)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("token file mode %v, want 0600", fi.Mode().Perm())
	}
	if again, _ := LoadToken(path); again != first {
		t.Errorf("second load gave a new token")
	}
	os.WriteFile(path, []byte("nonsense"), 0o600)
	if _, err := LoadToken(path); err == nil {
		t.Errorf("a corrupt token file loaded without error")
	}
}

func TestStatus(t *testing.T) {
	st := decode[repoStatus](t, get(newServer(t, true), apiURL("status", "repo", "alpha")))
	want := map[string]string{"docs/guide.md": "M", "docs/note.txt": "M", "new.txt": "U"}
	if !maps.Equal(st.Changes, want) {
		t.Errorf("changes %v, want %v", st.Changes, want)
	}
	if st.GitHub != "https://github.com/example/alpha" || st.Ref != "main" {
		t.Errorf("GitHub %q at %q", st.GitHub, st.Ref)
	}
	// The worktree's branch isn't on origin, so links use the default branch.
	if st := decode[repoStatus](t, get(newServer(t, true), apiURL("status", "repo", "worktrees/alpha/feature"))); st.Ref != "main" {
		t.Errorf("worktree ref %q, want main", st.Ref)
	}
	if st := decode[repoStatus](t, get(newServer(t, true), apiURL("status", "repo", "beta"))); st.GitHub != "" {
		t.Errorf("beta has no remote, but GitHub is %q", st.GitHub)
	}
}

func TestUncommitted(t *testing.T) {
	h := newServer(t, true)
	// alpha: guide.md and note.txt changed, new.txt untracked, deleted.txt
	// deleted. The worktree: feature.txt untracked.
	for repo, want := range map[string]int{"alpha": 4, "worktrees/alpha/feature": 1, "beta": 0} {
		got := decode[struct{ Count int }](t, get(h, apiURL("uncommitted", "repo", repo)))
		if got.Count != want {
			t.Errorf("%s: %d uncommitted, want %d", repo, got.Count, want)
		}
	}
	if rec := get(h, apiURL("uncommitted", "repo", "nope")); rec.Code != http.StatusNotFound {
		t.Errorf("unknown repo: %d", rec.Code)
	}
}

func TestGitHubRemotes(t *testing.T) {
	for _, remote := range []string{
		"git@github.com:example/alpha.git",
		"https://github.com/example/alpha.git",
		"https://github.com/example/alpha",
		"ssh://git@github.com/example/alpha.git",
	} {
		m := gitHubRemote.FindStringSubmatch(remote)
		if m == nil || m[1] != "example/alpha" {
			t.Errorf("%s: %v", remote, m)
		}
	}
	for _, remote := range []string{"https://gitlab.com/example/alpha.git", "https://github.com.evil.example/a/b", "/srv/git/alpha"} {
		if gitHubRemote.MatchString(remote) {
			t.Errorf("%s counted as GitHub", remote)
		}
	}
}

func TestBlame(t *testing.T) {
	h := newServer(t, true)
	b := decode[blame](t, get(h, apiURL("blame", "repo", "alpha", "path", "app/models/user.rb")))
	if !b.Committed || len(b.Lines) != 11 || len(b.Commits) != 2 {
		t.Fatalf("blame: %+v", b)
	}
	first, second := b.Commits[b.Lines[0]], b.Commits[b.Lines[10]]
	if first.Subject != "alpha" || second.Subject != "feat(user): say goodbye (#34)" || !first.You || first.Author != "Fixture" || first.Time == 0 {
		t.Errorf("commits %+v and %+v", first, second)
	}

	guide := decode[blame](t, get(h, apiURL("blame", "repo", "alpha", "path", "docs/guide.md")))
	if last := guide.Commits[guide.Lines[len(guide.Lines)-1]]; last.Hash != uncommitted || !last.You {
		t.Errorf("guide's last line: %+v", last)
	}
	if b := decode[blame](t, get(h, apiURL("blame", "repo", "alpha", "path", "new.txt"))); b.Committed {
		t.Errorf("new.txt was never committed, but blame says %+v", b)
	}
	if rec := get(h, apiURL("blame", "repo", "alpha", "path", ".git/config")); rec.Code != http.StatusNotFound {
		t.Errorf(".git/config blame: %d", rec.Code)
	}
}

func TestCommits(t *testing.T) {
	h := newServer(t, true)
	last := decode[struct{ Commit *commit }](t, get(h, apiURL("last-commit", "repo", "alpha", "path", "app/models/user.rb")))
	if last.Commit == nil || last.Commit.Subject != "feat(user): say goodbye (#34)" {
		t.Fatalf("user.rb's last commit: %+v", last.Commit)
	}
	if none := decode[struct{ Commit *commit }](t, get(h, apiURL("last-commit", "repo", "alpha", "path", "new.txt"))); none.Commit != nil {
		t.Errorf("new.txt was never committed, but has %+v", none.Commit)
	}

	c := decode[commit](t, get(h, apiURL("commit", "repo", "alpha", "hash", last.Commit.Hash)))
	for _, want := range []string{
		`<a href="https://github.com/example/alpha/issues/12">#12</a>`,
		"<h2>What</h2>",
		"<code>#99</code>",
		"javascript:alert(2)",
	} {
		if !strings.Contains(c.Body, want) {
			t.Errorf("body lacks %s:\n%s", want, c.Body)
		}
	}
	if strings.Contains(c.Body, `href="javascript:`) {
		t.Errorf("body links a javascript: URL:\n%s", c.Body)
	}
	for _, hash := range []string{"HEAD", "--output=/tmp/x", uncommitted, strings.Repeat("a", 40)} {
		if rec := get(h, apiURL("commit", "repo", "alpha", "hash", hash)); rec.Code == http.StatusOK {
			t.Errorf("commit %s: %d", hash, rec.Code)
		}
	}
}

func TestSearchFilters(t *testing.T) {
	h := newServer(t, true)
	for _, c := range []struct {
		params []string
		want   []string
	}{
		{[]string{"include", "app/**/*.rb"}, []string{"app/models/user.rb"}},
		{[]string{"include", "*.txt"}, []string{"new.txt"}},
		{[]string{"include", "app"}, []string{"app/models/user.rb"}},
		{[]string{"include", "*.rb, *.txt"}, []string{"app/models/user.rb", "new.txt"}},
		{[]string{"exclude", "app/"}, []string{"new.txt"}},
		{[]string{"word", "1"}, []string{"app/models/user.rb", "new.txt"}},
	} {
		paths, _ := search(t, h, append([]string{"q", "needle"}, c.params...)...)
		if !slices.Equal(paths, c.want) {
			t.Errorf("%v: %v, want %v", c.params, paths, c.want)
		}
	}
	if paths, _ := search(t, h, "q", "needl", "word", "1"); len(paths) != 0 {
		t.Errorf("whole word needl matched %v", paths)
	}
}

func TestWholeWords(t *testing.T) {
	for _, c := range []struct {
		q, line string
		want    int
	}{
		{"café", "un café noir", 1},
		{"café", "cafés", 0},
		{"caf", "un café noir", 0},
		{"@user", "ping @user now", 1},
		{"@user", "ping @username", 0},
		{"user", "ping @user now", 1},
		{"needle", "needle_case", 0},
		{"needle", "needle-case", 1},
	} {
		re, err := searchPattern(c.q, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := len((matcher{re: re, wholeWord: true}).find([]byte(c.line))); got != c.want {
			t.Errorf("%q in %q: %d matches, want %d", c.q, c.line, got, c.want)
		}
	}
}

func TestGlobList(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"*.rb", "user.rb", true},
		{"*.rb", "app/models/user.rb", true},
		{"*.rb", "app/models/user.rbx", false},
		{"app/*.rb", "app/models/user.rb", false},
		{"app/**/*.rb", "app/user.rb", true},
		{"app/**/*.rb", "lib/app/user.rb", false},
		{"spec", "spec/models/user_spec.rb", true},
		{"spec", "app/spec/x.rb", true},
		{"spec", "specs/x.rb", false},
		{"app/models/", "app/models/user.rb", true},
		{"u?er.rb", "app/user.rb", true},
		{"a.b", "axb", false},
		{"/app", "app/user.rb", true},
		{"/app", "lib/app/user.rb", false},
		{"/*.txt", "new.txt", true},
		{"/*.txt", "docs/note.txt", false},
	} {
		globs, err := globList(c.glob)
		if err != nil {
			t.Fatal(err)
		}
		if got := matchesAny(globs, c.path); got != c.want {
			t.Errorf("%s on %s: %v, want %v", c.glob, c.path, got, c.want)
		}
	}
	for _, glob := range []string{"*.{rb,erb}", "[ab].txt"} {
		if _, err := globList(glob); err == nil {
			t.Errorf("%s: want an error", glob)
		}
	}
}

func TestDiff(t *testing.T) {
	h := newServer(t, true)
	changes := func(path string, params ...string) fileDiff {
		t.Helper()
		return decode[fileDiff](t, get(h, apiURL("diff", append([]string{"repo", "alpha", "path", path}, params...)...)))
	}
	kinds := func(d fileDiff, kind string) (n int, html string) {
		for _, hunk := range d.Hunks {
			for _, l := range hunk.Lines {
				if l.Kind == kind {
					n++
					html += l.HTML + "\n"
				}
			}
		}
		return n, html
	}

	guide := changes("docs/guide.md")
	if n, html := kinds(guide, "added"); n != 2 || !strings.Contains(html, "An uncommitted line.") {
		t.Errorf("guide.md added %d lines:\n%s", n, html)
	}
	if n, _ := kinds(guide, "removed"); n != 2 {
		t.Errorf("guide.md removed %d lines, want 2", n)
	}
	if last := guide.Hunks[0].Lines[len(guide.Hunks[0].Lines)-1]; last.New != 5 {
		t.Errorf("guide.md's added line is line %d, want 5", last.New)
	}
	if d := changes("app/models/user.rb"); len(d.Hunks) != 0 {
		t.Errorf("unchanged user.rb has %d hunks", len(d.Hunks))
	}
	if n, _ := kinds(changes("new.txt"), "added"); n != 1 {
		t.Errorf("untracked new.txt added %d lines, want 1", n)
	}
	if d := changes(".env.local"); len(d.Hunks) != 0 {
		t.Errorf("ignored .env.local has %d hunks", len(d.Hunks))
	}

	// Git would read n?te.txt as a pattern that matches note.txt too.
	if d := changes("docs/n?te.txt"); len(d.Hunks) != 0 {
		t.Errorf("unchanged n?te.txt has note.txt's %d hunks", len(d.Hunks))
	}
	if h := decode[struct{ Commits []commit }](t, get(h, apiURL("history", "repo", "alpha", "path", "docs/n?te.txt"))); len(h.Commits) != 1 {
		t.Errorf("n?te.txt has %d commits, want 1", len(h.Commits))
	}

	history := decode[struct{ Commits []commit }](t, get(h, apiURL("history", "repo", "alpha", "path", "app/models/user.rb")))
	var subjects []string
	for _, c := range history.Commits {
		subjects = append(subjects, c.Subject)
	}
	if want := []string{"feat(user): say goodbye (#34)", "alpha"}; !slices.Equal(subjects, want) {
		t.Fatalf("history %v, want %v", subjects, want)
	}
	n, html := kinds(changes("app/models/user.rb", "commit", history.Commits[0].Hash), "added")
	if n != 6 || !strings.Contains(html, `<span class="nc">Farewell</span>`) {
		t.Errorf("goodbye commit added %d lines:\n%s", n, html)
	}
	if n, _ := kinds(changes("app/models/user.rb", "commit", history.Commits[1].Hash), "added"); n != 5 {
		t.Errorf("first commit added %d lines, want 5", n)
	}
	for _, hash := range []string{"HEAD", "--output=/tmp/x", uncommitted} {
		if rec := get(h, apiURL("diff", "repo", "alpha", "path", "app/models/user.rb", "commit", hash)); rec.Code != http.StatusBadRequest {
			t.Errorf("diff at %s: %d", hash, rec.Code)
		}
	}
}

// newRepo makes a repo with one committed file, a.txt.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "start"},
	} {
		if _, err := git.Run(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := git.Run(dir, "add", "a.txt"); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLeavesOutNestedRepos(t *testing.T) {
	dir := newRepo(t)
	if _, err := git.Run(dir, "init", "-q", "nested"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "nested", "b.txt"), []byte("b\n"), 0o644)
	l, err := listFiles(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l.Files, []string{"a.txt"}) {
		t.Errorf("files %q, want only a.txt", l.Files)
	}
}

// git status rewrites a stale index unless optional locks are off, and the
// lock it takes makes your own git add or commit fail meanwhile.
func TestStatusLeavesTheIndexAlone(t *testing.T) {
	dir := newRepo(t)
	index := filepath.Join(dir, ".git", "index")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(dir, "a.txt"), old, old)
	os.Chtimes(index, old, old)
	before, _ := os.Stat(index)
	if _, err := gitRun(dir, "status", "--porcelain"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(index); !after.ModTime().Equal(before.ModTime()) {
		t.Error("git status rewrote the index")
	}
}

func TestLineCountsCarryOnAsALogGrows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	var c lineCounts
	count := func(text string, appending bool) int {
		t.Helper()
		flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if appending {
			flags = os.O_WRONLY | os.O_APPEND
		}
		w, err := os.OpenFile(path, flags, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		w.WriteString(text)
		w.Close()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		info, _ := f.Stat()
		n, err := c.before(path, f, info, info.Size()-2)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count("a\nb\nc\n", false); n != 2 {
		t.Errorf("first count %d, want 2", n)
	}
	if n := count("d\ne\n", true); n != 4 {
		t.Errorf("after appending, %d, want 4", n)
	}
	if n := count("x\n", false); n != 0 {
		t.Errorf("after truncating, %d, want 0", n)
	}
}

func TestExplainsSubmodules(t *testing.T) {
	root := t.TempDir()
	sub, main := newRepo(t), filepath.Join(root, "main")
	if _, err := git.Run(sub, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "-m", "sub"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(newRepo(t), main); err != nil {
		t.Fatal(err)
	}
	if _, err := git.Run(main, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub"); err != nil {
		t.Fatal(err)
	}
	s, err := New(root, false, testToken)
	if err != nil {
		t.Fatal(err)
	}
	rec := get(s.Handler(), apiURL("file", "repo", "main", "path", "sub"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "sub is a submodule") {
		t.Errorf("opening a submodule: %d %s", rec.Code, rec.Body)
	}
}
