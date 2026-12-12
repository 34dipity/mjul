package campaign

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/schedule"
	"github.com/P4suta/mjul/internal/core/verdict"
)

func (c *campaign) execute(ctx context.Context, reached map[string][]testTarget) error {
	s, err := c.openStore()
	if err != nil {
		return err
	}
	var jobs []*report.Mutant
	for _, id := range c.result.Selection {
		key, err := identity.Parse(id)
		if err != nil {
			return err
		}
		m := c.results[id]
		if m.Verdict != "" || !c.options.Shard.Holds(key) {
			continue
		}
		tests := reached[id]
		for _, t := range tests {
			m.Tests = append(m.Tests, t.name())
		}
		if len(tests) == 0 {
			m.Verdict, m.Reason = verdict.NoCoverage.String(), "no baseline test reached the guard"
			continue
		}
		jobs = append(jobs, m)
	}
	group, active := errgroup.WithContext(ctx)
	group.SetLimit(c.options.Workers)
	ledger := schedule.New(len(jobs), c.options.Workers)
	var mu sync.Mutex
	for i, m := range jobs {
		if active.Err() != nil {
			break
		}
		group.Go(func() error {
			mu.Lock()
			started := ledger.Start(i)
			mu.Unlock()
			if !started {
				return fmt.Errorf("mutant %s could not acquire its worker", m.ID)
			}
			tests := reached[m.ID]
			reused, record, err := c.reuse(s, m, tests)
			if err == nil && !reused {
				err = c.measureMutant(active, m, tests)
				if err == nil {
					err = c.save(s, m, record)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				ledger.Interrupt(i)
				return err
			}
			if !ledger.Finish(i) {
				return fmt.Errorf("mutant %s already has a terminal state", m.ID)
			}
			return nil
		})
	}
	err = group.Wait()
	for i, m := range jobs {
		if ledger.State(i) != schedule.Completed {
			ledger.Interrupt(i)
			m.Verdict, m.Reason = verdict.Inconclusive.String(), "the run ended before every reaching test finished"
		}
	}
	return err
}

func (c *campaign) measureMutant(ctx context.Context, m *report.Mutant, tests []testTarget) error {
	for i, t := range tests {
		limit := c.limit(t)
		observe := func(limit time.Duration) (verdict.Observation, error) {
			run, err := c.invoke(ctx, t, m.ID, limit)
			if err != nil {
				return verdict.Observation{}, err
			}
			o := verdict.Observation{Witness: run.ids[m.ID], Timeout: run.Timeout, Memory: run.Memory, Failed: run.Code != 0}
			m.Runs = append(m.Runs, report.Run{Observation: o, Test: t.name(), ExitCode: run.Code, LimitNanos: int64(limit), DurationNanos: int64(run.Duration)})
			return o, nil
		}
		first, err := observe(limit)
		if err != nil {
			return err
		}
		var retry *verdict.Observation
		if first.Timeout {
			if limit > time.Duration(1<<62-1) {
				return errors.New("timeout confirmation duration overflows")
			}
			second, err := observe(2 * limit)
			if err != nil {
				return err
			}
			retry = &second
		}
		v, reason := verdict.Classify(first, retry)
		if v != verdict.Survived || i == len(tests)-1 {
			m.Verdict, m.Reason = v.String(), reason
			break
		}
	}
	return nil
}
