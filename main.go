// gitcue is a small terminal UI for reviewing changes, staging them file by
// file or hunk by hunk, and committing.
package main

import (
	"fmt"
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/paulsturgess/gitcue/internal/git"
	"github.com/paulsturgess/gitcue/internal/ui"
)

// version is set at build time via -ldflags (see ./build).
var version = "dev"

const usage = `gitcue: review, stage and commit changes.

Usage: gitcue            (run inside a git repository)
       git cue           (same thing, when git-cue is on your PATH)
       gitcue browse     (browse the repos under ~/src in a web browser;
                          see gitcue browse --help)

Files pane:  ↑↓ select · s stage/unstage file · enter view diff
Diff pane:   ↑↓ move · n/p next/prev change · [ ] prev/next file
             s toggle line (or click its number, or drag over several)
             e expand 20 hidden lines · E expand all · f full screen
             drag over code to copy it
Anywhere:    1 changes · 2 history · o preview · c commit · r refresh
             esc back · q quit
History:     tab commits/files/diff · y copy commit sha · read-only
`

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-v", "--version", "version":
			fmt.Println("gitcue", version)
			return
		case "browse":
			os.Exit(runBrowse(os.Args[2:]))
		case "-h", "--help", "help":
			fmt.Print(usage)
			return
		default:
			fmt.Fprintf(os.Stderr, "gitcue: unknown argument %q\n\n%s", os.Args[1], usage)
			os.Exit(2)
		}
	}

	if _, err := exec.LookPath("git"); err != nil {
		fmt.Fprintln(os.Stderr, "gitcue: git is not installed or not on your PATH")
		os.Exit(1)
	}
	repo, err := git.Open(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitcue: not inside a git repository")
		os.Exit(1)
	}

	p := tea.NewProgram(ui.New(repo), tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "gitcue:", err)
		os.Exit(1)
	}
}
