package core

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/spi"
)

type memStore struct {
	spi.Store

	mu      sync.Mutex
	repos   map[domain.RepoID]domain.Repository
	sources map[domain.MigrationSourceID]domain.MigrationSource
	jobs    map[domain.MigrationJobID]domain.MigrationJob
	blobs   map[string]domain.Blob
	assets  map[domain.RepoID]map[string]domain.Asset
	audits  []domain.AuditEvent
}

func newMemStore() *memStore {
	return &memStore{
		repos:   make(map[domain.RepoID]domain.Repository),
		sources: make(map[domain.MigrationSourceID]domain.MigrationSource),
		jobs:    make(map[domain.MigrationJobID]domain.MigrationJob),
		blobs:   make(map[string]domain.Blob),
		assets:  make(map[domain.RepoID]map[string]domain.Asset),
	}
}

func cloneRepo(r domain.Repository) domain.Repository {
	cp := r
	if r.Upstream != nil {
		u := *r.Upstream
		cp.Upstream = &u
	}
	if r.MemberIDs != nil {
		cp.MemberIDs = append([]domain.RepoID(nil), r.MemberIDs...)
	}
	return cp
}

func (s *memStore) CreateRepository(_ context.Context, repo domain.Repository) (domain.Repository, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.repos {
		if existing.Name == repo.Name {
			return domain.Repository{}, domain.Conflict("repository name already exists")
		}
	}
	now := time.Now().UTC()
	repo.CreatedAt = now
	repo.UpdatedAt = now
	s.repos[repo.ID] = cloneRepo(repo)
	return cloneRepo(repo), nil
}

func (s *memStore) GetRepository(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.repos[id]
	if !ok {
		return domain.Repository{}, domain.NotFound("repository not found")
	}
	return cloneRepo(r), nil
}

func (s *memStore) GetRepositoryByName(_ context.Context, name string) (domain.Repository, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.repos {
		if r.Name == name {
			return cloneRepo(r), nil
		}
	}
	return domain.Repository{}, domain.NotFound("repository not found")
}

func (s *memStore) PromoteRepositoryToHosted(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.repos[id]
	if !ok || r.Type != domain.RepoTypeProxy {
		return domain.Repository{}, domain.InvalidState("repository not found or is not a proxy repository")
	}
	r.Type = domain.RepoTypeHosted
	r.Upstream = nil
	r.UpdatedAt = time.Now().UTC()
	s.repos[id] = cloneRepo(r)
	return cloneRepo(r), nil
}

func (s *memStore) CreateMigrationSource(_ context.Context, src domain.MigrationSource) (domain.MigrationSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	src.CreatedAt = now
	src.UpdatedAt = now
	s.sources[src.ID] = src
	return src, nil
}

func (s *memStore) GetMigrationSource(_ context.Context, id domain.MigrationSourceID) (domain.MigrationSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src, ok := s.sources[id]
	if !ok {
		return domain.MigrationSource{}, domain.NotFound("migration source not found")
	}
	return src, nil
}

func (s *memStore) CreateMigrationJob(_ context.Context, job domain.MigrationJob) (domain.MigrationJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	job.CreatedAt = now
	job.UpdatedAt = now
	s.jobs[job.ID] = job
	return job, nil
}

func (s *memStore) GetMigrationJob(_ context.Context, id domain.MigrationJobID) (domain.MigrationJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return domain.MigrationJob{}, domain.NotFound("migration job not found")
	}
	return j, nil
}

func (s *memStore) UpdateMigrationJob(_ context.Context, job domain.MigrationJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[job.ID]; !ok {
		return domain.NotFound("migration job not found")
	}
	job.UpdatedAt = time.Now().UTC()
	s.jobs[job.ID] = job
	return nil
}

func (s *memStore) UpsertBlob(_ context.Context, blob domain.Blob) (domain.Blob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.blobs[blob.SHA256]; ok {
		return existing, nil
	}
	blob.CreatedAt = time.Now().UTC()
	s.blobs[blob.SHA256] = blob
	return blob, nil
}

func (s *memStore) UpsertAsset(_ context.Context, asset domain.Asset) (domain.Asset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.assets[asset.RepoID] == nil {
		s.assets[asset.RepoID] = make(map[string]domain.Asset)
	}
	now := time.Now().UTC()
	asset.CreatedAt = now
	asset.UpdatedAt = now
	s.assets[asset.RepoID][asset.Path] = asset
	return asset, nil
}

func (s *memStore) GetAssetByPath(_ context.Context, repoID domain.RepoID, path string) (domain.Asset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byPath := s.assets[repoID]
	if byPath == nil {
		return domain.Asset{}, domain.NotFound("asset not found")
	}
	a, ok := byPath[path]
	if !ok {
		return domain.Asset{}, domain.NotFound("asset not found")
	}
	return a, nil
}

func (s *memStore) ListAssets(_ context.Context, repoID domain.RepoID, prefix string, limit, offset int) ([]domain.Asset, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var assets []domain.Asset
	for _, asset := range s.assets[repoID] {
		if strings.HasPrefix(asset.Path, prefix) {
			assets = append(assets, asset)
		}
	}
	slices.SortFunc(assets, func(a, b domain.Asset) int { return strings.Compare(a.Path, b.Path) })
	if offset >= len(assets) {
		return nil, int64(len(assets)), nil
	}
	return assets[offset:min(len(assets), offset+limit)], int64(len(assets)), nil
}

func (s *memStore) InsertAuditEvent(_ context.Context, ev domain.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audits = append(s.audits, ev)
	return nil
}

func (s *memStore) auditEventsByAction(action string) []domain.AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.AuditEvent
	for _, ev := range s.audits {
		if ev.Action == action {
			out = append(out, ev)
		}
	}
	return out
}

func (s *memStore) repoCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.repos)
}

type memBlobStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemBlobStore() *memBlobStore {
	return &memBlobStore{data: make(map[string][]byte)}
}

func (b *memBlobStore) Driver() string { return "mem" }

func (b *memBlobStore) Put(_ context.Context, r io.Reader) (spi.BlobDigest, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	h256 := sha256.Sum256(raw)
	h1 := sha1.Sum(raw)
	hm := md5.Sum(raw)
	digest := spi.BlobDigest{
		SHA256:    hex.EncodeToString(h256[:]),
		SHA1:      hex.EncodeToString(h1[:]),
		MD5:       hex.EncodeToString(hm[:]),
		SizeBytes: int64(len(raw)),
	}
	b.mu.Lock()
	b.data[digest.SHA256] = raw
	b.mu.Unlock()
	return digest, nil
}

func (b *memBlobStore) Open(_ context.Context, sha256Hex string) (io.ReadCloser, error) {
	b.mu.Lock()
	raw, ok := b.data[sha256Hex]
	b.mu.Unlock()
	if !ok {
		return nil, domain.NotFound("blob not found")
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func (b *memBlobStore) Exists(_ context.Context, sha256Hex string) (bool, error) {
	b.mu.Lock()
	_, ok := b.data[sha256Hex]
	b.mu.Unlock()
	return ok, nil
}

func (b *memBlobStore) Delete(_ context.Context, sha256Hex string) error {
	b.mu.Lock()
	delete(b.data, sha256Hex)
	b.mu.Unlock()
	return nil
}

func (b *memBlobStore) Health(_ context.Context) error { return nil }

type stubFormatDriver struct {
	desc spi.FormatDescriptor
}

func (d *stubFormatDriver) Descriptor() spi.FormatDescriptor { return d.desc }
func (d *stubFormatDriver) ValidateConfig(json.RawMessage) error {
	return nil
}
func (d *stubFormatDriver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	clean := strings.TrimLeft(strings.TrimSpace(relPath), "/")
	if clean == "" {
		return "", nil, domain.InvalidInput("empty path")
	}
	return clean, nil, nil
}
func (d *stubFormatDriver) Serve(http.ResponseWriter, *http.Request, spi.ProtocolRequest, spi.Runtime) {
}
func (d *stubFormatDriver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	return rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        relPath,
		ContentType:    contentType,
		Body:           body,
		ExpectedSHA256: expectedSHA256,
	})
}
func (d *stubFormatDriver) ClientSnippets(string, domain.Repository) []spi.ClientSnippet { return nil }

type stubMigrationDriver struct {
	mu           sync.Mutex
	repos        []spi.RemoteRepository
	pagesByToken map[string]spi.RemoteAssetPage
	payloads     map[string][]byte
	seenTokens   []string
}

func (d *stubMigrationDriver) Driver() string      { return "nexus3" }
func (d *stubMigrationDriver) DisplayName() string { return "Stub Nexus 3" }
func (d *stubMigrationDriver) TestConnection(context.Context, domain.MigrationSource) error {
	return nil
}

func (d *stubMigrationDriver) ListRepositories(context.Context, domain.MigrationSource) ([]spi.RemoteRepository, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]spi.RemoteRepository, len(d.repos))
	copy(out, d.repos)
	return out, nil
}

func (d *stubMigrationDriver) ListAssets(_ context.Context, _ domain.MigrationSource, _ string, continuationToken string) (spi.RemoteAssetPage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seenTokens = append(d.seenTokens, continuationToken)
	page, ok := d.pagesByToken[continuationToken]
	if !ok {
		return spi.RemoteAssetPage{}, nil
	}
	return page, nil
}

func (d *stubMigrationDriver) DownloadAsset(_ context.Context, _ domain.MigrationSource, asset spi.RemoteAsset) (io.ReadCloser, string, error) {
	d.mu.Lock()
	raw, ok := d.payloads[asset.Path]
	d.mu.Unlock()
	if !ok {
		return nil, "", domain.NotFound("remote asset not found: " + asset.Path)
	}
	return io.NopCloser(bytes.NewReader(raw)), asset.ContentType, nil
}

func (d *stubMigrationDriver) recordedTokens() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, len(d.seenTokens))
	copy(out, d.seenTokens)
	return out
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func newWorkflowTestEnv(t *testing.T, migDrv *stubMigrationDriver) (*Kernel, *memStore, domain.Principal, domain.MigrationSource) {
	t.Helper()
	store := newMemStore()
	poolID := domain.NewPoolID()
	blobs := newMemBlobStore()

	formats := spi.NewFormatRegistry()
	formats.MustRegister(&stubFormatDriver{
		desc: spi.FormatDescriptor{
			Name:        "maven",
			DisplayName: "Maven",
			Capabilities: spi.FormatCapabilities{
				Hosted: true,
				Proxy:  true,
				Group:  true,
			},
		},
	})
	formats.MustRegister(&stubFormatDriver{
		desc: spi.FormatDescriptor{
			Name:        "raw",
			DisplayName: "Raw",
			Capabilities: spi.FormatCapabilities{
				Hosted: true,
				Proxy:  true,
			},
		},
	})
	formats.MustRegister(&stubFormatDriver{
		desc: spi.FormatDescriptor{
			Name:        "hostedonly",
			DisplayName: "Hosted Only",
			Capabilities: spi.FormatCapabilities{
				Hosted: true,
				Proxy:  false,
			},
		},
	})

	migDrivers := spi.NewMigrationSourceRegistry()
	if migDrv != nil {
		migDrivers.MustRegister(migDrv)
	}

	k := NewKernel(KernelOptions{
		Store:            store,
		Formats:          formats,
		BlobStores:       spi.NewBlobStoreRegistry(),
		MigrationDrivers: migDrivers,
		Auth:             auth.NewService(store, "test-secret", time.Hour),
		Events:           events.NewBus(),
		BaseURL:          "http://localhost:8080",
		DefaultPoolID:    poolID,
		DefaultBlobStore: blobs,
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = k.Shutdown(ctx)
	})

	admin := domain.Principal{
		UserID:        domain.NewUserID(),
		Username:      "admin",
		Role:          domain.RoleAdmin,
		Authenticated: true,
		AuthMethod:    "token",
	}

	src, err := store.CreateMigrationSource(context.Background(), domain.MigrationSource{
		ID:          domain.NewMigrationSourceID(),
		Name:        "legacy-nexus",
		Driver:      "nexus3",
		BaseURL:     "https://nexus.internal:8081",
		Username:    "mig-bot",
		Password:    "s3cret-pass",
		BearerToken: "tok-xyz",
	})
	if err != nil {
		t.Fatalf("seed migration source: %v", err)
	}

	return k, store, admin, src
}

func TestProvisionFromMigrationSource_HostedAndIdempotentSkip(t *testing.T) {
	ctx := context.Background()
	migDrv := &stubMigrationDriver{
		repos: []spi.RemoteRepository{
			{Name: "maven-releases", Format: "maven", RawFormat: "maven2", Type: "hosted", URL: "https://nexus.internal:8081/repository/maven-releases", Online: true},
			{Name: "raw-artifacts", Format: "raw", RawFormat: "raw", Type: "hosted", URL: "https://nexus.internal:8081/repository/raw-artifacts", Online: true},
			{Name: "docker-local", Format: "oci", RawFormat: "docker", Type: "hosted", URL: "https://nexus.internal:8081/repository/docker-local", Online: true},
			{Name: "mystery-repo", Format: "", RawFormat: "bower", Type: "hosted", Online: true},
		},
	}
	k, store, admin, src := newWorkflowTestEnv(t, migDrv)

	// Non-admin must be rejected.
	member := domain.Principal{UserID: domain.NewUserID(), Username: "dev", Role: domain.RoleMember, Authenticated: true}
	if _, err := k.ProvisionFromMigrationSource(ctx, member, ProvisionFromSourceInput{SourceID: src.ID}); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("expected forbidden for member, got %v", err)
	}

	// Invalid mode must be rejected.
	if _, err := k.ProvisionFromMigrationSource(ctx, admin, ProvisionFromSourceInput{SourceID: src.ID, Mode: "mirror"}); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("expected invalid_input for bad mode, got %v", err)
	}

	// Pre-create one repo to verify idempotent skipped_existing.
	existingRepo, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{
		Name:   "mig-raw-artifacts",
		Format: "raw",
		Type:   domain.RepoTypeHosted,
	})
	if err != nil {
		t.Fatalf("pre-create repo: %v", err)
	}

	// Default mode ("") should act as "hosted".
	res, err := k.ProvisionFromMigrationSource(ctx, admin, ProvisionFromSourceInput{
		SourceID:      src.ID,
		NamePrefix:    "mig-",
		AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("ProvisionFromMigrationSource failed: %v", err)
	}

	if res.Mode != ProvisionModeHosted {
		t.Fatalf("expected mode %q, got %q", ProvisionModeHosted, res.Mode)
	}
	if res.Created != 1 || res.Skipped != 1 || res.Unsupported != 2 || res.Failed != 0 {
		t.Fatalf("unexpected counts: %+v", res)
	}
	if len(res.Items) != 4 {
		t.Fatalf("expected 4 items, got %d", len(res.Items))
	}

	if res.Items[0].Outcome != "created" || res.Items[0].TargetRepoName != "mig-maven-releases" || res.Items[0].RepoID.IsZero() {
		t.Fatalf("unexpected item[0]: %+v", res.Items[0])
	}
	createdRepo, err := store.GetRepository(ctx, res.Items[0].RepoID)
	if err != nil {
		t.Fatalf("get created repo: %v", err)
	}
	if createdRepo.Type != domain.RepoTypeHosted || !createdRepo.AnonymousRead || createdRepo.Upstream != nil {
		t.Fatalf("unexpected created repo fields: %+v", createdRepo)
	}

	if res.Items[1].Outcome != "skipped_existing" || res.Items[1].RepoID != existingRepo.ID {
		t.Fatalf("expected item[1] skipped_existing with ID %s, got %+v", existingRepo.ID, res.Items[1])
	}
	if res.Items[2].Outcome != "unsupported" || res.Items[3].Outcome != "unsupported" {
		t.Fatalf("expected items[2..3] unsupported, got %+v / %+v", res.Items[2], res.Items[3])
	}

	audits := store.auditEventsByAction("migration_source.provision")
	if len(audits) != 1 {
		t.Fatalf("expected 1 provision audit event, got %d", len(audits))
	}
	var detail migrationProvisionAuditDetail
	if err := json.Unmarshal(audits[0].Detail, &detail); err != nil {
		t.Fatalf("unmarshal audit detail: %v", err)
	}
	if detail.Mode != ProvisionModeHosted || detail.Created != 1 || detail.Skipped != 1 || detail.Unsupported != 2 || detail.DryRun {
		t.Fatalf("unexpected audit detail: %+v", detail)
	}
}

func TestProvisionFromMigrationSource_PullThroughProxyAndFilter(t *testing.T) {
	ctx := context.Background()
	migDrv := &stubMigrationDriver{
		repos: []spi.RemoteRepository{
			{Name: "maven-central", Format: "maven", RawFormat: "maven2", Type: "proxy", URL: "https://nexus.internal:8081/repository/maven-central/", Online: true},
			{Name: "raw-releases", Format: "raw", RawFormat: "raw", Type: "hosted", URL: "", Online: true}, // tests BaseURL fallback
			{Name: "hosted-only-repo", Format: "hostedonly", RawFormat: "hostedonly", Type: "hosted", URL: "https://nexus.internal:8081/repository/hosted-only-repo", Online: true},
			{Name: "maven-ignored", Format: "maven", RawFormat: "maven2", Type: "hosted", URL: "https://nexus.internal:8081/repository/maven-ignored", Online: true},
		},
	}
	k, store, admin, src := newWorkflowTestEnv(t, migDrv)

	res, err := k.ProvisionFromMigrationSource(ctx, admin, ProvisionFromSourceInput{
		SourceID:        src.ID,
		Mode:            ProvisionModePullThroughProxy,
		RepoNames:       []string{"maven-central", "raw-releases", "hosted-only-repo"},
		CacheTTLSeconds: 7200,
		AnonymousRead:   true,
	})
	if err != nil {
		t.Fatalf("ProvisionFromMigrationSource pull_through_proxy failed: %v", err)
	}

	if res.Created != 2 || res.Unsupported != 1 || res.Skipped != 0 || res.Failed != 0 {
		t.Fatalf("unexpected result summary: %+v", res)
	}
	if len(res.Items) != 3 {
		t.Fatalf("expected 3 filtered items (maven-ignored excluded), got %d", len(res.Items))
	}

	mavenRepo, err := store.GetRepositoryByName(ctx, "maven-central")
	if err != nil {
		t.Fatalf("lookup maven-central: %v", err)
	}
	if mavenRepo.Type != domain.RepoTypeProxy || mavenRepo.Upstream == nil {
		t.Fatalf("expected proxy repo with upstream, got %+v", mavenRepo)
	}
	if mavenRepo.Upstream.URL != "https://nexus.internal:8081/repository/maven-central" ||
		!mavenRepo.Upstream.PullThroughPersist ||
		mavenRepo.Upstream.Username != src.Username ||
		mavenRepo.Upstream.Password != src.Password ||
		mavenRepo.Upstream.BearerToken != src.BearerToken ||
		mavenRepo.Upstream.CacheTTLSeconds != 7200 {
		t.Fatalf("unexpected upstream config: %+v", mavenRepo.Upstream)
	}

	rawRepo, err := store.GetRepositoryByName(ctx, "raw-releases")
	if err != nil {
		t.Fatalf("lookup raw-releases: %v", err)
	}
	if rawRepo.Upstream == nil || rawRepo.Upstream.URL != "https://nexus.internal:8081/repository/raw-releases" || !rawRepo.Upstream.PullThroughPersist {
		t.Fatalf("expected fallback upstream URL with PullThroughPersist=true, got %+v", rawRepo.Upstream)
	}

	if res.Items[2].Outcome != "unsupported" {
		t.Fatalf("expected hostedonly format to be unsupported in proxy mode, got %+v", res.Items[2])
	}
	if _, err := store.GetRepositoryByName(ctx, "maven-ignored"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("expected maven-ignored not to be created, got err=%v", err)
	}
}

func TestProvisionFromMigrationSource_DryRunWritesNothing(t *testing.T) {
	ctx := context.Background()
	migDrv := &stubMigrationDriver{
		repos: []spi.RemoteRepository{
			{Name: "maven-releases", Format: "maven", RawFormat: "maven2", Type: "hosted", URL: "https://nexus.internal:8081/repository/maven-releases", Online: true},
			{Name: "raw-existing", Format: "raw", RawFormat: "raw", Type: "hosted", URL: "https://nexus.internal:8081/repository/raw-existing", Online: true},
			{Name: "docker-unsupported", Format: "", RawFormat: "docker", Type: "hosted", Online: true},
		},
	}
	k, store, admin, src := newWorkflowTestEnv(t, migDrv)

	if _, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{
		Name:   "raw-existing",
		Format: "raw",
		Type:   domain.RepoTypeHosted,
	}); err != nil {
		t.Fatalf("seed existing repo: %v", err)
	}
	beforeCount := store.repoCount()

	res, err := k.ProvisionFromMigrationSource(ctx, admin, ProvisionFromSourceInput{
		SourceID: src.ID,
		Mode:     ProvisionModePullThroughProxy,
		DryRun:   true,
	})
	if err != nil {
		t.Fatalf("dry-run provision failed: %v", err)
	}
	if store.repoCount() != beforeCount {
		t.Fatalf("dry-run must not write repositories to store: before=%d after=%d", beforeCount, store.repoCount())
	}
	if !res.DryRun || res.Created != 0 || res.Planned != 1 || res.Skipped != 1 || res.Unsupported != 1 {
		t.Fatalf("unexpected dry-run summary: %+v", res)
	}
	if res.Items[0].Outcome != "planned" || res.Items[0].UpstreamURL != "https://nexus.internal:8081/repository/maven-releases" {
		t.Fatalf("unexpected planned item[0]: %+v", res.Items[0])
	}
	if res.Items[1].Outcome != "skipped_existing" {
		t.Fatalf("unexpected item[1]: %+v", res.Items[1])
	}
	if res.Items[2].Outcome != "unsupported" {
		t.Fatalf("unexpected item[2]: %+v", res.Items[2])
	}

	audits := store.auditEventsByAction("migration_source.provision")
	if len(audits) != 1 {
		t.Fatalf("expected 1 dry-run audit event, got %d", len(audits))
	}
	var detail migrationProvisionAuditDetail
	if err := json.Unmarshal(audits[0].Detail, &detail); err != nil {
		t.Fatalf("unmarshal dry-run audit detail: %v", err)
	}
	if !detail.DryRun || detail.Planned != 1 || detail.Created != 0 {
		t.Fatalf("unexpected dry-run audit detail: %+v", detail)
	}
}

func TestResumeMigrationJob_FromContinuationTokenAndStateChecks(t *testing.T) {
	ctx := context.Background()
	alreadyBytes := []byte("already-present")
	page2Bytes := []byte("asset-from-page-2")
	page3Bytes := []byte("asset-from-page-3")

	migDrv := &stubMigrationDriver{
		pagesByToken: map[string]spi.RemoteAssetPage{
			"tok-page-2": {
				Items: []spi.RemoteAsset{
					{Path: "existing.bin", ContentType: "application/octet-stream", SizeBytes: int64(len(alreadyBytes)), SHA256: sha256Hex(alreadyBytes)},
					{Path: "dir/page2.bin", ContentType: "application/octet-stream", SizeBytes: int64(len(page2Bytes)), SHA256: sha256Hex(page2Bytes)},
				},
				ContinuationToken: "tok-page-3",
			},
			"tok-page-3": {
				Items: []spi.RemoteAsset{
					{Path: "dir/page3.bin", ContentType: "application/octet-stream", SizeBytes: int64(len(page3Bytes)), SHA256: sha256Hex(page3Bytes)},
				},
				ContinuationToken: "",
			},
		},
		payloads: map[string][]byte{
			"existing.bin":  alreadyBytes,
			"dir/page2.bin": page2Bytes,
			"dir/page3.bin": page3Bytes,
		},
	}

	k, store, admin, src := newWorkflowTestEnv(t, migDrv)

	target, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{
		Name:   "raw-target",
		Format: "raw",
		Type:   domain.RepoTypeHosted,
	})
	if err != nil {
		t.Fatalf("create target repo: %v", err)
	}

	// Seed an existing identical asset so idempotent skip works on resume.
	if _, err := k.PutAsset(ctx, spi.PutAssetRequest{
		Repository:  target,
		RelPath:     "existing.bin",
		ContentType: "application/octet-stream",
		Body:        bytes.NewReader(alreadyBytes),
	}); err != nil {
		t.Fatalf("seed existing asset: %v", err)
	}

	// Verify non-resumable statuses fail with InvalidState.
	for _, st := range []domain.MigrationJobStatus{
		domain.MigrationStatusPending,
		domain.MigrationStatusRunning,
		domain.MigrationStatusCompleted,
	} {
		j, err := store.CreateMigrationJob(ctx, domain.MigrationJob{
			ID:             domain.NewMigrationJobID(),
			SourceID:       src.ID,
			SourceRepoName: "raw-src",
			TargetRepoID:   target.ID,
			Status:         st,
		})
		if err != nil {
			t.Fatalf("seed job %s: %v", st, err)
		}
		if _, err := k.ResumeMigrationJob(ctx, admin, j.ID); !domain.IsCode(err, domain.ErrCodeInvalidState) {
			t.Fatalf("expected invalid_state resuming %s job, got %v", st, err)
		}
	}

	// Create a failed job with saved ContinuationToken and prior counters.
	completedAt := time.Now().UTC().Add(-5 * time.Minute)
	failedJob, err := store.CreateMigrationJob(ctx, domain.MigrationJob{
		ID:                domain.NewMigrationJobID(),
		SourceID:          src.ID,
		SourceRepoName:    "raw-src",
		TargetRepoID:      target.ID,
		Status:            domain.MigrationStatusFailed,
		ContinuationToken: "tok-page-2",
		TotalDiscovered:   5,
		ImportedCount:     4,
		SkippedCount:      1,
		FailedCount:       0,
		BytesTransferred:  1024,
		LastError:         "upstream connection reset",
		CompletedAt:       &completedAt,
	})
	if err != nil {
		t.Fatalf("seed failed job: %v", err)
	}

	// Non-admin must be rejected.
	member := domain.Principal{UserID: domain.NewUserID(), Username: "member", Role: domain.RoleMember, Authenticated: true}
	if _, err := k.ResumeMigrationJob(ctx, member, failedJob.ID); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("expected forbidden for non-admin, got %v", err)
	}

	resumed, err := k.ResumeMigrationJob(ctx, admin, failedJob.ID)
	if err != nil {
		t.Fatalf("ResumeMigrationJob failed: %v", err)
	}
	if resumed.Status != domain.MigrationStatusPending {
		t.Fatalf("expected returned status pending, got %s", resumed.Status)
	}
	if resumed.LastError != "" || resumed.CompletedAt != nil {
		t.Fatalf("expected LastError and CompletedAt cleared on resume, got err=%q completedAt=%v", resumed.LastError, resumed.CompletedAt)
	}
	if resumed.ContinuationToken != "tok-page-2" || resumed.ImportedCount != 4 || resumed.TotalDiscovered != 5 {
		t.Fatalf("expected continuation token and counters preserved, got %+v", resumed)
	}

	// Wait for background goroutine to finish cleanly.
	k.bgWG.Wait()

	finalJob, err := store.GetMigrationJob(ctx, failedJob.ID)
	if err != nil {
		t.Fatalf("get final job: %v", err)
	}
	if finalJob.Status != domain.MigrationStatusCompleted {
		t.Fatalf("expected completed status, got %s (lastError=%q)", finalJob.Status, finalJob.LastError)
	}
	if finalJob.ContinuationToken != "" {
		t.Fatalf("expected empty continuation token after completion, got %q", finalJob.ContinuationToken)
	}
	if finalJob.TotalDiscovered != 8 || finalJob.ImportedCount != 6 || finalJob.SkippedCount != 2 || finalJob.FailedCount != 0 {
		t.Fatalf("expected accumulated counters (discovered=8 imported=6 skipped=2 failed=0), got %+v", finalJob)
	}
	expectedBytes := int64(1024 + len(page2Bytes) + len(page3Bytes))
	if finalJob.BytesTransferred != expectedBytes {
		t.Fatalf("expected bytesTransferred=%d, got %d", expectedBytes, finalJob.BytesTransferred)
	}

	tokens := migDrv.recordedTokens()
	if len(tokens) != 2 || tokens[0] != "tok-page-2" || tokens[1] != "tok-page-3" {
		t.Fatalf("expected driver ListAssets tokens [tok-page-2 tok-page-3], got %v", tokens)
	}

	// Verify both resumed assets are now stored in the target repository.
	if _, err := store.GetAssetByPath(ctx, target.ID, "dir/page2.bin"); err != nil {
		t.Fatalf("expected dir/page2.bin imported: %v", err)
	}
	if _, err := store.GetAssetByPath(ctx, target.ID, "dir/page3.bin"); err != nil {
		t.Fatalf("expected dir/page3.bin imported: %v", err)
	}

	// Verify canceled jobs are also resumable.
	canceledJob, err := store.CreateMigrationJob(ctx, domain.MigrationJob{
		ID:                domain.NewMigrationJobID(),
		SourceID:          src.ID,
		SourceRepoName:    "raw-src",
		TargetRepoID:      target.ID,
		Status:            domain.MigrationStatusCanceled,
		ContinuationToken: "tok-page-3",
		DryRun:            true,
		CompletedAt:       &completedAt,
	})
	if err != nil {
		t.Fatalf("seed canceled job: %v", err)
	}
	if _, err := k.ResumeMigrationJob(ctx, admin, canceledJob.ID); err != nil {
		t.Fatalf("ResumeMigrationJob on canceled job failed: %v", err)
	}
	k.bgWG.Wait()

	finalCanceled, err := store.GetMigrationJob(ctx, canceledJob.ID)
	if err != nil {
		t.Fatalf("get resumed canceled job: %v", err)
	}
	if finalCanceled.Status != domain.MigrationStatusCompleted {
		t.Fatalf("expected canceled job to complete on resume, got %s", finalCanceled.Status)
	}

	audits := store.auditEventsByAction("migration_job.resume")
	if len(audits) != 2 {
		t.Fatalf("expected 2 resume audit events, got %d", len(audits))
	}
	var detail migrationJobResumeAuditDetail
	if err := json.Unmarshal(audits[0].Detail, &detail); err != nil {
		t.Fatalf("unmarshal resume audit detail: %v", err)
	}
	if detail.PreviousStatus != string(domain.MigrationStatusFailed) || detail.ContinuationToken != "tok-page-2" || detail.TargetRepo != "raw-target" {
		t.Fatalf("unexpected resume audit detail: %+v", detail)
	}
}

func TestPromoteProxyToHosted(t *testing.T) {
	ctx := context.Background()
	k, store, admin, _ := newWorkflowTestEnv(t, &stubMigrationDriver{})

	proxyRepo, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{
		Name:   "maven-cutover",
		Format: "maven",
		Type:   domain.RepoTypeProxy,
		Upstream: &domain.UpstreamConfig{
			URL:                "https://nexus.internal:8081/repository/maven-releases",
			Username:           "mig-bot",
			Password:           "s3cret",
			CacheTTLSeconds:    3600,
			PullThroughPersist: true,
		},
	})
	if err != nil {
		t.Fatalf("create proxy repo: %v", err)
	}

	// Simulate a pull-through cached asset already persisted in the proxy repository.
	payload := []byte("cached-jar-bytes")
	cachedAsset, err := k.PutAsset(ctx, spi.PutAssetRequest{
		Repository:   proxyRepo,
		RelPath:      "com/example/demo/1.0.0/demo-1.0.0.jar",
		ContentType:  "application/java-archive",
		Body:         bytes.NewReader(payload),
		IsProxyCache: true,
	})
	if err != nil {
		t.Fatalf("seed cached asset: %v", err)
	}

	hostedRepo, err := k.CreateRepository(ctx, admin, CreateRepositoryInput{
		Name:   "already-hosted",
		Format: "maven",
		Type:   domain.RepoTypeHosted,
	})
	if err != nil {
		t.Fatalf("create hosted repo: %v", err)
	}

	// Non-admin rejected.
	member := domain.Principal{UserID: domain.NewUserID(), Username: "member", Role: domain.RoleMember, Authenticated: true}
	if _, err := k.PromoteProxyToHosted(ctx, member, proxyRepo.ID); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("expected forbidden for non-admin, got %v", err)
	}

	// Non-proxy repo rejected with InvalidState.
	if _, err := k.PromoteProxyToHosted(ctx, admin, hostedRepo.ID); !domain.IsCode(err, domain.ErrCodeInvalidState) {
		t.Fatalf("expected invalid_state promoting hosted repo, got %v", err)
	}

	// Missing repo returns NotFound.
	if _, err := k.PromoteProxyToHosted(ctx, admin, domain.NewRepoID()); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("expected not_found for unknown repo, got %v", err)
	}

	// Promote proxy -> hosted.
	promoted, err := k.PromoteProxyToHosted(ctx, admin, proxyRepo.ID)
	if err != nil {
		t.Fatalf("PromoteProxyToHosted failed: %v", err)
	}
	if promoted.Type != domain.RepoTypeHosted {
		t.Fatalf("expected promoted type hosted, got %s", promoted.Type)
	}
	if promoted.Upstream != nil {
		t.Fatalf("expected upstream cleared after promotion, got %+v", promoted.Upstream)
	}

	// Cached asset must remain intact and readable in the newly hosted repository.
	gotAsset, rc, err := k.GetAsset(ctx, promoted, cachedAsset.Path)
	if err != nil {
		t.Fatalf("get preserved asset after promotion: %v", err)
	}
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	if gotAsset.ID != cachedAsset.ID || !bytes.Equal(body, payload) {
		t.Fatalf("preserved asset mismatch: id=%s body=%q", gotAsset.ID, string(body))
	}

	// Second promotion attempt on the now-hosted repo must fail with InvalidState.
	if _, err := k.PromoteProxyToHosted(ctx, admin, proxyRepo.ID); !domain.IsCode(err, domain.ErrCodeInvalidState) {
		t.Fatalf("expected invalid_state on second promote, got %v", err)
	}

	audits := store.auditEventsByAction("repository.promote")
	if len(audits) != 1 {
		t.Fatalf("expected 1 promote audit event, got %d", len(audits))
	}
	var detail repositoryPromoteAuditDetail
	if err := json.Unmarshal(audits[0].Detail, &detail); err != nil {
		t.Fatalf("unmarshal promote audit detail: %v", err)
	}
	if detail.Name != "maven-cutover" ||
		detail.PreviousType != "proxy" ||
		detail.NewType != "hosted" ||
		detail.PreviousUpstream != "https://nexus.internal:8081/repository/maven-releases" ||
		!detail.PullThroughPersist {
		t.Fatalf("unexpected promote audit detail: %+v", detail)
	}
}

func TestProvisionPrivateSourceRejectsAnonymousRead(t *testing.T) {
	driver := &stubMigrationDriver{repos: []spi.RemoteRepository{
		{Name: "private", Format: "raw", Type: "hosted", Public: new(false), Online: true},
	}}
	k, store, admin, src := newWorkflowTestEnv(t, driver)

	for _, dryRun := range []bool{true, false} {
		input := ProvisionFromSourceInput{SourceID: src.ID, AnonymousRead: true, DryRun: dryRun}
		if _, err := k.ProvisionFromMigrationSource(t.Context(), admin, input); !domain.IsCode(err, domain.ErrCodeConflict) {
			t.Fatalf("expected conflict when dryRun=%t, got %v", dryRun, err)
		}
		if _, err := store.GetRepositoryByName(t.Context(), "private"); !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Fatalf("repository was created after a rejected provision request: %v", err)
		}
	}
}

func TestProvisionMixedPublicPrivateBatchRejectsBeforeAnyWrite(t *testing.T) {
	driver := &stubMigrationDriver{repos: []spi.RemoteRepository{
		{Name: "public-first", Format: "raw", Type: "hosted", Public: new(true), Online: true},
		{Name: "private-second", Format: "raw", Type: "hosted", Public: new(false), Online: true},
	}}
	k, store, admin, src := newWorkflowTestEnv(t, driver)

	input := ProvisionFromSourceInput{SourceID: src.ID, AnonymousRead: true, DryRun: false}
	if _, err := k.ProvisionFromMigrationSource(t.Context(), admin, input); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("expected conflict on mixed public/private batch, got %v", err)
	}
	for _, name := range []string{"public-first", "private-second"} {
		if _, err := store.GetRepositoryByName(t.Context(), name); !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Fatalf("expected zero repositories created before visibility validation, found %q: %v", name, err)
		}
	}
}
