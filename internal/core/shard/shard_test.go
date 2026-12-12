package shard_test

import (
	"encoding/binary"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/shard"
)

func TestMergeDiagnosticsExplainEachProblem(t *testing.T) {
	for problem, text := range map[shard.Problem]string{
		shard.NoParts: "no shard", shard.CountMismatch: "counts differ", shard.RepeatedShard: "twice",
		shard.MissingShard: "shard is missing", shard.SelectionMismatch: "different mutants",
		shard.ForeignResult: "outside it", shard.MissingResult: "no result", -1: "Problem(-1)",
	} {
		err := &shard.MergeError{Problem: problem}
		if !strings.Contains(problem.String(), text) || !strings.Contains(err.Error(), problem.String()) {
			t.Errorf("merge problem %d lost its explanation: %q", problem, err)
		}
	}
}

type fataler interface {
	Helper()
	Fatalf(format string, args ...any)
}

func id(v uint64) identity.ID {
	var i identity.ID
	binary.BigEndian.PutUint64(i[:], v)
	return i
}

func mustShard(t fataler, index, count int) shard.Shard {
	t.Helper()
	s, err := shard.New(index, count)
	if err != nil {
		t.Fatalf("New(%d, %d): %v", index, count, err)
	}
	return s
}

func TestParseAcceptsAnIndexAndACountFromOne(t *testing.T) {
	for _, c := range []struct {
		input        string
		index, count int
	}{{"1/1", 1, 1}, {"2/3", 2, 3}, {"10/10", 10, 10}, {"7/120", 7, 120}} {
		s, err := shard.Parse(c.input)
		if err != nil || s.Index() != c.index || s.Count() != c.count || s.String() != c.input {
			t.Errorf("Parse(%q) = %s (%d of %d), %v", c.input, s, s.Index(), s.Count(), err)
		}
	}
}

func TestParseRefusesEveryOtherString(t *testing.T) {
	for _, input := range []string{
		"", "0/1", "2/1", "1/0", "01/2", "1/02", "1 /2", "-1/2", "1/2/3", "a/b", "1/", "/2", "1", "+1/2",
		"99999999999999999999/99999999999999999999", "1/99999999999999999999",
		"99999999999999999999/" + strconv.Itoa(math.MaxInt),
	} {
		_, err := shard.Parse(input)
		var invalid *shard.ParseError
		if !errors.As(err, &invalid) || invalid.Input != input || !strings.Contains(err.Error(), "1 <= i <= n") {
			t.Errorf("Parse(%q) error = %v, want a ParseError naming it", input, err)
		}
	}
}

func TestNewRefusesAnIndexOutsideItsCount(t *testing.T) {
	if (shard.Shard{}).Holds(id(0)) {
		t.Error("an uninitialized shard holds a mutant")
	}
	for _, c := range [][2]int{{0, 1}, {2, 1}, {1, 0}, {-1, 3}, {4, 3}} {
		if _, err := shard.New(c[0], c[1]); err == nil || !strings.Contains(err.Error(), "between 1 and its count") {
			t.Errorf("New(%d, %d) error = %v", c[0], c[1], err)
		}
	}
}

func identifiers() *rapid.Generator[[]identity.ID] {
	return rapid.SliceOfDistinct(
		rapid.Custom(func(t *rapid.T) identity.ID { return id(rapid.Uint64().Draw(t, "id")) }),
		func(i identity.ID) identity.ID { return i },
	)
}

func TestShardsAreDisjointCoverEveryIdentifierAndIgnoreTheOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ids := identifiers().Draw(t, "ids")
		count := rapid.IntRange(1, 16).Draw(t, "count")
		shuffled := rapid.Permutation(ids).Draw(t, "shuffled")
		owner := map[identity.ID]int{}
		for index := 1; index <= count; index++ {
			s := mustShard(t, index, count)
			selected := shard.Select(ids, s)
			for _, i := range selected {
				if previous, ok := owner[i]; ok {
					t.Fatalf("%s is in shards %d and %d", i, previous, index)
				}
				owner[i] = index
				if !s.Holds(i) {
					t.Fatalf("shard %s selected %s that it doesn't hold", s, i)
				}
			}
			var inOrder []identity.ID
			for _, i := range ids {
				if s.Holds(i) {
					inOrder = append(inOrder, i)
				}
			}
			if !slices.Equal(selected, inOrder) {
				t.Fatalf("shard %s changed the order: %v, want %v", s, selected, inOrder)
			}
			again := shard.Select(shuffled, s)
			slices.SortFunc(again, compare)
			sorted := slices.Clone(selected)
			slices.SortFunc(sorted, compare)
			if !slices.Equal(again, sorted) {
				t.Fatalf("shard %s depends on the input order", s)
			}
		}
		if len(owner) != len(ids) {
			t.Fatalf("the shards hold %d of %d identifiers", len(owner), len(ids))
		}
	})
}

func compare(a, b identity.ID) int {
	return slices.Compare(a[:], b[:])
}

func parts(t fataler, ids []identity.ID, count int) []shard.Part[string] {
	t.Helper()
	var all []shard.Part[string]
	for index := 1; index <= count; index++ {
		s := mustShard(t, index, count)
		results := map[identity.ID]string{}
		for _, i := range shard.Select(ids, s) {
			results[i] = "verdict of " + i.String()
		}
		all = append(all, shard.Part[string]{Shard: s, Selection: slices.Clone(ids), Results: results})
	}
	return all
}

func TestMergingThePartsOfEveryShardReturnsEveryResultInAnyOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ids := identifiers().Draw(t, "ids")
		count := rapid.IntRange(1, 8).Draw(t, "count")
		all := rapid.Permutation(parts(t, ids, count)).Draw(t, "parts")
		for i := range all {
			all[i].Selection = rapid.Permutation(all[i].Selection).Draw(t, "selection")
		}
		merged, err := shard.Merge(all)
		if err != nil {
			t.Fatalf("Merge: %v", err)
		}
		want := map[identity.ID]string{}
		for _, i := range ids {
			want[i] = "verdict of " + i.String()
		}
		if !maps.Equal(merged, want) {
			t.Fatalf("Merge = %v, want %v", merged, want)
		}
	})
}

func TestMergeRefusesPartsThatDontFormOneRun(t *testing.T) {
	ids := []identity.ID{id(0), id(1), id(2), id(3), id(4), id(5)}
	cases := []struct {
		name    string
		edit    func([]shard.Part[string]) []shard.Part[string]
		problem shard.Problem
		index   int
	}{
		{"no parts", func([]shard.Part[string]) []shard.Part[string] { return nil }, shard.NoParts, 0},
		{"another count", func(p []shard.Part[string]) []shard.Part[string] {
			p[2].Shard = mustShard(t, 3, 4)
			return p
		}, shard.CountMismatch, 3},
		{"a repeated shard", func(p []shard.Part[string]) []shard.Part[string] {
			return append(p, p[0])
		}, shard.RepeatedShard, 1},
		{"a missing shard", func(p []shard.Part[string]) []shard.Part[string] {
			return []shard.Part[string]{p[0], p[2]}
		}, shard.MissingShard, 2},
		{"a missing final shard", func(p []shard.Part[string]) []shard.Part[string] {
			return p[:2]
		}, shard.MissingShard, 3},
		{"another selection", func(p []shard.Part[string]) []shard.Part[string] {
			p[2].Selection = p[2].Selection[1:]
			return p
		}, shard.SelectionMismatch, 3},
		{"a repeated selection entry", func(p []shard.Part[string]) []shard.Part[string] {
			p[1].Selection = append(p[1].Selection, id(0))
			return p
		}, shard.SelectionMismatch, 2},
		{"a foreign result", func(p []shard.Part[string]) []shard.Part[string] {
			p[0].Results[id(1)] = "stolen"
			return p
		}, shard.ForeignResult, 1},
		{"a result outside the selection", func(p []shard.Part[string]) []shard.Part[string] {
			p[0].Results[id(9)] = "unknown"
			return p
		}, shard.ForeignResult, 1},
		{"a missing result", func(p []shard.Part[string]) []shard.Part[string] {
			delete(p[1].Results, id(4))
			return p
		}, shard.MissingResult, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := shard.Merge(c.edit(parts(t, ids, 3)))
			var refused *shard.MergeError
			if !errors.As(err, &refused) {
				t.Fatalf("Merge error = %v, want a MergeError", err)
			}
			if refused.Problem != c.problem || refused.Shard.Index() != c.index {
				t.Fatalf("Merge refused with %s at shard %d, want %s at %d", refused.Problem, refused.Shard.Index(), c.problem, c.index)
			}
			if err.Error() == "" {
				t.Fatal("the refusal has no message")
			}
		})
	}
}

func TestMergeReportsTheSmallestOffendingIdentifier(t *testing.T) {
	ids := []identity.ID{id(9), id(7), id(1), id(2), id(3), id(8)}
	for _, problem := range []shard.Problem{shard.ForeignResult, shard.MissingResult} {
		for first := range ids {
			ordered := slices.Concat(ids[first:], ids[:first])
			all := parts(t, ordered, 1)
			if problem == shard.ForeignResult {
				all[0].Selection = nil
			} else {
				all[0].Results = nil
			}
			_, err := shard.Merge(all)
			var refused *shard.MergeError
			if !errors.As(err, &refused) || refused.Problem != problem || refused.ID != id(1) {
				t.Fatalf("Merge returned %v, want %s at %s", err, problem, id(1))
			}
		}
	}
}
