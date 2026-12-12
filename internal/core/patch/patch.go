package patch

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/P4suta/mjul/internal/core/identity"
)

const context = 3

type Patched struct {
	source []byte
	result []byte
}

type PositionError struct {
	Position identity.Position
	Lines    int
}

func (e *PositionError) Error() string {
	return fmt.Sprintf("position %d:%d is outside a source of %d lines", e.Position.Line, e.Position.Column, e.Lines)
}

type StaleError struct {
	Position identity.Position
	Original string
	Found    string
}

func (e *StaleError) Error() string {
	return fmt.Sprintf("the span at %d:%d holds %q instead of %q", e.Position.Line, e.Position.Column, e.Found, e.Original)
}

func lineStarts(source []byte) []int {
	starts := []int{0}
	for i, b := range source {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func offset(source []byte, starts []int, p identity.Position) (int, error) {
	if p.Line < 1 || p.Line > len(starts) || p.Column < 1 {
		return 0, &PositionError{Position: p, Lines: len(starts)}
	}
	start := starts[p.Line-1]
	end := len(source)
	if p.Line < len(starts) {
		end = starts[p.Line] - 1
	}
	if p.Column-1 > end-start {
		return 0, &PositionError{Position: p, Lines: len(starts)}
	}
	return start + (p.Column - 1), nil
}

func Apply(source []byte, k identity.Key) (Patched, error) {
	f := k.Fields()
	starts := lineStarts(source)
	start, err := offset(source, starts, f.Start)
	if err != nil {
		return Patched{}, err
	}
	end, err := offset(source, starts, f.End)
	if err != nil {
		return Patched{}, err
	}
	if found := string(source[start:end]); found != f.Original {
		return Patched{}, &StaleError{Position: f.Start, Original: f.Original, Found: found}
	}
	result := make([]byte, 0, len(source)-len(f.Original)+len(f.Replacement))
	result = append(result, source[:start]...)
	result = append(result, f.Replacement...)
	result = append(result, source[end:]...)
	return Patched{source: bytes.Clone(source), result: result}, nil
}

func (p Patched) Source() []byte {
	return bytes.Clone(p.source)
}

func (p Patched) Result() []byte {
	return bytes.Clone(p.result)
}

func splitLines(b []byte) []string {
	var lines []string
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return append(lines, string(b))
		}
		lines = append(lines, string(b[:i+1]))
		b = b[i+1:]
	}
	return lines
}

func hunkRange(start, count int) string {
	if count == 0 {
		return fmt.Sprintf("%d,0", start)
	}
	return fmt.Sprintf("%d,%d", start+1, count)
}

func writeLine(b *strings.Builder, mark byte, line string) {
	b.WriteByte(mark)
	b.WriteString(line)
	if !strings.HasSuffix(line, "\n") {
		b.WriteString("\n\\ No newline at end of file\n")
	}
}

func (p Patched) Diff(path string) string {
	before, after := splitLines(p.source), splitLines(p.result)
	prefix := 0
	for prefix < len(before) && prefix < len(after) && before[prefix] == after[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(before)-prefix && suffix < len(after)-prefix &&
		before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	leading := min(context, prefix)
	trailing := min(context, suffix)
	from := prefix - leading
	removed := before[prefix : len(before)-suffix]
	added := after[prefix : len(after)-suffix]

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)
	fmt.Fprintf(&b, "@@ -%s +%s @@\n",
		hunkRange(from, leading+len(removed)+trailing),
		hunkRange(from, leading+len(added)+trailing))
	for _, line := range before[from:prefix] {
		writeLine(&b, ' ', line)
	}
	for _, line := range removed {
		writeLine(&b, '-', line)
	}
	for _, line := range added {
		writeLine(&b, '+', line)
	}
	for _, line := range before[len(before)-suffix : len(before)-suffix+trailing] {
		writeLine(&b, ' ', line)
	}
	return b.String()
}
