package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	recordWordLimit      = 200
	recordCharacterLimit = 2000
)

var (
	recordStatuses        = []string{"proposed", "accepted", "amended", "superseded", "deprecated"}
	recordChangedStatuses = []string{"amended", "superseded"}
	recordSections        = []string{"Context", "Decision", "Alternatives", "Consequences", "Confirmation"}
)

type record struct {
	changedBy []string
	findings  []finding
}

func checkRecords(env environment, paths []string) outcome {
	var o outcome
	for _, p := range paths {
		text, err := os.ReadFile(filepath.Join(env.root, filepath.FromSlash(p)))
		if err != nil {
			return outcome{failure: err}
		}
		r := parseRecord(p, string(text))
		o.findings = append(o.findings, r.findings...)
		for _, successor := range r.changedBy {
			linked := path.Join(path.Dir(p), successor+".md")
			if _, err := os.Stat(filepath.Join(env.root, filepath.FromSlash(linked))); err != nil {
				o.findings = append(o.findings, finding{rule: "changed-by", path: p, line: 1, message: fmt.Sprintf("changed_by names %s, which does not exist", linked)})
			}
		}
	}
	return o
}

func checkRecord(p string, text []byte) []finding {
	return parseRecord(p, string(text)).findings
}

func parseRecord(p, text string) record {
	var r record
	add := func(line int, rule, message string) {
		r.findings = append(r.findings, finding{rule: rule, path: p, line: line, message: message})
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	body := parseFrontMatter(lines, &r, add)
	parseBody(p, lines, body, add)
	if words := recordWords(text); words > recordWordLimit {
		add(1, "word-budget", fmt.Sprintf("the record has %d words; the limit is %d, counting metadata and code", words, recordWordLimit))
	}
	if characters := recordCharacters(text); characters > recordCharacterLimit {
		add(1, "character-budget", fmt.Sprintf("the record has %d characters other than whitespace; the limit is %d", characters, recordCharacterLimit))
	}
	return r
}

func parseFrontMatter(lines []string, r *record, add func(int, string, string)) int {
	if len(lines) == 0 || lines[0] != "---" {
		add(1, "front-matter", "start the record with front matter between --- lines")
		return 0
	}
	end := slices.Index(lines[1:], "---") + 1
	if end == 0 {
		add(1, "front-matter", "close the front matter with a --- line")
		return 0
	}
	status, date := "", ""
	seen := map[string]bool{}
	for i := 1; i < end; i++ {
		key, value, ok := strings.Cut(lines[i], ":")
		if !ok {
			add(i+1, "front-matter", fmt.Sprintf("front matter line %q names no key", lines[i]))
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if seen[key] {
			add(i+1, "front-matter", "front matter repeats "+key)
		}
		seen[key] = true
		switch key {
		case "status":
			status = value
		case "date":
			date = value
		case "changed_by":
			r.changedBy = parseList(value)
		default:
			add(i+1, "front-matter", fmt.Sprintf("front matter key %q is not status, date, or changed_by", key))
		}
	}
	switch {
	case status == "":
		add(1, "status", "front matter needs a status: one of "+strings.Join(recordStatuses, ", "))
	case !slices.Contains(recordStatuses, status):
		add(1, "status", fmt.Sprintf("status %q is not one of %s", status, strings.Join(recordStatuses, ", ")))
	case slices.Contains(recordChangedStatuses, status) && len(r.changedBy) == 0:
		add(1, "changed-by", "an amended or superseded record names the records that changed it in changed_by")
	case !slices.Contains(recordChangedStatuses, status) && len(r.changedBy) > 0:
		add(1, "changed-by", "only an amended or superseded record names records in changed_by")
	}
	if date == "" {
		add(1, "date", "front matter needs a date in YYYY-MM-DD form")
	} else if _, err := time.Parse(time.DateOnly, date); err != nil {
		add(1, "date", fmt.Sprintf("date %q is not a YYYY-MM-DD day", date))
	}
	return end + 1
}

func parseList(value string) []string {
	var entries []string
	for entry := range strings.SplitSeq(strings.Trim(value, "[]"), ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			entries = append(entries, entry)
		}
	}
	return entries
}

func parseBody(p string, lines []string, start int, add func(int, string, string)) {
	type section struct {
		name    string
		line    int
		content bool
	}
	var sections []section
	title, titleLine := "", 0
	fenced := false
	for i := start; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if isFence(trimmed) {
			fenced = !fenced
			continue
		}
		switch {
		case fenced:
		case strings.HasPrefix(line, "# ") && title == "" && len(sections) == 0:
			title, titleLine = strings.TrimSpace(line[2:]), i+1
		case strings.HasPrefix(line, "## "):
			sections = append(sections, section{name: strings.TrimSpace(line[3:]), line: i + 1})
		case strings.HasPrefix(trimmed, "#"):
		case len(sections) > 0 && strings.ContainsFunc(line, isWordRune):
			sections[len(sections)-1].content = true
		}
	}
	want := strings.TrimSuffix(path.Base(p), ".md")
	switch {
	case title == "":
		add(start+1, "file-name", "start the body with a # title that names the decision")
	case recordSlug(title) != want:
		add(titleLine, "file-name", fmt.Sprintf("the title names %s.md, but the file is %s.md", recordSlug(title), want))
	}
	var names []string
	for _, s := range sections {
		names = append(names, s.name)
		if !s.content && slices.Contains(recordSections, s.name) {
			add(s.line, "empty-section", "write the "+s.name+" section in prose; a heading or a code block alone supplies nothing")
		}
	}
	if !slices.Equal(names, recordSections) {
		add(start+1, "sections", fmt.Sprintf("use exactly the sections %s, in that order; found %s", strings.Join(recordSections, ", "), strings.Join(names, ", ")))
	}
}

func isFence(trimmed string) bool {
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }

func recordWords(text string) int {
	words := 0
	for _, token := range strings.Fields(text) {
		if strings.ContainsFunc(token, isWordRune) {
			words++
		}
	}
	return words
}

func recordCharacters(text string) int {
	characters := 0
	for _, r := range text {
		if !unicode.IsSpace(r) {
			characters++
		}
	}
	return characters
}

func recordSlug(title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !isWordRune(r) })
	return strings.Join(words, "-")
}
