// Package buildinfo reports the build metadata shared by Arka binaries.
package buildinfo

import "runtime/debug"

const DevelopmentVersion = "dev"

// Release builds set these strings with the Go linker's -X flag.
var (
	Version   string
	Commit    string
	BuildDate string
)

type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	BuildDate string `json:"buildDate,omitempty"`
}

// Current uses Go module and VCS metadata when release metadata is absent.
// Go does not record the build date, so it is only available when injected.
func Current() Info {
	build, _ := debug.ReadBuildInfo()
	return resolve(Info{Version: Version, Commit: Commit, BuildDate: BuildDate}, build)
}

func resolve(info Info, build *debug.BuildInfo) Info {
	if info.Version == "" {
		info.Version = DevelopmentVersion
		if build != nil && build.Main.Version != "" && build.Main.Version != "(devel)" {
			info.Version = build.Main.Version
		}
	}
	if info.Commit == "" && build != nil {
		for _, setting := range build.Settings {
			if setting.Key == "vcs.revision" {
				info.Commit = setting.Value
				break
			}
		}
	}
	return info
}
