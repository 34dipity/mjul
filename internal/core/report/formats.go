package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/verdict"
)

type object = map[string]any

func array[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

func Render(r Report, format string) ([]byte, error) {
	if format == "github" {
		return r.GitHubAnnotations("")
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	var value any
	switch format {
	case "native":
		r.Skips = array(r.Skips)
		r.Mutants = slices.Clone(r.Mutants)
		for i, m := range r.Mutants {
			r.Mutants[i].Tests = array(m.Tests)
			r.Mutants[i].Runs = array(m.Runs)
			r.Mutants[i].Reproduce = array(m.Reproduce)
		}
		value = r
	case "stryker":
		value = stryker(r)
	case "sarif":
		value = sarif(r)
	case "html":
		var out bytes.Buffer
		t, err := r.Tally()
		if err != nil {
			return nil, err
		}
		err = page.Execute(&out, struct {
			Score   string
			Mutants []Mutant
		}{t.MutationScore().String(), bySurvival(r.Mutants)})
		return out.Bytes(), err
	case "markdown":
		return []byte(markdown(r)), nil
	default:
		return nil, fmt.Errorf("unknown report format %q", format)
	}
	data, err := json.MarshalIndent(value, "", "  ")
	return append(data, '\n'), err
}

func bySurvival(mutants []Mutant) []Mutant {
	out := slices.Clone(mutants)
	slices.SortStableFunc(out, func(a, b Mutant) int {
		if a.Verdict == b.Verdict {
			return 0
		}
		if a.Verdict == "Survived" {
			return -1
		}
		if b.Verdict == "Survived" {
			return 1
		}
		return strings.Compare(a.Verdict, b.Verdict)
	})
	return out
}

func (r Report) columns() func(string, identity.Position) identity.Position {
	index := make(map[string][]string)
	return func(file string, p identity.Position) identity.Position {
		lines, ok := index[file]
		if !ok {
			lines = strings.Split(r.Files[file], "\n")
			index[file] = lines
		}
		prefix := lines[p.Line-1][:p.Column-1]
		p.Column = 1
		for _, ch := range prefix {
			p.Column += utf16.RuneLen(ch)
		}
		return p
	}
}

func stryker(r Report) object {
	type file struct {
		Language string   `json:"language"`
		Source   string   `json:"source"`
		Mutants  []object `json:"mutants"`
	}
	column := r.columns()
	files := map[string]*file{}
	for path, source := range r.Files {
		files[path] = &file{"go", source, []object{}}
	}
	for _, m := range r.Mutants {
		f := files[m.File]
		v, _ := verdict.Parse(m.Verdict)
		f.Mutants = append(f.Mutants, object{"id": m.ID, "mutatorName": m.Key.Operator + "/" + m.Key.Variant, "replacement": m.Key.Replacement, "status": v.StrykerStatus(), "statusReason": m.Reason,
			"location": object{"start": column(m.File, m.Key.Start), "end": column(m.File, m.Key.End)}})
	}
	threshold, _ := verdict.ParseThreshold(strings.TrimSuffix(r.Threshold, "%"))
	low := threshold.Hundredths() / 100
	return object{"schemaVersion": "2", "thresholds": object{"high": max(low, 80), "low": low}, "files": files}
}

func uriPath(path string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		v := path[i]
		if v >= 'a' && v <= 'z' || v >= 'A' && v <= 'Z' || v >= '0' && v <= '9' || strings.ContainsRune("/-._~", rune(v)) {
			b.WriteByte(v)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[v>>4])
		b.WriteByte(hex[v&15])
	}
	return b.String()
}

func sarif(r Report) object {
	column := r.columns()
	results := []object{}
	for _, m := range r.Mutants {
		level := "note"
		if m.Verdict == "Survived" || m.Verdict == "Inconclusive" {
			level = "warning"
		}
		start, end := column(m.File, m.Key.Start), column(m.File, m.Key.End)
		loc := object{"artifactLocation": object{"uri": uriPath(m.File)}, "region": object{"startLine": start.Line, "startColumn": start.Column, "endLine": end.Line, "endColumn": end.Column}}
		results = append(results, object{"ruleId": m.Key.Operator, "level": level, "message": object{"text": m.Verdict + " " + m.ID + ": " + m.Reason},
			"locations": []object{{"physicalLocation": loc}}, "partialFingerprints": object{"mjulMutantId": m.ID}, "properties": object{"verdict": m.Verdict}})
	}
	return object{"version": "2.1.0", "$schema": "https://json.schemastore.org/sarif-2.1.0.json", "runs": []object{{"tool": object{"driver": object{"name": "mjul"}}, "columnKind": "utf16CodeUnits", "results": results}}}
}

func fenced(text string) string {
	maxRun, n := 2, 0
	for _, ch := range text {
		if ch == '`' {
			n++
			maxRun = max(maxRun, n)
		} else {
			n = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	return fence + "\n" + strings.TrimSuffix(text, "\n") + "\n" + fence + "\n"
}

func markdown(r Report) string {
	t, _ := r.Tally()
	var out strings.Builder
	fmt.Fprintf(&out, "# Mutation report\n\nMutation score %s from %d mutants.\n", t.MutationScore(), t.Total())
	for _, m := range bySurvival(r.Mutants) {
		fmt.Fprintf(&out, "\n## %s %s\n\n", m.Verdict, m.ID)
		out.WriteString(fenced(m.File + ":" + fmt.Sprint(m.Key.Start.Line) + "\n" + m.Reason + "\n" + m.Diff + strings.Join(m.Tests, "\n") + "\n" + m.Command()))
	}
	return out.String()
}

func (r Report) JobSummary() ([]byte, error) {
	t, err := r.Tally()
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# Mutation report\n\nMutation score %s from %d mutants.\n\n| Verdict | Mutants |\n| --- | ---: |\n", t.MutationScore(), t.Total())
	for _, v := range verdict.All() {
		fmt.Fprintf(&out, "| %s | %d |\n", v, t.Of(v))
	}
	return []byte(out.String()), nil
}

func (r Report) GitHubAnnotations(prefix string) ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	column := r.columns()
	escape := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	property := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C")
	var b strings.Builder
	for _, m := range r.Mutants {
		level := "notice"
		if m.Verdict == "Survived" || m.Verdict == "Inconclusive" {
			level = "warning"
		}
		fmt.Fprintf(&b, "::%s file=%s,line=%d,col=%d::%s\n", level, property.Replace(prefix+m.File), m.Key.Start.Line, column(m.File, m.Key.Start).Column, escape.Replace(m.Verdict+" "+m.ID+" "+m.Reason))
	}
	return []byte(b.String()), nil
}

var page = template.Must(template.New("mutation report").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Mutation report</title><style>
html{font:112.5%/1.6 system-ui,sans-serif;color:#000;background:#fff}
body{max-width:72ch;margin:0 auto;padding:1rem;overflow-wrap:anywhere}
article{border-top:1px solid;padding-block:1rem}h1,h2{line-height:1.25}
pre{white-space:pre-wrap;overflow-wrap:anywhere;font-size:1em}code{font-size:1em}
</style></head><body><main><h1>Mutation report</h1><p>Mutation score {{.Score}}.</p>
{{range .Mutants}}<article><h2>{{.Verdict}} <code>{{.ID}}</code></h2>
<p>{{.File}}:{{.Key.Start.Line}}:{{.Key.Start.Column}}</p><p>{{.Reason}}</p>
<pre><code>{{.Diff}}</code></pre>{{if .Tests}}<h3>Reaching tests</h3><pre>{{range .Tests}}{{.}}
{{end}}</pre>{{end}}<h3>Reproduce</h3><pre><code>{{.Command}}</code></pre></article>
{{else}}<p>No mutants matched the selection.</p>{{end}}</main></body></html>
`))
