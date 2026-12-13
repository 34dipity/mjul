package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/P4suta/mjul/internal/adapter/storage"
	"github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/report"
)

const nativeFile = "mjul-report/report.json"

func absolute(dir, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(dir, filepath.FromSlash(name))
}

func sameReportPath(file, reserved string) (bool, error) {
	if file == reserved {
		return true, nil
	}
	name, want := filepath.Base(file), filepath.Base(reserved)
	if !strings.EqualFold(name, want) {
		return false, nil
	}
	parent, err := os.Stat(filepath.Dir(file))
	if err != nil {
		return false, err
	}
	target, err := os.Stat(filepath.Dir(reserved))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !os.SameFile(parent, target) {
		return false, err
	}
	if name == want {
		return true, nil
	}
	return sameEntryIgnoringCase(file, reserved)
}

func sameEntryIgnoringCase(file, native string) (bool, error) {
	for _, path := range []string{file, native} {
		if exists, err := regularReportFile(path); err != nil {
			return false, err
		} else if !exists {
			return probeReportAlias(file, native)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(native))
	if err != nil {
		return false, err
	}
	matches := 0
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), filepath.Base(native)) {
			matches++
		}
	}
	if matches == 0 {
		return probeReportAlias(file, native)
	}
	return matches == 1, nil
}

func probeReportAlias(file, native string) (same bool, err error) {
	name := filepath.Base(file)
	probe, err := os.MkdirTemp(filepath.Dir(native), ".mjul-*-"+name)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, os.Remove(probe)) }()
	alias, err := os.Lstat(strings.TrimSuffix(probe, name) + filepath.Base(native))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(probe)
	return os.SameFile(info, alias), err
}

func readReport(dir, path string) (report.Report, error) {
	var r report.Report
	data, err := os.ReadFile(absolute(dir, path))
	if err != nil {
		return r, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return r, err
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return r, errors.New("unexpected data after native report")
	}
	return r, r.Validate()
}

func savedCommand(dir string, args []string, out io.Writer) (outcome.Outcome, error) {
	command := args[0]
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	path, output := "", ""
	var opts outputOptions
	if command != "merge" {
		f.StringVar(&path, "input", nativeFile, "native report")
	}
	if command == "merge" {
		f.StringVar(&output, "output", nativeFile, "merged report")
	}
	if command == "report" {
		opts.Formats = []string{"native", "stryker"}
		listFlag(f, "format", &opts.Formats, "requested formats")
		f.StringVar(&opts.Compare, "compare", "", "previous native report")
	}
	if err := f.Parse(args[1:]); err != nil {
		return outcome.UsageError, err
	}
	if err := opts.validate(); err != nil {
		return outcome.UsageError, err
	}
	if command == "merge" {
		var reports []report.Report
		for _, p := range f.Args() {
			r, err := readReport(dir, p)
			if err != nil {
				return outcome.ToolFailure, err
			}
			reports = append(reports, r)
		}
		merged, err := report.Merge(reports)
		if err != nil {
			return outcome.UsageError, err
		}
		data, err := report.Render(merged, "native")
		if err != nil {
			return outcome.ToolFailure, err
		}
		file := absolute(dir, output)
		managed, err := nativeDestination(dir, file)
		if err != nil {
			return outcome.ToolFailure, err
		}
		if managed {
			err = publishReports(dir, map[string][]byte{formatFiles["native"]: data}, false)
		} else {
			err = storage.Write(file, data, 0o644)
		}
		if err != nil {
			return outcome.ToolFailure, err
		}
		if _, err := fmt.Fprintf(out, "Merged %d mutants into %s\n", len(merged.Mutants), output); err != nil {
			return outcome.ToolFailure, err
		}
		return outcome.Passed, nil
	}
	if command == "report" {
		if f.NArg() != 0 {
			return outcome.UsageError, errors.New("report takes options only")
		}
		err := withReportLock(dir, func(locked string) error {
			r, err := readReport(dir, path)
			if err != nil {
				return err
			}
			if err := opts.loadComparison(dir); err != nil {
				return err
			}
			opts.extend = true
			if err := writeLockedReports(dir, locked, opts, r, out); err != nil {
				return err
			}
			return printSummary(out, r)
		})
		if err != nil {
			return outcome.ToolFailure, err
		}
		return outcome.Passed, nil
	}
	if f.NArg() != 1 {
		return outcome.UsageError, fmt.Errorf("usage: mjul %s <mutant-id>", command)
	}
	r, err := readReport(dir, path)
	if err != nil {
		return outcome.ToolFailure, err
	}
	for _, m := range r.Mutants {
		if m.ID != f.Arg(0) {
			continue
		}
		detail := m.Diff
		if command == "explain" {
			detail = m.Detail() + m.Reason + "\n"
		}
		if _, err := io.WriteString(out, detail); err != nil {
			return outcome.ToolFailure, err
		}
		return outcome.Passed, nil
	}
	return outcome.UsageError, fmt.Errorf("report contains no mutant %q", f.Arg(0))
}

func reportDirectory(dir string) (string, error) {
	path := filepath.Join(dir, "mjul-report")
	if err := os.Mkdir(path, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("report path is not a directory: %s", path)
	}
	ignore := filepath.Join(path, reportIgnore)
	if exists, err := regularReportFile(ignore); err != nil {
		return "", err
	} else if !exists {
		if err := storage.Write(ignore, []byte("*\n"), 0o644); err != nil {
			return "", err
		}
	}
	return path, nil
}

var formatFiles = map[string]string{"native": "report.json", "stryker": "stryker.json", "html": "index.html", "markdown": "summary.md", "sarif": "report.sarif"}

func (o outputOptions) validate() error {
	for _, format := range o.Formats {
		if _, ok := formatFiles[format]; !ok && format != "github" {
			return fmt.Errorf("unknown report format %q", format)
		}
	}
	return nil
}

func (o *outputOptions) loadComparison(dir string) error {
	if o.Compare == "" {
		return nil
	}
	r, err := readReport(dir, o.Compare)
	if err != nil {
		return err
	}
	o.previous = &r
	return nil
}

func annotationPrefix(dir string) string {
	workspace := os.Getenv("GITHUB_WORKSPACE")
	if workspace == "" {
		return ""
	}
	rel, err := filepath.Rel(workspace, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel) + "/"
}

func writeReports(dir string, opts outputOptions, r report.Report, out io.Writer) error {
	return withReportLock(dir, func(locked string) error {
		return writeLockedReports(dir, locked, opts, r, out)
	})
}

func writeLockedReports(dir, locked string, opts outputOptions, r report.Report, out io.Writer) error {
	if opts.previous != nil {
		if err := compare(out, *opts.previous, r); err != nil {
			return err
		}
	}
	formats := slices.Clone(opts.Formats)
	if !slices.Contains(formats, "native") {
		formats = append(formats, "native")
	}
	files := map[string][]byte{}
	var annotations []byte
	for _, format := range formats {
		if format == "github" {
			data, err := r.GitHubAnnotations(annotationPrefix(dir))
			if err != nil {
				return err
			}
			annotations = data
			continue
		}
		data, err := report.Render(r, format)
		if err != nil {
			return err
		}
		files[formatFiles[format]] = data
	}
	if err := replaceReports(locked, files, opts.extend, os.Rename); err != nil {
		return err
	}
	if annotations != nil {
		if opts.annotations != nil {
			out = opts.annotations
		}
		if _, err := out.Write(annotations); err != nil {
			return err
		}
		if summary := os.Getenv("GITHUB_STEP_SUMMARY"); summary != "" {
			md, err := r.JobSummary()
			if err != nil {
				return err
			}
			f, err := os.OpenFile(summary, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
			if err != nil {
				return err
			}
			_, err = f.Write(md)
			return errors.Join(err, f.Close())
		}
	}
	return nil
}

func compare(out io.Writer, before, after report.Report) error {
	old := map[string]string{}
	for _, m := range before.Mutants {
		old[m.ID] = m.Verdict
	}
	added, changed, same := 0, 0, 0
	var rows strings.Builder
	for _, m := range after.Mutants {
		v, ok := old[m.ID]
		switch {
		case !ok:
			added++
			fmt.Fprintf(&rows, "Added %s %s\n", m.ID, m.Verdict)
		case v != m.Verdict:
			changed++
			fmt.Fprintf(&rows, "Changed %s %s to %s\n", m.ID, v, m.Verdict)
		default:
			same++
		}
		delete(old, m.ID)
	}
	for _, id := range slices.Sorted(maps.Keys(old)) {
		fmt.Fprintf(&rows, "Removed %s %s\n", id, old[id])
	}
	a, err := before.Tally()
	if err != nil {
		return err
	}
	b, err := after.Tally()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Mutation score %s to %s, %d added, %d changed, %d removed, %d unchanged\n%s", a.MutationScore(), b.MutationScore(), added, changed, len(old), same, rows.String())
	return err
}

func nativeDestination(dir, file string) (bool, error) {
	base := filepath.Base(file)
	if runtime.GOOS == "windows" && strings.TrimRight(base, " .") != base {
		return false, fmt.Errorf("ambiguous merge output: %s", file)
	}
	path := filepath.Dir(absolute(dir, nativeFile))
	names := append(slices.Sorted(maps.Values(formatFiles)), projectionList, reportLock, reportIgnore)
	for _, name := range names {
		same, err := sameReportPath(file, filepath.Join(path, name))
		if err != nil {
			return false, err
		}
		if same {
			if name == formatFiles["native"] {
				return true, nil
			}
			return false, fmt.Errorf("reserved report path: %s", file)
		}
	}
	return false, nil
}
