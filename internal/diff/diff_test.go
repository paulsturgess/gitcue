package diff

import (
	"strings"
	"testing"
)

const sample = `diff --git a/f.txt b/f.txt
index 1111111..2222222 100644
--- a/f.txt
+++ b/f.txt
@@ -2,4 +2,5 @@ func one
 b
-c
+C
+C2
 d
 e
@@ -20,3 +21,2 @@ func two
 t
-u
 v
`

func TestParse(t *testing.T) {
	f := Parse(sample)
	if len(f.Header) != 4 || len(f.Hunks) != 2 {
		t.Fatalf("header=%d hunks=%d", len(f.Header), len(f.Hunks))
	}
	h := f.Hunks[0]
	if h.OldStart != 2 || h.OldCount != 4 || h.NewStart != 2 || h.NewCount != 5 || h.Section != "func one" {
		t.Fatalf("bad header parse: %+v", h)
	}
	want := []Line{
		{Context, "b", 2, 2},
		{Removed, "c", 3, 0},
		{Added, "C", 0, 3},
		{Added, "C2", 0, 4},
		{Context, "d", 4, 5},
		{Context, "e", 5, 6},
	}
	for i, l := range want {
		if h.Lines[i] != l {
			t.Errorf("line %d = %+v, want %+v", i, h.Lines[i], l)
		}
	}
}

func TestHunkPatch(t *testing.T) {
	f := Parse(sample)
	p := f.HunkPatch(1)
	if !strings.HasPrefix(p, "diff --git a/f.txt b/f.txt\n") ||
		!strings.Contains(p, "@@ -20,3 +21,2 @@ func two\n t\n-u\n v\n") ||
		strings.Contains(p, "func one") {
		t.Fatalf("unexpected patch:\n%s", p)
	}
}

func TestGaps(t *testing.T) {
	f := Parse(sample)
	g := f.Gaps(30)
	// Above hunk 0: new line 1, same number on the old side.
	// Between hunks: new 7..20 = old 6..19 (one line was added).
	// Below hunk 1: new 23..30 = old 23..30 after the removal re-balances.
	want := []Gap{{1, 1, 0}, {7, 20, -1}, {23, 30, 0}}
	for i := range want {
		if g[i] != want[i] {
			t.Errorf("gap %d = %+v, want %+v", i, g[i], want[i])
		}
	}
}

func TestGapsNewFile(t *testing.T) {
	f := Parse("diff --git a/n b/n\nnew file mode 100644\n--- /dev/null\n+++ b/n\n@@ -0,0 +1,2 @@\n+a\n+b\n")
	g := f.Gaps(2)
	if g[0].Size() != 0 || g[1].Size() != 0 {
		t.Fatalf("new file should have no gaps: %+v", g)
	}
}

func TestSides(t *testing.T) {
	f := Parse(sample)
	newLines := strings.Split("a b C C2 d e f g h i j k l m n o p q r s t v", " ")
	old, new := f.Sides(newLines)
	if got, want := strings.Join(old, " "), "a b c d e f g h i j k l m n o p q r s t u v"; got != want {
		t.Errorf("old = %q, want %q", got, want)
	}
	if strings.Join(new, " ") != strings.Join(newLines, " ") {
		t.Errorf("new = %q", new)
	}

	old, new = f.Sides(nil)
	if len(old) != 22 || old[0] != "" || old[2] != "c" || old[20] != "u" {
		t.Errorf("old without new side = %q", old)
	}
	if len(new) != 22 || new[2] != "C" || new[21] != "v" {
		t.Errorf("new without new side = %q", new)
	}
}
