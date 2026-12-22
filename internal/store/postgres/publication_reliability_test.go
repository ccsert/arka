package postgres

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/pub"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
	storagefs "github.com/ccsert/arka/internal/storage/fs"
)

func publicationFixture(t *testing.T, format string) (*Store, domain.Repository, string) {
	t.Helper()
	if blobTestDSN() == "" {
		t.Skip("set ARKA_TEST_USAGE_DATABASE_URL to an isolated PostgreSQL database")
	}
	u, err := url.Parse(blobTestDSN())
	if err != nil {
		t.Fatal(err)
	}
	params := u.Query()
	params.Set("pool_max_conns", "2")
	u.RawQuery = params.Encode()
	s, err := Open(t.Context(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := domain.NewRepoID()
	pool, err := s.CreatePool(t.Context(), domain.StoragePool{Name: id.String(), Driver: "fs"})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := s.CreateRepository(t.Context(), domain.Repository{
		ID: id, PoolID: pool.ID, Type: domain.RepoTypeHosted, Name: id.String(), Format: format, Online: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.pool.Exec(ctx, "DELETE FROM upload_sessions WHERE repo_id=$1", repo.ID); err != nil {
			t.Error(err)
		}
		if err := s.DeleteRepository(ctx, repo.ID); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE pool_id=$1", pool.ID); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM storage_pools WHERE id=$1", pool.ID); err != nil {
			t.Error(err)
		}
	})
	return s, repo, u.String()
}

func publicationKernel(t *testing.T, s *Store, repo domain.Repository, bs spi.BlobStore, drivers ...spi.FormatDriver) *core.Kernel {
	t.Helper()
	registry := spi.NewFormatRegistry()
	for _, driver := range drivers {
		registry.MustRegister(driver)
	}
	k := core.NewKernel(core.KernelOptions{Store: s, Formats: registry, DefaultPoolID: repo.PoolID, DefaultBlobStore: bs})
	t.Cleanup(func() {
		if err := k.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return k
}

func TestLiveSmallPoolConcurrentPubMigrationPublications(t *testing.T) {
	s, repo, _ := publicationFixture(t, "pub")
	bs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	driver := pub.New()
	k := publicationKernel(t, s, repo, bs, driver)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 3 {
		name := fmt.Sprintf("package_%d", i)
		rel := "packages/" + name + "/versions/1.0.0.tar.gz"
		var archive bytes.Buffer
		z := gzip.NewWriter(&archive)
		tw := tar.NewWriter(z)
		spec := "name: " + name + "\nversion: 1.0.0\n"
		if err := tw.WriteHeader(&tar.Header{Name: "pubspec.yaml", Mode: 0o600, Size: int64(len(spec))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, spec); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			key := "migration_sync:" + repo.ID.String() + ":" + name
			ok, err := s.TryWithAdvisoryLock(ctx, key, func(ctx context.Context) error {
				_, err := driver.ImportAsset(auth.WithAssetOrigin(ctx, "migration"), k, repo, rel, "", &archive, "")
				return err
			})
			if !ok || err != nil {
				t.Errorf("import %s: locked=%v, error=%v", name, ok, err)
				return
			}
			for _, path := range []string{rel, rel + ".json"} {
				if asset, err := s.GetAssetByPath(ctx, repo.ID, path); err != nil || asset.Origin != "migration" {
					t.Errorf("check archived output %s: origin=%q, err=%v", path, asset.Origin, err)
				}
			}
		})
	}
	wg.Wait()
	if acquired := s.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("%d database connections remain checked out", acquired)
	}
}

type pausedStagingRead struct {
	*storagefs.Store
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (s *pausedStagingRead) OpenPart(ctx context.Context, uploadID, partID domain.UploadID) (io.ReadCloser, error) {
	s.once.Do(func() { close(s.entered) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.resume:
		return s.Store.OpenPart(ctx, uploadID, partID)
	}
}

func TestLiveUploadPreparationAllowsConcurrentSameRepositoryWrites(t *testing.T) {
	s, repo, _ := publicationFixture(t, "oci")
	bs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stage := &pausedStagingRead{Store: bs, entered: make(chan struct{}), resume: make(chan struct{})}
	k := publicationKernel(t, s, repo, stage)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session, err := k.StartUpload(ctx, repo, "project")
	if err != nil {
		t.Fatal(err)
	}
	session, err = k.WriteUpload(ctx, repo, "project", session.ID, 0, 5, strings.NewReader("first"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("firstlast")))
	path := "blobs/" + sum
	type result struct {
		upload domain.UploadSession
		err    error
	}
	finished := make(chan result, 1)
	go func() {
		defer close(finished)
		upload, err := k.WriteUpload(ctx, repo, "project", session.ID, 5, 4, strings.NewReader("last"), path, sum)
		finished <- result{upload, err}
	}()
	defer func() {
		cancel()
		for range finished {
		}
	}()
	select {
	case <-stage.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	writeCtx, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if _, err := k.PutAsset(writeCtx, spi.PutAssetRequest{Repository: repo, RelPath: "unrelated", Body: strings.NewReader("data")}); err != nil {
		t.Fatalf("same-repository publish blocked during staged reads: %v", err)
	}
	// A PATCH can progress while the old offset is being prepared. Once the
	// finalizer resumes, its precondition must reject the stale snapshot.
	if _, err := k.WriteUpload(writeCtx, repo, "project", session.ID, 5, 4, strings.NewReader("last"), "", ""); err != nil {
		t.Fatal(err)
	}
	close(stage.resume)
	got := <-finished
	if !domain.IsCode(got.err, domain.ErrCodeConflict) {
		t.Fatalf("finalizing stale snapshot: %+v", got)
	}
	if _, err := s.GetAssetByPath(ctx, repo.ID, path); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("stale finalization published a blob: %v", err)
	}
	upload, err := k.WriteUpload(ctx, repo, "project", session.ID, 9, 0, nil, path, sum)
	if err != nil || upload.Digest != sum || upload.Offset != 9 {
		t.Fatalf("retry finalization: %+v, %v", upload, err)
	}
}

type pausedRetentionPlanner struct {
	*pub.Driver
	entered chan struct{}
	resume  chan struct{}
}

func (p *pausedRetentionPlanner) RetentionGrouping() domain.RetentionGrouping {
	return domain.RetentionByAsset
}

func (p *pausedRetentionPlanner) PlanRetention(ctx context.Context, input spi.RetentionInput) (spi.RetentionPlan, error) {
	asset := input.Assets[0]
	r, err := input.Open(ctx, asset)
	if err != nil {
		return spi.RetentionPlan{}, err
	}
	defer r.Close()
	if p.entered == nil {
		return spi.RetentionPlan{Delete: []domain.Asset{asset}}, nil
	}
	close(p.entered)
	select {
	case <-ctx.Done():
		return spi.RetentionPlan{}, ctx.Err()
	case <-p.resume:
		return spi.RetentionPlan{Delete: []domain.Asset{asset}}, nil
	}
}

func TestLiveSemanticRetentionRejectsAssetReplacedDuringPlanning(t *testing.T) {
	s, repo, _ := publicationFixture(t, "pub")
	bs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	planner := &pausedRetentionPlanner{Driver: pub.New(), resume: make(chan struct{})}
	k := publicationKernel(t, s, repo, bs, planner)
	svc := retention.NewService(s, s, s, func(context.Context, domain.PoolID) (spi.BlobStore, error) { return bs, nil }, nil)
	svc.SetSemanticRuntime(k)
	if _, err := s.UpsertRetentionPolicy(ctx, domain.RetentionPolicy{RepoID: repo.ID, Enabled: true, MinSizeBytes: 1}); err != nil {
		t.Fatal(err)
	}
	put := func(ctx context.Context, body string) (domain.Asset, error) {
		return k.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "manifest", Body: strings.NewReader(body)})
	}
	old, err := put(ctx, "old")
	if err != nil {
		t.Fatal(err)
	}
	actor := domain.Principal{Role: domain.RoleAdmin, Authenticated: true, UserID: domain.NewUserID()}
	plan, err := svc.Preview(ctx, actor, repo.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Pause the second evaluation after reading storage, before the write lock.
	planner.entered = make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		defer close(finished)
		_, err := svc.Execute(ctx, actor, repo.ID, plan.PlanID)
		finished <- err
	}()
	defer func() {
		cancel()
		for range finished {
		}
	}()
	select {
	case <-planner.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	writeCtx, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	replacement, err := put(writeCtx, "new")
	if err != nil {
		t.Fatalf("retention planning blocked same-repository overwrite: %v", err)
	}
	if replacement.ID != old.ID || replacement.BlobID == old.BlobID {
		t.Fatalf("test did not replace the existing asset: %+v / %+v", old, replacement)
	}
	close(planner.resume)
	if err := <-finished; !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("stale plan must fail atomically: %v", err)
	}
	current, err := s.GetAssetByPath(ctx, repo.ID, "manifest")
	if err != nil || current.BlobID != replacement.BlobID {
		t.Fatalf("replacement was changed by stale retention: %+v / %v", current, err)
	}
}
