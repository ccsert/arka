package retention

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/spi"
)

type fakeRepoStore struct {
	spi.RepositoryStore
	repos map[domain.RepoID]domain.Repository
}

func (f *fakeRepoStore) GetRepository(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	r, ok := f.repos[id]
	if !ok {
		return domain.Repository{}, domain.NotFound("repository not found")
	}
	return r, nil
}

type fakeArtifactStore struct {
	spi.ArtifactStore
	mu      sync.Mutex
	assets  map[string]domain.Asset
	deleted []string
}

func (f *fakeArtifactStore) ListAssets(_ context.Context, repoID domain.RepoID, prefix string, limit int, offset int) ([]domain.Asset, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var matched []domain.Asset
	for _, a := range f.assets {
		if a.RepoID != repoID {
			continue
		}
		if prefix != "" && !strings.HasPrefix(a.Path, prefix) {
			continue
		}
		matched = append(matched, a)
	}
	total := int64(len(matched))
	if offset >= len(matched) {
		return nil, total, nil
	}
	end := offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	return matched[offset:end], total, nil
}

func (f *fakeArtifactStore) DeleteAssetIfUnchanged(_ context.Context, asset domain.Asset) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := asset.RepoID.String() + ":" + asset.Path
	current, ok := f.assets[key]
	if !ok || current.ID != asset.ID || !current.UpdatedAt.Equal(asset.UpdatedAt) {
		return false, nil
	}
	delete(f.assets, key)
	f.deleted = append(f.deleted, asset.Path)
	return true, nil
}

type fakeRetentionStore struct {
	plan domain.RetentionRunPlan
	spi.RetentionStore
	mu            sync.Mutex
	policies      map[domain.RepoID]domain.RetentionPolicy
	orphans       []domain.Blob
	pending       []domain.Blob
	referencedIDs map[domain.BlobID]bool // simulates concurrent upload re-referencing blob before delete
	opLog         []string
	touchedAt     map[domain.RepoID]time.Time
}

func (f *fakeRetentionStore) GetRetentionPolicyByRepo(_ context.Context, repoID domain.RepoID) (domain.RetentionPolicy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.policies[repoID]
	if !ok {
		return domain.RetentionPolicy{}, domain.NotFound("policy not found")
	}
	return p, nil
}

func (f *fakeRetentionStore) TouchRetentionPolicyRun(_ context.Context, repoID domain.RepoID, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.policies[repoID]
	if !ok {
		return domain.NotFound("policy not found")
	}
	p.LastRunAt = &at
	f.policies[repoID] = p
	f.touchedAt[repoID] = at
	return nil
}

func (f *fakeRetentionStore) ListUnreferencedBlobs(_ context.Context, limit int) ([]domain.Blob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	candidates := append(append([]domain.Blob(nil), f.pending...), f.orphans...)
	return candidates[:min(limit, len(candidates))], nil
}

func (f *fakeRetentionStore) CollectBlob(ctx context.Context, b domain.Blob, remove func(context.Context, string) error) (bool, error) {
	f.opLog = append(f.opLog, "db-claim:"+b.ID.String())
	if f.referencedIDs[b.ID] {
		return false, nil
	}
	for i, candidate := range f.orphans {
		if candidate.ID == b.ID {
			f.pending = append(f.pending, candidate)
			f.orphans = append(f.orphans[:i], f.orphans[i+1:]...)
			break
		}
	}
	if err := remove(ctx, b.ObjectKey()); err != nil {
		return false, err
	}
	f.opLog = append(f.opLog, "db-finish:"+b.ID.String())
	for i, candidate := range f.pending {
		if candidate.ID == b.ID {
			f.pending = append(f.pending[:i], f.pending[i+1:]...)
			break
		}
	}
	return true, nil
}

type fakeBlobStore struct {
	mu           sync.Mutex
	opLog        *[]string
	deletedSHA   []string
	blobIDByHash map[string]domain.BlobID
	deleteErr    error
	failKey      string
}

func (b *fakeBlobStore) Driver() string { return "mem" }
func (b *fakeBlobStore) Put(_ context.Context, _ io.Reader) (spi.BlobDigest, error) {
	return spi.BlobDigest{}, nil
}
func (b *fakeBlobStore) Open(_ context.Context, _ string) (io.ReadCloser, error) { return nil, nil }
func (b *fakeBlobStore) Exists(_ context.Context, _ string) (bool, error)        { return true, nil }
func (b *fakeBlobStore) Health(_ context.Context) error                          { return nil }
func (b *fakeBlobStore) Delete(_ context.Context, sha256Hex string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deletedSHA = append(b.deletedSHA, sha256Hex)
	if b.opLog != nil {
		id := b.blobIDByHash[sha256Hex]
		*b.opLog = append(*b.opLog, "blob-delete:"+id.String())
	}
	if b.failKey == "" || b.failKey == sha256Hex {
		return b.deleteErr
	}
	return nil
}

func adminPrincipal() domain.Principal {
	return domain.Principal{
		UserID:        domain.NewUserID(),
		Username:      "admin",
		Role:          domain.RoleAdmin,
		Authenticated: true,
		AuthMethod:    "session",
	}
}

func TestRunRepositoryRetentionDryRunAndLive(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	repoID := domain.NewRepoID()

	repos := &fakeRepoStore{
		repos: map[domain.RepoID]domain.Repository{
			repoID: {ID: repoID, Name: "snapshots", Format: "maven", Type: domain.RepoTypeHosted, Online: true},
		},
	}

	makeAsset := func(path string, ageDays int, size int64) domain.Asset {
		ts := now.Add(-time.Duration(ageDays) * 24 * time.Hour)
		return domain.Asset{
			ID:        domain.NewAssetID(),
			RepoID:    repoID,
			Path:      path,
			SizeBytes: size,
			CreatedAt: ts,
			UpdatedAt: ts,
		}
	}

	allAssets := []domain.Asset{
		// Matching prefix "snapshots/" (5 assets):
		makeAsset("snapshots/app-5.jar", 1, 100),  // kept (newest #1)
		makeAsset("snapshots/app-4.jar", 5, 100),  // kept (newest #2)
		makeAsset("snapshots/app-3.jar", 10, 100), // kept (not older than 30 days)
		makeAsset("snapshots/app-2.jar", 45, 250), // deleted (outside keep=2 AND >30d)
		makeAsset("snapshots/app-1.jar", 90, 350), // deleted (outside keep=2 AND >30d)
		// Non-matching prefix (must never be touched):
		makeAsset("releases/app-0.jar", 365, 999),
	}
	assetMap := make(map[string]domain.Asset, len(allAssets))
	for _, a := range allAssets {
		assetMap[repoID.String()+":"+a.Path] = a
	}

	artifacts := &fakeArtifactStore{assets: assetMap}
	retStore := &fakeRetentionStore{
		policies: map[domain.RepoID]domain.RetentionPolicy{
			repoID: {
				ID:               domain.NewRetentionPolicyID(),
				RepoID:           repoID,
				Enabled:          true,
				MaxAgeDays:       30,
				KeepLastVersions: 2,
				PathPrefix:       "snapshots/",
			},
		},
		touchedAt: make(map[domain.RepoID]time.Time),
	}

	bus := events.NewBus()
	var auditEvents []spi.Event
	bus.Subscribe(func(_ context.Context, ev spi.Event) {
		auditEvents = append(auditEvents, ev)
	})

	svc := NewService(repos, artifacts, retStore, nil, bus)
	svc.now = func() time.Time { return now }

	ctx := context.Background()

	// Non-admin must be rejected.
	if _, err := svc.Preview(ctx, domain.AnonymousPrincipal(), repoID, nil, nil); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("expected unauthorized error for anonymous principal, got %v", err)
	}

	// 1) Dry-run: computes exact candidates without deleting assets or touching LastRunAt.
	svc.SetSemanticRuntime(artifacts)
	actor := adminPrincipal()
	dryRes, err := svc.Preview(ctx, actor, repoID, nil, nil)
	if err != nil {
		t.Fatalf("dry-run retention: %v", err)
	}
	if !dryRes.DryRun || dryRes.EvaluatedCount != 5 || dryRes.DeletedAssets != 2 || dryRes.ReclaimedBytes != 600 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	if len(artifacts.deleted) != 0 {
		t.Fatalf("dry-run must not delete assets, deleted=%v", artifacts.deleted)
	}
	if _, touched := retStore.touchedAt[repoID]; touched {
		t.Fatal("dry-run must not update LastRunAt")
	}

	// 2) Live run: deletes matched assets and updates LastRunAt.
	liveRes, err := svc.Execute(ctx, actor, repoID, dryRes.PlanID)
	if err != nil {
		t.Fatalf("live retention: %v", err)
	}
	if liveRes.DryRun || liveRes.EvaluatedCount != 5 || liveRes.DeletedAssets != 2 || liveRes.ReclaimedBytes != 600 {
		t.Fatalf("unexpected live result: %+v", liveRes)
	}
	if len(artifacts.deleted) != 2 {
		t.Fatalf("expected 2 deleted assets, got %v", artifacts.deleted)
	}
	if _, exists := artifacts.assets[repoID.String()+":releases/app-0.jar"]; !exists {
		t.Fatal("asset outside PathPrefix was unexpectedly deleted")
	}
	if _, exists := artifacts.assets[repoID.String()+":snapshots/app-3.jar"]; !exists {
		t.Fatal("asset younger than MaxAgeDays was unexpectedly deleted")
	}
	if got := retStore.touchedAt[repoID]; !got.Equal(now) {
		t.Fatalf("expected TouchRetentionPolicyRun at %v, got %v", now, got)
	}

	// Verify typed audit events were emitted.
	if len(auditEvents) != 2 {
		t.Fatalf("expected 2 audit events (dry-run + live), got %d", len(auditEvents))
	}
	var detail retentionAuditDetail
	if err := json.Unmarshal(auditEvents[1].Detail, &detail); err != nil {
		t.Fatalf("unmarshal audit detail: %v", err)
	}
	if auditEvents[1].Action != "retention.run" || detail.DryRun || detail.DeletedAssets != 2 || detail.ReclaimedBytes != 600 {
		t.Fatalf("unexpected audit event: %+v detail=%+v", auditEvents[1], detail)
	}
}

func TestRunBlobGCDryRunAndRaceSafeOrdering(t *testing.T) {
	poolID := domain.NewPoolID()
	orphanSafe := domain.Blob{ID: domain.NewBlobID(), PoolID: poolID, SHA256: "aaaa1111", SizeBytes: 1024}
	orphanRaced := domain.Blob{ID: domain.NewBlobID(), PoolID: poolID, SHA256: "bbbb2222", SizeBytes: 2048}

	retStore := &fakeRetentionStore{
		orphans: []domain.Blob{orphanSafe, orphanRaced},
		// Simulate publication committing after listing but before GC can claim the candidate.
		referencedIDs: map[domain.BlobID]bool{
			orphanRaced.ID: true,
		},
	}

	bs := &fakeBlobStore{
		opLog: &retStore.opLog,
		blobIDByHash: map[string]domain.BlobID{
			orphanSafe.SHA256:  orphanSafe.ID,
			orphanRaced.SHA256: orphanRaced.ID,
		},
	}

	bus := events.NewBus()
	var auditEvents []spi.Event
	bus.Subscribe(func(_ context.Context, ev spi.Event) {
		auditEvents = append(auditEvents, ev)
	})

	svc := NewService(nil, nil, retStore, func(_ context.Context, pid domain.PoolID) (spi.BlobStore, error) {
		if pid != poolID {
			t.Fatalf("unexpected poolID %v", pid)
		}
		return bs, nil
	}, bus)

	ctx := context.Background()

	// 1) Dry-run: reports orphans & reclaimable bytes, touches neither DB nor BlobStore.
	dryRes, err := svc.RunBlobGC(ctx, adminPrincipal(), true, 100)
	if err != nil {
		t.Fatalf("dry-run blob gc: %v", err)
	}
	if !dryRes.DryRun || dryRes.OrphanedBlobs != 2 || dryRes.DeletedBlobs != 0 || dryRes.ReclaimedBytes != 3072 {
		t.Fatalf("unexpected dry-run gc result: %+v", dryRes)
	}
	if len(retStore.opLog) != 0 || len(bs.deletedSHA) != 0 {
		t.Fatalf("dry-run must not mutate DB or BlobStore: ops=%v deleted=%v", retStore.opLog, bs.deletedSHA)
	}

	// Claim before deleting bytes, finalize afterward, and skip the referenced blob.
	liveRes, err := svc.RunBlobGC(ctx, adminPrincipal(), false, 100)
	if err != nil {
		t.Fatalf("live blob gc: %v", err)
	}
	if liveRes.DryRun || liveRes.OrphanedBlobs != 2 || liveRes.DeletedBlobs != 1 || liveRes.ReclaimedBytes != 1024 {
		t.Fatalf("unexpected live gc result: %+v", liveRes)
	}

	wantOps := []string{
		"db-claim:" + orphanSafe.ID.String(),
		"blob-delete:" + orphanSafe.ID.String(),
		"db-finish:" + orphanSafe.ID.String(),
		"db-claim:" + orphanRaced.ID.String(),
	}
	if len(retStore.opLog) != len(wantOps) {
		t.Fatalf("unexpected op log length:\n got: %v\nwant: %v", retStore.opLog, wantOps)
	}
	for i := range wantOps {
		if retStore.opLog[i] != wantOps[i] {
			t.Fatalf("op[%d] mismatch: got %q, want %q (full log: %v)", i, retStore.opLog[i], wantOps[i], retStore.opLog)
		}
	}
	if len(bs.deletedSHA) != 1 || bs.deletedSHA[0] != orphanSafe.SHA256 {
		t.Fatalf("expected only %q deleted from blob store, got %v", orphanSafe.SHA256, bs.deletedSHA)
	}
	if len(auditEvents) != 2 || auditEvents[1].Action != "blob_gc.run" {
		t.Fatalf("expected 2 blob_gc.run audit events, got %+v", auditEvents)
	}
}

func TestRunBlobGCRetriesPendingDeletion(t *testing.T) {
	poolID := domain.NewPoolID()
	blob := domain.Blob{ID: domain.NewBlobID(), PoolID: poolID, SHA256: "digest", SizeBytes: 16}
	retStore := &fakeRetentionStore{orphans: []domain.Blob{blob}}
	unavailable := errors.New("object store unavailable")
	bs := &fakeBlobStore{deleteErr: unavailable}
	resolver := func(context.Context, domain.PoolID) (spi.BlobStore, error) { return bs, nil }
	actor := adminPrincipal()

	result, err := NewService(nil, nil, retStore, resolver, nil).RunBlobGC(t.Context(), actor, false, 1)
	if !errors.Is(err, unavailable) || result.DeletedBlobs != 0 || len(retStore.pending) != 1 {
		t.Fatalf("failed delete should retain pending work: result=%+v pending=%v err=%v", result, retStore.pending, err)
	}

	// A new collector finds the durable work even when the object was already removed.
	bs.deleteErr = fs.ErrNotExist
	result, err = NewService(nil, nil, retStore, resolver, nil).RunBlobGC(t.Context(), actor, false, 1)
	if err != nil || result.DeletedBlobs != 1 || result.ReclaimedBytes != 16 || len(retStore.pending) != 0 {
		t.Fatalf("retry should finalize a missing object: result=%+v pending=%v err=%v", result, retStore.pending, err)
	}
}

func TestRetentionKeepsNewestEligibleAssetAndProtectsExcludedPaths(t *testing.T) {
	now := time.Now().UTC()
	repoID := domain.NewRepoID()
	repos := &fakeRepoStore{repos: map[domain.RepoID]domain.Repository{repoID: {ID: repoID}}}
	assets := &fakeArtifactStore{assets: make(map[string]domain.Asset)}
	for _, tc := range []struct {
		path string
		size int64
		age  time.Duration
	}{
		{"protected.bin", 10, 0},
		{"tiny.bin", 9, 0},
		{"skip.txt", 99, 0},
		{"a.bin", 10, time.Hour},
		{"z.bin", 10, time.Hour},
	} {
		stamp := now.Add(-tc.age)
		assets.assets[repoID.String()+":"+tc.path] = domain.Asset{
			ID: domain.NewAssetID(), RepoID: repoID, Path: tc.path, SizeBytes: tc.size, UpdatedAt: stamp, CreatedAt: stamp,
		}
	}
	policy := domain.RetentionPolicy{
		RepoID: repoID, Enabled: true, IncludeRegex: `\.bin$`, ExcludeRegex: `^protected`, MinSizeBytes: 10, KeepLastVersions: 1,
	}
	policies := &fakeRetentionStore{
		policies: map[domain.RepoID]domain.RetentionPolicy{repoID: policy}, touchedAt: make(map[domain.RepoID]time.Time),
	}
	svc := NewService(repos, assets, policies, nil, nil)
	svc.SetSemanticRuntime(assets)
	actor := adminPrincipal()
	plan, err := svc.Preview(t.Context(), actor, repoID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Execute(t.Context(), actor, repoID, plan.PlanID)
	if err != nil {
		t.Fatal(err)
	}
	if res.EvaluatedCount != 5 || res.DeletedAssets != 1 || len(res.DeletedPaths) != 1 || res.DeletedPaths[0] != "z.bin" || len(assets.assets) != 4 {
		t.Fatalf("retention did not use the eligible set or stable tie-break order: %+v", res)
	}

	for _, invalid := range []domain.RetentionPolicy{{IncludeRegex: "["}, {ExcludeRegex: "("}, {MinSizeBytes: -1}} {
		if err := ValidatePolicyPatterns(invalid); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
			t.Errorf("policy validation returned %v", err)
		}
	}
}

func TestBlobGCContinuesAfterFailedDelete(t *testing.T) {
	pool := domain.NewPoolID()
	fail := domain.Blob{ID: domain.NewBlobID(), PoolID: pool, SHA256: "bad"}
	healthy := domain.Blob{ID: domain.NewBlobID(), PoolID: pool, SHA256: "healthy", SizeBytes: 21}
	store := &fakeRetentionStore{orphans: []domain.Blob{fail, healthy}}
	unavailable := errors.New("object store unavailable")
	backend := &fakeBlobStore{failKey: fail.SHA256, deleteErr: unavailable}
	service := NewService(nil, nil, store, func(context.Context, domain.PoolID) (spi.BlobStore, error) { return backend, nil }, nil)
	got, err := service.RunBlobGC(t.Context(), adminPrincipal(), false, 10)
	if !errors.Is(err, unavailable) || got.DeletedBlobs != 1 || got.ReclaimedBytes != 21 || len(store.pending) != 1 || store.pending[0].ID != fail.ID {
		t.Fatalf("batch did not isolate the failed object: %+v, pending=%+v, err=%v", got, store.pending, err)
	}
}

func (f *fakeArtifactStore) WithReadSnapshot(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}
func (f *fakeArtifactStore) RetentionRevision(context.Context, domain.RepoID) (int64, error) {
	return 1, nil
}
func (f *fakeArtifactStore) Formats() *spi.FormatRegistry { return nil }
func (f *fakeArtifactStore) WithPreparedPublication(ctx context.Context, _ domain.RepoID, _ []spi.PutAssetRequest, fn, finalize func(context.Context) error) error {
	if err := fn(ctx); err != nil {
		return err
	}
	return finalize(ctx)
}
func (f *fakeRetentionStore) RetentionUsage(context.Context, domain.RepoID) (int64, int64, error) {
	return 0, 0, nil
}
func (f *fakeArtifactStore) DeleteAssetsIfUnchanged(ctx context.Context, _ domain.RepoID, assets []domain.Asset) ([]domain.AssetID, error) {
	var ids []domain.AssetID
	for _, a := range assets {
		ok, err := f.DeleteAssetIfUnchanged(ctx, a)
		if err != nil {
			return nil, err
		}
		if ok {
			ids = append(ids, a.ID)
		}
	}
	return ids, nil
}
func (f *fakeRetentionStore) SaveRetentionPlan(_ context.Context, p domain.RetentionRunPlan) error {
	f.plan = p
	return nil
}
func (f *fakeRetentionStore) LoadRetentionPlan(_ context.Context, id domain.RetentionPlanID, repo domain.RepoID, actor domain.UserID) (domain.RetentionRunPlan, error) {
	if f.plan.ID != id || f.plan.RepoID != repo || f.plan.ActorID != actor {
		return domain.RetentionRunPlan{}, domain.NotFound("plan")
	}
	return f.plan, nil
}
func (f *fakeRetentionStore) LockRetentionPolicyRevision(_ context.Context, _ domain.RepoID, _ time.Time) error {
	return nil
}
func (f *fakeRetentionStore) CompleteRetentionPlan(ctx context.Context, p domain.RetentionRunPlan, r domain.RetentionRunResult) error {
	f.plan.Result = &r
	return f.TouchRetentionPolicyRun(ctx, p.RepoID, p.EvaluatedAt)
}

func (f *fakeArtifactStore) RecheckAdmin(context.Context, domain.Principal) error { return nil }

// Another pool owns the same legacy object. Only the obsolete row disappears.
type sharedAliasStore struct{ *fakeRetentionStore }

func (s sharedAliasStore) CollectBlob(context.Context, domain.Blob, func(context.Context, string) error) (bool, error) {
	return true, nil
}

func TestSharedAliasRetirementDoesNotReportPhysicalSavings(t *testing.T) {
	store := sharedAliasStore{&fakeRetentionStore{orphans: []domain.Blob{{ID: domain.NewBlobID(), PoolID: domain.NewPoolID(), SizeBytes: 4096}}}}
	svc := NewService(nil, nil, store, func(context.Context, domain.PoolID) (spi.BlobStore, error) {
		t.Fatal("shared alias must not touch storage")
		return nil, nil
	}, nil)
	got, err := svc.RunBlobGC(t.Context(), adminPrincipal(), false, 100)
	if err != nil || got.OrphanedBlobs != 1 || got.DeletedBlobs != 0 || got.ReclaimedBytes != 0 {
		t.Fatal(got, err)
	}
}

func (*fakeRetentionStore) ProtectedRetentionPaths(context.Context, domain.RepoID, string) (map[string]string, error) {
	return nil, nil
}
