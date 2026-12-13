package identity_test

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/P4suta/mjul/internal/core/identity"
)

func addition() identity.Fields {
	return identity.Fields{
		Module:      "example.com/calc",
		File:        "add.go",
		Start:       identity.Position{Line: 3, Column: 9},
		End:         identity.Position{Line: 3, Column: 14},
		Operator:    "arithmetic",
		Variant:     "add-to-sub",
		Original:    "a + b",
		Replacement: "a - b",
	}
}

func deletion() identity.Fields {
	return identity.Fields{
		Module:      "example",
		File:        "a/b/c.go",
		Start:       identity.Position{Line: 10, Column: 1},
		End:         identity.Position{Line: 12, Column: 2},
		Operator:    "statement",
		Variant:     "delete",
		Original:    "x = f(:,)",
		Replacement: "",
	}
}

func mustKey(t testing.TB, f identity.Fields) identity.Key {
	t.Helper()
	k, err := identity.NewKey(f)
	if err != nil {
		t.Fatalf("NewKey(%+v): %v", f, err)
	}
	return k
}

func TestEncodeFramesEveryFieldAsANetstringInOrder(t *testing.T) {
	cases := []struct {
		fields identity.Fields
		want   string
	}{
		{addition(), "16:example.com/calc,6:add.go,1:3,1:9,1:3,2:14,10:arithmetic,10:add-to-sub,5:a + b,5:a - b,"},
		{deletion(), "7:example,8:a/b/c.go,2:10,1:1,2:12,1:2,9:statement,6:delete,9:x = f(:,),0:,"},
	}
	for _, c := range cases {
		if got := string(mustKey(t, c.fields).Encode()); got != c.want {
			t.Errorf("Encode(%+v)\n got %q\nwant %q", c.fields, got, c.want)
		}
	}
}

func TestIDIsTheFirstEightBytesOfTheDigestInLowercaseHexadecimal(t *testing.T) {
	cases := []struct {
		fields identity.Fields
		want   string
	}{
		{addition(), "77eb104bb8148794"},
		{deletion(), "e95eb604e7185d44"},
	}
	for _, c := range cases {
		if got := mustKey(t, c.fields).ID().String(); got != c.want {
			t.Errorf("ID(%+v) = %s, want %s", c.fields, got, c.want)
		}
	}
}

func decodeNetstrings(b []byte) ([]string, error) {
	var fields []string
	for len(b) > 0 {
		colon := bytes.IndexByte(b, ':')
		if colon <= 0 {
			return nil, fmt.Errorf("no length before %q", b)
		}
		n, err := strconv.Atoi(string(b[:colon]))
		if err != nil || n < 0 || strconv.Itoa(n) != string(b[:colon]) {
			return nil, fmt.Errorf("length %q is not canonical", b[:colon])
		}
		end := colon + 1 + n
		if end >= len(b) || b[end] != ',' {
			return nil, fmt.Errorf("field of length %d is not closed by a comma", n)
		}
		fields = append(fields, string(b[colon+1:end]))
		b = b[end+1:]
	}
	return fields, nil
}

func flatten(f identity.Fields) []string {
	return []string{
		f.Module, f.File,
		strconv.Itoa(f.Start.Line), strconv.Itoa(f.Start.Column),
		strconv.Itoa(f.End.Line), strconv.Itoa(f.End.Column),
		f.Operator, f.Variant, f.Original, f.Replacement,
	}
}

func validFields() *rapid.Generator[identity.Fields] {
	return rapid.Custom(func(t *rapid.T) identity.Fields {
		start := identity.Position{
			Line:   rapid.IntRange(1, 1<<20).Draw(t, "start line"),
			Column: rapid.IntRange(1, 1<<12).Draw(t, "start column"),
		}
		end := start
		if rapid.Bool().Draw(t, "later line") {
			end.Line += rapid.IntRange(1, 1<<10).Draw(t, "extra lines")
			end.Column = rapid.IntRange(1, 1<<12).Draw(t, "end column")
		} else {
			end.Column += rapid.IntRange(0, 1<<10).Draw(t, "extra columns")
		}
		original := rapid.StringN(1, 40, -1).Draw(t, "original")
		replacement := rapid.StringN(0, 40, -1).Draw(t, "replacement")
		if replacement == original {
			replacement += ","
		}
		return identity.Fields{
			Module:      rapid.StringMatching(`[a-z0-9.:,/-]{1,24}`).Draw(t, "module"),
			File:        rapid.StringMatching(`[a-z0-9_:,-]{1,8}(/[a-z0-9_:,-]{1,8}){0,3}\.go`).Draw(t, "file"),
			Start:       start,
			End:         end,
			Operator:    rapid.StringMatching(`[a-z0-9:,-]{1,16}`).Draw(t, "operator"),
			Variant:     rapid.StringMatching(`[a-z0-9:,-]{1,16}`).Draw(t, "variant"),
			Original:    original,
			Replacement: replacement,
		}
	})
}

func TestEncodeHasALeftInverseSoNoTwoKeysShareAnEncoding(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := validFields().Draw(t, "fields")
		k, err := identity.NewKey(f)
		if err != nil {
			t.Fatalf("NewKey(%+v): %v", f, err)
		}
		got, err := decodeNetstrings(k.Encode())
		if err != nil {
			t.Fatalf("decode %q: %v", k.Encode(), err)
		}
		want := flatten(f)
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") || len(got) != len(want) {
			t.Fatalf("decoded %q, want %q", got, want)
		}
	})
}

func TestKeyReturnsTheFieldsItWasBuiltFrom(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := validFields().Draw(t, "fields")
		k, err := identity.NewKey(f)
		if err != nil {
			t.Fatalf("NewKey(%+v): %v", f, err)
		}
		if k.Fields() != f {
			t.Fatalf("Fields() = %+v, want %+v", k.Fields(), f)
		}
	})
}

func TestParseAcceptsEveryPrintedIdentifier(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		k, err := identity.NewKey(validFields().Draw(t, "fields"))
		if err != nil {
			t.Fatal(err)
		}
		id := k.ID()
		parsed, err := identity.Parse(id.String())
		if err != nil {
			t.Fatalf("Parse(%q): %v", id.String(), err)
		}
		if parsed != id {
			t.Fatalf("Parse(%q) = %s", id.String(), parsed)
		}
	})
}

func TestParseRejectsEveryOtherString(t *testing.T) {
	for _, input := range []string{
		"",
		"77eb104bb814879",
		"77eb104bb81487944",
		"77EB104BB8148794",
		"77eb104bb814879g",
		" 77eb104bb8148794",
		"0x77eb104bb81487",
		"77eb104b-b8148794",
	} {
		id, err := identity.Parse(input)
		var parseError *identity.ParseError
		if !errors.As(err, &parseError) {
			t.Errorf("Parse(%q) = %s, %v; want a ParseError", input, id, err)
			continue
		}
		if parseError.Input != input {
			t.Errorf("Parse(%q) error names %q", input, parseError.Input)
		}
	}
}

func TestParseRejectsRandomStringsThatAreNotIdentifiers(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		input := rapid.String().Draw(t, "input")
		valid := fmt.Sprintf("%016x", rapid.Uint64().Draw(t, "identifier"))
		for _, s := range []string{input, valid, valid[:15] + "g"} {
			_, err := identity.Parse(s)
			canonical := len(s) == 16 && strings.Trim(s, "0123456789abcdef") == ""
			if canonical != (err == nil) {
				t.Fatalf("Parse(%q) error = %v, canonical = %t", s, err, canonical)
			}
		}
	})
}

func TestNewKeyRefusesFieldsThatCannotNameAMutant(t *testing.T) {
	cases := []struct {
		name    string
		edit    func(*identity.Fields)
		problem identity.Problem
	}{
		{"empty module", func(f *identity.Fields) { f.Module = "" }, identity.EmptyModule},
		{"empty file", func(f *identity.Fields) { f.File = "" }, identity.InvalidFile},
		{"absolute file", func(f *identity.Fields) { f.File = "/add.go" }, identity.InvalidFile},
		{"parent file", func(f *identity.Fields) { f.File = "../add.go" }, identity.InvalidFile},
		{"unclean file", func(f *identity.Fields) { f.File = "pkg/./add.go" }, identity.InvalidFile},
		{"trailing slash", func(f *identity.Fields) { f.File = "pkg/" }, identity.InvalidFile},
		{"backslash file", func(f *identity.Fields) { f.File = `pkg\add.go` }, identity.InvalidFile},
		{"dot file", func(f *identity.Fields) { f.File = "." }, identity.InvalidFile},
		{"zero start line", func(f *identity.Fields) { f.Start.Line = 0 }, identity.InvalidPosition},
		{"zero start column", func(f *identity.Fields) { f.Start.Column = 0 }, identity.InvalidPosition},
		{"negative end line", func(f *identity.Fields) { f.End.Line = -1 }, identity.InvalidPosition},
		{"zero end column", func(f *identity.Fields) { f.End.Column = 0 }, identity.InvalidPosition},
		{"end line before start", func(f *identity.Fields) { f.End.Line = 2 }, identity.EndBeforeStart},
		{"end column before start", func(f *identity.Fields) { f.End.Column = 8 }, identity.EndBeforeStart},
		{"empty operator", func(f *identity.Fields) { f.Operator = "" }, identity.EmptyOperator},
		{"empty variant", func(f *identity.Fields) { f.Variant = "" }, identity.EmptyVariant},
		{"empty original", func(f *identity.Fields) { f.Original = "" }, identity.EmptyOriginal},
		{"unchanged text", func(f *identity.Fields) { f.Replacement = f.Original }, identity.Unchanged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := addition()
			c.edit(&f)
			_, err := identity.NewKey(f)
			var keyError *identity.KeyError
			if !errors.As(err, &keyError) {
				t.Fatalf("NewKey(%+v) error = %v, want a KeyError", f, err)
			}
			if keyError.Problem != c.problem {
				t.Fatalf("NewKey(%+v) problem = %s, want %s", f, keyError.Problem, c.problem)
			}
			if !strings.Contains(err.Error(), c.problem.String()) {
				t.Fatalf("message %q does not name %s", err, c.problem)
			}
		})
	}
}

func TestEveryProblemHasADistinctDescription(t *testing.T) {
	if got := identity.Problem(-1).String(); got != "problem -1" {
		t.Errorf("unknown problem: %q", got)
	}
	seen := map[string]identity.Problem{}
	for _, p := range identity.Problems() {
		s := p.String()
		if s == "" {
			t.Errorf("problem %d has no description", int(p))
		}
		if other, ok := seen[s]; ok {
			t.Errorf("problems %d and %d share %q", int(other), int(p), s)
		}
		seen[s] = p
	}
	if len(seen) != 8 {
		t.Errorf("got %d problems, want 8", len(seen))
	}
}

func TestNewSetKeepsInputOrderAndFindsEachKey(t *testing.T) {
	a, d := mustKey(t, addition()), mustKey(t, deletion())
	set, err := identity.NewSet([]identity.Key{d, a})
	if err != nil {
		t.Fatal(err)
	}
	if set.Len() != 2 {
		t.Fatalf("Len() = %d", set.Len())
	}
	keys := set.Keys()
	if keys[0] != d || keys[1] != a {
		t.Fatalf("Keys() = %v, want deletion then addition", keys)
	}
	keys[0] = a
	if set.Keys()[0] != d {
		t.Fatal("Keys() exposes the set's storage")
	}
	for _, k := range []identity.Key{a, d} {
		got, ok := set.Lookup(k.ID())
		if !ok || got != k {
			t.Errorf("Lookup(%s) = %v, %t", k.ID(), got, ok)
		}
	}
	if _, ok := set.Lookup(identity.ID{}); ok {
		t.Error("Lookup found the zero identifier")
	}
}

func TestNewSetRefusesTwoKeysWithOneIdentifier(t *testing.T) {
	a, d := mustKey(t, addition()), mustKey(t, deletion())
	_, err := identity.NewSet([]identity.Key{a, d, a})
	var duplicate *identity.DuplicateError
	if !errors.As(err, &duplicate) {
		t.Fatalf("NewSet error = %v, want a DuplicateError", err)
	}
	if duplicate.ID != a.ID() || duplicate.First != a || duplicate.Second != a {
		t.Fatalf("DuplicateError = %+v", duplicate)
	}
	if duplicate.FirstIndex != 0 || duplicate.SecondIndex != 2 {
		t.Fatalf("DuplicateError indexes = %d, %d", duplicate.FirstIndex, duplicate.SecondIndex)
	}
	if !strings.Contains(err.Error(), a.ID().String()) || !strings.Contains(err.Error(), "add.go:3:9") {
		t.Fatalf("message %q names neither the identifier nor the site", err)
	}
}
