package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/P4suta/mjul/internal/campaign"
	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/verdict"
)

var distributionVersion string

func moduleVersion(info *debug.BuildInfo, ok bool) string {
	if ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func Execute(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) int {
	log := stdout
	if os.Getenv("MJUL_GITHUB_ACTION") == "1" {
		log = stderr
	}
	code, err := execute(ctx, dir, args, log, stdout)
	if err != nil {
		if _, writeErr := fmt.Fprintln(stderr, err); writeErr != nil {
			return outcome.ToolFailure.ExitStatus()
		}
		if ctx.Err() != nil {
			return outcome.Incomplete.ExitStatus()
		}
		var f *campaign.Failure
		if errors.As(err, &f) {
			return f.Outcome.ExitStatus()
		}
	}
	return code.ExitStatus()
}

func execute(ctx context.Context, dir string, args []string, stdout, annotations io.Writer) (outcome.Outcome, error) {
	const usage = "usage: mjul <run|list|show|explain|report|merge|operators|version> [options]"
	if len(args) == 0 {
		return outcome.UsageError, errors.New(usage)
	}
	success := func(err error) (outcome.Outcome, error) {
		if err != nil {
			return outcome.ToolFailure, err
		}
		return outcome.Passed, nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		_, err := fmt.Fprintln(stdout, usage)
		return success(err)
	case "operators":
		if len(args) != 1 {
			return outcome.UsageError, errors.New("usage: mjul operators")
		}
		for _, op := range catalog.Operators() {
			if _, err := fmt.Fprintf(stdout, "%s\t%s\t%s\n", op, op.Profile(), op.Description()); err != nil {
				return outcome.ToolFailure, err
			}
		}
		return outcome.Passed, nil
	case "version", "--version":
		if len(args) != 1 {
			return outcome.UsageError, errors.New("usage: mjul version")
		}
		version := distributionVersion
		if version == "" {
			version = moduleVersion(debug.ReadBuildInfo())
		}
		_, err := fmt.Fprintln(stdout, "mjul", version)
		return success(err)
	case "show", "explain", "report", "merge":
		return savedCommand(dir, args, stdout)
	case "list", "run":
		opts, output, err := options(ctx, dir, args[1:])
		if err != nil {
			return outcome.UsageError, err
		}
		list := args[0] == "list"
		if !list {
			if err := output.loadComparison(dir); err != nil {
				return outcome.ToolFailure, err
			}
			if _, err := reportDirectory(dir); err != nil {
				return outcome.ToolFailure, err
			}
			output.annotations = annotations
			opts.Publish = func(r report.Report) error {
				if err := printSummary(stdout, r); err != nil {
					return err
				}
				return writeReports(dir, output, r, stdout)
			}
		}
		r, err := campaign.Measure(ctx, opts, list)
		if err != nil {
			return outcome.ToolFailure, err
		}
		if list {
			for _, m := range r.Mutants {
				if _, err := fmt.Fprintf(stdout, "%s %s:%d:%d %s/%s %s\n", m.ID, m.File, m.Key.Start.Line, m.Key.Start.Column, m.Key.Operator, m.Key.Variant, strings.TrimSpace(m.Verdict+" "+m.Reason)); err != nil {
					return outcome.ToolFailure, err
				}
			}
			for _, s := range r.Skips {
				if _, err := fmt.Fprintf(stdout, "Skipped %s:%d %s\n", s.File, s.Line, s.Reason); err != nil {
					return outcome.ToolFailure, err
				}
			}
			return outcome.Passed, nil
		}
		for _, o := range outcome.All() {
			if o.String() == r.Outcome {
				return o, nil
			}
		}
		return outcome.ToolFailure, fmt.Errorf("unknown outcome %q", r.Outcome)
	default:
		return outcome.UsageError, fmt.Errorf("unknown command %q", args[0])
	}
}

func printSummary(w io.Writer, r report.Report) error {
	for _, m := range r.Mutants {
		if m.Verdict == verdict.Survived.String() {
			if _, err := io.WriteString(w, m.Detail()); err != nil {
				return err
			}
		}
	}
	t, err := r.Tally()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Mutation score %s, covered score %s (%d mutants)\n", t.MutationScore(), t.CoveredScore(), t.Total())
	return err
}
