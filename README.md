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

## Development

```sh
go test ./...
go run .
./build        # install to ~/.local/bin/gitcue (and git-cue)
```

## License

MIT. See [LICENSE](LICENSE).
