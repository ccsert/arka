// Package wire defines the private protocol between Arka and its scanner.
package wire

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"
	"time"
)

const (
	ScanPath        = "/internal/scan"
	StatusPath      = "/internal/status"
	HealthPath      = "/healthz"
	ReadyPath       = "/readyz"
	DigestHeader    = "X-Arka-Scan-SHA256"
	FilenameHeader  = "X-Arka-Scan-Filename"
	MaxOutputBytes  = 16 << 20 // Per tool output.
	MaxReplyBytes   = 3*MaxOutputBytes + (1 << 20)
	Engine          = "syft+grype"
	SidecarDriver   = "sidecar"
	profileRevision = "v1:"
)

var suffix = regexp.MustCompile(`^\.[a-z0-9]{1,16}$`)

// InputName removes repository-specific paths from shared results while
// retaining the suffix that selects a cataloger or archive decoder.
func InputName(assetPath string) string {
	name := path.Base(assetPath)
	switch name {
	case "package.json", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock",
		"pnpm-lock.yaml", "requirements.txt", "Pipfile.lock", "poetry.lock", "pyproject.toml",
		"go.mod", "go.sum", "Cargo.lock", "composer.lock", "Gemfile.lock", "pom.xml":
		return name
	}
	name = strings.ToLower(name)
	for _, compound := range []string{".tar.gz", ".tar.bz2", ".tar.xz"} {
		if strings.HasSuffix(name, compound) {
			return "artifact" + compound
		}
	}
	if ext := path.Ext(name); suffix.MatchString(ext) {
		return "artifact" + ext
	}
	return "artifact"
}

func InputProfile(assetPath string) string { return profileRevision + InputName(assetPath) }

type Toolchain struct {
	SyftVersion  string    `json:"syftVersion"`
	GrypeVersion string    `json:"grypeVersion"`
	DBVersion    string    `json:"dbVersion"`
	DBSchema     string    `json:"dbSchema"`
	DBBuiltAt    time.Time `json:"dbBuiltAt"`
	DBReady      bool      `json:"dbReady"`
	DBAutoUpdate bool      `json:"dbAutoUpdate"`
}

func (t Toolchain) EngineVersion() string { return t.SyftVersion + "/" + t.GrypeVersion }

type Status struct {
	Toolchain
	Version            string `json:"version"`
	Reason             string `json:"reason,omitempty"`
	Ready              bool   `json:"ready"`
	Active             int    `json:"active"`
	MaxConcurrent      int    `json:"maxConcurrent"`
	QueueDepth         int    `json:"queueDepth"`
	MaxQueueDepth      int    `json:"maxQueueDepth"`
	DiskAvailableBytes int64  `json:"diskAvailableBytes"`
	DiskUsedBytes      int64  `json:"diskUsedBytes"`
	DiskReservedBytes  int64  `json:"diskReservedBytes"`
	DiskQuotaBytes     int64  `json:"diskQuotaBytes"`
	DiskReady          bool   `json:"diskReady"`
	QueueRejectedTotal uint64 `json:"queueRejectedTotal"`
	DiskRejectedTotal  uint64 `json:"diskRejectedTotal"`
}

type Finding struct {
	ID               string `json:"id"`
	Severity         string `json:"severity"`
	Package          string `json:"package"`
	InstalledVersion string `json:"installedVersion"`
	FixedVersion     string `json:"fixedVersion"`
	Title            string `json:"title"`
	URL              string `json:"url"`
}

type Result struct {
	Toolchain
	SHA256    string          `json:"sha256"`
	Profile   string          `json:"profile"`
	CycloneDX json.RawMessage `json:"cycloneDx"`
	SPDX      json.RawMessage `json:"spdx"`
	Findings  []Finding       `json:"findings"`
}

type Problem struct {
	Message string `json:"message"`
}
