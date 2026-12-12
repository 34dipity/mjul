package campaign

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/P4suta/mjul/internal/adapter/gotool"
	"github.com/P4suta/mjul/internal/adapter/stage"
	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/filter"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/shard"
	"github.com/P4suta/mjul/internal/core/suppress"
	"github.com/P4suta/mjul/internal/core/verdict"
	"github.com/P4suta/mjul/internal/instrument"
)

type Options struct {
	Root, Cache, CopyRoot               string
	Patterns, Tags, TestArgs, Reproduce []string
	Operators                           catalog.Selection
	Files                               filter.Files
	IDs                                 filter.IDs
	Changes                             *filter.Changes
	Suppress                            []suppress.Rule
	Threshold                           verdict.Threshold
	Shard                               shard.Shard
	Workers                             int
	Limit                               time.Duration
	Memory                              uint64
	NoCache, Resume, PackageTests       bool
	Publish                             func(report.Report) error
}

type Failure struct {
	Outcome outcome.Outcome
	Err     error
}

func (e *Failure) Error() string { return e.Err.Error() }
func (e *Failure) Unwrap() error { return e.Err }

func fail(kind outcome.Outcome, err error) error {
	return &Failure{Outcome: kind, Err: err}
}

type unit struct {
	loaded     gotool.Loaded
	discovery  instrument.Discovery
	candidates []instrument.Candidate
	embedding  instrument.Embedding
}

type campaign struct {
	options            Options
	stage              *stage.Stage
	scratch, converter string
	units              []unit
	results            map[string]*report.Mutant
	result             report.Report
	binaries           []*binary
}

func Measure(ctx context.Context, opts Options, list bool) (result report.Report, err error) {
	s, err := stage.Open(opts.Root, os.Getenv("GOWORK"), opts.CopyRoot, opts.Cache)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	scratch, err := os.MkdirTemp(s.WorkDir, "campaign-")
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	c := campaign{stage: s, options: opts, scratch: scratch, results: map[string]*report.Mutant{},
		result: report.Report{SchemaVersion: 1, Shard: opts.Shard.String(), Files: map[string]string{}, Mutants: []report.Mutant{}, Selection: []string{}, Skips: []report.Skip{}, Threshold: opts.Threshold.String()}}
	if err := c.discover(ctx); err != nil {
		return result, err
	}
	slices.Sort(c.result.Selection)
	c.result.Inputs = c.inputs()
	if !list {
		if err := c.build(ctx); err != nil {
			return result, err
		}
		reached, err := c.baseline(ctx)
		if err != nil {
			return result, err
		}
		if err := c.execute(ctx, reached); err != nil && ctx.Err() == nil {
			return result, err
		}
	}
	for _, id := range c.result.Selection {
		m := c.results[id]
		parsed, err := identity.Parse(id)
		if err != nil {
			return result, err
		}
		if m == nil || !opts.Shard.Holds(parsed) {
			continue
		}
		if !list && m.Verdict == "" {
			m.Verdict, m.Reason = verdict.Inconclusive.String(), "the run was interrupted before classification"
		}
		c.result.Mutants = append(c.result.Mutants, *m)
	}
	if !list {
		c.result.Interrupted = ctx.Err() != nil
		if err := c.result.Conclude(); err != nil {
			return result, err
		}
		if opts.Publish != nil {
			if err := opts.Publish(c.result); err != nil {
				return result, err
			}
		}
	}
	return c.result, nil
}

func environment(work string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		key, _, _ := strings.Cut(v, "=")
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		return key == "GOWORK" || key == "MJUL_ACTIVE" || key == "MJUL_TRACE" || key == "MJUL_GITHUB_ACTION"
	})
	return append(env, "GOWORK="+work)
}

func (c *campaign) discover(ctx context.Context) error {
	patterns := slices.Clone(c.options.Patterns)
	if len(patterns) == 0 {
		patterns = []string{"./..."}
		if c.stage.WorkFile != "off" && filepath.Dir(c.stage.WorkFile) == c.stage.Dir {
			patterns = nil
			for _, module := range c.stage.Modules {
				patterns = append(patterns, filepath.ToSlash(module)+"/...")
			}
			if len(patterns) == 0 {
				return fail(outcome.UsageError, errors.New("workspace has no modules"))
			}
		}
	}
	loaded, err := gotool.Load(ctx, gotool.LoadConfig{Dir: c.stage.Dir, Patterns: patterns, Tags: c.options.Tags, Env: environment(c.stage.WorkFile)})
	if err != nil {
		return fail(outcome.BaselineFailed, err)
	}
	slices.SortFunc(loaded, func(a, b gotool.Loaded) int { return strings.Compare(a.Package.ImportPath, b.Package.ImportPath) })
	all, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		return err
	}
	var keys []identity.Key
	for _, l := range loaded {
		discovery, err := instrument.Discover(l.Package, all)
		if err != nil {
			return err
		}
		c.units = append(c.units, unit{loaded: l, discovery: discovery})
		for _, candidate := range discovery.Candidates {
			keys = append(keys, candidate.Key())
		}
	}
	if _, err := identity.NewSet(keys); err != nil {
		return err
	}
	settings := suppress.Apply(c.options.Suppress, keys)
	if unused := settings.Unused(); len(unused) > 0 {
		return fail(outcome.UsageError, fmt.Errorf("unused suppression %s", unused[0]))
	}
	var ids []identity.ID
	var files []string
	for i := range c.units {
		if err := c.selectUnit(&c.units[i], settings, &files, &ids); err != nil {
			return err
		}
	}
	if missing := c.options.Files.Unmatched(files); len(missing) > 0 {
		return fail(outcome.UsageError, fmt.Errorf("file pattern %q matched no file", missing[0]))
	}
	if missing := c.options.IDs.Unmatched(ids); len(missing) > 0 {
		return fail(outcome.UsageError, fmt.Errorf("unknown mutant %s", missing[0]))
	}
	return nil
}

func (c *campaign) selectUnit(u *unit, settings suppress.Applied, files *[]string, ids *[]identity.ID) error {
	sources := map[string][]byte{}
	paths := map[string]string{}
	for _, f := range u.loaded.Package.Files {
		file, err := filepath.Rel(c.stage.Dir, filepath.Join(u.loaded.ModuleDir, filepath.FromSlash(f.Path)))
		if err != nil {
			return err
		}
		paths[f.Path] = filepath.ToSlash(file)
		sources[f.Path] = f.Source
		*files = append(*files, paths[f.Path])
	}
	var keys []identity.Key
	for _, candidate := range u.discovery.Candidates {
		keys = append(keys, candidate.Key())
	}
	local := suppress.Apply(u.discovery.Rules, keys)
	if unused := local.Unused(); len(unused) > 0 {
		return fail(outcome.UsageError, fmt.Errorf("unused suppression %s", unused[0]))
	}
	for _, candidate := range u.discovery.Candidates {
		k := candidate.Key()
		f, id := k.Fields(), k.ID()
		*ids = append(*ids, id)
		file := paths[f.File]
		op, err := catalog.ParseOperator(f.Operator)
		if err != nil {
			return err
		}
		if !c.options.Operators.Has(op) || !c.options.Files.Admits(file) || !c.options.IDs.Admits(id) {
			continue
		}
		if c.options.Changes != nil && !c.options.Changes.Touches(file, f.Start.Line, f.End.Line) {
			continue
		}
		m, err := report.NewMutant(k, file, sources[f.File], c.options.Reproduce)
		if err != nil {
			return err
		}
		c.result.Files[file] = string(sources[f.File])
		c.results[m.ID] = &m
		rule, ignored := local.Ignored(id)
		if !ignored {
			rule, ignored = settings.Ignored(id)
		}
		if ignored {
			m.Verdict, m.Reason = verdict.Ignored.String(), rule.Reason()
		} else {
			u.candidates = append(u.candidates, candidate)
		}
	}
	embed, err := instrument.Embed(u.loaded.Package, u.candidates)
	if err != nil {
		return err
	}
	u.embedding = embed
	for _, f := range embed.Failures {
		m := c.results[f.Key.ID().String()]
		m.Verdict, m.Reason = verdict.CompileError.String(), strings.Join(f.Errors, "\n")
	}
	for _, s := range slices.Concat(u.discovery.Skips, embed.Skips) {
		c.result.Skips = append(c.result.Skips, report.Skip{File: paths[s.File], Line: s.Start.Line, Operator: s.Operator.String(), Reason: s.Reason.String()})
	}
	active := map[string]bool{}
	for _, k := range embed.Guards {
		active[k.ID().String()] = true
	}
	for _, k := range keys {
		id := k.ID().String()
		if m := c.results[id]; m != nil {
			if m.Verdict != "" || active[id] {
				c.result.Selection = append(c.result.Selection, id)
			} else {
				delete(c.results, id)
			}
		}
	}
	return nil
}
