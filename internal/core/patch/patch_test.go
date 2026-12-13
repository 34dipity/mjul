package patch_test

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/patch"
)

func position(source string, offset int) identity.Position {
	line := 1 + strings.Count(source[:offset], "\n")
	column := offset - (strings.LastIndexByte(source[:offset], '\n') + 1) + 1
	return identity.Position{Line: line, Column: column}
}

func key(t fataler, source string, start, end int, replacement string) identity.Key {
	t.Helper()
	k, err := identity.NewKey(identity.Fields{
		Module:      "example.com/m",
		File:        "f.go",
		Start:       position(source, start),
		End:         position(source, end),
		Operator:    "arithmetic",
		Variant:     "add-to-sub",
		Original:    source[start:end],
		Replacement: replacement,
	})
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	return k
}

func keyAt(t fataler, source, original, replacement string) identity.Key {
	t.Helper()
	start := strings.Index(source, original)
	if start < 0 {
		t.Fatalf("%q is not in the source", original)
	}
	return key(t, source, start, start+len(original), replacement)
}

type fataler interface {
	Helper()
	Fatalf(format string, args ...any)
}

const ten = "package m\n\nfunc f(a, b int) int {\n\tx := 1\n\ty := 2\n\treturn a + b\n}\n\nfunc g() {}\n\nvar z = 3\n"

func TestApplyReplacesTheSpanAndDiffRendersAUnifiedHunk(t *testing.T) {
	cases := []struct {
		name        string
		source      string
		original    string
		replacement string
		want        string
	}{
		{
			name: "append an identical line", source: "a\n", original: "a\n", replacement: "a\na\n",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,1 +1,2 @@\n a\n+a\n",
		},
		{
			name: "delete a repeated line", source: "a\na\n", original: "a\n", replacement: "",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,2 +1,1 @@\n a\n-a\n",
		},
		{
			name: "append one full line", source: "a\n", original: "a\n", replacement: "a\nb\n",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,1 +1,2 @@\n a\n+b\n",
		},
		{
			name: "remove the only line", source: "a\n", original: "a\n", replacement: "",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,1 +0,0 @@\n-a\n",
		},
		{
			name: "remove the last full line", source: "a\nb\n", original: "b\n", replacement: "",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,2 +1,1 @@\n a\n-b\n",
		},
		{
			name: "prepend one full line", source: "a\n", original: "a\n", replacement: "b\na\n",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,1 +1,2 @@\n+b\n a\n",
		},
		{
			name: "remove the first full line", source: "b\na\n", original: "b\n", replacement: "",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,2 +1,1 @@\n-b\n a\n",
		},
		{
			name: "one line", source: ten, original: "a + b", replacement: "a - b",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -3,7 +3,7 @@\n func f(a, b int) int {\n \tx := 1\n \ty := 2\n-\treturn a + b\n+\treturn a - b\n }\n \n func g() {}\n",
		},
		{
			name: "three lines into one", source: "a\nb\nc\nf(1,\n2,\n3)\nd\ne\nf\ng\n", original: "f(1,\n2,\n3)", replacement: "f(0)",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,9 +1,7 @@\n a\n b\n c\n-f(1,\n-2,\n-3)\n+f(0)\n d\n e\n f\n",
		},
		{
			name: "deletion", source: ten, original: "y := 2", replacement: "",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -2,7 +2,7 @@\n \n func f(a, b int) int {\n \tx := 1\n-\ty := 2\n+\t\n \treturn a + b\n }\n \n",
		},
		{
			name: "first line without a final newline", source: "a := 1 + 2\nb", original: "1 + 2", replacement: "1 - 2",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,2 +1,2 @@\n-a := 1 + 2\n+a := 1 - 2\n b\n\\ No newline at end of file\n",
		},
		{
			name: "last line without a final newline", source: "a\nb\nc := true", original: "true", replacement: "false",
			want: "--- a/pkg/f.go\n+++ b/pkg/f.go\n@@ -1,3 +1,3 @@\n a\n b\n-c := true\n\\ No newline at end of file\n+c := false\n\\ No newline at end of file\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			k := keyAt(t, c.source, c.original, c.replacement)
			p, err := patch.Apply([]byte(c.source), k)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			want := strings.Replace(c.source, c.original, c.replacement, 1)
			if string(p.Result()) != want {
				t.Fatalf("Result() = %q, want %q", p.Result(), want)
			}
			if got := p.Diff("pkg/f.go"); got != c.want {
				t.Fatalf("Diff\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestApplyRefusesAPositionOutsideTheSource(t *testing.T) {
	source := "a + b\nc\n"
	k := keyAt(t, source, "a + b", "a - b")
	for _, shifted := range []string{"x\n", "a +\nb\n", "", "a + "} {
		_, err := patch.Apply([]byte(shifted), k)
		var outside *patch.PositionError
		if !errors.As(err, &outside) {
			t.Errorf("Apply(%q) error = %v, want a PositionError", shifted, err)
		}
	}
	laterLine := keyAt(t, "a\nb\nc\n", "c", "d")
	_, err := patch.Apply([]byte("a\nb"), laterLine)
	var outside *patch.PositionError
	if !errors.As(err, &outside) || outside.Position != laterLine.Fields().Start || outside.Lines != 2 || !strings.Contains(err.Error(), "position 3:1") {
		t.Errorf("absent start line returned %v, want the first invalid position", err)
	}
}

func TestApplyRejectsAnEndColumnBeyondTheLastLine(t *testing.T) {
	const source = "first\nlast"
	fields := keyAt(t, source, "last", "end").Fields()
	fields.End.Column = math.MaxInt
	k, err := identity.NewKey(fields)
	if err != nil {
		t.Fatal(err)
	}
	_, err = patch.Apply([]byte(source), k)
	var outside *patch.PositionError
	if !errors.As(err, &outside) || outside.Position != fields.End {
		t.Fatalf("Apply returned %v for an out-of-range end column", err)
	}
}

func TestApplyRefusesASpanWhoseBytesDifferFromTheOriginal(t *testing.T) {
	k := keyAt(t, "a + b\nc\n", "a + b", "a - b")
	_, err := patch.Apply([]byte("a * b\nc\n"), k)
	var stale *patch.StaleError
	if !errors.As(err, &stale) || stale.Found != "a * b" || stale.Original != "a + b" {
		t.Fatalf("Apply error = %v, want a StaleError with both texts", err)
	}
	if !strings.Contains(err.Error(), "a * b") || !strings.Contains(err.Error(), "1:1") {
		t.Fatalf("message %q names neither the found text nor the position", err)
	}
}

type generated struct {
	source      string
	start, end  int
	replacement string
}

func edits() *rapid.Generator[generated] {
	return rapid.Custom(func(t *rapid.T) generated {
		lines := rapid.SliceOfN(rapid.StringMatching(`[ab\t ]{0,6}`), 1, 16).Draw(t, "lines")
		source := strings.Join(lines, "\n")
		if rapid.Bool().Draw(t, "final newline") {
			source += "\n"
		}
		if source == "" {
			source = "a"
		}
		start := rapid.IntRange(0, len(source)-1).Draw(t, "start")
		end := rapid.IntRange(start+1, len(source)).Draw(t, "end")
		replacement := rapid.StringMatching(`[ab\n]{0,8}`).Draw(t, "replacement")
		if replacement == source[start:end] {
			replacement += "b"
		}
		return generated{source, start, end, replacement}
	})
}

func TestAPatchChangesOnlyTheBytesOfItsSpan(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		g := edits().Draw(t, "edit")
		p, err := patch.Apply([]byte(g.source), key(t, g.source, g.start, g.end, g.replacement))
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		want := g.source[:g.start] + g.replacement + g.source[g.end:]
		if string(p.Result()) != want {
			t.Fatalf("Result() = %q, want %q", p.Result(), want)
		}
		if string(p.Source()) != g.source {
			t.Fatalf("Source() = %q", p.Source())
		}
	})
}

func splitLines(s string) []string {
	var lines []string
	for s != "" {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			return append(lines, s)
		}
		lines = append(lines, s[:i+1])
		s = s[i+1:]
	}
	return lines
}

type hunk struct {
	oldStart, oldCount, newStart, newCount int
	old, new                               []string
}

func parseRange(s string) (start, count int, err error) {
	first, second, _ := strings.Cut(s, ",")
	if start, err = strconv.Atoi(first); err != nil {
		return 0, 0, err
	}
	if count, err = strconv.Atoi(second); err != nil {
		return 0, 0, err
	}
	return start, count, nil
}

func parseDiff(diff string) (hunk, error) {
	lines := splitLines(diff)
	if len(lines) < 3 || lines[0] != "--- a/f.go\n" || lines[1] != "+++ b/f.go\n" {
		return hunk{}, fmt.Errorf("bad header in %q", diff)
	}
	var h hunk
	var oldRange, newRange string
	if _, err := fmt.Sscanf(lines[2], "@@ -%s +%s @@\n", &oldRange, &newRange); err != nil {
		return hunk{}, fmt.Errorf("bad hunk header %q: %w", lines[2], err)
	}
	var err error
	if h.oldStart, h.oldCount, err = parseRange(oldRange); err != nil {
		return hunk{}, err
	}
	if h.newStart, h.newCount, err = parseRange(newRange); err != nil {
		return hunk{}, err
	}
	var previous *[]string
	for _, line := range lines[3:] {
		body := line[1:]
		switch line[0] {
		case ' ':
			h.old = append(h.old, body)
			h.new = append(h.new, body)
			previous = nil
		case '-':
			h.old = append(h.old, body)
			previous = &h.old
		case '+':
			h.new = append(h.new, body)
			previous = &h.new
		case '\\':
			if line != "\\ No newline at end of file\n" {
				return hunk{}, fmt.Errorf("bad marker %q", line)
			}
			if previous == nil {
				if len(h.old) == 0 || len(h.new) == 0 {
					return hunk{}, errors.New("marker without a line")
				}
				h.old[len(h.old)-1] = strings.TrimSuffix(h.old[len(h.old)-1], "\n")
				h.new[len(h.new)-1] = strings.TrimSuffix(h.new[len(h.new)-1], "\n")
				continue
			}
			side := *previous
			side[len(side)-1] = strings.TrimSuffix(side[len(side)-1], "\n")
		default:
			return hunk{}, fmt.Errorf("bad line %q", line)
		}
	}
	return h, nil
}

func lineRange(lines []string, start, count int) string {
	from := start - 1
	if count == 0 {
		from = start
	}
	return strings.Join(lines[from:from+count], "")
}

func TestEveryHunkMatchesTheSourceAndThePatchedLinesAtItsStatedStart(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		g := edits().Draw(t, "edit")
		p, err := patch.Apply([]byte(g.source), key(t, g.source, g.start, g.end, g.replacement))
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		diff := p.Diff("f.go")
		h, err := parseDiff(diff)
		if err != nil {
			t.Fatalf("%v\n%s", err, diff)
		}
		before, after := splitLines(string(p.Source())), splitLines(string(p.Result()))
		if len(h.old) != h.oldCount || len(h.new) != h.newCount {
			t.Fatalf("hunk counts %d,%d disagree with %d,%d lines\n%s", h.oldCount, h.newCount, len(h.old), len(h.new), diff)
		}
		if got, want := strings.Join(h.old, ""), lineRange(before, h.oldStart, h.oldCount); got != want {
			t.Fatalf("old side %q, source lines %q\n%s", got, want, diff)
		}
		if got, want := strings.Join(h.new, ""), lineRange(after, h.newStart, h.newCount); got != want {
			t.Fatalf("new side %q, patched lines %q\n%s", got, want, diff)
		}
		prefixOld, prefixNew := h.oldStart-1, h.newStart-1
		if h.oldCount == 0 {
			prefixOld++
		}
		if h.newCount == 0 {
			prefixNew++
		}
		if strings.Join(before[:prefixOld], "") != strings.Join(after[:prefixNew], "") ||
			strings.Join(before[prefixOld+h.oldCount:], "") != strings.Join(after[prefixNew+h.newCount:], "") {
			t.Fatalf("lines outside the hunk differ\n%s", diff)
		}
		if !bytes.Contains([]byte(diff), []byte("\n-")) && !bytes.Contains([]byte(diff), []byte("\n+")) {
			t.Fatalf("the diff shows no change\n%s", diff)
		}
	})
}

func TestColumnCannotCrossThePhysicalNewline(t *testing.T) {
	k := keyAt(t, "first\nabc+\nxyz", "+", "-")
	_, err := patch.Apply([]byte("first\na\nb+\nxyz"), k)
	var bad *patch.PositionError
	if !errors.As(err, &bad) || bad.Position != k.Fields().Start {
		t.Errorf("column on the next line returned %v", err)
	}
}
