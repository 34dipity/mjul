package schedule_test

import (
	"testing"

	"github.com/P4suta/mjul/internal/core/schedule"
	"pgregory.net/rapid"
)

func TestAnyCompletionOrderKeepsOneResultAndTheWorkerBound(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 12).Draw(t, "mutants")
		limit := rapid.IntRange(1, 4).Draw(t, "workers")
		l := schedule.New(n, limit)
		for _, op := range rapid.SliceOfN(rapid.IntRange(0, n*4-1), 0, 100).Draw(t, "events") {
			id := op / 4
			before := l.State(id)
			var changed, want bool
			switch op % 4 {
			case 0:
				want = before == schedule.Queued && l.Active() < limit
				changed = l.Start(id)
			case 1:
				want = before == schedule.Running
				changed = l.Finish(id)
			case 2, 3:
				want = before == schedule.Queued || before == schedule.Running
				changed = l.Interrupt(id)
			}
			if changed != want || changed != (before != l.State(id)) {
				t.Fatalf("event %d for job %d in state %d reported %t, want %t", op%4, id, before, changed, want)
			}
			if (before == schedule.Completed || before == schedule.Interrupted) && before != l.State(id) {
				t.Fatalf("terminal state changed for %d", id)
			}
			running := 0
			for i := range n {
				if l.State(i) == schedule.Running {
					running++
				}
			}
			if running != l.Active() || running > limit {
				t.Fatalf("active %d, running %d, limit %d", l.Active(), running, limit)
			}
		}
		for id := range n {
			l.Interrupt(id)
			if l.State(id) != schedule.Completed && l.State(id) != schedule.Interrupted {
				t.Fatalf("missing terminal result for %d", id)
			}
		}
	})
}
