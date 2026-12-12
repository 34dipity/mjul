//go:build e2e

package stage_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/P4suta/mjul/internal/adapter/gotool"
	"github.com/P4suta/mjul/internal/adapter/stage"
	"github.com/P4suta/mjul/internal/instrument"
)

func TestBinaryFindsItsPrivateSourceAfterChangingDirectory(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module sample\ngo 1.26\n")
	const src = `package p
import ("os"; "path/filepath"; "runtime")
func Touch() error {
	_, file, _, _ := runtime.Caller(0)
	return os.WriteFile(filepath.Join(filepath.Dir(file), "stamp"), []byte("run"), 0600)
}
`
	write(t, filepath.Join(root, "p", "p.go"), src)
	write(t, filepath.Join(root, "p", "p_test.go"), `package p
import "testing"
func TestTouch(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := Touch(); err != nil { t.Fatal(err) }
}
`)
	s, err := stage.Open(root, "off", "", cache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	worker, err := s.Worker(0)
	if err != nil {
		t.Fatal(err)
	}
	var overlay gotool.Overlay
	overlay.Add(worker.Dir, instrument.File{Path: "p/p.go", Source: []byte(src + "\n")})
	file, err := overlay.Write(filepath.Join(t.TempDir(), "overlay"))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "p.test")
	target := gotool.Target{ImportPath: "sample/p", Dir: filepath.Join(worker.Dir, "p"), Output: binary, Overlaid: []string{"p.go"}}
	config := gotool.BuildConfig{Dir: worker.Dir, Overlay: file, Env: append(os.Environ(), "GOWORK=off")}
	if built, err := gotool.BuildTest(t.Context(), config, target); !built || err != nil {
		t.Fatalf("build = %t, %v", built, err)
	}
	cmd := exec.CommandContext(t.Context(), binary)
	cmd.Dir = target.Dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run: %v\n%s", err, output)
	}
	contents(t, filepath.Join(target.Dir, "stamp"), "run")
	missing(t, filepath.Join(root, "p", "stamp"))
	missing(t, filepath.Join(s.Dir, "p", "stamp"))
	if err := worker.Restore(); err != nil {
		t.Fatal(err)
	}
	missing(t, filepath.Join(target.Dir, "stamp"))
}
