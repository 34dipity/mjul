package campaign

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/P4suta/mjul/internal/adapter/stage"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/shard"
	"github.com/P4suta/mjul/internal/core/verdict"
)

func TestCampaignIdentityAndLocalReuseTrackTheirRespectiveInputs(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	src := filepath.Join(root, "go.mod")
	executable := filepath.Join(t.TempDir(), "test-binary")
	if err := os.WriteFile(src, []byte("module example.org/p\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, []byte("first binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	part, err := shard.New(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Shard: part, Resume: true, Patterns: []string{"./..."}, Limit: time.Second, Memory: 16 << 20}
	open := func(o Options, selection []string) (string, store) {
		t.Helper()
		s, err := stage.Open(root, "off", "", cache)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}()
		c := campaign{stage: s, options: o, binaries: []*binary{{pkg: "example.org/p", file: executable}}}
		c.result.Inputs, c.result.Selection = c.inputs(), selection
		store, err := c.openStore()
		if err != nil {
			t.Fatal(err)
		}
		return c.result.Inputs, store
	}
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(src, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MJUL_TEST_CACHE_ENVIRONMENT", "first")
	selection := []string{"0011223344556677"}
	identity, first := open(o, selection)
	marker := filepath.Join(first.journal, "measurement")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again, s := open(o, selection); again != identity || s.inputs != first.inputs || s.journal != first.journal {
		t.Fatal("identical inputs did not reopen the same journal")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "keep" {
		t.Errorf("resuming discarded a measurement: %q, %v", data, err)
	}
	o.Resume = false
	if again, _ := open(o, selection); again != identity {
		t.Error("starting a fresh journal changed the input identity")
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fresh campaign retained a journal entry: %v", err)
	}
	if again, s := open(o, []string{"1122334455667788"}); again != identity || s.inputs != first.inputs || s.journal == first.journal {
		t.Error("a different selection must use its own journal for the same inputs")
	}
	if again, s := open(Options{Shard: part, Limit: o.Limit, Memory: o.Memory, Patterns: []string{"./changed"}}, selection); again == identity || s.inputs == first.inputs {
		t.Error("a different package selection reused the campaign identity or local cache")
	}
	t.Setenv("MJUL_TEST_CACHE_ENVIRONMENT", "second")
	if again, s := open(o, selection); again != identity || s.inputs == first.inputs {
		t.Error("an environment change must invalidate local reuse while preserving the source identity")
	}
	t.Setenv("MJUL_TEST_CACHE_ENVIRONMENT", "first")
	later := stamp.Add(time.Minute)
	if err := os.Chtimes(src, later, later); err != nil {
		t.Fatal(err)
	}
	if again, s := open(o, selection); again != identity || s.inputs == first.inputs {
		t.Error("source timestamps must affect only local reuse")
	}
	if err := os.WriteFile(executable, []byte("second binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, s := open(o, selection); first.binaries["example.org/p"] == "" || s.binaries["example.org/p"] == first.binaries["example.org/p"] {
		t.Error("a rebuilt test binary retained the previous digest")
	}
}

func TestActivationTimeLimitsRoundUpAndRespectTheConfiguredMaximum(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct{ baseline, maximum, want time.Duration }{
		{0, time.Second, 250 * ms}, {25 * ms, time.Second, 250 * ms}, {25*ms + 1, time.Second, 300 * ms},
		{50 * ms, time.Second, 300 * ms}, {50*ms + 1, time.Second, 400 * ms}, {100 * ms, time.Second, 500 * ms},
		{70 * ms, 320 * ms, 320 * ms}, {0, 100 * ms, 100 * ms},
	} {
		c := campaign{options: Options{Limit: tc.maximum}}
		if got := c.limit(testTarget{duration: tc.baseline}); got != tc.want {
			t.Errorf("baseline %s, maximum %s: got %s, want %s", tc.baseline, tc.maximum, got, tc.want)
		}
	}
}

func TestResumeReportsUnreadableAndMalformedJournalEntries(t *testing.T) {
	c := campaign{options: Options{Resume: true, NoCache: true, Limit: time.Second}}
	s := store{root: t.TempDir(), journal: t.TempDir(), inputs: "fixture"}
	m := report.Mutant{ID: "0011223344556677"}
	path := filepath.Join(s.journal, m.ID+".json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	var readFailure *os.PathError
	if hit, _, err := c.reuse(s, &m, nil); hit || !errors.As(err, &readFailure) || readFailure.Path != path {
		t.Errorf("unreadable journal entry returned %t, %v", hit, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var invalid *json.SyntaxError
	if hit, _, err := c.reuse(s, &m, nil); hit || !errors.As(err, &invalid) {
		t.Errorf("malformed journal entry returned %t, %v", hit, err)
	}
}

func TestSavePreservesAResumableVerdictWhenOnlyTheCacheWriteFails(t *testing.T) {
	c := campaign{options: Options{Limit: time.Second}}
	tgt := testTarget{binary: &binary{pkg: "p"}, test: "TestOne"}
	targets := []testTarget{tgt}
	m := report.Mutant{ID: "0011223344556677", Tests: []string{tgt.name()}, Verdict: "Survived", Reason: "the reaching test passed"}
	m.Runs = []report.Run{{Test: tgt.name(), LimitNanos: int64(c.limit(tgt)), Observation: verdict.Observation{Witness: true}}}
	s := store{root: t.TempDir(), journal: t.TempDir(), inputs: "baseline"}
	_, record, err := c.reuse(s, &m, targets)
	if err != nil {
		t.Fatal(err)
	}
	root, journal := s.root, s.journal
	c.options.NoCache = true
	if err := c.save(s, &m, record); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, record.Key+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cache-disabled measurement wrote a shared verdict: %v", err)
	}
	if _, err := os.Stat(filepath.Join(journal, m.ID+".json")); err != nil {
		t.Errorf("cache-disabled measurement lost its journal: %v", err)
	}
	c.options.NoCache = false
	s.journal = filepath.Join(journal, "missing")
	if err := c.save(s, &m, record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing journal directory returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, record.Key+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the cache was updated despite a failed journal write: %v", err)
	}
	journal = t.TempDir()
	s.journal, s.root = journal, filepath.Join(root, "missing")
	if err := c.save(s, &m, record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing cache directory returned %v", err)
	}
	c.options.Resume, c.options.NoCache = true, true
	recovered := report.Mutant{ID: m.ID, Tests: m.Tests}
	if hit, _, err := c.reuse(s, &recovered, targets); err != nil || !hit || recovered.Verdict != m.Verdict || !slices.Equal(recovered.Runs, m.Runs) {
		t.Fatalf("resume after a failed cache write returned %+v, %v", recovered, err)
	}
	for name, damage := range map[string]func(*saved){
		"key":    func(r *saved) { r.Key = "a different key" },
		"inputs": func(r *saved) { r.Inputs = []string{"a different baseline"} },
	} {
		t.Run(name, func(t *testing.T) {
			stale := record
			stale.Verdict, stale.Reason, stale.Runs = m.Verdict, m.Reason, m.Runs
			damage(&stale)
			data, err := json.Marshal(stale)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(journal, m.ID+".json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			got := report.Mutant{ID: m.ID, Tests: m.Tests}
			if hit, _, err := c.reuse(s, &got, targets); err != nil || hit || got.Reused {
				t.Errorf("reused a stale journal entry: %+v, %v", got, err)
			}
		})
	}
}

func TestVerdictReuseDistinguishesJournalCacheAndChangedMeasurementInputs(t *testing.T) {
	c := campaign{options: Options{Limit: time.Second}}
	s := store{root: t.TempDir(), journal: t.TempDir(), inputs: "source and environment", binaries: map[string]string{"p": "test binary"}}
	b := &binary{pkg: "p"}
	tests := []testTarget{{binary: b, test: "TestOne", duration: time.Millisecond}, {binary: b, test: "TestTwo", duration: 100 * time.Millisecond}}
	m := report.Mutant{ID: "0011223344556677", Tests: []string{tests[0].name(), tests[1].name()}}
	reused, record, err := c.reuse(s, &m, tests)
	if err != nil || reused {
		t.Fatalf("empty store returned %t, %v", reused, err)
	}
	m.Verdict, m.Reason = "Killed", "the first test failed after activation"
	m.Runs = []report.Run{{Test: m.Tests[0], Observation: verdict.Observation{Failed: true, Witness: true}, ExitCode: 1, LimitNanos: int64(c.limit(tests[0]))}}
	if err := c.save(s, &m, record); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ resume, disableCache, want bool }{{false, false, true}, {false, true, false}, {true, false, true}, {true, true, true}} {
		c.options.Resume, c.options.NoCache = tc.resume, tc.disableCache
		got := report.Mutant{ID: m.ID, Tests: slices.Clone(m.Tests)}
		reused, _, err := c.reuse(s, &got, tests)
		if err != nil || reused != tc.want || got.Reused != tc.want || tc.want && (got.Verdict != m.Verdict || got.Reason != m.Reason || !slices.Equal(got.Runs, m.Runs)) {
			t.Errorf("resume %t, disable cache %t: %+v, %v", tc.resume, tc.disableCache, got, err)
		}
	}
	c.options.Resume, c.options.NoCache = true, false
	for _, tc := range []struct {
		s      store
		target []testTarget
	}{
		{store{s.root, s.journal, "changed source", s.binaries}, tests},
		{store{s.root, s.journal, s.inputs, map[string]string{"p": "other binary"}}, tests},
		{s, []testTarget{tests[1], tests[0]}},
		{s, []testTarget{tests[0]}},
		{s, []testTarget{{binary: b, test: "TestOne", duration: 200 * time.Millisecond}, tests[1]}},
	} {
		got := report.Mutant{ID: m.ID, Tests: m.Tests}
		if hit, _, err := c.reuse(tc.s, &got, tc.target); err != nil || hit || got.Reused {
			t.Errorf("reused stale inputs: %v, %v, %v", tc.s.inputs, tc.target, err)
		}
	}
	path := filepath.Join(s.journal, m.ID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, damage := range []func(*saved){
		func(r *saved) { r.ID = "8899aabbccddeeff" }, func(r *saved) { r.Tests = r.Tests[:1] },
		func(r *saved) { r.Verdict = "Inconclusive" }, func(r *saved) { r.Reason = "" }, func(r *saved) { r.Runs = nil },
		func(r *saved) { r.Runs[0].LimitNanos = 0 },
	} {
		var damaged saved
		if err := json.Unmarshal(data, &damaged); err != nil {
			t.Fatal(err)
		}
		damage(&damaged)
		encoded, err := json.Marshal(damaged)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, encoded, 0o600); err != nil {
			t.Fatal(err)
		}
		got := report.Mutant{ID: m.ID, Tests: m.Tests}
		if hit, _, err := c.reuse(s, &got, tests); err == nil || hit || got.Reused || got.Verdict != "" || got.Reason != "" || len(got.Runs) != 0 {
			t.Errorf("accepted inconsistent journal entry %s", encoded)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, journal := range [][]byte{nil, []byte(`{"key":"other campaign"}`)} {
		if journal != nil {
			if err := os.WriteFile(path, journal, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got := report.Mutant{ID: m.ID, Tests: m.Tests}
		if hit, _, err := c.reuse(s, &got, tests); err != nil || !hit || !got.Reused || !slices.Equal(got.Runs, m.Runs) {
			t.Errorf("cache fallback for journal %q returned %+v, %v", journal, got, err)
		}
		entry, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		c.options.NoCache = true
		resumed := report.Mutant{ID: m.ID, Tests: m.Tests}
		if hit, _, err := c.reuse(s, &resumed, tests); err != nil || !hit || !slices.Equal(resumed.Runs, m.Runs) {
			t.Errorf("the cache hit was missing from the journal: %v, %v", resumed, err)
		}
		if unchanged, err := os.Stat(path); err != nil || !os.SameFile(entry, unchanged) {
			t.Errorf("resume replaced its own journal entry: %v", err)
		}
		c.options.NoCache = false
	}
	missing := s
	missing.journal = filepath.Join(s.journal, "missing")
	got := report.Mutant{ID: m.ID, Tests: m.Tests}
	if hit, _, err := c.reuse(missing, &got, tests); !errors.Is(err, os.ErrNotExist) || hit || got.Reused || got.Verdict != "" || len(got.Runs) != 0 {
		t.Errorf("cache fallback without a writable journal returned %+v, %v", got, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	c.options.NoCache = true
	m.Verdict = "Inconclusive"
	if err := c.save(s, &m, record); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("inconclusive result wrote a journal entry: %v", err)
	}
}

func TestOpeningAStoreRequiresBothDirectoriesAndEveryBinary(t *testing.T) {
	c := campaign{stage: &stage.Stage{WorkDir: t.TempDir()}, options: Options{Workers: 1}}
	t.Setenv("MJUL_TEST_FIRST", "first")
	t.Setenv("MJUL_TEST_SECOND", "second")
	s, err := c.openStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{s.root, s.journal} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("missing store directory %q: %v", dir, err)
		}
	}
	if err := os.Unsetenv("MJUL_TEST_FIRST"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MJUL_TEST_FIRST", "first")
	if same, err := c.openStore(); err != nil || s.inputs != same.inputs {
		t.Errorf("environment order changed the cache key: %v", err)
	}
	c.binaries = []*binary{{file: filepath.Join(t.TempDir(), "absent.test"), pkg: "example.org/p"}}
	if _, err := c.openStore(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing binary returned %v", err)
	}
	c.binaries = nil
	c.options.Resume = true
	if err := os.Remove(s.journal); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.journal, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var blocked *os.PathError
	if err := c.execute(t.Context(), nil); !errors.As(err, &blocked) || blocked.Path != s.journal || blocked.Op != "mkdir" {
		t.Errorf("blocked journal returned %v", err)
	}
	if err := os.Remove(s.journal); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.root, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.openStore(); !errors.As(err, &blocked) || blocked.Path != s.root || blocked.Op != "mkdir" {
		t.Errorf("blocked cache returned %v", err)
	}
}

func TestExecutionKeepsSuppressedResultsAndPropagatesAnInvalidJournal(t *testing.T) {
	part, err := shard.New(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	const ignored, measured = "0011223344556677", "1122334455667788"
	c := campaign{
		stage:   &stage.Stage{WorkDir: t.TempDir()},
		options: Options{Workers: 1, Limit: time.Second, Shard: part, Resume: true},
		results: map[string]*report.Mutant{
			ignored:  {ID: ignored, Verdict: "Ignored", Reason: "fixture"},
			measured: {ID: measured},
		},
	}
	c.result.Selection = []string{"invalid"}
	if err := c.execute(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Errorf("invalid selection returned %v", err)
	}
	c.result.Selection = []string{ignored, measured}
	s, err := c.openStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.journal, measured+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string][]testTarget{measured: {{binary: &binary{pkg: "example.org/p"}, test: "TestP"}}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.execute(ctx, tests); err != nil || c.results[measured].Verdict != "Inconclusive" {
		t.Errorf("a canceled campaign read the damaged journal: %+v, %v", c.results[measured], err)
	}
	c.results[measured] = &report.Mutant{ID: measured}
	var parse *json.SyntaxError
	if err := c.execute(t.Context(), tests); !errors.As(err, &parse) {
		t.Errorf("invalid journal: %v", err)
	}
	if m := c.results[ignored]; m.Verdict != "Ignored" || m.Reason != "fixture" {
		t.Errorf("executed a suppressed mutant: %+v", m)
	}
	if m := c.results[measured]; m.Verdict != "Inconclusive" || len(m.Runs) != 0 || m.Reused {
		t.Errorf("accepted a damaged measurement: %+v", m)
	}
}

func TestFreshMeasurementCannotKeepAnUndeletableJournal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix directory permissions")
	}
	c := campaign{stage: &stage.Stage{WorkDir: t.TempDir()}}
	s, err := c.openStore()
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(s.journal)
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(parent, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := os.Mkdir(filepath.Join(parent, "probe"), 0o700); !errors.Is(err, os.ErrPermission) {
		t.Skip("the process can modify a read-only directory")
	}
	if _, err := c.openStore(); !errors.Is(err, os.ErrPermission) {
		t.Errorf("starting with a stale journal returned %v", err)
	}
	c.options.Resume = true
	if resumed, err := c.openStore(); err != nil || resumed.journal != s.journal {
		t.Errorf("resuming the existing journal returned %q, %v", resumed.journal, err)
	}
}
