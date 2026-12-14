# gitcue

A small terminal UI for the step before a commit goes live: review your
changes, stage whole files or individual changes, and commit.

- One list of changed files, each marked fully staged (`✓`), partly staged
  (`~`) or not staged (`·`)
- One diff per file showing everything since the last commit. Staged changes
  have green and red line numbers and a brighter background, unstaged ones
  grey line numbers, and nothing disappears when you toggle it, so you can
  always change your mind
- **Syntax-highlighted** diffs with old/new **line numbers**
- Unchanged code between changes is collapsed. **Expand** it (20 lines at a
  time, or all) to see the surrounding context
- Toggle **whole files**, **individual changes** or **single lines**, in
  and out of the commit
- **Commit** with a summary and description
- **Preview** any text file full screen: Markdown rendered, anything else
  as highlighted source
- Shows the current **branch**
- **History**: browse the current branch's commits, newest first, with each
  commit's message, changed files and diffs. Read-only. Commits that haven't
  been pushed are marked `↑`, and committing takes you there to see the new one
- **Branch diff**: every commit on the current branch combined into one diff,
  file by file, like a pull request
- **Unpushed diff**: the changes a push would add, to check them over first
- Mouse support: click files, click a line number to toggle that line (or
  drag over line numbers to toggle several), click
  `N unchanged lines` to expand, scroll, and drag over code in the diff or
  preview, or over the commit message, to **copy** it

Staging uses git's real index, so `git status` and other git tools always
agree with what gitcue shows.

Deliberately out of scope: push/pull, merging, rebasing, branch switching.

`gitcue browse` is a separate, read-only mode for reading code in a web
browser when your editor can't see the disk it's on, such as code inside a VM
or container. See [Browsing code](#browsing-code).

## Install

Needs Go 1.25+.

```sh
go install github.com/paulsturgess/gitcue@latest
```

To run gitcue as `git cue` too, add a `git-cue` link next to the binary:

```sh
ln -s gitcue "$(go env GOPATH)/bin/git-cue"
```

## Usage

Run `gitcue`, or `git cue` with the link, inside a git repository.

| Where | Key | Action |
|---|---|---|
| Anywhere | `1`–`4` | Show the Changes, Unpushed, Branch or History tab (or click the tab) |
| | `space` / `s` | Toggle the selected file (file list) or the line under the cursor (diff) |
| | `a` | Stage every file, or unstage them all if they're all already fully staged |
| | `tab` | Switch between the file list and the diff |
| | `f` | Toggle full-screen diff (hides the file list) |
| | `[` / `]` | Previous / next file (works in full screen too) |
| | `c` | Commit staged changes: fill in the summary (and optional description), then `tab` to the Commit button and press `enter`, or click it. Drag over the summary or description to copy it; paste with your terminal's usual shortcut. `esc` cancels |
| | `o` | Open the file's working-tree version full screen: Markdown rendered, anything else as highlighted source. `↑` `↓`, `pgup` `pgdown` and `g` `G` scroll, `m` flips a Markdown file between the rendered view and the source, `[` / `]` move to other files, drag copies text, `o`, `space` or `esc` closes it |
| | `r` | Refresh (also happens automatically when the terminal regains focus) |
| | `esc` | Back: leave full screen, return to the file list, or cancel the commit dialog |
| | `q` | Quit (asks first if you have an unfinished commit message, and does nothing in full screen or a preview; `ctrl+c` always quits immediately) |
| File list | `↑` `↓` / `j` `k` | Select a file |
| | `enter` | Move into the diff |
| Diff | `↑` `↓` / `j` `k` | Move the cursor |
| | `n` / `p` | Jump to the next / previous change |
| | click / drag | Click a line number to toggle that line, or drag down the line numbers to toggle a range (the first line decides whether the range is staged or unstaged) |
| | drag over code | Copy the text dragged over, without line numbers or `+`/`-` signs |
| | `e` / `E` | Expand 20 / all hidden lines above the current change |
| | `pgup` `pgdown` `g` `G` | Scroll by half a page / to the top / to the bottom |

### Copying text

Copying locally uses the system clipboard; over
SSH gitcue asks the terminal to set the clipboard (OSC 52), which some
terminals need allowing first (in iTerm2: *Applications in terminal may
access clipboard*). To select text anywhere else, use your terminal's own
selection by holding Shift while dragging (Option in iTerm2).

## Tabs

Each tab's list starts with a row saying what's in it, such as how many files
are staged or how many commits a diff combines. Pressing a tab's key again
works the tab's diff out afresh.

Unpushed, Branch and History all depend on the branch the current branch was
made from. Git doesn't record which branch a branch was made from,
so gitcue picks the other branch, local or remote, that the current branch is
fewest commits ahead of, leaving out branches made from the current branch.

### Changes (`1`)

The Changes tab is where you stage and commit, using the keys above. In the
file list, `space` on a partly staged file stages the rest of the file, and on
a fully staged file unstages the file. Deleted, renamed and binary files can
only be toggled as a whole.

### Unpushed (`2`)

The Unpushed tab shows the unpushed diff on any branch, `main` included: what
a push would add to the upstream, combined into one diff with the files on
the left. The tab is dimmed when there's nothing to push. Changes from the
branch the current branch was made from are left out, so after rebasing onto
a newer `main` the tab shows only your new work. Leaving those changes out
needs the rebase to have applied cleanly: if you resolved conflicts with
`main`, gitcue can't tell your changes from `main`'s and says so. A branch
that's never been pushed is all unpushed.

### Branch (`3`)

The Branch tab shows the branch diff: all the branch's commits combined,
compared with where the branch forked from the branch it was made from, with
the files on the left and the details above the diff saying which branch the
diff is compared with. The diff includes your uncommitted changes, staged or
not, untracked files included, and the details say so: `w` leaves the
uncommitted changes out to show only what's committed, and `w` again puts them
back. Your staging is left as it is. On the default branch the tab is dimmed
and says why there's nothing to show.

### History (`4`)

In History the panes are commits, the selected commit's files and the diff,
left to right: `tab` cycles through the panes, `enter` / `esc` move right /
left, and `↑` `↓`, `[` / `]`, `n` / `p`, `e` / `E` and `f` work as in Changes.
`y`, or clicking the short SHA in the commit's details, copies the full SHA.
Merge commits are shown against their first parent.

A commit counts as not pushed, and is marked `↑`, when the commit isn't on the
branch's upstream or, for a branch without one, on any remote branch. Commits
from the branch the current branch was made from don't count, and nor do ones
whose changes the upstream already has, so after rebasing onto a newer `main`
only what's really new is marked. On a branch other than the default one,
commits that aren't the branch's own are dimmed.

## Browsing code

`gitcue browse [dir]` serves a web page for browsing every git repo directly
under `dir` (default `~/src`), and each repo's worktrees:

- A **repo list** showing each repo and worktree with its branch, latest
  commit and how many changes aren't committed yet, with a filter box
- A **file tree** of the files git lists: tracked files and new files git
  doesn't ignore. Never `node_modules` or build output, unless you ask.
  Files changed since the last commit are marked M (modified), A (added) or
  U (untracked), and folders holding them get a dot. The page asks git again
  when you come back to its tab
- **Highlighted files** with line numbers and indent guides. Click a number
  to link to the line, and shift-click another to link to the range. Select
  a word to highlight everywhere else it appears. **Wrap** (`Alt+Z` or `⌥Z`)
  wraps long lines. Lines changed since the last commit get VS Code's change
  bars, and **Changes** shows the file's uncommitted changes as a diff
- **Blame**, as GitLens shows it: click a line to see who last changed it,
  when, and the commit's subject. Hover over that for the whole commit
  message, with links to the commit and its pull request on GitHub. The
  file's header shows the commit that last changed the file, and **History**
  lists the latest 50 commits that changed it, each opening what that commit
  changed in the file
- **Copy** the file's relative path, or its URL on GitHub with the selected
  lines. GitHub links point at the tree's branch when origin has it,
  otherwise at origin's default branch
- **Markdown** rendered, with a Source/Preview toggle, an outline of the
  headings, and a Copy button on each code block. Relative links and images
  open from the same repo. Raw HTML in Markdown is left out, and images
  from other sites, such as CI badges, don't load, so the page never
  contacts another site
- **Go to file** (`Ctrl+P` or `⌘P`): a fuzzy finder that filters as you type,
  and lists the files you opened most recently before you type
- **Search** (`Ctrl+Shift+F` or `⌘⇧F`): plain text or a regular expression,
  whole words if you like, with results streamed as they're found. **⋯**
  narrows the search to files to include or exclude, such as `app/**/*.rb`. Log files (`*.log` and anything
  under a `log/` folder) aren't searched
- Every file, folder and line has its own URL, so the back button and
  bookmarks work

Each repo's file list is read from git when you open the repo. **Reload
files** reads the list again, for files created since.

| Flag | Default | What it does |
|---|---|---|
| `--addr` | `127.0.0.1:7070` | The address to listen on |
| `--ignored` | off | Also show the files git ignores, such as `.env.local`, to debug an app from config that never goes into git. Each wholly ignored folder, such as `node_modules/`, shows dimmed and loads only when expanded. The finder and search include ignored files but never what's inside ignored folders |
| `--url` | | Print the URL with the access token and exit |

### Access token

Every request for repo data needs an access token. `gitcue browse` makes the
token on its first start, keeps the token in `gitcue/browse-token` under your
config folder (`~/.config` on Linux), and prints a URL carrying the token
after a `#`, the part of a URL browsers never send to a server. Opening that
URL once saves the token in that browser, after which `http://localhost:7070/`
works on its own. `gitcue browse --url` prints the URL again. Delete the token
file and restart to shut every browser out.

The browser keeps the token in the page's own storage rather than a cookie,
because browsers send a `localhost` cookie to every port, so any other app
you open on `localhost` would receive the token.

The token matters when `gitcue browse` has to listen on an address other
processes can reach. For example, a port published from a VM may need
`--addr 0.0.0.0:7070`, which other containers on the VM can also reach.

The server also refuses any request whose `Host` isn't `localhost` or
`127.0.0.1`, so a web page can't reach the server through DNS rebinding.
Files are only served from the repo's file list, through Go's `os.Root`, so
`..`, absolute paths and symlinks that lead out of the repo are refused. A
symlink is only followed to a file that's in the list too.

Large files show their first 1 MB, and logs their last 1 MB. Search skips
files over 1 MB and binary files, and stops at 1,000 matches.

## Development

```sh
go test ./...
go run .
./build        # install to ~/.local/bin/gitcue (and git-cue)
```

`internal/browse/testdata/make-fixture <dir>` builds the folder of repos the
`gitcue browse` tests use, for trying the browser by hand too:
`gitcue browse --ignored <dir>/src`.

`TestPage` drives the `gitcue browse` page in headless Chrome. It finds
Chrome through `GITCUE_TEST_CHROME` or the usual install paths, and skips
when there's none, except in CI (`CI` set), where a missing Chrome fails it.
`go test -short` leaves it out.

## License

MIT. See [LICENSE](LICENSE).
