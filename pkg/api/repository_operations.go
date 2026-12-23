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
type AssetDeleteImpact struct {
	Path            string          `json:"path"`
	SHA256          string          `json:"sha256"`
	SizeBytes       int64           `json:"sizeBytes"`
	Detailed        bool            `json:"detailed" doc:"Only platform admins can see relationships and file holds"`
	Held            bool            `json:"held"`
	OtherPaths      int64           `json:"otherPaths" doc:"Other paths referencing this blob in the same repository"`
	Siblings        int64           `json:"siblings" doc:"Other files associated with this artifact version"`
	NamedReferences int64           `json:"namedReferences" doc:"Other named references to this blob, including any also selected for deletion"`
	RelatedPaths    []string        `json:"relatedPaths" nullable:"false" doc:"Up to ten other paths, named references first"`
	Items           []AssetBuildUse `json:"items" nullable:"false" doc:"Up to twenty recorded build relationships"`
	Total           int64           `json:"total"`
}
