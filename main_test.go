package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCommandExitAndDiagnosticStreams(t *testing.T) {
	const key = "MJUL_TEST_COMMAND"
	if arg := os.Getenv(key); arg != "" {
		switch arg {
		case "missing-directory":
			dir, err := filepath.Abs("temporary")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dir)
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			arg = "version"
		case "version", "unknown":
		default:
			t.Fatalf("unexpected command fixture %q", arg)
		}
		os.Args = []string{"mjul", arg}
		main()
		t.Fatal("the command returned without an exit status")
	}
	for _, tc := range []struct {
		arg, stdout, stderr string
		code                int
	}{
		{"version", "mjul ", "", 0},
		{"unknown", "", "unknown command", 2},
		{"missing-directory", "", "getwd", 5},
	} {
		if tc.arg == "missing-directory" && runtime.GOOS != "linux" {
			continue
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCommandExitAndDiagnosticStreams$")
		cmd.Dir = t.TempDir()
		cmd.Env = append(cmd.Environ(), key+"="+tc.arg)
		var out, diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diag
		err := cmd.Run()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code ||
			(tc.stdout == "") != (out.Len() == 0) || !strings.HasPrefix(out.String(), tc.stdout) ||
			(tc.stderr == "") != (diag.Len() == 0) || !strings.Contains(diag.String(), tc.stderr) {
			t.Errorf("%s: %v, stdout %q, stderr %q", tc.arg, err, out.String(), diag.String())
		}
	}
}
