package shard

import (
	"encoding/binary"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"

	"github.com/P4suta/mjul/internal/core/identity"
)

type Shard struct {
	index int
	count int
}

type RangeError struct {
	Index int
	Count int
}

func (e *RangeError) Error() string {
	return fmt.Sprintf("shard %d of %d is not between 1 and its count", e.Index, e.Count)
}

func New(index, count int) (Shard, error) {
	if count < 1 || index < 1 || index > count {
		return Shard{}, &RangeError{Index: index, Count: count}
	}
	return Shard{index: index, count: count}, nil
}

type ParseError struct {
	Input string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("%q is not a shard of the form i/n with 1 <= i <= n", e.Input)
}

var pattern = regexp.MustCompile(`^([1-9][0-9]*)/([1-9][0-9]*)$`)

func Parse(s string) (Shard, error) {
	match := pattern.FindStringSubmatch(s)
	if match == nil {
		return Shard{}, &ParseError{Input: s}
	}
	index, err := strconv.Atoi(match[1])
	if err != nil {
		return Shard{}, &ParseError{Input: s}
	}
	count, err := strconv.Atoi(match[2])
	if err != nil {
		return Shard{}, &ParseError{Input: s}
	}
	shard, err := New(index, count)
	if err != nil {
		return Shard{}, &ParseError{Input: s}
	}
	return shard, nil
}

func (s Shard) Index() int {
	return s.index
}

func (s Shard) Count() int {
	return s.count
}

func (s Shard) String() string {
	return fmt.Sprintf("%d/%d", s.index, s.count)
}

func (s Shard) Holds(id identity.ID) bool {
	if s.count < 1 {
		return false
	}
	return binary.BigEndian.Uint64(id[:])%uint64(s.count)+1 == uint64(s.index)
}

func Select(ids []identity.ID, s Shard) []identity.ID {
	var held []identity.ID
	for _, id := range ids {
		if s.Holds(id) {
			held = append(held, id)
		}
	}
	return held
}

type Part[T any] struct {
	Shard     Shard
	Selection []identity.ID
	Results   map[identity.ID]T
}

type Problem int

const (
	NoParts Problem = iota + 1
	CountMismatch
	RepeatedShard
	MissingShard
	SelectionMismatch
	ForeignResult
	MissingResult
)

func (p Problem) String() string {
	switch p {
	case NoParts:
		return "no shard was given"
	case CountMismatch:
		return "the shard counts differ"
	case RepeatedShard:
		return "a shard appears twice"
	case MissingShard:
		return "a shard is missing"
	case SelectionMismatch:
		return "the shards selected different mutants"
	case ForeignResult:
		return "a shard holds the result of a mutant outside it"
	case MissingResult:
		return "a mutant of the shard has no result"
	}
	return "Problem(" + strconv.Itoa(int(p)) + ")"
}

type MergeError struct {
	Problem Problem
	Shard   Shard
	ID      identity.ID
}

func (e *MergeError) Error() string {
	switch e.Problem {
	case NoParts:
		return "merge: " + e.Problem.String()
	case ForeignResult, MissingResult:
		return fmt.Sprintf("merge: shard %s: %s: %s", e.Shard, e.Problem, e.ID)
	case CountMismatch, RepeatedShard, MissingShard, SelectionMismatch:
		return fmt.Sprintf("merge: shard %s: %s", e.Shard, e.Problem)
	}
	return "merge: " + e.Problem.String()
}

func set(ids []identity.ID) (map[identity.ID]bool, bool) {
	s := make(map[identity.ID]bool, len(ids))
	for _, id := range ids {
		s[id] = true
	}
	return s, len(s) == len(ids)
}

func compare(a, b identity.ID) int {
	return slices.Compare(a[:], b[:])
}

func Merge[T any](parts []Part[T]) (map[identity.ID]T, error) {
	if len(parts) == 0 {
		return nil, &MergeError{Problem: NoParts}
	}
	count := parts[0].Shard.Count()
	reference, _ := set(parts[0].Selection)
	seen := map[int]bool{}
	merged := map[identity.ID]T{}
	for _, part := range parts {
		s := part.Shard
		if s.Count() != count || s.count < 1 {
			return nil, &MergeError{Problem: CountMismatch, Shard: s}
		}
		if seen[s.Index()] {
			return nil, &MergeError{Problem: RepeatedShard, Shard: s}
		}
		seen[s.Index()] = true
		selection, distinct := set(part.Selection)
		if !distinct || !maps.Equal(selection, reference) {
			return nil, &MergeError{Problem: SelectionMismatch, Shard: s}
		}
		for _, id := range slices.SortedFunc(maps.Keys(part.Results), compare) {
			if !selection[id] || !s.Holds(id) {
				return nil, &MergeError{Problem: ForeignResult, Shard: s, ID: id}
			}
			merged[id] = part.Results[id]
		}
		for _, id := range slices.SortedFunc(maps.Keys(selection), compare) {
			if _, ok := part.Results[id]; s.Holds(id) && !ok {
				return nil, &MergeError{Problem: MissingResult, Shard: s, ID: id}
			}
		}
	}
	for index := 1; index <= count; index++ {
		if !seen[index] {
			return nil, &MergeError{Problem: MissingShard, Shard: Shard{index: index, count: count}}
		}
	}
	return merged, nil
}
