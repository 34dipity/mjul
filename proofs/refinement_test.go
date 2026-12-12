package proofs_test

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/core/cache"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/schedule"
	"github.com/P4suta/mjul/internal/core/shard"
)

//go:embed vectors.txt
var vectors string

func TestProductionFunctionsMatchTheLeanVectors(t *testing.T) {
	fields := []string{"", ":,", "é", "\xff"}
	var out strings.Builder
	out.WriteString("encoded")
	for _, b := range identity.EncodeFields(fields...) {
		fmt.Fprintf(&out, " %d", b)
	}
	out.WriteByte('\n')
	parts := make([]shard.Part[uint64], 3)
	var ids []identity.ID
	for _, value := range []uint64{0, 1, 2, 255, 256, ^uint64(0)} {
		var id identity.ID
		binary.BigEndian.PutUint64(id[:], value)
		ids = append(ids, id)
		for i := range parts {
			s, err := shard.New(i+1, len(parts))
			if err != nil {
				t.Fatal(err)
			}
			if parts[i].Results == nil {
				parts[i] = shard.Part[uint64]{Shard: s, Results: map[identity.ID]uint64{}}
			}
			if s.Holds(id) {
				parts[i].Results[id] = value
				fmt.Fprintf(&out, "shard %d %d\n", value, i+1)
			}
		}
	}
	for i := range parts {
		parts[i].Selection = ids
	}
	merged, err := shard.Merge(parts)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if value, ok := merged[id]; !ok || value != binary.BigEndian.Uint64(id[:]) {
			t.Errorf("lost shard result for %s", id)
		}
	}
	for _, phase := range []schedule.Phase{schedule.Queued, schedule.Running, schedule.Completed, schedule.Interrupted} {
		for event := range 3 {
			l := schedule.New(1, 1)
			switch phase {
			case schedule.Queued:
			case schedule.Running:
				l.Start(0)
			case schedule.Completed:
				l.Start(0)
				l.Finish(0)
			case schedule.Interrupted:
				l.Interrupt(0)
			}
			[]func(int) bool{l.Start, l.Finish, l.Interrupt}[event](0)
			fmt.Fprintf(&out, "step %d %d %d\n", phase, l.State(0), l.Active())
		}
	}
	reverse := slices.Clone(fields)
	slices.Reverse(reverse)
	for _, input := range [][]string{fields, reverse, {}, append(slices.Clone(fields), "")} {
		fmt.Fprintf(&out, "reuse %t\n", cache.Reusable(fields, input))
	}
	if out.String() != vectors {
		t.Errorf("Go refinement differs from the model vectors:\n%s", out.String())
	}
}
