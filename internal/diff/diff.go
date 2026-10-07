// Package diff parses single-file unified diffs, builds single-hunk patches
// for partial staging, and works out the unchanged gaps between hunks.
package diff

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Kind is the type of a diff line.
type Kind int

const (
	Context Kind = iota
	Added
	Removed
	NoNewline // "\ No newline at end of file"
)

// Line is one line of a hunk. Old and New are 1-based line numbers on each
// side, or 0 when the line doesn't exist on that side.
type Line struct {
	Kind     Kind
	Text     string
	Old, New int
}

// Hunk is one @@ block.
type Hunk struct {
	Header                                 string
	OldStart, OldCount, NewStart, NewCount int
	Section                                string // text after the closing @@, usually the enclosing function
	Lines                                  []Line
	raw                                    []string
}

// File is a parsed diff for a single file.
type File struct {
	Header  []string // everything before the first hunk
	Hunks   []Hunk
	Binary  bool
	NewFile bool
	Deleted bool
	Renamed bool
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@ ?(.*)$`)

// Parse parses the output of `git diff` for a single file.
func Parse(text string) *File {
	f := &File{}
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return f
	}
	cur := -1
	var o, n int
	for _, l := range strings.Split(text, "\n") {
		if m := hunkHeader.FindStringSubmatch(l); m != nil {
			h := Hunk{
				Header:   l,
				OldStart: atoi(m[1]), OldCount: count(m[2]),
				NewStart: atoi(m[3]), NewCount: count(m[4]),
				Section: m[5],
			}
			f.Hunks = append(f.Hunks, h)
			cur = len(f.Hunks) - 1
			o, n = h.OldStart, h.NewStart
			continue
		}
		if cur < 0 {
			f.Header = append(f.Header, l)
			switch {
			case strings.HasPrefix(l, "Binary files "), l == "GIT binary patch":
				f.Binary = true
			case strings.HasPrefix(l, "new file mode"):
				f.NewFile = true
			case strings.HasPrefix(l, "deleted file mode"):
				f.Deleted = true
			case strings.HasPrefix(l, "rename from"):
				f.Renamed = true
			}
			continue
		}
		h := &f.Hunks[cur]
		switch {
		case l == "" || l[0] == ' ':
			if l == "" {
				l = " "
			}
			h.Lines = append(h.Lines, Line{Kind: Context, Text: l[1:], Old: o, New: n})
			o++
			n++
		case l[0] == '+':
			h.Lines = append(h.Lines, Line{Kind: Added, Text: l[1:], New: n})
			n++
		case l[0] == '-':
			h.Lines = append(h.Lines, Line{Kind: Removed, Text: l[1:], Old: o})
			o++
		case l[0] == '\\':
			h.Lines = append(h.Lines, Line{Kind: NoNewline, Text: strings.TrimPrefix(l, "\\ ")})
		default:
			continue
		}
		h.raw = append(h.raw, l)
	}
	return f
}

func atoi(s string) int {
	v, _ := strconv.Atoi(s)
	return v
}

func count(s string) int {
	if s == "" {
		return 1
	}
	return atoi(s)
}

// HunkPatch returns a patch containing only hunk i, suitable for
// `git apply --cached`. git locates the hunk using its context lines, so
// leaving the other hunks out is fine.
func (f *File) HunkPatch(i int) string {
	var b strings.Builder
	for _, l := range f.Header {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	h := f.Hunks[i]
	b.WriteString(h.Header)
	b.WriteByte('\n')
	for _, l := range h.raw {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}

// ErrNoNewline means the line can't be staged on its own: the file's last
// line has no trailing newline, and git can't express keeping that line as
// it is while adding lines after it.
var ErrNoNewline = errors.New("this line can't be staged on its own because the file has no newline at the end. Stage the whole change instead")

// LinePatch returns a patch containing only the change on line j of hunk i.
// See Patch.
func (f *File) LinePatch(i, j int, reverse bool) (string, error) {
	return f.Patch(map[int]map[int]bool{i: {j: true}}, reverse)
}

// Patch returns a patch, for `git apply --cached`, containing only the
// selected changes: sel maps hunk index -> set of indexes into Hunk.Lines.
// Every other change is neutralised: when staging, unselected added lines
// are dropped and unselected removed lines become context; when unstaging
// (reverse) the roles swap, because the patch is applied backwards.
func (f *File) Patch(sel map[int]map[int]bool, reverse bool) (string, error) {
	var b strings.Builder
	for _, l := range f.patchHeader() {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	for i := range f.Hunks {
		if len(sel[i]) == 0 {
			continue
		}
		body, oldCount, newCount, err := f.hunkBody(i, sel[i], reverse)
		if err != nil {
			return "", err
		}
		h := f.Hunks[i]
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", start(h.OldStart, oldCount), oldCount, start(h.NewStart, newCount), newCount)
		for _, l := range body {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

// start fixes up a hunk start for a recounted range: a range that was empty
// (start 0, at the top of the file) begins at line 1 once it has lines.
func start(s, count int) int {
	if s == 0 && count > 0 {
		return 1
	}
	return s
}

// patchHeader is the file header for a partial patch. A new file's header is
// rewritten as a change to an existing (empty) file: a "new file" patch must
// create the whole file, but here only some lines are being applied to an
// index entry that already exists.
func (f *File) patchHeader() []string {
	if !f.NewFile {
		return f.Header
	}
	path := ""
	for _, l := range f.Header {
		if strings.HasPrefix(l, "+++ b/") {
			path = strings.TrimPrefix(l, "+++ b/")
		}
	}
	var out []string
	for _, l := range f.Header {
		switch {
		case strings.HasPrefix(l, "new file mode"), strings.HasPrefix(l, "index "):
		case l == "--- /dev/null":
			out = append(out, "--- a/"+path)
		default:
			out = append(out, l)
		}
	}
	return out
}

func (f *File) hunkBody(i int, sel map[int]bool, reverse bool) (body []string, oldCount, newCount int, err error) {
	h := f.Hunks[i]
	prev := Kind(-1)                   // kind of the previous line in the patch, -1 if it was dropped
	oldEnded, newEnded := false, false // a side reached "\ No newline at end of file"
	for k, l := range h.Lines {
		raw := h.raw[k]
		kind := l.Kind
		if !sel[k] && (kind == Added || kind == Removed) {
			keepAsContext := (kind == Removed) != reverse
			if !keepAsContext {
				prev = -1
				continue
			}
			kind = Context
			raw = " " + raw[1:]
		}
		switch kind {
		case Context:
			if oldEnded || newEnded {
				return nil, 0, 0, ErrNoNewline
			}
			oldCount++
			newCount++
		case Added:
			if newEnded {
				return nil, 0, 0, ErrNoNewline
			}
			newCount++
		case Removed:
			if oldEnded {
				return nil, 0, 0, ErrNoNewline
			}
			oldCount++
		case NoNewline:
			// The marker belongs to the line before it.
			switch prev {
			case -1:
				continue
			case Context:
				oldEnded, newEnded = true, true
			case Added:
				newEnded = true
			case Removed:
				oldEnded = true
			}
		}
		body = append(body, raw)
		prev = kind
	}
	return body, oldCount, newCount, nil
}

// Find locates an added line by its new-side number, or a removed line by
// its old-side number, returning its hunk and index within Hunk.Lines.
func (f *File) Find(kind Kind, num int) (hunk, line int, ok bool) {
	for i, h := range f.Hunks {
		for j, l := range h.Lines {
			if l.Kind == kind && ((kind == Added && l.New == num) || (kind == Removed && l.Old == num)) {
				return i, j, true
			}
		}
	}
	return 0, 0, false
}

// OldToNew maps an old-side line number to the new side, for a line this
// diff doesn't remove.
func (f *File) OldToNew(n int) (int, bool) {
	return f.mapLine(n, true)
}

// NewToOld maps a new-side line number to the old side, for a line this
// diff doesn't add.
func (f *File) NewToOld(n int) (int, bool) {
	return f.mapLine(n, false)
}

func (f *File) mapLine(n int, fromOld bool) (int, bool) {
	delta := 0 // (to side) - (from side) for lines between hunks
	for _, h := range f.Hunks {
		start, count, toCount := h.NewStart, h.NewCount, h.OldCount
		if fromOld {
			start, count, toCount = h.OldStart, h.OldCount, h.NewCount
		}
		// With a zero count, start is the line *before* the (empty) range.
		if (count == 0 && n <= start) || (count > 0 && n < start) {
			return n + delta, true
		}
		if count > 0 && n < start+count {
			for _, l := range h.Lines {
				from, to := l.New, l.Old
				if fromOld {
					from, to = l.Old, l.New
				}
				if from == n {
					return to, l.Kind == Context
				}
			}
			return 0, false
		}
		delta += toCount - count
	}
	return n + delta, true
}

// HasChanges reports whether the hunk adds or removes anything.
func (h Hunk) HasChanges() bool {
	for _, l := range h.Lines {
		if l.Kind == Added || l.Kind == Removed {
			return true
		}
	}
	return false
}

// Gap is a run of unchanged lines that the diff doesn't show: before the
// first hunk, between two hunks, or after the last one.
type Gap struct {
	Start, End int // new-side line numbers, inclusive; empty when End < Start
	Offset     int // add to a new-side line number to get the old-side one
}

// Size is the number of lines in the gap.
func (g Gap) Size() int {
	if g.End < g.Start {
		return 0
	}
	return g.End - g.Start + 1
}

// next returns the first line after a hunk's range. When count is 0, git
// reports start as the line *before* the (empty) range.
func next(start, count int) int {
	if count == 0 {
		return start + 1
	}
	return start + count
}

// Gaps returns len(Hunks)+1 gaps: gap i sits directly above hunk i, and the
// last one is below the final hunk. totalNew is the number of lines in the
// new-side file.
func (f *File) Gaps(totalNew int) []Gap {
	gaps := make([]Gap, 0, len(f.Hunks)+1)
	start, offset := 1, 0
	for _, h := range f.Hunks {
		first := h.NewStart
		if h.NewCount == 0 {
			first = h.NewStart + 1
		}
		gaps = append(gaps, Gap{Start: start, End: first - 1, Offset: offset})
		start = next(h.NewStart, h.NewCount)
		offset = next(h.OldStart, h.OldCount) - start
	}
	gaps = append(gaps, Gap{Start: start, End: totalNew, Offset: offset})
	return gaps
}

// Sides rebuilds the full text of each side of the diff, indexed by line
// number - 1, from the new side's text. Without newLines (a deleted file, or
// one that can't be read) only the lines the diff shows are known, and the
// rest are left empty.
func (f *File) Sides(newLines []string) (old, new []string) {
	set := func(side *[]string, n int, text string) {
		for len(*side) < n {
			*side = append(*side, "")
		}
		(*side)[n-1] = text
	}
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			if l.Old > 0 {
				set(&old, l.Old, l.Text)
			}
			if l.New > 0 {
				set(&new, l.New, l.Text)
			}
		}
	}
	if newLines == nil {
		return old, new
	}
	for _, g := range f.Gaps(len(newLines)) {
		for n := g.Start; n <= g.End; n++ {
			set(&old, n+g.Offset, newLines[n-1])
		}
	}
	return old, newLines
}
