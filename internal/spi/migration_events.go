package spi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// RemoteRepository describes a repository discovered from an external MigrationSource (e.g. Nexus 3).
type RemoteRepository struct {
	Name        string
	Format      string // Normalized Arka format name (e.g. "maven", "raw", "npm")
	RawFormat   string // Source-native format name (e.g. "maven2", "docker")
	Type        string // "hosted", "proxy", "group"
	URL         string
	UpstreamURL string
	MemberNames []string // nil when topology settings are unavailable
	Public      *bool    // nil when the source does not report anonymous visibility
	Online      bool
	Supported   bool
	Unsupported string
}

// RemoteAsset describes a single downloadable asset discovered from an external source repository.
type RemoteAsset struct {
	Path         string
	ModifiedAt   *time.Time
	DownloadURL  string
	SourceFormat string
	ContentType  string
	SizeBytes    int64
	SizeKnown    bool `json:"-"` // Distinguishes a declared zero length from a missing size.
	SHA256       string
	SHA1         string
	MD5          string
}

// RemoteAssetPage is a paginated inventory slice from a MigrationSource.
type RemoteAssetPage struct {
	Items             []RemoteAsset
	ContinuationToken string
	InventoryMissing  bool
}

// MigrationSourceDriver abstracts an external artifact registry (Nexus 3, Artifactory, Harbor, ...).
type MigrationSourceDriver interface {
	Driver() string
	DisplayName() string
	TestConnection(ctx context.Context, src domain.MigrationSource) error
	ListRepositories(ctx context.Context, src domain.MigrationSource) ([]RemoteRepository, error)
	ListAssets(ctx context.Context, src domain.MigrationSource, remoteRepo string, continuationToken string) (RemoteAssetPage, error)
	DownloadAsset(ctx context.Context, src domain.MigrationSource, asset RemoteAsset) (io.ReadCloser, string, error)
}

// MigrationIncrementalDriver filters an inventory by an inclusive source timestamp.
// Continuation tokens retain the same ordering and meaning throughout one pass.
type MigrationIncrementalDriver interface {
	ListAssetsSince(context.Context, domain.MigrationSource, string, string, *time.Time) (RemoteAssetPage, error)
}

// MigrationSourceRegistry stores all registered MigrationSourceDrivers.
type MigrationSourceRegistry struct {
	mu      sync.RWMutex
	drivers map[string]MigrationSourceDriver
}

func NewMigrationSourceRegistry() *MigrationSourceRegistry {
	return &MigrationSourceRegistry{drivers: make(map[string]MigrationSourceDriver)}
}

func (r *MigrationSourceRegistry) MustRegister(d MigrationSourceDriver) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.drivers[d.Driver()]; exists {
		panic(fmt.Sprintf("migration source driver %q already registered", d.Driver()))
	}
	r.drivers[d.Driver()] = d
}

func (r *MigrationSourceRegistry) Get(driver string) (MigrationSourceDriver, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.drivers[driver]
	return d, ok
}

func (r *MigrationSourceRegistry) Drivers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.drivers))
	for k := range r.drivers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Event is a decoupled domain event emitted on the EventBus.
type Event struct {
	WebhookPersisted                     bool
	AuditPersisted                       bool
	RepositoryID, RepositoryName, Format string
	RepositoryIDs, Formats               []string
	ID                                   WebhookEventID
	Action                               string
	Actor                                string
	ResourceType                         string
	ResourceID                           string
	Outcome                              string
	RequestID                            string
	Detail                               json.RawMessage
	OccurredAt                           time.Time
}

// EventHandler consumes domain events (audit writer, webhooks, scanners, metrics).
type EventHandler func(ctx context.Context, ev Event)

// EventBus decouples producers from audit/webhook/scanning consumers.
type EventBus interface {
	Publish(ctx context.Context, ev Event)
	Subscribe(handler EventHandler)
}
