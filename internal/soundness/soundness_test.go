//go:build soundness

package soundness_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/P4suta/mjul/internal/adapter/gotool"
	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/patch"
	"github.com/P4suta/mjul/internal/instrument"
)

const fixture = "../../fixtures/soundness"

type outcome struct {
	exit       int
	transcript []string
}

func difference(got, want outcome) string {
	var b strings.Builder
	if got.exit != want.exit {
		fmt.Fprintf(&b, "exit %d, want %d\n", got.exit, want.exit)
	}
	for i := range max(len(got.transcript), len(want.transcript)) {
		g, w := line(got.transcript, i), line(want.transcript, i)
		if g != w {
			fmt.Fprintf(&b, "got  %s\nwant %s\n", g, w)
		}
	}
	return b.String()
}

func line(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return "(nothing)"
}

func environment(extra ...string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "MJUL_") || strings.HasPrefix(v, "GOWORK=")
	})
	return append(env, append([]string{"GOWORK=off"}, extra...)...)
}

func copyTree(t *testing.T, from string) string {
	t.Helper()
	to := filepath.Join(t.TempDir(), "tree")
	if err := os.CopyFS(to, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	return to
}

func build(t *testing.T, config gotool.BuildConfig, target gotool.Target) {
	t.Helper()
	config.Env = environment()
	built, err := gotool.BuildTest(t.Context(), config, target)
	if err != nil {
		t.Fatal(err)
	}
	if !built {
		t.Fatalf("%s has no tests", target.ImportPath)
	}
}

func run(t *testing.T, binary, dir string, env ...string) outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-test.count=1")
	cmd.Dir, cmd.Env = dir, environment(env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var exit *exec.ExitError
	o := outcome{}
	switch {
	case errors.As(err, &exit):
		o.exit = exit.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatalf("%s timed out:\n%s", binary, out.String())
	}
	for l := range strings.Lines(out.String()) {
		if strings.HasPrefix(l, "transcript ") {
			o.transcript = append(o.transcript, strings.TrimSuffix(l, "\n"))
		}
	}
	if len(o.transcript) == 0 {
		t.Fatalf("%s printed no transcript:\n%s", binary, out.String())
	}
	return o
}

func describe(k identity.Key) string {
	f := k.Fields()
	return fmt.Sprintf("%s:%d:%d %s/%s %q -> %q", f.File, f.Start.Line, f.Start.Column, f.Operator, f.Variant, f.Original, f.Replacement)
}

func expectedSkips(t *testing.T, tree string) map[string]bool {
	t.Helper()
	want := map[string]bool{}
	for _, s := range []struct {
		file, line string
		reason     instrument.SkipReason
	}{
		{"forms/forms.go", "if err = recover(); err != nil {", instrument.RecoverInFunctionLiteral},
		{"order/order.go", "case c <- g + 1 + bump():", instrument.UnkeepableOrder},
		{"order/order.go", "for i := range [2]int{g + 1, bump()} {", instrument.UnkeepableOrder},
		{"order/order.go", "v, cause := g+1+bump(), recover()", instrument.RecoverInFunctionLiteral},
	} {
		source, err := os.ReadFile(filepath.Join(tree, filepath.FromSlash(s.file)))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(source), "\n")
		at := slices.IndexFunc(lines, func(l string) bool { return strings.TrimSpace(l) == s.line })
		if at < 0 {
			t.Fatalf("%s has no line %q", s.file, s.line)
		}
		want[fmt.Sprintf("%s:%d %s", s.file, at+1, s.reason)] = true
	}
	return want
}

func overlaid(e instrument.Embedding) []string {
	var names []string
	for _, f := range append(slices.Clone(e.Files), e.Runtime) {
		names = append(names, path.Base(f.Path))
	}
	return names
}

func checkOutcomes(t *testing.T, candidates []instrument.Candidate, e instrument.Embedding) {
	t.Helper()
	if len(e.Failures) > 0 {
		t.Fatalf("unexpected embedding failures: %v", e.Failures)
	}
	remaining := map[identity.Fields]bool{}
	for _, candidate := range candidates {
		f := candidate.Key().Fields()
		if remaining[f] {
			t.Fatalf("duplicate candidate: %v", f)
		}
		remaining[f] = true
	}
	for _, guard := range e.Guards {
		if !remaining[guard.Fields()] {
			t.Fatalf("unknown or repeated guard: %s", describe(guard))
		}
		delete(remaining, guard.Fields())
	}
	for _, skip := range e.Skips {
		var matches []identity.Fields
		for f := range remaining {
			if f.File == skip.File && f.Start == skip.Start && f.End == skip.End &&
				f.Operator == skip.Operator.String() && f.Variant == skip.Variant {
				matches = append(matches, f)
			}
		}
		if len(matches) != 1 {
			t.Fatalf("skip %v matches %d remaining candidates", skip, len(matches))
		}
		delete(remaining, matches[0])
	}
	if len(remaining) > 0 {
		t.Fatalf("candidates without a guard or skip: %v", slices.Collect(maps.Keys(remaining)))
	}
}

func TestEveryMutantBehavesLikeItsPatchAndNoMutantLikeTheOriginal(t *testing.T) {
	tree := copyTree(t, fixture)
	work := t.TempDir()
	loaded, err := gotool.Load(t.Context(), gotool.LoadConfig{Dir: tree, Patterns: []string{"./..."}, Env: environment()})
	if err != nil {
		t.Fatal(err)
	}
	selection, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var overlay gotool.Overlay
	skipped := map[string]bool{}
	embeddings := make([]instrument.Embedding, len(loaded))
	for i, l := range loaded {
		d, err := instrument.Discover(l.Package, selection)
		if err != nil {
			t.Fatal(err)
		}
		e, err := instrument.Embed(l.Package, d.Candidates)
		if err != nil {
			t.Fatal(err)
		}
		checkOutcomes(t, d.Candidates, e)
		for _, s := range e.Skips {
			skipped[fmt.Sprintf("%s:%d %s", s.File, s.Start.Line, s.Reason)] = true
		}
		embeddings[i] = e
		overlay.Add(l.ModuleDir, e.Files...)
		overlay.Add(l.ModuleDir, e.Runtime)
	}
	if want := expectedSkips(t, tree); !maps.Equal(skipped, want) {
		t.Errorf("skips %v, want %v", slices.Sorted(maps.Keys(skipped)), slices.Sorted(maps.Keys(want)))
	}
	overlayFile, err := overlay.Write(filepath.Join(work, "overlay"))
	if err != nil {
		t.Fatal(err)
	}
	patched := copyTree(t, tree)
	mutants := 0
	for i, l := range loaded {
		e := embeddings[i]
		if len(e.Guards) == 0 {
			t.Errorf("%s has no mutant", l.Package.ImportPath)
			continue
		}
		rel, err := filepath.Rel(tree, l.Dir)
		if err != nil {
			t.Fatal(err)
		}
		instrumented, plain := filepath.Join(work, "instrumented.test"), filepath.Join(work, "plain.test")
		build(t, gotool.BuildConfig{Dir: tree, Overlay: overlayFile}, gotool.Target{ImportPath: l.Package.ImportPath, Dir: l.Dir, Output: instrumented, Overlaid: overlaid(e)})
		build(t, gotool.BuildConfig{Dir: tree}, gotool.Target{ImportPath: l.Package.ImportPath, Dir: l.Dir, Output: plain})
		baseline := run(t, plain, l.Dir)
		if d := difference(run(t, instrumented, l.Dir), baseline); d != "" {
			t.Errorf("%s without an active mutant differs from the plain build:\n%s", l.Package.ImportPath, d)
		}
		for _, k := range e.Guards {
			mutants++
			trace := t.TempDir()
			active := run(t, instrumented, l.Dir, "MJUL_ACTIVE="+k.ID().String(), "MJUL_TRACE="+trace)
			_, err := os.Stat(filepath.Join(trace, k.ID().String()))
			witnessed := err == nil
			file := filepath.Join(patched, filepath.FromSlash(k.Fields().File))
			original, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			p, err := patch.Apply(original, k)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, p.Result(), 0o644); err != nil {
				t.Fatal(err)
			}
			binary := filepath.Join(work, "patched.test")
			dir := filepath.Join(patched, rel)
			build(t, gotool.BuildConfig{Dir: patched}, gotool.Target{ImportPath: l.Package.ImportPath, Dir: dir, Output: binary})
			reference := run(t, binary, dir)
			if err := os.WriteFile(file, original, 0o644); err != nil {
				t.Fatal(err)
			}
			if d := difference(active, reference); d != "" {
				t.Errorf("%s with its guard on differs from its patch:\n%s", describe(k), d)
			}
			if d := difference(active, baseline); !witnessed && d != "" {
				t.Errorf("%s left no witness but changed the behavior:\n%s", describe(k), d)
			}
		}
	}
	t.Logf("compared %d mutants with their patches", mutants)
}
