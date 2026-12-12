package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/P4suta/mjul/internal/campaign"
	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/filter"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/shard"
	"github.com/P4suta/mjul/internal/core/suppress"
	"github.com/P4suta/mjul/internal/core/verdict"
)

type settings struct {
	Profile          string             `toml:"profile"`
	Operators        []string           `toml:"operators"`
	ExcludeOperators []string           `toml:"exclude-operators"`
	Include          []string           `toml:"include"`
	Exclude          []string           `toml:"exclude"`
	Mutants          []string           `toml:"mutants"`
	Tags             []string           `toml:"tags"`
	Threshold        any                `toml:"min-score"`
	Workers          int                `toml:"workers"`
	Timeout          string             `toml:"timeout"`
	Memory           string             `toml:"memory"`
	Shard            string             `toml:"shard"`
	Since            string             `toml:"since"`
	CopyRoot         string             `toml:"copy-root"`
	Selection        string             `toml:"test-selection"`
	NoCache          bool               `toml:"no-cache"`
	Resume           bool               `toml:"resume"`
	Suppress         []suppress.Setting `toml:"suppress"`
	Formats          []string           `toml:"formats"`
	Compare          string             `toml:"compare"`
}

type outputOptions struct {
	Formats     []string
	Compare     string
	previous    *report.Report
	extend      bool
	annotations io.Writer
}

func listFlag(f *flag.FlagSet, name string, values *[]string, usage string) {
	set := false
	f.Func(name, usage, func(v string) error {
		if !set {
			*values = nil
			set = true
		}
		for item := range strings.SplitSeq(v, ",") {
			if item == "" {
				return fmt.Errorf("empty value for --%s", name)
			}
			*values = append(*values, item)
		}
		return nil
	})
}

func memoryBytes(v string) (uint64, error) {
	for _, u := range []struct {
		name string
		size uint64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}, {"B", 1}, {"", 1}} {
		if n, ok := strings.CutSuffix(v, u.name); ok {
			value, err := strconv.ParseUint(n, 10, 64)
			if err != nil || value == 0 || value > ^uint64(0)/u.size {
				return 0, fmt.Errorf("invalid memory limit %q", v)
			}
			return value * u.size, nil
		}
	}
	return 0, fmt.Errorf("invalid memory limit %q", v)
}

func options(ctx context.Context, dir string, args []string) (o campaign.Options, output outputOptions, err error) {
	cfg := settings{Profile: "default", Workers: min(runtime.GOMAXPROCS(0), 4), Threshold: "0", Timeout: "30s", Memory: "1GiB", Shard: "1/1", Selection: "test", Formats: []string{"native", "stryker"}}
	file, err := os.ReadFile(filepath.Join(dir, "mjul.toml"))
	if err == nil {
		if err := toml.NewDecoder(bytes.NewReader(file)).DisallowUnknownFields().Decode(&cfg); err != nil {
			return o, output, fmt.Errorf("mjul.toml: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return o, output, err
	}
	f := flag.NewFlagSet("run", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&cfg.Profile, "profile", cfg.Profile, "operator profile")
	f.StringVar(&cfg.Shard, "shard", cfg.Shard, "part i/n")
	f.StringVar(&cfg.Since, "since", cfg.Since, "select lines changed since a revision")
	f.StringVar(&cfg.CopyRoot, "copy-root", cfg.CopyRoot, "directory containing additional test inputs")
	f.StringVar(&cfg.Selection, "test-selection", cfg.Selection, "test or package")
	threshold := fmt.Sprint(cfg.Threshold)
	f.StringVar(&threshold, "min-score", threshold, "minimum mutation score")
	f.IntVar(&cfg.Workers, "workers", cfg.Workers, "maximum concurrent test processes")
	f.StringVar(&cfg.Timeout, "timeout", cfg.Timeout, "maximum time for the first run")
	f.StringVar(&cfg.Memory, "memory", cfg.Memory, "memory limit per test process tree")
	f.BoolVar(&cfg.NoCache, "no-cache", cfg.NoCache, "ignore saved verdicts")
	f.BoolVar(&cfg.Resume, "resume", cfg.Resume, "resume a matching interrupted run")
	f.StringVar(&cfg.Compare, "compare", cfg.Compare, "previous native report")
	listFlag(f, "operator", &cfg.Operators, "additional operators")
	listFlag(f, "exclude-operator", &cfg.ExcludeOperators, "excluded operators")
	listFlag(f, "include", &cfg.Include, "included file patterns")
	listFlag(f, "exclude", &cfg.Exclude, "excluded file patterns")
	listFlag(f, "mutant", &cfg.Mutants, "mutant identifiers")
	listFlag(f, "tags", &cfg.Tags, "Go build tags")
	listFlag(f, "format", &cfg.Formats, "report formats")
	if split := slices.Index(args, "--"); split >= 0 {
		o.TestArgs = slices.Clone(args[split+1:])
		args = args[:split]
	}
	var flags []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			o.Patterns = append(o.Patterns, arg)
			continue
		}
		name, _, withValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		option := f.Lookup(name)
		if option == nil {
			return o, output, fmt.Errorf("unknown option %q", arg)
		}
		flags = append(flags, arg)
		if b, ok := option.Value.(interface{ IsBoolFlag() bool }); !withValue && (!ok || !b.IsBoolFlag()) {
			if i+1 == len(args) {
				return o, output, fmt.Errorf("missing value for %s", arg)
			}
			i++
			flags = append(flags, args[i])
		}
	}
	if err = f.Parse(flags); err != nil {
		return o, output, err
	}
	o.Root, o.Workers, o.CopyRoot, o.Tags = dir, cfg.Workers, cfg.CopyRoot, cfg.Tags
	o.NoCache, o.Resume = cfg.NoCache, cfg.Resume
	o.Cache, err = os.UserCacheDir()
	if err != nil {
		return o, output, err
	}
	if o.Workers < 1 {
		return o, output, errors.New("workers must be positive")
	}
	if cfg.Selection != "test" && cfg.Selection != "package" {
		return o, output, fmt.Errorf("unknown test selection %q", cfg.Selection)
	}
	o.PackageTests = cfg.Selection == "package"
	o.Limit, err = time.ParseDuration(cfg.Timeout)
	if err != nil || o.Limit <= 0 || o.Limit > time.Duration(1<<62-1) {
		return o, output, fmt.Errorf("invalid time limit %q", cfg.Timeout)
	}
	if o.Memory, err = memoryBytes(cfg.Memory); err != nil {
		return o, output, err
	}
	if o.Threshold, err = verdict.ParseThreshold(threshold); err != nil {
		return o, output, err
	}
	if o.Shard, err = shard.Parse(cfg.Shard); err != nil {
		return o, output, err
	}
	if o.Files, err = filter.NewFiles(cfg.Include, cfg.Exclude); err != nil {
		return o, output, err
	}
	if o.IDs, err = filter.ParseIDs(cfg.Mutants); err != nil {
		return o, output, err
	}
	profile, err := catalog.ParseProfile(cfg.Profile)
	if err != nil {
		return o, output, err
	}
	add, err := operators(cfg.Operators)
	if err != nil {
		return o, output, err
	}
	remove, err := operators(cfg.ExcludeOperators)
	if err != nil {
		return o, output, err
	}
	if o.Operators, err = catalog.Select(profile, add, remove); err != nil {
		return o, output, err
	}
	for i, s := range cfg.Suppress {
		r, err := suppress.FromSetting(i+1, s)
		if err != nil {
			return o, output, err
		}
		o.Suppress = append(o.Suppress, r)
	}
	if cfg.Since != "" {
		changed, err := changes(ctx, dir, cfg.Since)
		if err != nil {
			return o, output, err
		}
		o.Changes = &changed
	}
	o.Reproduce = []string{"--profile", cfg.Profile, "--shard", "1/1", "--no-cache", "--resume=false"}
	f.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "include":
			o.Reproduce = append(o.Reproduce, "--include", strings.Join(cfg.Include, ","))
		case "exclude":
			o.Reproduce = append(o.Reproduce, "--exclude", strings.Join(cfg.Exclude, ","))
		case "copy-root", "memory", "test-selection", "timeout", "workers":
			o.Reproduce = append(o.Reproduce, "--"+option.Name, option.Value.String())
		}
	})
	for _, op := range cfg.Operators {
		o.Reproduce = append(o.Reproduce, "--operator", op)
	}
	for _, op := range cfg.ExcludeOperators {
		o.Reproduce = append(o.Reproduce, "--exclude-operator", op)
	}
	if len(cfg.Tags) > 0 {
		o.Reproduce = append(o.Reproduce, "--tags", strings.Join(cfg.Tags, ","))
	}
	o.Reproduce = append(o.Reproduce, o.Patterns...)
	if len(o.TestArgs) > 0 {
		o.Reproduce = append(append(o.Reproduce, "--"), o.TestArgs...)
	}
	output = outputOptions{Formats: cfg.Formats, Compare: cfg.Compare}
	return o, output, output.validate()
}

func operators(names []string) ([]catalog.Operator, error) {
	var ops []catalog.Operator
	for _, name := range names {
		o, err := catalog.ParseOperator(name)
		if err != nil {
			return nil, err
		}
		ops = append(ops, o)
	}
	return ops, nil
}

func changes(ctx context.Context, dir, rev string) (filter.Changes, error) {
	git := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		var e *exec.ExitError
		if errors.As(err, &e) {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, e.Stderr)
		}
		return out, err
	}
	hash, err := git("rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return filter.Changes{}, err
	}
	diff, err := git("-c", "core.quotePath=false", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", "--relative", "--unified=0", strings.TrimSpace(string(hash)), "--", ".")
	if err != nil {
		return filter.Changes{}, err
	}
	c, err := filter.ParseDiff(diff)
	if err != nil {
		return c, err
	}
	untracked, err := git("ls-files", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		return c, err
	}
	for _, file := range bytes.Split(untracked, []byte{0}) {
		if len(file) > 0 {
			c = c.WithWholeFile(string(file))
		}
	}
	return c, nil
}
