package filter_test

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/P4suta/mjul/internal/core/filter"
	"github.com/P4suta/mjul/internal/core/identity"
)

func TestGlobMatchesSegmentsAndAnyNumberOfThemForDoubleStar(t *testing.T) {
	cases := []struct {
		pattern string
		match   []string
		miss    []string
	}{
		{"**/*.go", []string{"a.go", "x/y/a.go"}, []string{"a.go/x", "a.txt"}},
		{"internal/**", []string{"internal", "internal/a.go", "internal/x/y.go"}, []string{"cmd/a.go", "internalx/a.go"}},
		{"internal/**/gen.go", []string{"internal/gen.go", "internal/a/b/gen.go"}, []string{"internal/a/gen.go.bak", "gen.go"}},
		{"*.go", []string{"a.go"}, []string{"x/a.go"}},
		{"a*b*c", []string{"abc", "a0b1c"}, []string{"ac"}},
		{"cmd/*/main.go", []string{"cmd/x/main.go"}, []string{"cmd/x/y/main.go", "cmd/main.go"}},
		{"[ab].go", []string{"a.go", "b.go"}, []string{"c.go"}},
		{"**", []string{"a.go", "x/y.go"}, nil},
		{`dir/\[draft\].go`, []string{"dir/[draft].go"}, []string{"dir/d.go"}},
		{`\**.go`, []string{"*.go", "*x.go"}, []string{"x.go"}},
		{`*\*.go`, []string{"*.go", "x*.go"}, []string{"x.go"}},
		{`[*][*].go`, []string{"**.go"}, []string{"x.go"}},
		{`prefix[**]suffix.go`, []string{"prefix*suffix.go"}, []string{"prefixxsuffix.go"}},
		{`[\]**].go`, []string{"].go", "*.go"}, []string{"x.go"}},
		{`*\**.go`, []string{"one*two.go", "*.go"}, []string{"one.go"}},
		{`*[a\]]*.go`, []string{"a.go", "x]y.go"}, []string{"xy.go"}},
	}
	for _, c := range cases {
		g, err := filter.ParseGlob(c.pattern)
		if err != nil {
			t.Errorf("ParseGlob(%q): %v", c.pattern, err)
			continue
		}
		if g.String() != c.pattern {
			t.Errorf("String() = %q, want %q", g, c.pattern)
		}
		for _, f := range c.match {
			if !g.Match(f) {
				t.Errorf("%q doesn't match %q", c.pattern, f)
			}
		}
		for _, f := range c.miss {
			if g.Match(f) {
				t.Errorf("%q matches %q", c.pattern, f)
			}
		}
	}
}

func TestGlobMatchesLongPathsWithRepeatedWildcards(t *testing.T) {
	pattern, err := filter.ParseGlob(strings.Repeat("**/", 10) + "found.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", strings.Repeat("dir/", 40)} {
		if !pattern.Match(prefix+"found.go") || pattern.Match(prefix+"missing.go") {
			t.Errorf("wildcards matched the wrong suffix for %q", prefix)
		}
	}
}

func TestParseGlobRefusesMalformedPatterns(t *testing.T) {
	for _, p := range []string{"", "/a", "a/", "a//b", "../a", "a/../b", "./a", "a/.", "a/[", "a**b", `a\`, `a\/b`, `\***`} {
		_, err := filter.ParseGlob(p)
		var invalid *filter.GlobError
		if !errors.As(err, &invalid) || invalid.Pattern != p || invalid.Reason == "" {
			t.Errorf("ParseGlob(%q) error = %v, want a GlobError with a reason", p, err)
		}
	}
}

func TestFilesAdmitIncludedFilesThatNoExcludeMatches(t *testing.T) {
	f, err := filter.NewFiles([]string{"internal/**", "cmd/**"}, []string{"**/*_gen.go"})
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]bool{
		"internal/a.go":     true,
		"internal/x_gen.go": false,
		"cmd/m/main.go":     true,
		"pkg/a.go":          false,
	} {
		if f.Admits(file) != want {
			t.Errorf("Admits(%q) = %t", file, !want)
		}
	}
	everything, err := filter.NewFiles(nil, []string{"vendor/**"})
	if err != nil {
		t.Fatal(err)
	}
	if !everything.Admits("a.go") || everything.Admits("vendor/x.go") {
		t.Error("an empty include list must admit every file that no exclude matches")
	}
	unmatched := f.Unmatched([]string{"internal/a.go", "internal/b.go"})
	var names []string
	for _, g := range unmatched {
		names = append(names, g.String())
	}
	if !slices.Equal(names, []string{"cmd/**", "**/*_gen.go"}) {
		t.Errorf("Unmatched = %v", names)
	}
}

func TestNewFilesNamesTheMalformedPattern(t *testing.T) {
	_, err := filter.NewFiles([]string{"ok/**"}, []string{"bad/["})
	var invalid *filter.GlobError
	if !errors.As(err, &invalid) || invalid.Pattern != "bad/[" {
		t.Fatalf("NewFiles error = %v", err)
	}
}

const modified = `diff --git a/pkg/add.go b/pkg/add.go
index 1111111..2222222 100644
--- a/pkg/add.go
+++ b/pkg/add.go
@@ -3 +3 @@ func f() {
-	return a + b
+	return a - b
@@ -10,0 +11,2 @@ func g() {
+	x++
+	y++
@@ -20,2 +22,0 @@
-	z++
-	w++
diff --git a/new.go b/new.go
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/new.go
@@ -0,0 +1,3 @@
+package m
+
+var x = 1
diff --git a/old.go b/old.go
deleted file mode 100644
index 4444444..0000000
--- a/old.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package m
-var y = 2
diff --git a/a.go b/b.go
similarity index 90%
rename from a.go
rename to b.go
index 5555555..6666666 100644
--- a/a.go
+++ b/b.go
@@ -2 +2 @@
-x
+y
\ No newline at end of file
diff --git a/img.png b/img.png
index 7777777..8888888 100644
Binary files a/img.png and b/img.png differ
diff --git a/mode.sh b/mode.sh
old mode 100644
new mode 100755
diff --git "a/dir/caf\303\251 x.go" "b/dir/caf\303\251 x.go"
index 9999999..aaaaaaa 100644
--- "a/dir/caf\303\251 x.go"
+++ "b/dir/caf\303\251 x.go"
@@ -1 +1 @@
-a
+b
diff --git a/sp ace.go b/sp ace.go
index bbbbbbb..ccccccc 100644
--- a/sp ace.go
+++ b/sp ace.go
@@ -4 +4 @@
-a
+b
`

func TestParseDiffCollectsTheChangedLinesOfTheNewTree(t *testing.T) {
	c, err := filter.ParseDiff([]byte(modified))
	if err != nil {
		t.Fatalf("ParseDiff: %v", err)
	}
	want := map[string][]int{
		"pkg/add.go":    {3, 11, 12},
		"new.go":        {1, 2, 3},
		"b.go":          {2},
		"dir/café x.go": {1},
		"sp ace.go":     {4},
	}
	if got := c.Files(); !slices.Equal(got, []string{"b.go", "dir/café x.go", "new.go", "pkg/add.go", "sp ace.go"}) {
		t.Errorf("Files() = %q", got)
	}
	for file, lines := range want {
		if got := c.Lines(file); !slices.Equal(got, lines) {
			t.Errorf("Lines(%q) = %v, want %v", file, got, lines)
		}
	}
	for _, file := range []string{"old.go", "a.go", "img.png", "mode.sh"} {
		if got := c.Lines(file); len(got) != 0 {
			t.Errorf("Lines(%q) = %v, want none", file, got)
		}
	}
	for _, s := range []struct {
		file        string
		first, last int
		want        bool
	}{
		{"pkg/add.go", 1, 2, false},
		{"pkg/add.go", 2, 3, true},
		{"pkg/add.go", 13, 30, false},
		{"pkg/add.go", 12, 12, true},
		{"elsewhere.go", 1, 100, false},
	} {
		if got := c.Touches(s.file, s.first, s.last); got != s.want {
			t.Errorf("Touches(%q, %d, %d) = %t", s.file, s.first, s.last, got)
		}
	}
	whole := c.WithWholeFile("untracked.go")
	if !whole.Touches("untracked.go", 7, 7) || c.Touches("untracked.go", 7, 7) {
		t.Error("WithWholeFile must mark every line of the file in a new value")
	}
}

func TestChangesIncludeWholeFilesWithoutMutatingThePreviousSelection(t *testing.T) {
	var empty filter.Changes
	one := empty.WithWholeFile("a.go")
	both := one.WithWholeFile("b.go")
	if empty.Touches("a.go", 1, 1) || one.Touches("b.go", 2, 2) ||
		!both.Touches("a.go", 3, 3) || !both.Touches("b.go", 4, 4) {
		t.Fatal("adding a whole file changed the original selection or lost a file")
	}
}

func TestDiffCombinesFileSectionsAndAcceptsAnUnterminatedLastLine(t *testing.T) {
	const header = "diff --git a/x b/x\n--- a/x\n+++ b/x\n"
	c, err := filter.ParseDiff([]byte(header + "@@ -1 +1 @@\n-a\n+b\n" + header + "@@ -3 +3 @@\n-c\n+d"))
	if err != nil || !slices.Equal(c.Lines("x"), []int{1, 3}) {
		t.Errorf("repeated sections for x returned %v, %v", c.Lines("x"), err)
	}
}

func TestDiffSkipsContextBetweenChangesInOneHunk(t *testing.T) {
	const header = "diff --git a/x b/x\n--- a/x\n+++ b/x\n"
	for _, context := range []string{" keep", " ", ""} {
		diff := header + "@@ -1,3 +1,4 @@\n-a\n+A\n+B\n" + context + "\n-c\n+C\n@@ -9 +10 @@\n-d\n+D\n"
		c, err := filter.ParseDiff([]byte(diff))
		if err != nil || !slices.Equal(c.Lines("x"), []int{1, 2, 4, 10}) {
			t.Errorf("context %q returned lines %v, %v", context, c.Lines("x"), err)
		}
	}
}

func TestDiffIncludesTheLargestRepresentableLine(t *testing.T) {
	diff := fmt.Sprintf("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +%d,2 @@\n+a\n+b\n", math.MaxInt-1)
	c, err := filter.ParseDiff([]byte(diff))
	if err != nil || !slices.Equal(c.Lines("x"), []int{math.MaxInt - 1, math.MaxInt}) {
		t.Errorf("last two lines returned %v, %v", c.Lines("x"), err)
	}
}

func TestParseDiffRefusesACorruptDiff(t *testing.T) {
	for _, diff := range []string{
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n+b\n-a\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1 @@\n+b\n extra\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n-a\n extra\n",
		"\n",
		"diff --git a/x b/x\n--- a/x\n+++ /dev/null\n@@ -1 +1 @@\n-a\n+b\n",
		"diff --git a/x b/x\n--- a/x\n@@ -1 +1 @@\n-a\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +0 @@\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n-extra\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1 @@\n-a\n+b\n+extra\n-c\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,999999999999999999999 +1 @@\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +999999999999999999999 @@\n-a\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1,999999999999999999999 @@\n-a\n",
		fmt.Sprintf("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +%d,2 @@\n+a\n+b\n", math.MaxInt),
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n+only the new line\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n-a\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ one @@\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n+c\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1 @@\n-a\n+b\n+extra\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1 @@\n-a\n context\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n-a\n-extra\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ \"b/x\n@@ -1 +1 @@\n-a\n+b\n",
		"@@ -1 +1 @@\n-a\n+b\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n+++ b/y\n@@ -3 +3 @@\n-c\n+d\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n--- a/y\n",
		"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\nindex 1..2 100644\n",
	} {
		_, err := filter.ParseDiff([]byte(diff))
		var corrupt *filter.DiffError
		if !errors.As(err, &corrupt) || corrupt.Line < 1 {
			t.Errorf("ParseDiff(%q) error = %v, want a DiffError with a line", diff, err)
		}
	}
}

type generatedFile struct {
	name  string
	diff  string
	lines []int
}

func generatedDiff() *rapid.Generator[[]generatedFile] {
	file := rapid.Custom(func(t *rapid.T) generatedFile {
		name := rapid.StringMatching(`[a-z]{1,6}(/[a-z]{1,6}){0,2}\.go`).Draw(t, "name")
		var b strings.Builder
		fmt.Fprintf(&b, "diff --git a/%s b/%s\nindex 1..2 100644\n--- a/%s\n+++ b/%s\n", name, name, name, name)
		var lines []int
		next := 1
		count := func(n int) string {
			if n == 1 && rapid.Bool().Draw(t, "omit one") {
				return ""
			}
			return fmt.Sprintf(",%d", n)
		}
		for range rapid.IntRange(0, 5).Draw(t, "hunks") {
			start := next + rapid.IntRange(0, 4).Draw(t, "gap")
			added := rapid.IntRange(0, 3).Draw(t, "added")
			removed := rapid.IntRange(0, 3).Draw(t, "removed")
			if added == 0 && removed == 0 {
				added = 1
			}
			header := start
			if added == 0 {
				header = start - 1
			}
			fmt.Fprintf(&b, "@@ -%d%s +%d%s @@\n", rapid.IntRange(1, 99).Draw(t, "old start"), count(removed), header, count(added))
			for range removed {
				b.WriteString("-old\n")
			}
			for i := range added {
				b.WriteString("+new\n")
				lines = append(lines, start+i)
			}
			next = start + added + 1
		}
		return generatedFile{name: name, diff: b.String(), lines: lines}
	})
	return rapid.SliceOfDistinct(file, func(f generatedFile) string { return f.name })
}

func TestParsedLinesEqualTheAddedLinesOfAGeneratedDiff(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		files := generatedDiff().Draw(t, "files")
		var diff strings.Builder
		for _, f := range files {
			diff.WriteString(f.diff)
		}
		c, err := filter.ParseDiff([]byte(diff.String()))
		if err != nil {
			t.Fatalf("ParseDiff: %v\n%s", err, diff.String())
		}
		for _, f := range files {
			if got := c.Lines(f.name); !slices.Equal(got, f.lines) {
				t.Fatalf("Lines(%q) = %v, want %v\n%s", f.name, got, f.lines, diff.String())
			}
		}
	})
}

func TestIdentifierFilterAdmitsNamedMutantsAndReportsTheRest(t *testing.T) {
	everything, err := filter.ParseIDs(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !everything.Admits(identity.ID{1}) {
		t.Error("an empty identifier filter must admit every mutant")
	}
	ids, err := filter.ParseIDs([]string{"0100000000000000", "0200000000000000", "0100000000000000"})
	if err != nil {
		t.Fatal(err)
	}
	if !ids.Admits(identity.ID{1}) || !ids.Admits(identity.ID{2}) || ids.Admits(identity.ID{3}) {
		t.Error("the filter must admit exactly the named identifiers")
	}
	if got := ids.Unmatched([]identity.ID{{1}, {3}}); !slices.Equal(got, []identity.ID{{2}}) {
		t.Errorf("Unmatched = %v", got)
	}
	if got := ids.Unmatched(nil); !slices.Equal(got, []identity.ID{{1}, {2}}) {
		t.Errorf("unmatched names in first occurrence order = %v", got)
	}
	_, err = filter.ParseIDs([]string{"0100000000000000", "nope"})
	var invalid *identity.ParseError
	if !errors.As(err, &invalid) || invalid.Input != "nope" {
		t.Errorf("ParseIDs error = %v", err)
	}
}

func TestMalformedHeadersAndHunksFailOnTheOffendingLine(t *testing.T) {
	const section = "diff --git a/a.go b/a.go\n"
	const header = "+++ b/a.go\n"
	for _, tc := range []struct {
		text string
		line int
	}{
		{"+++ \"b/unfinished\n", 2},
		{"+++ a/wrong-prefix.go\n", 2},
		{header + "+added before a hunk\n", 3},
		{header + "-removed before a hunk\n", 3},
		{header + "@@ -1 +1 @@\n+added\n+extra\n", 5},
		{header + "@@ -1 +1 @@\ninvalid\n", 4},
		{header + "@@ -1,0 +2 @@\n context\n", 4},
		{header + "@@ -1 +2,0 @@\n context\n", 4},
	} {
		_, err := filter.ParseDiff([]byte(section + tc.text))
		var problem *filter.DiffError
		if !errors.As(err, &problem) || problem.Line != tc.line || !strings.Contains(problem.Reason, "malformed") && !strings.Contains(problem.Reason, "stated length") {
			t.Errorf("invalid diff %q: %v, want malformed input on line %d", tc.text, err, tc.line)
		}
	}
	_, err := filter.ParseDiff([]byte(section + header + "@@ -1 +1 @@\n-old\n+added\n+extra\n"))
	var problem *filter.DiffError
	if !errors.As(err, &problem) || problem.Line != 6 || !strings.Contains(problem.Reason, "after a complete hunk") {
		t.Errorf("extra text on line 6: %v", err)
	}
	if _, err := filter.ParseGlob("[a]**.go"); err == nil {
		t.Error("a character class hid two trailing stars")
	}
}
