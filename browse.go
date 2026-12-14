package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/paulsturgess/gitcue/internal/browse"
)

const browseUsage = `Usage: gitcue browse [flags] [dir]

Serves a web page for browsing the code in every git repo directly under dir
(default ~/src) and in their worktrees: a file tree, highlighted files,
rendered Markdown, a fuzzy file finder (Ctrl+P) and search (Ctrl+Shift+F).

The URL printed on start carries an access token. Opening it once saves the
token in that browser, after which http://localhost:<port>/ works on its
own. The token is kept in %s.

Flags:
`

// runBrowse runs `gitcue browse` and returns the exit code.
func runBrowse(args []string) int {
	tokenPath, err := browse.TokenPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitcue browse:", err)
		return 1
	}
	fs := flag.NewFlagSet("browse", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:7070", "address to listen on")
	withIgnored := fs.Bool("ignored", false, "also show files git ignores, such as .env.local")
	printURL := fs.Bool("url", false, "print the URL with the access token and exit")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), browseUsage, tokenPath)
		fs.PrintDefaults()
	}
	dir, err := parseBrowseArgs(fs, args)
	if err == flag.ErrHelp {
		return 0
	}
	if err == errBadFlag {
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitcue browse:", err)
		return 2
	}

	_, port, err := net.SplitHostPort(*addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitcue browse: --addr needs a host and port, such as 127.0.0.1:7070")
		return 2
	}
	token, err := browse.LoadToken(tokenPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitcue browse:", err)
		return 1
	}
	// The token goes in the fragment, which browsers never send to a server.
	url := fmt.Sprintf("http://localhost:%s/#token=%s", port, token)
	if *printURL {
		fmt.Println(url)
		return 0
	}

	if _, err := exec.LookPath("git"); err != nil {
		fmt.Fprintln(os.Stderr, "gitcue browse: git is not installed or not on your PATH")
		return 1
	}
	srv, err := browse.New(dir, *withIgnored, token)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitcue browse:", err)
		return 1
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitcue browse:", err)
		return 1
	}
	fmt.Printf("gitcue browse: serving the repos under %s\nOpen %s\n", dir, url)
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	if err := hs.Serve(ln); err != nil {
		fmt.Fprintln(os.Stderr, "gitcue browse:", err)
		return 1
	}
	return 0
}

// errBadFlag stands for a mistake in the flags, which the flag package has
// already printed along with the usage.
var errBadFlag = errors.New("bad flag")

// parseBrowseArgs parses flags on either side of the optional dir.
func parseBrowseArgs(fs *flag.FlagSet, args []string) (string, error) {
	parse := func(args []string) error {
		err := fs.Parse(args)
		if err != nil && err != flag.ErrHelp {
			return errBadFlag
		}
		return err
	}
	if err := parse(args); err != nil {
		return "", err
	}
	var dir string
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
		if err := parse(fs.Args()[1:]); err != nil {
			return "", err
		}
		if fs.NArg() > 0 {
			return "", fmt.Errorf("one folder at most, got %q and %q", dir, fs.Arg(0))
		}
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, "src")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder", abs)
	}
	return abs, nil
}
