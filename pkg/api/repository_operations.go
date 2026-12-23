package api

import "time"

type ProxyDiagnosticsInput struct {
	ID string `path:"id" format:"uuid"`
}
type ProxyObservation struct {
	At         time.Time `json:"at"`
	DurationMS int64     `json:"durationMs"`
	Status     int       `json:"status" doc:"Zero when no HTTP response was received"`
	Reason     string    `json:"reason,omitempty" enum:"offline,blocked,policy,timeout,dns,certificate,connection,credentials,rateLimit,missing,unsupported,server,request,redirect"`
}
type ProxyDiagnostics struct {
	Since        *time.Time        `json:"since,omitempty" doc:"First observation on this instance, reset on restart or eviction"`
	Hits         int64             `json:"hits"`
	Misses       int64             `json:"misses"`
	Missing      int64             `json:"missing"`
	NegativeHits int64             `json:"negativeHits"`
	Revalidated  int64             `json:"revalidated"`
	Stale        int64             `json:"stale"`
	Errors       int64             `json:"errors"`
	Blocked      int64             `json:"blocked"`
	Last         *ProxyObservation `json:"last,omitempty"`
	Failure      *ProxyObservation `json:"failure,omitempty"`
	Probe        *ProxyObservation `json:"probe,omitempty"`
}
type AssetDeleteImpactInput struct {
	ID      string `path:"id" format:"uuid"`
	Path    string `query:"path" doc:"Exact stored path, or supply subject and name instead"`
	Subject string `query:"subject"`
	Name    string `query:"name"`
}
type AssetBuildUse struct {
	BuildID string `json:"buildId" format:"uuid"`
	Name    string `json:"name"`
	Number  string `json:"number"`
	Kind    string `json:"kind" enum:"output,dependency,promotion"`
}
type DirectReferences struct {
	Complete  bool     `json:"complete" doc:"False when unavailable, unsupported or above the 1 MiB preview limit"`
	Manifests int      `json:"manifests"`
	Layers    int      `json:"layers"`
	Blobs     int      `json:"blobs" doc:"Other blobs including configuration"`
	Subject   string   `json:"subject,omitempty"`
	Digests   []string `json:"digests,omitempty" doc:"First ten direct descriptors in manifest, layer, then blob order"`
}

type ReferenceGraph struct {
	Topology           *ReferenceTopology `json:"topology,omitempty"`
	Complete           bool               `json:"complete" doc:"False for incomplete, unavailable or truncated inventories"`
	Manifests          int                `json:"manifests" doc:"Distinct manifest digests per image, including roots"`
	Layers             int                `json:"layers"`
	Blobs              int                `json:"blobs" doc:"Distinct configuration and other non-layer blobs"`
	Referrers          int                `json:"referrers" doc:"Related manifests with a subject. Does not verify signatures."`
	Missing            int                `json:"missing"`
	FirstMissing       string             `json:"firstMissing,omitempty"`
	SharedBlobs        int64              `json:"sharedBlobs" doc:"Layer and other blob objects referenced by other repositories"`
	SharedRepositories int64              `json:"sharedRepositories"`
}
type AssetDeleteImpact struct {
	Dependencies          *ReferenceGraph   `json:"dependencies,omitempty"`
	Direct                *DirectReferences `json:"direct,omitempty" doc:"Direct references declared by a named object, without traversing child content"`
	SharedRepositories    int64             `json:"sharedRepositories,omitempty" doc:"Other repositories referencing this physical blob"`
	SharedPaths           int64             `json:"sharedPaths,omitempty" doc:"References in other repositories, not dependency edges"`
	SharedRepositoryNames []string          `json:"sharedRepositoryNames,omitempty" doc:"Up to ten other repositories referencing this blob, admin only"`
	RecoveryDays          int               `json:"recoveryDays,omitempty" doc:"Send this period with the reviewed deletion to require a recoverable batch"`
	Path                  string            `json:"path"`
	SHA256                string            `json:"sha256"`
	SizeBytes             int64             `json:"sizeBytes"`
	Detailed              bool              `json:"detailed" doc:"Only platform admins can see relationships and file holds"`
	Held                  bool              `json:"held"`
	OtherPaths            int64             `json:"otherPaths" doc:"Other paths referencing this blob in the same repository"`
	Siblings              int64             `json:"siblings" doc:"Other files associated with this artifact version"`
	NamedReferences       int64             `json:"namedReferences" doc:"Other named references to this blob, including any also selected for deletion"`
	RelatedPaths          []string          `json:"relatedPaths" nullable:"false" doc:"Up to ten other paths, named references first"`
	Items                 []AssetBuildUse   `json:"items" nullable:"false" doc:"Up to twenty recorded build relationships"`
	Total                 int64             `json:"total"`
}

type ReferenceTopology struct {
	Items     []ReferenceNode `json:"items"`
	Total     int             `json:"total" doc:"Number of nodes included in this view"`
	Links     []ReferenceLink `json:"links"`
	Truncated bool            `json:"truncated" doc:"The view reached its display budget. This is independent of dependency verification."`
}
type ReferenceNode struct {
	Kind               string `json:"kind" enum:"tag,index,manifest,attachment,layer,config,blob"`
	Label              string `json:"label,omitempty"`
	Digest             string `json:"digest"`
	MediaType          string `json:"mediaType,omitempty"`
	SizeBytes          *int64 `json:"sizeBytes,omitempty"`
	Missing            bool   `json:"missing,omitempty"`
	SharedRepositories int64  `json:"sharedRepositories,omitempty" doc:"Other repositories with a live reference to this storage object"`
}
type ReferenceLink struct {
	Source int `json:"source" doc:"Zero-based source index in items"`
	Target int `json:"target" doc:"Zero-based target index in items"`
}
type AssetDependenciesInput struct {
	ID      string `path:"id" format:"uuid"`
	Subject string `query:"subject" required:"true" minLength:"1" maxLength:"255"`
	Name    string `query:"name" required:"true" minLength:"1" maxLength:"128"`
}
