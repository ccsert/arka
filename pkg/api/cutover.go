package api

import "time"

type VerifyMigrationRequest struct {
	SourceRepoName   string `json:"sourceRepoName" required:"true" minLength:"1"`
	TargetRepoID     string `json:"targetRepoId" required:"true" format:"uuid"`
	ShadowReadSample int    `json:"shadowReadSample,omitempty" minimum:"0" maximum:"100" doc:"Sample up to N digest-matched assets for live byte/SHA-256 shadow-read parity check"`
	MaxDiffItems     int    `json:"maxDiffItems,omitempty" minimum:"1" maximum:"200" default:"50"`
	AllowExtraInArka *bool  `json:"allowExtraInArka,omitempty" doc:"When true (default), additional assets in Arka do not fail readiness"`
}

type MigrationChecksumMismatch struct {
	Path        string `json:"path"`
	Algorithm   string `json:"algorithm" enum:"sha256,sha1,md5,size"`
	RemoteValue string `json:"remoteValue"`
	LocalValue  string `json:"localValue"`
}

type ShadowReadFailure struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type MigrationParityBlocker struct {
	Code   string `json:"code" enum:"source_inventory_incomplete,source_digest_missing,byte_read_failed,target_asset_missing,checksum_mismatch,extra_target_asset"`
	Count  int64  `json:"count" doc:"Number of occurrences of this blocker"`
	Path   string `json:"path,omitempty" doc:"Path from the first occurrence, when applicable"`
	Detail string `json:"detail"`
}

type VerifyMigrationResponse struct {
	SourceID              string                      `json:"sourceId" format:"uuid"`
	SourceName            string                      `json:"sourceName"`
	SourceRepoName        string                      `json:"sourceRepoName"`
	TargetRepoID          string                      `json:"targetRepoId" format:"uuid"`
	TargetRepoName        string                      `json:"targetRepoName"`
	Format                string                      `json:"format"`
	Blockers              []MigrationParityBlocker    `json:"blockers" doc:"Evidence gaps and mismatches that block cutover, grouped by code"`
	ByteVerifiedCount     int64                       `json:"byteVerifiedCount" doc:"Matched assets verified by reading both streams because the source had no supported digest"`
	ReadyForCutover       bool                        `json:"readyForCutover"`
	TotalRemote           int64                       `json:"totalRemote"`
	TotalLocal            int64                       `json:"totalLocal"`
	SkippedGeneratedCount int64                       `json:"skippedGeneratedCount"`
	Matched               int64                       `json:"matched"`
	MissingCount          int64                       `json:"missingCount"`
	MissingSample         []string                    `json:"missingSample"`
	ChecksumMismatchCount int64                       `json:"checksumMismatchCount"`
	ChecksumMismatches    []MigrationChecksumMismatch `json:"checksumMismatches"`
	ExtraInArkaCount      int64                       `json:"extraInArkaCount"`
	ExtraSample           []string                    `json:"extraSample"`
	ShadowReadChecked     int                         `json:"shadowReadChecked"`
	ShadowReadPassed      int                         `json:"shadowReadPassed"`
	ShadowReadFailed      int                         `json:"shadowReadFailed"`
	ShadowReadFailures    []ShadowReadFailure         `json:"shadowReadFailures"`
	DurationMs            int64                       `json:"durationMs"`
	VerifiedAt            time.Time                   `json:"verifiedAt"`
}

type MigrationPreflightResponse struct {
	Reachable                  bool     `json:"reachable"`
	Server                     string   `json:"server,omitempty"`
	Version                    string   `json:"version,omitempty"`
	RepositoriesReadable       bool     `json:"repositoriesReadable"`
	RepositorySettingsReadable bool     `json:"repositorySettingsReadable"`
	SecurityAPIReadable        bool     `json:"securityApiReadable"`
	HostedCount                int      `json:"hostedCount"`
	ProxyCount                 int      `json:"proxyCount"`
	GroupCount                 int      `json:"groupCount"`
	OtherTypeCount             int      `json:"otherTypeCount"`
	SupportedCount             int      `json:"supportedCount"`
	UnsupportedCount           int      `json:"unsupportedCount"`
	Warnings                   []string `json:"warnings"`
}
