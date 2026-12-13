package cache_test

import (
	"fmt"
	"testing"

	"github.com/P4suta/mjul/internal/core/cache"
	"pgregory.net/rapid"
)

func TestEveryMeasuredInputMustMatchForReuse(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		fields := rapid.SliceOfN(rapid.String(), 1, 16).Draw(t, "inputs")
		first := cache.Key(fields...)
		for i := range fields {
			changed := append([]string(nil), fields...)
			changed[i] += "x"
			if cache.Key(changed...) == first || cache.Reusable(fields, changed) {
				t.Fatalf("field %d did not change the key: %s", i, fmt.Sprint(fields))
			}
		}
		if !cache.Reusable(fields, fields) || cache.Reusable(append(fields, ""), fields) || cache.Key(append(fields, "")...) == first {
			t.Fatal("a missing field matched an empty field")
		}
	})
}
