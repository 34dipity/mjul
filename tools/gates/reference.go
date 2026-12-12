package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/P4suta/mjul/internal/core/catalog"
	coreoutcome "github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/verdict"
)

const referenceDir = "docs/reference"

type referencePage struct {
	path    string
	content []byte
}

type pageWriter struct {
	b bytes.Buffer
}

func (w *pageWriter) line(format string, args ...any) {
	fmt.Fprintf(&w.b, format+"\n", args...)
}

func (w *pageWriter) table(header ...string) {
	w.line("| %s |", strings.Join(header, " | "))
	w.line("|%s", strings.Repeat(" --- |", len(header)))
}

func (w *pageWriter) row(cells ...string) {
	w.line("| %s |", strings.Join(cells, " | "))
}

func cell(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

func code(s string) string {
	return "`" + cell(s) + "`"
}

func header(w *pageWriter, title, source string) {
	w.line("# %s", title)
	w.line("")
	w.line("`mise run generate` writes this page from `%s`, so a change belongs there.", source)
	w.line("")
}

func operatorPage() referencePage {
	var w pageWriter
	header(&w, "Operators", "internal/core/catalog")
	var profiles []string
	for _, p := range catalog.Profiles() {
		profiles = append(profiles, code(p.String()))
	}
	w.line("Each profile includes the operators of the profiles before it, in the order %s.", strings.Join(profiles, ", "))
	w.line("")
	w.table("Operator", "Profile", "Description")
	for _, o := range catalog.Operators() {
		w.row(code(o.String()), code(o.Profile().String()), cell(o.Description()))
	}
	for _, o := range catalog.Operators() {
		w.line("")
		w.line("## %s", code(o.String()))
		w.line("")
		w.table("Variant", "Before", "After")
		for _, v := range o.Variants() {
			after := "deleted"
			if v.After != "" {
				after = code(v.After)
			}
			w.row(code(v.Name), code(v.Before), after)
		}
	}
	return referencePage{path: referenceDir + "/operators.md", content: w.b.Bytes()}
}

func verdictPage() referencePage {
	var w pageWriter
	header(&w, "Verdicts", "internal/core/verdict")
	w.table("Verdict", "Meaning", "Stryker status", "Bucket")
	for _, v := range verdict.All() {
		w.row(code(v.String()), cell(v.Description()), code(v.StrykerStatus()), v.Bucket().String())
	}
	return referencePage{path: referenceDir + "/verdicts.md", content: w.b.Bytes()}
}

func exitStatusPage() referencePage {
	var w pageWriter
	header(&w, "Exit statuses", "internal/core/outcome")
	w.table("Status", "Outcome", "Meaning")
	for _, o := range coreoutcome.All() {
		w.row(fmt.Sprint(o.ExitStatus()), o.String(), cell(o.Description()))
	}
	return referencePage{path: referenceDir + "/exit-statuses.md", content: w.b.Bytes()}
}

func referencePages() []referencePage {
	return []referencePage{operatorPage(), verdictPage(), exitStatusPage()}
}

func committedPages(root string) (map[string][]byte, error) {
	dir := filepath.Join(root, filepath.FromSlash(referenceDir))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string][]byte{}, nil
	}
	if err != nil {
		return nil, err
	}
	pages := map[string][]byte{}
	for _, e := range entries {
		content, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		pages[path.Join(referenceDir, e.Name())] = content
	}
	return pages, nil
}

func checkReference(env environment, _ []string) outcome {
	committed, err := committedPages(env.root)
	if err != nil {
		return outcome{failure: err}
	}
	var o outcome
	for _, p := range referencePages() {
		content, ok := committed[p.path]
		delete(committed, p.path)
		switch {
		case !ok:
			o.findings = append(o.findings, finding{rule: "missing", path: p.path, message: "the page is missing; run mise run generate"})
		case !bytes.Equal(content, p.content):
			o.findings = append(o.findings, finding{rule: "stale", path: p.path, message: "the page differs from the code; run mise run generate"})
		}
	}
	for p := range committed {
		o.findings = append(o.findings, finding{rule: "unowned", path: p, message: "no generator writes this page; generate it or move it out of " + referenceDir})
	}
	return o
}

func runGenerate(env environment, c console) int {
	dir := filepath.Join(env.root, filepath.FromSlash(referenceDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.err.printf("%v\n", err)
		return statusFailure
	}
	for _, p := range referencePages() {
		if err := os.WriteFile(filepath.Join(env.root, filepath.FromSlash(p.path)), p.content, 0o644); err != nil {
			c.err.printf("%v\n", err)
			return statusFailure
		}
		c.out.printf("wrote %s\n", p.path)
	}
	return statusClean
}
