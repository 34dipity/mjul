package cli

import (
	"bytes"
	"io"
	"runtime/debug"
	"testing"
)

func TestVersionUsesTheDistributionOrTheMainModuleVersion(t *testing.T) {
	original := distributionVersion
	t.Cleanup(func() { distributionVersion = original })
	module := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		module = info.Main.Version
	}
	for _, tc := range []struct{ distribution, want string }{
		{"", module}, {"v1.2.3-rc.1", "v1.2.3-rc.1"},
	} {
		distributionVersion = tc.distribution
		var out bytes.Buffer
		if code := Execute(t.Context(), t.TempDir(), []string{"version"}, &out, io.Discard); code != 0 || out.String() != "mjul "+tc.want+"\n" {
			t.Errorf("distribution version %q printed %q with exit %d", tc.distribution, out.String(), code)
		}
	}
}

func TestModuleVersionFallsBackOnlyWhenBuildMetadataIsUnavailable(t *testing.T) {
	info := &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}
	if got := moduleVersion(info, true); got != "v1.2.3" {
		t.Errorf("installed module version = %q", got)
	}
	for _, got := range []string{moduleVersion(nil, false), moduleVersion(&debug.BuildInfo{}, true)} {
		if got != "(devel)" {
			t.Errorf("local development version = %q", got)
		}
	}
}
