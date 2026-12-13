package campaign

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/P4suta/mjul/internal/adapter/storage"
	"github.com/P4suta/mjul/internal/core/cache"
	"github.com/P4suta/mjul/internal/core/report"
)

type store struct {
	root, journal, inputs string
	binaries              map[string]string
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), errors.Join(err, f.Close())
}

func (c *campaign) inputs() string {
	o := c.options
	return cache.Key(c.stage.Fingerprint(false), runtime.Version(), runtime.GOOS, runtime.GOARCH, cache.Key(o.Patterns...), cache.Key(o.Tags...), cache.Key(o.TestArgs...), strconv.FormatUint(o.Memory, 10), o.Limit.String(), strconv.FormatBool(o.PackageTests))
}

func (c *campaign) openStore() (store, error) {
	s := store{root: filepath.Join(c.stage.WorkDir, "verdicts"), binaries: map[string]string{}}
	executable, err := os.Executable()
	if err != nil {
		return s, err
	}
	tool, err := fileDigest(executable)
	if err != nil {
		return s, err
	}
	env := os.Environ()
	slices.Sort(env)
	s.inputs = cache.Key(c.result.Inputs, c.stage.Fingerprint(true), tool, cache.Key(env...))
	for _, b := range c.binaries {
		digest, err := fileDigest(b.file)
		if err != nil {
			return s, err
		}
		s.binaries[b.pkg] = digest
	}
	s.journal = filepath.Join(c.stage.WorkDir, "journals", cache.Key(s.inputs, c.options.Shard.String(), cache.Key(c.result.Selection...)))
	if !c.options.Resume {
		if err := os.RemoveAll(s.journal); err != nil {
			return s, err
		}
	}
	if err := os.MkdirAll(s.journal, 0o700); err != nil {
		return s, err
	}
	return s, os.MkdirAll(s.root, 0o700)
}

func (c *campaign) limit(t testTarget) time.Duration {
	const unit = 100 * time.Millisecond
	scaled := t.duration*4 + 100*time.Millisecond
	return min(c.options.Limit, max(250*time.Millisecond, (scaled+unit-1)/unit*unit))
}

type saved struct {
	Inputs  []string     `json:"inputs"`
	Key     string       `json:"key"`
	ID      string       `json:"id"`
	Tests   []string     `json:"tests"`
	Verdict string       `json:"verdict"`
	Reason  string       `json:"reason"`
	Runs    []report.Run `json:"runs"`
}

func (c *campaign) reuse(s store, m *report.Mutant, tests []testTarget) (bool, saved, error) {
	fields := []string{s.inputs, m.ID}
	for _, t := range tests {
		fields = append(fields, t.name(), s.binaries[t.binary.pkg], c.limit(t).String())
	}
	record := saved{Key: cache.Key(fields...), Inputs: fields, ID: m.ID, Tests: m.Tests}
	journal := filepath.Join(s.journal, m.ID+".json")
	var from []string
	if c.options.Resume {
		from = append(from, journal)
	}
	if !c.options.NoCache {
		from = append(from, filepath.Join(s.root, record.Key+".json"))
	}
	for _, path := range from {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, record, err
		}
		var stored saved
		if err := json.Unmarshal(data, &stored); err != nil {
			return false, record, fmt.Errorf("read saved verdict: %w", err)
		}
		if stored.Key != record.Key || !cache.Reusable(stored.Inputs, record.Inputs) {
			continue
		}
		if stored.ID != m.ID || !slices.Equal(m.Tests, stored.Tests) || stored.Reason == "" {
			return false, record, errors.New("saved verdict has inconsistent identity or tests")
		}
		if stored.Verdict != "Killed" && stored.Verdict != "Survived" && stored.Verdict != "Timeout" {
			return false, record, errors.New("invalid saved verdict")
		}
		candidate := *m
		candidate.Verdict, candidate.Reason, candidate.Runs = stored.Verdict, stored.Reason, stored.Runs
		if err := candidate.ValidateRuns(); err != nil {
			return false, record, err
		}
		if path != journal {
			if err := storage.Write(journal, data, 0o600); err != nil {
				return false, record, err
			}
		}
		candidate.Reused = true
		*m = candidate
		return true, record, nil
	}
	return false, record, nil
}

func (c *campaign) save(s store, m *report.Mutant, record saved) error {
	if m.Verdict == "Inconclusive" {
		return nil
	}
	record.Verdict, record.Reason, record.Runs = m.Verdict, m.Reason, m.Runs
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := storage.Write(filepath.Join(s.journal, m.ID+".json"), data, 0o600); err != nil {
		return err
	}
	if c.options.NoCache {
		return nil
	}
	return storage.Write(filepath.Join(s.root, record.Key+".json"), data, 0o600)
}
