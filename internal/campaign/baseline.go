package campaign

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/P4suta/mjul/internal/adapter/process"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/outcome"
)

type testTarget struct {
	binary   *binary
	test     string
	duration time.Duration
}

func (t testTarget) name() string {
	if t.test == "" {
		return t.binary.pkg + " (package)"
	}
	return t.binary.pkg + "." + t.test
}

type trace struct {
	process.Result
	ids   map[string]bool
	tests []string
}

func (c *campaign) invoke(ctx context.Context, t testTarget, id string, limit time.Duration) (trace, error) {
	b := t.binary
	b.slot.Lock()
	defer b.slot.Unlock()
	if err := ctx.Err(); err != nil {
		return trace{}, err
	}
	if err := b.slot.worker.Restore(); err != nil {
		return trace{}, err
	}
	dir, err := os.MkdirTemp(c.scratch, "trace-")
	if err != nil {
		return trace{}, err
	}
	args := []string{"-p", b.pkg, b.file}
	args = append(args, c.options.TestArgs...)
	args = append(args, "-test.v=test2json", "-test.timeout=0")
	if t.test != "" {
		args = append(args, "-test.run=^"+regexp.QuoteMeta(t.test)+"$")
	}
	if id != "" {
		args = append(args, "-test.failfast")
	}
	env := environment(b.slot.workFile)
	env = append(env, "PWD="+b.dir, "MJUL_TRACE="+dir, "MJUL_ACTIVE="+id)
	var tests []string
	parse := func(output io.Reader) error {
		var err error
		tests, err = testEvents(output, t)
		return err
	}
	run, err := process.Run(ctx, process.Request{Program: c.converter, Dir: b.dir, Args: args, Env: env, Limit: limit, MemoryBytes: c.options.Memory, ParseOutput: parse})
	if err != nil {
		return trace{}, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return trace{}, err
	}
	tr := trace{Result: run, ids: map[string]bool{}, tests: tests}
	for _, entry := range entries {
		name := entry.Name()
		if _, err := identity.Parse(name); err != nil || !entry.Type().IsRegular() || (id != "" && id != name) {
			return trace{}, fmt.Errorf("unexpected activation record %q for mutant %q", name, id)
		}
		tr.ids[name] = true
	}
	if err := os.RemoveAll(dir); err != nil {
		return trace{}, err
	}
	return tr, nil
}

func testEvents(output io.Reader, t testTarget) ([]string, error) {
	dec := json.NewDecoder(output)
	seen := map[string]bool{}
	var tests []string
	complete := false
	for {
		var event struct{ Action, Test, Package string }
		err := dec.Decode(&event)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode test2json output: %w", err)
		}
		if event.Package != t.binary.pkg {
			return nil, fmt.Errorf("unexpected package %q in test2json output", event.Package)
		}
		if event.Test == "" && event.Action == "pass" {
			complete = true
		}
		if event.Action == "run" && event.Test != "" && !strings.Contains(event.Test, "/") && !seen[event.Test] {
			seen[event.Test] = true
			tests = append(tests, event.Test)
		}
	}
	if !complete {
		return nil, fmt.Errorf("test2json has no package pass event for %s", t.binary.pkg)
	}
	if t.test != "" && !seen[t.test] {
		return nil, fmt.Errorf("the test binary did not run %s", t.name())
	}
	return tests, nil
}

func (c *campaign) passing(ctx context.Context, t testTarget) (trace, error) {
	tr, err := c.invoke(ctx, t, "", c.options.Limit)
	if err != nil {
		return tr, err
	}
	if tr.Timeout || tr.Memory || tr.Code != 0 {
		return tr, fail(outcome.BaselineFailed, fmt.Errorf("baseline %s exited %d (timeout %t, memory limit %t):\n%s", t.name(), tr.Code, tr.Timeout, tr.Memory, tr.Output))
	}
	return tr, nil
}

func runFilter(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "-test.run" || name == "--test.run"
}

func (c *campaign) baseline(ctx context.Context) (map[string][]testTarget, error) {
	reached := map[string][]testTarget{}
	for _, b := range c.binaries {
		whole := testTarget{binary: b}
		first, err := c.passing(ctx, whole)
		if err != nil {
			return nil, err
		}
		second, err := c.passing(ctx, whole)
		if err != nil {
			return nil, err
		}
		whole.duration = max(first.Duration, second.Duration)
		for id := range second.ids {
			first.ids[id] = true
		}
		local := map[string]bool{}
		names := slices.Concat(first.tests, second.tests)
		slices.Sort(names)
		names = slices.Compact(names)
		if !c.options.PackageTests && !slices.ContainsFunc(c.options.TestArgs, runFilter) {
			for _, name := range names {
				single := testTarget{binary: b, test: name}
				run, err := c.passing(ctx, single)
				if err != nil {
					return nil, err
				}
				single.duration = run.Duration
				for id := range run.ids {
					reached[id] = append(reached[id], single)
					local[id] = true
				}
			}
		}
		for id := range first.ids {
			if !local[id] || len(names) > 1 {
				reached[id] = append(reached[id], whole)
			}
		}
	}
	for _, tests := range reached {
		slices.SortFunc(tests, func(a, b testTarget) int {
			if (a.test == "") != (b.test == "") {
				if a.test == "" {
					return 1
				}
				return -1
			}
			return cmp.Or(cmp.Compare(a.duration, b.duration), strings.Compare(a.name(), b.name()))
		})
	}
	return reached, nil
}
