//go:build e2e

package site

import (
	"os"
	"testing"
)

func TestGolden(t *testing.T) {
	if _, err := os.ReadFile("testdata/golden.txt"); err != nil {
		t.Fatal(err)
	}
}
