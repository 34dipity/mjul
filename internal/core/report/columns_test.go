package report

import (
	"testing"

	"github.com/P4suta/mjul/internal/core/identity"
)

func TestRepeatedColumnLookupsReuseEachFilesLines(t *testing.T) {
	r := Report{Files: map[string]string{"a.go": "package a\n\U0001F680x\n", "b.go": "package b\nabcde\n"}}
	column := r.columns()
	pos := identity.Position{Line: 2, Column: 5}
	check := func() {
		if a, b := column("a.go", pos), column("b.go", pos); a.Line != 2 || a.Column != 3 || b != pos {
			t.Fatalf("UTF-16 positions: %v, %v", a, b)
		}
	}
	check()
	if allocations := testing.AllocsPerRun(100, check); allocations != 0 {
		t.Errorf("a repeated lookup allocated %v objects", allocations)
	}
}
