package filter

import (
	"bytes"
	"fmt"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/P4suta/mjul/internal/core/identity"
)

type Glob struct {
	pattern  string
	segments []string
}

type GlobError struct {
	Pattern string
	Reason  string
}

func (e *GlobError) Error() string {
	return fmt.Sprintf("the pattern %q %s", e.Pattern, e.Reason)
}

func globProblem(p string) string {
	switch {
	case p == "":
		return "is empty"
	case strings.HasPrefix(p, "/"):
		return "is absolute; write it relative to the directory that mjul runs in"
	case strings.HasSuffix(p, "/"):
		return "ends with a slash; write dir/** for a directory"
	}
	for _, segment := range strings.Split(p, "/") {
		switch segment {
		case "":
			return "holds an empty segment"
		case ".", "..":
			return "holds a . or .. segment"
		}
		if _, err := path.Match(segment, ""); err != nil {
			return "holds the malformed segment " + strconv.Quote(segment)
		}
		if segment != "**" && holdsDoubleStar(segment) {
			return "holds ** inside a segment; ** must be a whole segment"
		}
	}
	return ""
}

func holdsDoubleStar(segment string) bool {
	star := false
	for i := 0; i < len(segment); i++ {
		switch segment[i] {
		case '\\':
			i++
			star = false
		case '[':
			for i++; i < len(segment) && segment[i] != ']'; i++ {
				if segment[i] == '\\' {
					i++
				}
			}
			star = false
		case '*':
			if star {
				return true
			}
			star = true
		default:
			star = false
		}
	}
	return false
}

func ParseGlob(p string) (Glob, error) {
	if reason := globProblem(p); reason != "" {
		return Glob{}, &GlobError{Pattern: p, Reason: reason}
	}
	return Glob{pattern: p, segments: strings.Split(p, "/")}, nil
}

func (g Glob) String() string {
	return g.pattern
}

func (g Glob) Match(file string) bool {
	return matchSegments(g.segments, strings.Split(file, "/"))
}

func matchSegments(pattern, file []string) bool {
	matched := make([]bool, len(file)+1)
	matched[0] = true
	for _, segment := range pattern {
		if segment == "**" {
			for i := range file {
				matched[i+1] = matched[i+1] || matched[i]
			}
		} else {
			for i, name := range slices.Backward(file) {
				ok, _ := path.Match(segment, name)
				matched[i+1] = matched[i] && ok
			}
			matched[0] = false
		}
	}
	return matched[len(file)]
}

type Files struct {
	include []Glob
	exclude []Glob
}

func parseGlobs(patterns []string) ([]Glob, error) {
	globs := make([]Glob, 0, len(patterns))
	for _, p := range patterns {
		g, err := ParseGlob(p)
		if err != nil {
			return nil, err
		}
		globs = append(globs, g)
	}
	return globs, nil
}

func NewFiles(include, exclude []string) (Files, error) {
	in, err := parseGlobs(include)
	if err != nil {
		return Files{}, err
	}
	out, err := parseGlobs(exclude)
	if err != nil {
		return Files{}, err
	}
	return Files{include: in, exclude: out}, nil
}

func anyMatch(globs []Glob, file string) bool {
	return slices.ContainsFunc(globs, func(g Glob) bool { return g.Match(file) })
}

func (f Files) Admits(file string) bool {
	return (len(f.include) == 0 || anyMatch(f.include, file)) && !anyMatch(f.exclude, file)
}

func (f Files) Unmatched(files []string) []Glob {
	var unmatched []Glob
	for _, g := range slices.Concat(f.include, f.exclude) {
		if !slices.ContainsFunc(files, g.Match) {
			unmatched = append(unmatched, g)
		}
	}
	return unmatched
}

type Changes struct {
	lines map[string]map[int]struct{}
	whole map[string]bool
}

type DiffError struct {
	Line   int
	Reason string
}

func (e *DiffError) Error() string {
	return fmt.Sprintf("diff line %d: %s", e.Line, e.Reason)
}

var hunkHeader = regexp.MustCompile(`^@@ -[0-9]+(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@`)

func count(s string) int {
	if s == "" {
		return 1
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}

func newPath(line string) (string, bool) {
	name := strings.TrimSuffix(strings.TrimPrefix(line, "+++ "), "\t")
	if name == "/dev/null" {
		return "", true
	}
	if strings.HasPrefix(name, `"`) {
		unquoted, err := strconv.Unquote(name)
		if err != nil {
			return "", false
		}
		name = unquoted
	}
	after, ok := strings.CutPrefix(name, "b/")
	return after, ok
}

type diffParser struct {
	changes        Changes
	file           string
	inFile         bool
	inHeaders      bool
	removed, added int
	next           int
	number         int
	removedSeen    int
	addedSeen      int
	adding         bool
}

func (p *diffParser) fail(reason string) error {
	return &DiffError{Line: p.number, Reason: reason}
}

func (p *diffParser) inHunk() bool {
	return p.removedSeen < p.removed || p.addedSeen < p.added
}

func (p *diffParser) line(text string) error {
	if p.inHunk() {
		switch {
		case strings.HasPrefix(text, "-") && p.removedSeen < p.removed && !p.adding:
			p.removedSeen++
		case strings.HasPrefix(text, "+") && p.addedSeen < p.added:
			p.changes.lines[p.file][p.next+p.addedSeen] = struct{}{}
			p.addedSeen++
			p.adding = true
		case (text == "" || strings.HasPrefix(text, " ")) && p.removedSeen < p.removed && p.addedSeen < p.added:
			p.removedSeen++
			p.addedSeen++
			p.adding = false
		case strings.HasPrefix(text, `\ `):
		default:
			return p.fail("the hunk ends before its stated length")
		}
		return nil
	}
	switch {
	case strings.HasPrefix(text, `\ `):
	case strings.HasPrefix(text, "diff --git "):
		p.inFile, p.inHeaders, p.file = true, true, ""
	case !p.inFile:
		return p.fail("text outside a file section")
	case !p.inHeaders && !strings.HasPrefix(text, "@@"):
		return p.fail("a line after a complete hunk starts neither a hunk nor a file section")
	case strings.HasPrefix(text, "+++ "):
		name, ok := newPath(text)
		if !ok {
			return p.fail("the new path is malformed")
		}
		p.file = name
		if name != "" && p.changes.lines[name] == nil {
			p.changes.lines[name] = map[int]struct{}{}
		}
	case strings.HasPrefix(text, "@@"):
		match := hunkHeader.FindStringSubmatch(text)
		if match == nil {
			return p.fail("the hunk header is malformed")
		}
		p.removed, p.added = count(match[1]), count(match[3])
		start, err := strconv.Atoi(match[2])
		if err != nil || p.removed < 0 || p.added < 0 {
			return p.fail("the hunk header is malformed")
		}
		if p.added > 0 && (p.file == "" || start == 0 || p.added-1 > math.MaxInt-start) {
			return p.fail("the added lines need a destination file and a valid line range")
		}
		p.next, p.removedSeen, p.addedSeen = start, 0, 0
		p.inHeaders, p.adding = false, false
	case strings.HasPrefix(text, "+"), strings.HasPrefix(text, "-") && !strings.HasPrefix(text, "--- "):
		return p.fail("a hunk line exceeds the stated length")
	}
	return nil
}

func ParseDiff(diff []byte) (Changes, error) {
	p := diffParser{changes: Changes{lines: map[string]map[int]struct{}{}, whole: map[string]bool{}}}
	for len(diff) > 0 {
		p.number++
		text := diff
		if i := bytes.IndexByte(diff, '\n'); i >= 0 {
			text, diff = diff[:i], diff[i+1:]
		} else {
			diff = nil
		}
		if err := p.line(string(text)); err != nil {
			return Changes{}, err
		}
	}
	if p.inHunk() {
		return Changes{}, p.fail("the diff ends inside a hunk")
	}
	for name, lines := range p.changes.lines {
		if len(lines) == 0 {
			delete(p.changes.lines, name)
		}
	}
	return p.changes, nil
}

func (c Changes) Files() []string {
	return slices.Sorted(maps.Keys(c.lines))
}

func (c Changes) Lines(file string) []int {
	return slices.Sorted(maps.Keys(c.lines[file]))
}

func (c Changes) Touches(file string, first, last int) bool {
	if c.whole[file] {
		return true
	}
	for line := range c.lines[file] {
		if first <= line && line <= last {
			return true
		}
	}
	return false
}

func (c Changes) WithWholeFile(file string) Changes {
	whole := maps.Clone(c.whole)
	if whole == nil {
		whole = map[string]bool{}
	}
	whole[file] = true
	return Changes{lines: c.lines, whole: whole}
}

type IDs struct {
	named map[identity.ID]bool
	order []identity.ID
}

func ParseIDs(names []string) (IDs, error) {
	ids := IDs{named: map[identity.ID]bool{}}
	for _, name := range names {
		id, err := identity.Parse(name)
		if err != nil {
			return IDs{}, err
		}
		if !ids.named[id] {
			ids.named[id] = true
			ids.order = append(ids.order, id)
		}
	}
	return ids, nil
}

func (s IDs) Admits(id identity.ID) bool {
	return len(s.named) == 0 || s.named[id]
}

func (s IDs) Unmatched(all []identity.ID) []identity.ID {
	var unmatched []identity.ID
	for _, id := range s.order {
		if !slices.Contains(all, id) {
			unmatched = append(unmatched, id)
		}
	}
	return unmatched
}
