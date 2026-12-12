package instrument_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/core/suppress"
	"github.com/P4suta/mjul/internal/instrument"
)

func ruleLines(d instrument.Discovery) []string {
	var lines []string
	for _, r := range d.Rules {
		lines = append(lines, r.String()+" "+r.Reason())
	}
	return lines
}

func TestEachDirectiveCoversTheLinesOfWhatItAnnotates(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   []string
	}{
		{
			name: "after code on its line",
			source: `package p

func f(a, b int) int {
	return a + b //mjul:ignore arithmetic the sum is a placeholder
}
`,
			want: []string{"p/p.go:4 the sum is a placeholder"},
		},
		{
			name: "on a line of its own before a statement",
			source: `package p

func f(a, b int) int {
	//mjul:ignore * the branch only logs
	if a > b {
		return a
	}

	return b
}
`,
			want: []string{"p/p.go:5-7 the branch only logs"},
		},
		{
			name: "inside a doc comment before a declaration",
			source: `package p

// f adds.
//mjul:ignore arithmetic/add-to-sub,boundary the result feeds a log line
func f(a, b int) int {
	return a + b
}
`,
			want: []string{"p/p.go:5-7 the result feeds a log line"},
		},
		{
			name:   "the next declaration touches the end of the group",
			source: "package p\n//mjul:ignore arithmetic the sum is a placeholder\n/* group */func f(a, b int) int {\nreturn a+b\n}\n",
			want:   []string{"p/p.go:3-5 the sum is a placeholder"},
		},
		{
			name: "before an element of a composite literal",
			source: `package p

var m = map[string]bool{
	"a": true,
	//mjul:ignore boolean the default is irrelevant
	"b": false,
}
`,
			want: []string{"p/p.go:6 the default is irrelevant"},
		},
		{
			name: "before the package clause",
			source: `//mjul:ignore * the file is a fixture
package p

func f(a, b int) int { return a + b }
`,
			want: []string{"p/p.go:2-4 the file is a fixture"},
		},
		{
			name: "at the end of a block",
			source: `package p

func f() {
	println()
	//mjul:ignore * nothing follows
}

func g() { println() }
`,
			want: []string{"p/p.go:5 nothing follows"},
		},
		{
			name: "two directives in order",
			source: `package p

func f(a, b int) int {
	a++ //mjul:ignore increment first
	//mjul:ignore arithmetic second
	return a + b
}
`,
			want: []string{"p/p.go:4 first", "p/p.go:6 second"},
		},
		{
			name: "ordinary comments",
			source: `package p

// mjul is a mutation tester.
func f() {
	/* no directive */
}
`,
			want: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(c.source)}), everyOperator(t))
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			if got := ruleLines(d); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestDiscoverRefusesAMalformedDirectiveWithItsPosition(t *testing.T) {
	cases := []struct {
		comment string
		problem suppress.Problem
	}{
		{"// mjul:ignore * spaced", suppress.MisplacedPrefix},
		{"//mjul:skip * wrong verb", suppress.UnknownVerb},
		{"//mjul:ignore arithmetic", suppress.MissingReason},
		{"//mjul:ignore nonsense because", suppress.InvalidTarget},
	}
	for _, c := range cases {
		source := "package p\n\nfunc f(a, b int) int {\n\t" + c.comment + "\n\treturn a + b\n}\n"
		_, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)}), everyOperator(t))
		var positioned *instrument.DirectiveError
		var cause *suppress.DirectiveError
		if !errors.As(err, &positioned) || positioned.File != "p/p.go" || positioned.Line != 4 {
			t.Errorf("%q: error = %v, want a DirectiveError at p/p.go:4", c.comment, err)
			continue
		}
		if !errors.As(err, &cause) || cause.Problem != c.problem {
			t.Errorf("%q: error = %v, want the problem %v", c.comment, err, c.problem)
		}
		if !strings.HasPrefix(err.Error(), "p/p.go:4: ") {
			t.Errorf("%q: the message %q doesn't start with the position", c.comment, err)
		}
	}
}

func TestDiscoverReportsEveryMalformedDirective(t *testing.T) {
	source := "package p\n\n//mjul:ignore\n//mjul:later\nfunc f() {}\n\n//mjul:what\nfunc g() {}\n"
	_, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)}), everyOperator(t))
	for _, position := range []string{"p/p.go:3: ", "p/p.go:4: ", "p/p.go:7: "} {
		if err == nil || !strings.Contains(err.Error(), position) {
			t.Errorf("error = %v, want a diagnostic at %s", err, position)
		}
	}
}

func TestDirectivesUsePhysicalColumnsAndRequireAFileName(t *testing.T) {
	const source = "package p\n//line other.go:10\n//mjul:ignore * test fixture\n//mjul:ignore boolean second rule\nfunc f() {\n}\n"
	file := instrument.File{Path: "p/p.go", Source: []byte(source)}
	got, err := instrument.Discover(pkg(t, "go1.26", file), everyOperator(t))
	if err != nil || !slices.Equal(ruleLines(got), []string{"p/p.go:5-6 test fixture", "p/p.go:5-6 second rule"}) {
		t.Errorf("remapped directive: %q, %v", ruleLines(got), err)
	}
	file.Path = ""
	_, err = instrument.Discover(pkg(t, "go1.26", file), everyOperator(t))
	var cause *suppress.SpanError
	if !errors.As(err, &cause) || cause.File != "" || !strings.Contains(err.Error(), ":3: ") || !strings.Contains(err.Error(), ":4: ") {
		t.Errorf("missing file returned %v", err)
	}
}
