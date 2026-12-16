package cli

import (
	"runtime/debug"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v0.1.0":  "0.1.0",
		"(devel)": "dev",
		"":        "dev",
		"v0.1.1-0.20261216000000-b49da3f5a2bf+dirty": "0.1.1-0.20261216000000-b49da3f5a2bf+dirty",
	} {
		if got := buildVersion(&debug.BuildInfo{Main: debug.Module{Version: in}}); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := buildVersion(nil); got != "dev" {
		t.Errorf("no build info: %q", got)
	}
}
