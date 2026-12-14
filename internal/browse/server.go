// Package browse is a small web server for browsing the code in the git
// repos under one folder: a file tree, highlighted files, rendered Markdown,
// a fuzzy file finder and search.
package browse

import (
	"bytes"
	"cmp"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

//go:embed static
var static embed.FS

//go:embed static/index.html
var indexPage []byte

// Server serves the repos under root. Every API request needs the token, as
// a bearer token, because the server may have to bind an interface other
// processes on the machine can reach. Pages get the token from the URL's
// fragment, which gitcue browse prints.
type Server struct {
	root        string
	withIgnored bool
	token       string
	css         []byte

	mu    sync.Mutex
	repos map[string]Repo
	lists map[string]*fileList

	logLines lineCounts
}

// New returns a server for the repos directly under root. withIgnored also
// shows the files git ignores.
func New(root string, withIgnored bool, token string) (*Server, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if !validToken(token) {
		return nil, errors.New("invalid access token")
	}
	css, err := chromaCSS()
	if err != nil {
		return nil, err
	}
	return &Server{root: root, withIgnored: withIgnored, token: token, css: css, lists: map[string]*fileList{}}, nil
}

// Handler is the server's HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	staticFS, _ := fs.Sub(static, "static")
	mux.Handle("GET /_/static/", http.StripPrefix("/_/static/", http.FileServerFS(staticFS)))
	mux.HandleFunc("GET /_/chroma.css", s.handleCSS)
	mux.HandleFunc("GET /", s.handlePage)

	// The page shell above holds no repo data, so only the API needs the token.
	api := http.NewServeMux()
	api.HandleFunc("GET /_/api/repos", s.handleRepos)
	api.HandleFunc("GET /_/api/files", s.handleFiles)
	api.HandleFunc("GET /_/api/dir", s.handleDir)
	api.HandleFunc("GET /_/api/file", s.handleFile)
	api.HandleFunc("GET /_/api/raw", s.handleRaw)
	api.HandleFunc("GET /_/api/search", s.handleSearch)
	api.HandleFunc("GET /_/api/status", s.handleStatus)
	api.HandleFunc("GET /_/api/uncommitted", s.handleUncommitted)
	api.HandleFunc("GET /_/api/blame", s.handleBlame)
	api.HandleFunc("GET /_/api/commit", s.handleCommit)
	api.HandleFunc("GET /_/api/last-commit", s.handleLastCommit)
	api.HandleFunc("GET /_/api/diff", s.handleDiff)
	api.HandleFunc("GET /_/api/history", s.handleHistory)
	mux.Handle("GET /_/api/", s.checkToken(api))

	return s.checkHost(securityHeaders(mux))
}

// checkHost refuses requests for any other host name, so a web page can't
// reach the server through DNS rebinding.
func (s *Server) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "localhost" && host != "127.0.0.1" {
			http.Error(w, "gitcue browse only answers to localhost and 127.0.0.1", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkToken lets a request through when its Authorization header holds
// the token. Pages keep the token in their own storage, which browsers keep
// apart by port, unlike cookies.
func (s *Server) checkToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !s.tokenMatches(token) {
			writeError(w, http.StatusUnauthorized, errors.New("this browser doesn't have gitcue browse's access token"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) tokenMatches(token string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) == 1
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handlePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(indexPage)
}

func (s *Server) handleCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(s.css)
}

func (s *Server) handleRepos(w http.ResponseWriter, r *http.Request) {
	repos, err := s.loadRepos()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, map[string]any{"repos": repos})
}

func (s *Server) loadRepos() ([]Repo, error) {
	repos, err := findRepos(s.root)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]Repo, len(repos))
	for _, r := range repos {
		byName[r.Name] = r
	}
	s.mu.Lock()
	s.repos = byName
	s.mu.Unlock()
	return repos, nil
}

// repo finds a repo by name, looking again in case it was cloned since.
func (s *Server) repo(name string) (Repo, bool) {
	s.mu.Lock()
	r, ok := s.repos[name]
	s.mu.Unlock()
	if ok {
		return r, true
	}
	if _, err := s.loadRepos(); err != nil {
		return Repo{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok = s.repos[name]
	return r, ok
}

// repoFiles finds the request's repo and its file list, asking git afresh
// when reload is set or the list hasn't been loaded yet.
func (s *Server) repoFiles(w http.ResponseWriter, r *http.Request, reload bool) (Repo, *fileList, bool) {
	repo, ok := s.repo(r.URL.Query().Get("repo"))
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("no such repo"))
		return Repo{}, nil, false
	}
	s.mu.Lock()
	l := s.lists[repo.Path]
	s.mu.Unlock()
	if l != nil && !reload {
		return repo, l, true
	}
	l, err := listFiles(repo.Path, s.withIgnored)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return Repo{}, nil, false
	}
	s.mu.Lock()
	s.lists[repo.Path] = l
	s.mu.Unlock()
	return repo, l, true
}

func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	if _, l, ok := s.repoFiles(w, r, true); ok {
		writeJSON(w, l)
	}
}

// openFile is the file or folder a request names, opened inside its repo.
type openFile struct {
	repo Repo
	path string
	root *os.Root
	file *os.File
	info fs.FileInfo
}

func (o *openFile) Close() {
	o.file.Close()
	o.root.Close()
}

// open opens the request's path, if the repo's file list allows it, through
// os.Root, which refuses symlinks that lead out of the repo.
func (s *Server) open(w http.ResponseWriter, r *http.Request) (*openFile, bool) {
	repo, l, ok := s.repoFiles(w, r, false)
	if !ok {
		return nil, false
	}
	p := r.URL.Query().Get("path")
	if !l.allows(p) {
		writeError(w, http.StatusNotFound, errors.New("not a file in this repo"))
		return nil, false
	}
	if !linksWithinList(repo.Path, p, l) {
		writeError(w, http.StatusNotFound, fmt.Errorf("%s is a symlink to a file gitcue browse doesn't show.", p))
		return nil, false
	}
	root, err := os.OpenRoot(repo.Path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return nil, false
	}
	f, err := root.Open(p)
	if err != nil {
		writeError(w, http.StatusNotFound, openError(root, p, err))
		root.Close()
		return nil, false
	}
	info, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		f.Close()
		root.Close()
		return nil, false
	}
	return &openFile{repo: repo, path: p, root: root, file: f, info: info}, true
}

// linksWithinList reports whether p, after following any symlinks, is still
// a path the file list allows, so a committed link can't show .git or an
// ignored file. A path that doesn't resolve is left for opening to report.
func linksWithinList(repoPath, p string, l *fileList) bool {
	top, err := filepath.EvalSymlinks(repoPath)
	if err != nil {
		return false
	}
	real, err := filepath.EvalSymlinks(filepath.Join(top, p))
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(top, real)
	return err == nil && l.allows(filepath.ToSlash(rel))
}

// openError explains why a listed file can't be opened.
func openError(root *os.Root, p string, err error) error {
	fi, lerr := root.Lstat(p)
	switch {
	case errors.Is(lerr, fs.ErrNotExist):
		return fmt.Errorf("%s no longer exists. Reload the files to update the list.", p)
	case lerr == nil && fi.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a symlink that leads outside the repo or to nothing, so gitcue browse doesn't open it.", p)
	}
	return err
}

type dirEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}

// handleDir lists one level of a wholly ignored folder, which the file tree
// loads only when the folder is expanded.
func (s *Server) handleDir(w http.ResponseWriter, r *http.Request) {
	o, ok := s.open(w, r)
	if !ok {
		return
	}
	defer o.Close()
	if !o.info.IsDir() {
		writeError(w, http.StatusBadRequest, errors.New("not a folder"))
		return
	}
	des, err := o.file.ReadDir(-1)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	entries := make([]dirEntry, len(des))
	for i, de := range des {
		isDir := de.IsDir()
		if de.Type()&fs.ModeSymlink != 0 {
			fi, err := o.root.Stat(o.path + "/" + de.Name())
			isDir = err == nil && fi.IsDir()
		}
		entries[i] = dirEntry{Name: de.Name(), Dir: isDir}
	}
	slices.SortFunc(entries, func(a, b dirEntry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	writeJSON(w, map[string]any{"entries": entries})
}

func writeJSON(w http.ResponseWriter, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// Highlighted code is mostly markup, which escaping would double in size.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

func writeError(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
