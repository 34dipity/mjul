package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strconv"
	"strings"
)

type Position struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

func (p Position) valid() bool {
	return p.Line >= 1 && p.Column >= 1
}

func (p Position) before(q Position) bool {
	return p.Line < q.Line || p.Line == q.Line && p.Column < q.Column
}

type Fields struct {
	Module      string   `json:"module"`
	File        string   `json:"file"`
	Start       Position `json:"start"`
	End         Position `json:"end"`
	Operator    string   `json:"operator"`
	Variant     string   `json:"variant"`
	Original    string   `json:"original"`
	Replacement string   `json:"replacement"`
}

func (f Fields) site() string {
	return fmt.Sprintf("%s %s:%d:%d", f.Module, f.File, f.Start.Line, f.Start.Column)
}

type Key struct {
	fields Fields
}

type ID [8]byte

type Problem int

const (
	EmptyModule Problem = iota + 1
	InvalidFile
	InvalidPosition
	EndBeforeStart
	EmptyOperator
	EmptyVariant
	EmptyOriginal
	Unchanged
)

func Problems() []Problem {
	return []Problem{
		EmptyModule, InvalidFile, InvalidPosition, EndBeforeStart,
		EmptyOperator, EmptyVariant, EmptyOriginal, Unchanged,
	}
}

func (p Problem) String() string {
	switch p {
	case EmptyModule:
		return "the module path is empty"
	case InvalidFile:
		return "the file is not a clean relative slash-separated path"
	case InvalidPosition:
		return "a position is not at line 1, column 1 or later"
	case EndBeforeStart:
		return "the end position precedes the start position"
	case EmptyOperator:
		return "the operator is empty"
	case EmptyVariant:
		return "the variant is empty"
	case EmptyOriginal:
		return "the original text is empty"
	case Unchanged:
		return "the replacement equals the original text"
	}
	return "problem " + strconv.Itoa(int(p))
}

type KeyError struct {
	Problem Problem
	Fields  Fields
}

func (e *KeyError) Error() string {
	return fmt.Sprintf("mutant at %s: %s", e.Fields.site(), e.Problem)
}

type ParseError struct {
	Input string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("%q is not a mutant identifier of 16 lowercase hexadecimal digits", e.Input)
}

type DuplicateError struct {
	ID          ID
	First       Key
	FirstIndex  int
	Second      Key
	SecondIndex int
}

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("mutants %d at %s and %d at %s share the identifier %s",
		e.FirstIndex, e.First.fields.site(), e.SecondIndex, e.Second.fields.site(), e.ID)
}

func validFile(f string) bool {
	return f != "" && f != "." && !path.IsAbs(f) && path.Clean(f) == f &&
		f != ".." && !strings.HasPrefix(f, "../") && !strings.Contains(f, `\`)
}

func check(f Fields) (Problem, bool) {
	switch {
	case f.Module == "":
		return EmptyModule, false
	case !validFile(f.File):
		return InvalidFile, false
	case !f.Start.valid() || !f.End.valid():
		return InvalidPosition, false
	case f.End.before(f.Start):
		return EndBeforeStart, false
	case f.Operator == "":
		return EmptyOperator, false
	case f.Variant == "":
		return EmptyVariant, false
	case f.Original == "":
		return EmptyOriginal, false
	case f.Replacement == f.Original:
		return Unchanged, false
	}
	return 0, true
}

func NewKey(f Fields) (Key, error) {
	if p, ok := check(f); !ok {
		return Key{}, &KeyError{Problem: p, Fields: f}
	}
	return Key{fields: f}, nil
}

func (k Key) Fields() Fields {
	return k.fields
}

func netstring(b []byte, field string) []byte {
	b = strconv.AppendInt(b, int64(len(field)), 10)
	b = append(b, ':')
	b = append(b, field...)
	return append(b, ',')
}

func EncodeFields(fields ...string) []byte {
	var b []byte
	for _, field := range fields {
		b = netstring(b, field)
	}
	return b
}

func (k Key) Encode() []byte {
	f := k.fields
	return EncodeFields(
		f.Module, f.File,
		strconv.Itoa(f.Start.Line), strconv.Itoa(f.Start.Column),
		strconv.Itoa(f.End.Line), strconv.Itoa(f.End.Column),
		f.Operator, f.Variant, f.Original, f.Replacement,
	)
}

func (k Key) ID() ID {
	digest := sha256.Sum256(k.Encode())
	var id ID
	copy(id[:], digest[:len(id)])
	return id
}

func (id ID) String() string {
	return hex.EncodeToString(id[:])
}

func Parse(s string) (ID, error) {
	var id ID
	if len(s) != 2*len(id) || strings.ToLower(s) != s {
		return ID{}, &ParseError{Input: s}
	}
	if _, err := hex.Decode(id[:], []byte(s)); err != nil {
		return ID{}, &ParseError{Input: s}
	}
	return id, nil
}

type Set struct {
	keys []Key
	byID map[ID]int
}

func NewSet(keys []Key) (Set, error) {
	byID := make(map[ID]int, len(keys))
	for i, k := range keys {
		id := k.ID()
		if j, ok := byID[id]; ok {
			return Set{}, &DuplicateError{ID: id, First: keys[j], FirstIndex: j, Second: k, SecondIndex: i}
		}
		byID[id] = i
	}
	return Set{keys: append([]Key(nil), keys...), byID: byID}, nil
}

func (s Set) Len() int {
	return len(s.keys)
}

func (s Set) Keys() []Key {
	return append([]Key(nil), s.keys...)
}

func (s Set) Lookup(id ID) (Key, bool) {
	i, ok := s.byID[id]
	if !ok {
		return Key{}, false
	}
	return s.keys[i], true
}
