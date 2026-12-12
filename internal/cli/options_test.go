package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/P4suta/mjul/internal/core/catalog"
)

func TestMain(m *testing.M) {
	keys, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		panic(err)
	}
	for key := range strings.FieldsSeq(string(keys)) {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
	m.Run()
}

func TestConfigurationIsStrictAndFlagsWin(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "mjul.toml")
	if err := os.WriteFile(file, []byte("workers = 2\nprofile = 'strong'\nmin-score = '82.50'\nexclude = ['vendor/**']\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts, _, err := options(t.Context(), dir, []string{"--workers", "1", "--mutant", "0123456789abcdef", "./p", "--", "-custom=value"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Workers != 1 || !opts.Operators.Has(catalog.Bitwise) || opts.Threshold.String() != "82.50%" || opts.Files.Admits("vendor/p.go") || len(opts.TestArgs) != 1 || len(opts.Patterns) != 1 {
		t.Errorf("decoded configuration and flags: %+v", opts)
	}
	if err := os.WriteFile(file, []byte("workres = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := options(t.Context(), dir, nil); err == nil {
		t.Error("unknown TOML key passed")
	}
}

func TestUnreadableConfigurationIsReportedBeforeDefaultOptionsApply(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "mjul.toml")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := options(t.Context(), root, nil); err == nil {
		t.Error("accepted an unreadable configuration file")
	}
}

func TestMemoryAcceptsPositiveByteCountsWithoutOverflow(t *testing.T) {
	for input, want := range map[string]uint64{
		"1": 1, "12B": 12, "3KiB": 3 << 10, "2MiB": 2 << 20, "1GiB": 1 << 30,
		"18446744073709551615B": ^uint64(0), "17179869183GiB": 17179869183 << 30,
	} {
		if got, err := memoryBytes(input); err != nil || got != want {
			t.Errorf("memoryBytes(%q) = %d, %v, want %d", input, got, err, want)
		}
	}
	for _, input := range []string{"0", "0GiB", "-1", "1MB", "GiB", "18446744073709551616B", "17179869184GiB", "18014398509481984KiB"} {
		if _, err := memoryBytes(input); err == nil {
			t.Errorf("accepted invalid memory limit %q", input)
		}
	}
}

func TestOptionsSeparatePackagesFlagsAndTestArguments(t *testing.T) {
	dir := t.TempDir()
	opts, output, err := options(t.Context(), dir, []string{
		"./a", "--workers=1", "./b", "--no-cache", "--test-selection=package",
		"--tags", "unix,fast", "--tags=integration", "--timeout=17ms", "--format=html",
		"--operator=bitwise", "--", "-test.count=2", "--custom=value",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opts.Patterns, []string{"./a", "./b"}) || !slices.Equal(opts.TestArgs, []string{"-test.count=2", "--custom=value"}) ||
		!opts.NoCache || !opts.PackageTests || opts.Workers != 1 || opts.Limit != 17*time.Millisecond || !slices.Equal(output.Formats, []string{"html"}) {
		t.Fatalf("parsed options = %+v, outputs = %+v", opts, output)
	}
	want := []string{"--profile", "default", "--shard", "1/1", "--no-cache", "--resume=false", "--test-selection", "package", "--timeout", "17ms", "--workers", "1", "--operator", "bitwise", "--tags", "unix,fast,integration", "./a", "./b", "--", "-test.count=2", "--custom=value"}
	if !slices.Equal(opts.Reproduce, want) {
		t.Errorf("reproduction arguments = %q, want %q", opts.Reproduce, want)
	}
}

func TestComparisonChangesOutputAndLeavesReproductionArgumentsAlone(t *testing.T) {
	opts, output, err := options(t.Context(), t.TempDir(), []string{"--compare", "previous report.json", "."})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--profile", "default", "--shard", "1/1", "--no-cache", "--resume=false", "."}
	if output.Compare != "previous report.json" || !slices.Equal(opts.Reproduce, want) {
		t.Errorf("comparison %q, reproduction %q", output.Compare, opts.Reproduce)
	}
}

func TestOptionsRejectEachInvalidValue(t *testing.T) {
	dir := t.TempDir()
	for _, arg := range []string{"--workers", "--workers=0", "--workers=-1", "--workers=x", "--unexpected", "--test-selection=other", "--timeout=0", "--timeout=-1s", "--timeout=bad", "--timeout=4611686018427387904ns", "--profile=bad", "--operator=bad", "--exclude-operator=bad", "--format=bad", "--format=html,", "--include=../foo", "--mutant=bad", "--shard=2/1", "--min-score=101"} {
		if _, _, err := options(t.Context(), dir, []string{arg}); err == nil {
			t.Errorf("accepted %s", arg)
		}
	}
	if _, _, err := options(t.Context(), dir, []string{"--operator=bitwise", "--exclude-operator=bitwise"}); err == nil {
		t.Error("accepted an operator as both included and excluded")
	}
}

func TestReproductionKeepsTheTestEnvironmentAndMeasuresAgain(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mjul.toml"), []byte("include = ['root/**']\nexclude = ['pkg/**']\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	input := []string{"--include", "pkg/**,extra/**", "--include", "cmd/**", "--exclude", "pkg/gen/**,extra/gen/**", "--exclude", "cmd/gen/**", "--memory", "7MiB", "--timeout", "12s", "--copy-root", "../data", "--test-selection", "package", "--workers", "1", "./pkg", "--", "-test.count=4"}
	original, _, err := options(t.Context(), dir, input)
	if err != nil {
		t.Fatal(err)
	}
	rerun, _, err := options(t.Context(), dir, append([]string{"--mutant", "0123456789abcdef"}, original.Reproduce...))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{"pkg/p.go": true, "extra/p.go": true, "cmd/p.go": true, "root/p.go": false, "pkg/gen/p.go": false, "extra/gen/p.go": false, "cmd/gen/p.go": false} {
		if original.Files.Admits(path) != want || rerun.Files.Admits(path) != want {
			t.Errorf("reproduction changed the selection of %s: %q", path, original.Reproduce)
		}
	}
	if rerun.Limit != original.Limit || rerun.Memory != original.Memory || rerun.CopyRoot != original.CopyRoot || rerun.PackageTests != original.PackageTests || rerun.Workers != original.Workers ||
		!slices.Equal(rerun.Patterns, original.Patterns) || !slices.Equal(rerun.TestArgs, original.TestArgs) || !rerun.NoCache || rerun.Resume {
		t.Fatalf("reproduction changed the execution settings: %q", original.Reproduce)
	}
}

func TestSinceDoesNotWriteToTheRepositoryThatInvokedTheHook(t *testing.T) {
	outer := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const fixture = "TestSinceUsesRelativeChangedLinesAndUntrackedFiles"
	cmd := exec.CommandContext(t.Context(), exe, "-test.v", "-test.run=^"+fixture+"$")
	cmd.Env = append(os.Environ(), "GIT_DIR="+filepath.Join(outer, ".git"),
		"GIT_WORK_TREE="+outer, "GIT_INDEX_FILE="+filepath.Join(outer, "index"))
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "--- PASS: "+fixture) {
		t.Errorf("Git fixture failed under the hook environment: %v\n%s", err, output)
	}
	if files, err := os.ReadDir(outer); err != nil || len(files) != 0 {
		t.Errorf("the fixture changed the hook repository: %v, %v", files, err)
	}
}

func TestSinceUsesRelativeChangedLinesAndUntrackedFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v, %s", args[0], err, output)
		}
	}
	dir := filepath.Join(root, "pkg")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(file, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "--quiet")
	git("config", "diff.noprefix", "true")
	git("config", "diff.digest.textconv", "git hash-object")
	write(".gitattributes", "*.go diff=digest\n")
	write("pkg/name.go", "package p\nvar a = 1\nvar b = 2\n")
	write(".gitignore", "ignored.go\n")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--quiet", "-m", "test: add the baseline")
	write("pkg/name.go", "package p\nvar a = 3\nvar b = 2\n")
	write("pkg/extra file.go", "package p\n")
	write("pkg/ignored.go", "package p\n")
	write("outside.go", "package other\n")
	opts, _, err := options(t.Context(), dir, []string{"--since", "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	c := opts.Changes
	if c == nil || !c.Touches("name.go", 2, 2) || c.Touches("name.go", 1, 1) || c.Touches("name.go", 3, 3) ||
		!c.Touches("extra file.go", 1, 1) || c.Touches("ignored.go", 1, 1) || c.Touches("outside.go", 1, 1) || c.Touches("", 1, 1) {
		t.Fatalf("unexpected changed lines from the package directory: %+v", c)
	}
	var failed *exec.ExitError
	if _, _, err := options(t.Context(), dir, []string{"--since", "no-such-revision"}); !errors.As(err, &failed) || !strings.Contains(err.Error(), "git rev-parse:") {
		t.Errorf("unknown revision lost its original diagnostic: %v", err)
	}
	broken := filepath.Join(t.TempDir(), "invalid-index")
	if err := os.WriteFile(broken, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_INDEX_FILE", broken)
	_, err = changes(t.Context(), dir, "HEAD")
	if !errors.As(err, &failed) || !strings.Contains(err.Error(), "git -c:") || len(failed.Stderr) == 0 {
		t.Errorf("failed Git diff lost its original diagnostic: %v", err)
	}
}

func TestOptionsOverrideLimitsAndExclusionsAndAllowAnInitialSeparator(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mjul.toml"), []byte("exclude = ['old/**']\nmin-score = 51\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts, _, err := options(t.Context(), dir, []string{"--memory=7MiB", "--min-score=87.65", "--exclude=gen/**", "--timeout=4611686018427387903ns", "--resume", "./cmd"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Memory != 7<<20 || opts.Limit != 1<<62-1 || opts.Threshold.String() != "87.65%" ||
		!opts.Files.Admits("old/main.go") || opts.Files.Admits("gen/main.go") || !opts.Resume || !slices.Equal(opts.Patterns, []string{"./cmd"}) {
		t.Errorf("lost an explicit argument: %+v", opts)
	}
	args := []string{"-test.count=1", "--workers", "x"}
	opts, _, err = options(t.Context(), dir, append([]string{"--"}, args...))
	if err != nil || len(opts.Patterns) != 0 || !slices.Equal(opts.TestArgs, args) {
		t.Errorf("leading separator: %+v, %v", opts, err)
	}
	for _, flag := range []string{"--tags=a,,b", "--memory=0", "--memory=abc", "--exclude=../x"} {
		if _, _, err := options(t.Context(), dir, []string{flag}); err == nil {
			t.Errorf("accepted %q", flag)
		}
	}
}

func TestConfigurationReportsTheIndexOfEachSuppression(t *testing.T) {
	dir := t.TempDir()
	const config = "[[suppress]]\nfiles = ['one.go']\nreason = 'first'\n[[suppress]]\nfiles = ['two.go']\n"
	if err := os.WriteFile(filepath.Join(dir, "mjul.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := options(t.Context(), dir, nil); err == nil || !strings.Contains(err.Error(), "suppression #2") {
		t.Errorf("wrong invalid setting: %v", err)
	}
}

func TestOptionsReportAnUnavailableUserCacheDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"XDG_CACHE_HOME", "HOME", "LocalAppData"} {
		t.Setenv(key, "")
	}
	if _, err := os.UserCacheDir(); err == nil {
		t.Skip("the platform provides a cache directory without the user environment")
	}
	if _, _, err := options(t.Context(), dir, nil); err == nil {
		t.Error("accepted options without a cache directory")
	}
}

func TestOptionsKeepTheRejectedProfileAndOperatorNames(t *testing.T) {
	dir := t.TempDir()
	_, _, err := options(t.Context(), dir, []string{"--profile=absent"})
	var profile *catalog.UnknownProfileError
	if !errors.As(err, &profile) || profile.Name != "absent" {
		t.Errorf("unknown profile: %v", err)
	}
	for _, flag := range []string{"--operator", "--exclude-operator"} {
		_, _, err = options(t.Context(), dir, []string{flag, "arithmetic,missing"})
		var operator *catalog.UnknownOperatorError
		if !errors.As(err, &operator) || operator.Name != "missing" {
			t.Errorf("%s rejected the wrong operator: %v", flag, err)
		}
	}
}

func TestSinceRejectsIncompleteChangeInformation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test requires a POSIX shell")
	}
	const git = `#!/bin/sh
case "$1" in
	rev-parse) echo abc123 ;;
	-c) printf '%s' "$MJUL_TEST_DIFF" ;;
	ls-files) echo "index unavailable" >&2; exit 7 ;;
	*) exit 2 ;;
esac
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(git), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("MJUL_TEST_DIFF", "diff --git a/p.go b/p.go\n+++ b/p.go\n@@ -1 +1 @@\n-old\n")
	if _, err := changes(t.Context(), dir, "HEAD"); err == nil || !strings.Contains(err.Error(), "the diff ends inside a hunk") {
		t.Errorf("truncated diff returned %v", err)
	}
	t.Setenv("MJUL_TEST_DIFF", "")
	var failed *exec.ExitError
	if _, err := changes(t.Context(), dir, "HEAD"); !errors.As(err, &failed) || failed.ExitCode() != 7 || !strings.Contains(err.Error(), "index unavailable") {
		t.Errorf("failed untracked file query returned %v", err)
	}
}
