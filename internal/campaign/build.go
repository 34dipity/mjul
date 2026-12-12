package campaign

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/P4suta/mjul/internal/adapter/gotool"
	"github.com/P4suta/mjul/internal/adapter/stage"
	"github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/verdict"
	"github.com/P4suta/mjul/internal/instrument"
)

type slot struct {
	sync.Mutex
	worker            *stage.Worker
	workFile, overlay string
}

type binary struct {
	pkg, file, dir string
	slot           *slot
}

func (c *campaign) workerPath(w *stage.Worker, path string) (string, error) {
	rel, err := filepath.Rel(c.stage.Tree, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("path %q is outside the staged tree", path)
	}
	return filepath.Join(w.Tree, rel), nil
}

func (c *campaign) overlay(sl *slot, embeddings []instrument.Embedding) (string, error) {
	var overlay gotool.Overlay
	for i, e := range embeddings {
		if len(e.Guards) == 0 {
			continue
		}
		dir, err := c.workerPath(sl.worker, c.units[i].loaded.ModuleDir)
		if err != nil {
			return "", err
		}
		overlay.Add(dir, e.Files...)
		overlay.Add(dir, e.Runtime)
	}
	return overlay.Write(sl.overlay)
}

func (c *campaign) build(ctx context.Context) error {
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	c.converter = filepath.Join(c.stage.WorkDir, "test2json"+suffix)
	cmd := exec.CommandContext(ctx, "go", "build", "-o", c.converter, "cmd/test2json")
	cmd.Dir, cmd.Env = c.stage.Dir, environment(c.stage.WorkFile)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build test2json: %w: %s", err, output)
	}
	var workers []*slot
	for i := range c.units {
		u := &c.units[i]
		if len(u.loaded.Package.TestFiles) == 0 {
			continue
		}
		index := len(c.binaries) % c.options.Workers
		if index == len(workers) {
			w, err := c.stage.Worker(index)
			if err != nil {
				return err
			}
			sl := &slot{worker: w, workFile: "off", overlay: filepath.Join(c.stage.WorkDir, "overlays", strconv.Itoa(index))}
			if c.stage.WorkFile != "off" {
				sl.workFile, err = c.workerPath(w, c.stage.WorkFile)
				if err != nil {
					return err
				}
			}
			workers = append(workers, sl)
		}
		sl := workers[index]
		dir, err := c.workerPath(sl.worker, u.loaded.Dir)
		if err != nil {
			return err
		}
		b := &binary{pkg: u.loaded.Package.ImportPath, file: filepath.Join(c.scratch, strconv.Itoa(i)+".test"+suffix), dir: dir, slot: sl}
		for {
			embeddings := make([]instrument.Embedding, len(c.units))
			for j := range c.units {
				embeddings[j] = c.units[j].embedding
			}
			built, err := c.compile(ctx, b, i, embeddings)
			if err == nil {
				if !built {
					return fmt.Errorf("package %s has tests but produced no binary", b.pkg)
				}
				break
			}
			var diagnostic *gotool.BuildError
			if !errors.As(err, &diagnostic) {
				return err
			}
			if err := c.rejectCompilation(diagnostic, func(parts []instrument.Embedding) error {
				_, err := c.compile(ctx, b, i, parts)
				return err
			}); err != nil {
				return err
			}
		}
		c.binaries = append(c.binaries, b)
	}
	return nil
}

func (c *campaign) compile(ctx context.Context, b *binary, index int, embeddings []instrument.Embedding) (bool, error) {
	cfg := gotool.BuildConfig{Dir: b.slot.worker.Dir, Tags: c.options.Tags, Env: environment(b.slot.workFile)}
	t := gotool.Target{ImportPath: b.pkg, Dir: b.dir, Output: b.file}
	if embeddings != nil {
		path, err := c.overlay(b.slot, embeddings)
		if err != nil {
			return false, err
		}
		cfg.Overlay = path
		e := embeddings[index]
		if len(e.Guards) > 0 {
			t.Overlaid = append(t.Overlaid, filepath.Base(e.Runtime.Path))
			for _, f := range e.Files {
				t.Overlaid = append(t.Overlaid, filepath.Base(f.Path))
			}
		}
	}
	return gotool.BuildTest(ctx, cfg, t)
}

var sourceDiagnostic = regexp.MustCompile(`(?m)^([^\r\n]+\.go):([0-9]+)(?::[0-9]+)?:`)

func implicated(detail string, candidate instrument.Candidate) bool {
	f := candidate.Key().Fields()
	for _, m := range sourceDiagnostic.FindAllStringSubmatch(detail, -1) {
		file := filepath.ToSlash(m[1])
		line, err := strconv.Atoi(m[2])
		if err == nil && filepath.Base(file) == filepath.Base(f.File) && f.Start.Line <= line && line <= f.End.Line {
			return true
		}
	}
	return false
}

func (c *campaign) rejectCompilation(diagnostic *gotool.BuildError, compile func([]instrument.Embedding) error) error {
	if err := compile(nil); err != nil {
		return fail(outcome.BaselineFailed, err)
	}
	rejected := false
	for j := range c.units {
		u := &c.units[j]
		drop := map[string]bool{}
		for _, candidate := range u.candidates {
			if !implicated(diagnostic.Output, candidate) {
				continue
			}
			isolated := make([]instrument.Embedding, len(c.units))
			e, err := instrument.Embed(u.loaded.Package, []instrument.Candidate{candidate})
			if err != nil {
				return err
			}
			if len(e.Guards) != 1 {
				continue
			}
			isolated[j] = e
			err = compile(isolated)
			var single *gotool.BuildError
			if err != nil && !errors.As(err, &single) {
				return err
			}
			if single == nil || !implicated(single.Output, candidate) {
				continue
			}
			id := candidate.Key().ID().String()
			m := c.results[id]
			m.Verdict, m.Reason = verdict.CompileError.String(), strings.TrimSpace(single.Output)
			drop[id], rejected = true, true
		}
		if len(drop) > 0 {
			u.candidates = slices.DeleteFunc(u.candidates, func(k instrument.Candidate) bool { return drop[k.Key().ID().String()] })
			e, err := instrument.Embed(u.loaded.Package, u.candidates)
			if err != nil {
				return err
			}
			u.embedding = e
		}
	}
	if !rejected {
		return fmt.Errorf("compilation failed outside an individually confirmed mutant: %w", diagnostic)
	}
	return nil
}
