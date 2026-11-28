package buildinfo

import (
	"runtime/debug"
	"testing"
)

func TestCurrentUsesInjectedBuildInfo(t *testing.T) {
	previous := Info{Version: Version, Commit: Commit, BuildDate: BuildDate}
	t.Cleanup(func() { Version, Commit, BuildDate = previous.Version, previous.Commit, previous.BuildDate })
	want := Info{Version: "1.0.0-rc.1", Commit: "9156fd46", BuildDate: "2026-11-28T00:00:00Z"}
	Version, Commit, BuildDate = want.Version, want.Commit, want.BuildDate
	if got := Current(); got != want {
		t.Fatalf("Current() = %+v, want %+v", got, want)
	}
}

func TestBuildInfoFallback(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build *debug.BuildInfo
		want  Info
	}{
		{"unavailable", nil, Info{Version: "dev"}},
		{"development", &debug.BuildInfo{
			Main:     debug.Module{Version: "(devel)"},
			Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "9156fd46"}, {Key: "vcs.time", Value: "2026-11-27T00:00:00Z"}},
		}, Info{Version: "dev", Commit: "9156fd46"}},
		{"module", &debug.BuildInfo{Main: debug.Module{Version: "v1.0.0"}}, Info{Version: "v1.0.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolve(Info{}, tc.build); got != tc.want {
				t.Fatalf("resolve() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
