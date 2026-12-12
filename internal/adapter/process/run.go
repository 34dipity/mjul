package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

type Request struct {
	Program     string
	Args, Env   []string
	Dir         string
	Limit       time.Duration
	MemoryBytes uint64
	ParseOutput func(io.Reader) error
}

type Result struct {
	Code            int
	Output          []byte
	Duration        time.Duration
	Timeout, Memory bool
}

func RunCommand(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd.WaitDelay = time.Second
	g, err := startGroup(cmd, 0)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return errors.Join(err, g.stop())
	case <-ctx.Done():
		stop := g.stop()
		return errors.Join(ctx.Err(), stop, <-done)
	}
}

func Run(ctx context.Context, req Request) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if req.Limit <= 0 {
		return Result{}, fmt.Errorf("process time limit must be positive: %s", req.Limit)
	}
	cmd := exec.Command(req.Program, req.Args...)
	cmd.Env, cmd.Dir = req.Env, req.Dir
	reader, writer, err := os.Pipe()
	if err != nil {
		return Result{}, err
	}
	cmd.Stdout, cmd.Stderr = writer, writer
	start := time.Now()
	g, err := startGroup(cmd, req.MemoryBytes)
	if err != nil {
		return Result{}, errors.Join(err, reader.Close(), writer.Close())
	}
	written := make(chan error, 1)
	var capture boundedOutput
	var outputErr error
	go func() {
		if req.ParseOutput != nil {
			outputErr = req.ParseOutput(io.TeeReader(reader, &capture))
		}
		_, err := io.Copy(&capture, reader)
		written <- err
	}()
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	result := Result{Code: -1}
	err = writer.Close()
	var waited bool
	var waitErr error
	if err == nil {
		timer := time.NewTimer(req.Limit)
		defer timer.Stop()
		var ticks <-chan time.Time
		if req.MemoryBytes != 0 {
			ticker := time.NewTicker(40 * time.Millisecond)
			defer ticker.Stop()
			ticks = ticker.C
		}
	monitor:
		for {
			select {
			case waitErr = <-finished:
				waited = true
				if req.MemoryBytes != 0 {
					result.Memory, err = g.memoryLimitAtExit(req.MemoryBytes)
				}
				break monitor
			case <-ctx.Done():
				err = ctx.Err()
				break monitor
			case <-timer.C:
				result.Timeout = true
				break monitor
			case <-ticks:
				result.Memory, err = g.overMemory(ctx, req.MemoryBytes)
				if err != nil || result.Memory {
					break monitor
				}
			}
		}
	}
	err = errors.Join(err, g.stop())
	if !waited {
		waitErr = <-finished
	}
	result.Duration = time.Since(start)
	select {
	case readErr := <-written:
		err = errors.Join(err, readErr, reader.Close())
	case <-time.After(time.Second):
		err = errors.Join(err, errors.New("test descendants kept the output pipe open"), reader.Close(), <-written)
	}
	result.Output = capture.data.Bytes()
	if capture.truncated {
		result.Output = append(result.Output, "\n[additional test output omitted]\n"...)
	}
	if cmd.ProcessState != nil {
		result.Code = cmd.ProcessState.ExitCode()
	}
	if result.Code == 0 && !result.Timeout && !result.Memory {
		err = errors.Join(err, outputErr)
	}
	var exit *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exit) {
		err = errors.Join(err, waitErr)
	}
	return result, err
}

type boundedOutput struct {
	data      bytes.Buffer
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	const limit = 8 << 20
	if len(p) > limit-b.data.Len() {
		p = p[:limit-b.data.Len()]
		b.truncated = true
	}
	_, err := b.data.Write(p)
	return n, err
}
