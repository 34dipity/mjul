package process_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/P4suta/mjul/internal/adapter/process"
)

func TestSupervisedHelper(t *testing.T) {
	mode := os.Getenv("MJUL_TEST_HELPER")
	switch mode {
	case "":
		return
	case "exit":
		t.Fatal("test failure")
	case "verbose":
		if _, err := os.Stdout.Write(bytes.Repeat([]byte{'x'}, 8<<20+1)); err != nil {
			t.Fatal(err)
		}
	case "parent":
		c := exec.Command(os.Args[0], "-test.run=^TestSupervisedHelper$")
		c.Env = append(os.Environ(), "MJUL_TEST_HELPER=child")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		if err := c.Process.Release(); err != nil {
			t.Fatal(err)
		}
		waitForFile(t, os.Getenv("MJUL_TEST_FILE")+".ready")
	case "child":
		path := os.Getenv("MJUL_TEST_FILE")
		if err := os.WriteFile(path+".ready", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		waitForFile(t, path+".released")
		if err := os.WriteFile(path, []byte("escaped"), 0o600); err != nil {
			t.Fatal(err)
		}
	case "timeout":
		time.Sleep(2 * time.Second)
	case "within limit":
		time.Sleep(160 * time.Millisecond)
	case "cancel":
		if err := os.WriteFile(os.Getenv("MJUL_TEST_FILE"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
	case "memory":
		data := make([]byte, 64<<20)
		for i := range data {
			data[i] = 42
		}
		time.Sleep(time.Second)
		runtime.KeepAlive(data)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func helper(t *testing.T, mode string) process.Request {
	t.Helper()
	return process.Request{
		Program: os.Args[0], Args: []string{"-test.run=^TestSupervisedHelper$"},
		Env: append(os.Environ(), "MJUL_TEST_HELPER="+mode), Dir: t.TempDir(), Limit: 3 * time.Second,
	}
}

func TestRunCommandBoundsOutputDrainAndRetainsTheExitStatus(t *testing.T) {
	req := helper(t, "exit")
	cmd := exec.Command(req.Program, req.Args...)
	cmd.Dir, cmd.Env = req.Dir, req.Env
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	var failure *exec.ExitError
	if err := process.RunCommand(t.Context(), cmd); !errors.As(err, &failure) || failure.ExitCode() != 1 {
		t.Fatalf("command status: %v", err)
	}
	if cmd.WaitDelay <= 0 || cmd.WaitDelay > time.Second || !strings.Contains(output.String(), "test failure") {
		t.Errorf("command drained output %q with wait delay %v", output.String(), cmd.WaitDelay)
	}
}

func TestRunPreservesAnOrdinaryTestFailure(t *testing.T) {
	r, err := process.Run(t.Context(), helper(t, "exit"))
	if err != nil || r.Code != 1 || r.Timeout || r.Memory || !bytes.Contains(r.Output, []byte("test failure")) ||
		bytes.Contains(r.Output, []byte("omitted")) {
		t.Fatalf("run = %+v, %v", r, err)
	}
}

func TestOutputParserReadsTheWholeStreamWhenCaptureIsTruncated(t *testing.T) {
	req := helper(t, "verbose")
	var size int64
	req.ParseOutput = func(reader io.Reader) error {
		var err error
		size, err = io.Copy(io.Discard, reader)
		return err
	}
	result, err := process.Run(t.Context(), req)
	const limit = 8 << 20
	const suffix = "\n[additional test output omitted]\n"
	if err != nil || result.Code != 0 || size <= limit || len(result.Output) != limit+len(suffix) ||
		!bytes.HasSuffix(result.Output, []byte(suffix)) {
		t.Errorf("code %d, parsed %d bytes, retained %d bytes, error %v", result.Code, size, len(result.Output), err)
	}
}

func TestOutputValidationPreservesProcessFailuresAndRejectsInvalidSuccess(t *testing.T) {
	bad := errors.New("unexpected output")
	for _, tc := range []struct {
		mode string
		code int
	}{{"exit", 1}, {"success", 0}} {
		req := helper(t, tc.mode)
		req.ParseOutput = func(io.Reader) error { return bad }
		r, err := process.Run(t.Context(), req)
		if r.Code != tc.code || errors.Is(err, bad) != (tc.code == 0) || !strings.Contains(string(r.Output), "PASS") && !strings.Contains(string(r.Output), "FAIL") {
			t.Errorf("%s: code %d, error %v, output %q", tc.mode, r.Code, err, r.Output)
		}
	}
}

func TestStartFailureAndInvalidTimeoutReturnWithoutLaunchingAChild(t *testing.T) {
	req := helper(t, "success")
	req.Program = filepath.Join(t.TempDir(), "absent-program")
	if _, err := process.Run(t.Context(), req); !errors.Is(err, os.ErrNotExist) && !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("starting a missing program returned %v", err)
	}
	for _, limit := range []time.Duration{0, -time.Second} {
		req.Limit = limit
		if _, err := process.Run(t.Context(), req); err == nil || !strings.Contains(err.Error(), "time limit must be positive") {
			t.Errorf("invalid limit %s reached process startup: %v", limit, err)
		}
	}
}

func TestRunStopsOnTimeoutAndMemory(t *testing.T) {
	slow := helper(t, "timeout")
	slow.Limit = 250 * time.Millisecond
	r, err := process.Run(t.Context(), slow)
	if err != nil || !r.Timeout || r.Memory || r.Code == 0 || r.Duration >= 2*time.Second {
		t.Errorf("slow process = %+v, %v", r, err)
	}
	large := helper(t, "memory")
	large.MemoryBytes = 32 << 20
	r, err = process.Run(t.Context(), large)
	if err != nil || !r.Memory || r.Timeout {
		t.Errorf("large process = %+v, %v", r, err)
	}
}

func TestRunReapsChildrenWhenTheParentExits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "child")
	req := helper(t, "parent")
	req.Env = append(req.Env, "MJUL_TEST_FILE="+path)
	r, err := process.Run(t.Context(), req)
	if err != nil || r.Code != 0 {
		t.Fatalf("parent = %+v, %v", r, err)
	}
	if err := os.WriteFile(path+".released", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("child completed after its parent exited: %v", err)
	}
}

func TestSamplingBelowTheMemoryLimitLetsTheProcessFinish(t *testing.T) {
	req := helper(t, "within limit")
	req.MemoryBytes = 512 << 20
	r, err := process.Run(t.Context(), req)
	if err != nil || r.Code != 0 || r.Memory || r.Timeout || !strings.Contains(string(r.Output), "PASS") {
		t.Errorf("ordinary process under its memory limit returned %+v, %v", r, err)
	}
}

func TestCancelingAnAlreadyRunningProcessReportsInterruption(t *testing.T) {
	req := helper(t, "cancel")
	path := filepath.Join(t.TempDir(), "ready")
	req.Env = append(req.Env, "MJUL_TEST_FILE="+path)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type completion struct {
		result process.Result
		err    error
	}
	done := make(chan completion, 1)
	go func() {
		r, err := process.Run(ctx, req)
		done <- completion{r, err}
	}()
	waitForFile(t, path)
	cancel()
	got := <-done
	if !errors.Is(got.err, context.Canceled) || got.result.Memory || got.result.Timeout {
		t.Errorf("canceling the running process returned %+v, %v", got.result, got.err)
	}
}

func TestRunReturnsCancellationAsAnInterruption(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := helper(t, "timeout")
	req.Program = filepath.Join(t.TempDir(), "absent-program")
	cmd := exec.Command(req.Program)
	if err := process.RunCommand(ctx, cmd); !errors.Is(err, context.Canceled) || cmd.Process != nil {
		t.Errorf("canceled command returned %v with process %v", err, cmd.Process)
	}
	if _, err := process.Run(ctx, req); !errors.Is(err, context.Canceled) {
		t.Errorf("interrupted run: %v", err)
	}
}
