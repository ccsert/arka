package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/gcs"
	"github.com/ccsert/arka/internal/testutil/gcstest"
	"github.com/ccsert/arka/pkg/api"
)

func TestLiveGCSPool(t *testing.T) {
	f := newOperationsFixture(t)
	ctx := f.ctx
	const bucket, prefix = "arka-gcs-e2e", "arka/private"
	backend := gcstest.New()
	backend.RequireToken, backend.Token = true, "e2e-access-token"
	var stall, bucketMissing atomic.Bool
	started, release, completed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"e2e-access-token","token_type":"Bearer","expires_in":3600}`)
			return
		}
		if bucketMissing.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":404,"errors":[{"reason":"notFound"}]}}`)
			return
		}
		if r.Method == http.MethodPost && stall.CompareAndSwap(true, false) {
			// Accept the upload bytes, but make its object visible only after
			// the disconnected Arka replica has released the session lock.
			data, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(data))
			close(started)
			<-release
			defer close(completed)
		}
		backend.ServeHTTP(w, r)
	}))
	defer server.Close()
	defer unblock()

	key, _ := gcstest.ServiceAccount(t, server.URL+"/token")
	nextKey, _ := gcstest.ServiceAccount(t, server.URL+"/token")
	publicEndpoint := "https://downloads.example/gcs"
	pool, err := f.auth.CreateStoragePool(ctx, api.CreateStoragePoolRequest{
		Name: "gcs-e2e", Driver: "gcs", Bucket: bucket, Prefix: prefix + "/", Endpoint: server.URL, PublicEndpoint: publicEndpoint,
		AuthMode: "service_account_json", ServiceAccountJSON: key,
	})
	mustOperations(t, err)
	id, err := domain.ParsePoolID(pool.ID)
	mustOperations(t, err)
	checkPool := func(mode, expectedKey string) string {
		t.Helper()
		p, err := f.auth.GetStoragePool(ctx, pool.ID)
		mustOperations(t, err)
		want := api.StoragePoolCapabilities{UploadStaging: true, GenerationCleanup: true, PresignedDownload: mode == "service_account_json"}
		if p.Config.Bucket != bucket || p.Config.AuthMode != mode || p.Config.HasServiceAccountJSON != (expectedKey != "") ||
			p.Config.Prefix != prefix+"/" || p.Config.PublicEndpoint != publicEndpoint || p.Capabilities != want {
			t.Fatalf("unexpected GCS pool view: %+v", p)
		}
		all, err := f.auth.ListStoragePools(ctx)
		mustOperations(t, err)
		wire, err := json.Marshal(all)
		mustOperations(t, err)
		if bytes.Contains(wire, []byte("serviceAccountJson\"")) || bytes.Contains(wire, []byte("PRIVATE KEY")) ||
			bytes.Contains(wire, []byte(gcstest.ClientEmail)) {
			t.Fatal("GCS key material leaked from the API")
		}
		stored, err := f.peer.GetPool(ctx, id)
		mustOperations(t, err)
		var cfg gcs.Config
		mustOperations(t, json.Unmarshal(stored.Config, &cfg))
		if cfg.ServiceAccountJSON != expectedKey {
			t.Fatal("unexpected stored service account key")
		}
		var sealed, identity string
		mustOperations(t, f.db.Pool().QueryRow(ctx, "SELECT config #>> '{}', backend_identity FROM storage_pools WHERE id=$1", id).Scan(&sealed, &identity))
		if !strings.HasPrefix(sealed, "enc:v1:") || identity == "" || identity != gcs.BackendIdentity(stored.Config) {
			t.Fatal("missing encrypted envelope or backend identity")
		}
		return identity
	}
	identity := checkPool("service_account_json", key)
	_, err = f.auth.UpdateStoragePool(ctx, pool.ID, api.UpdateStoragePoolRequest{Name: new("gcs-e2e-renamed")})
	mustOperations(t, err)
	if checkPool("service_account_json", key) != identity {
		t.Fatal("renaming a pool changed its backend identity")
	}
	publicEndpoint = "https://new-downloads.example/gcs"
	_, err = f.auth.UpdateStoragePool(ctx, pool.ID, api.UpdateStoragePoolRequest{ServiceAccountJSON: &nextKey, PublicEndpoint: &publicEndpoint})
	mustOperations(t, err)
	if checkPool("service_account_json", nextKey) != identity {
		t.Fatal("rotating a key changed its backend identity")
	}
	probe, err := f.auth.TestStoragePool(ctx, pool.ID)
	mustOperations(t, err)
	if !probe.OK || len(backend.Names(bucket)) != 0 {
		t.Fatalf("GCS connectivity probe failed or left an object: %+v", probe)
	}

	actor := domain.Principal{Username: "admin", Role: domain.RoleAdmin, Authenticated: true}
	repo, err := f.kernel.CreateRepository(ctx, actor, core.CreateRepositoryInput{
		Name: "gcs-e2e-repo", Type: domain.RepoTypeHosted, Format: "raw", PoolID: id,
	})
	mustOperations(t, err)
	const target, assetPath = "test/upload", "test.bin"
	part, tail := strings.Repeat("a", (4<<20)+1), "last chunk"
	sha256Hex := func(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }
	upload, err := f.kernel.StartUpload(ctx, repo, target)
	mustOperations(t, err)
	offset := int64(len(part))
	_, err = f.kernel.WriteUpload(ctx, repo, target, upload.ID, 0, offset, strings.NewReader(part), "", "")
	mustOperations(t, err)
	if _, err := f.peerKernel.WriteUpload(ctx, repo, target, upload.ID, offset, int64(len(tail)),
		strings.NewReader(tail), assetPath, strings.Repeat("0", 64)); !domain.IsCode(err, domain.ErrCodeChecksumMismatch) {
		t.Fatalf("wrong upload checksum: %v", err)
	}
	if len(backend.Names(bucket)) != 2 {
		t.Fatal("mismatched upload was committed or staged its final body")
	}
	digest := sha256Hex(part + tail)
	_, err = f.peerKernel.WriteUpload(ctx, repo, target, upload.ID, offset, int64(len(tail)), strings.NewReader(tail), assetPath, digest)
	mustOperations(t, err)
	asset, body, err := f.kernel.GetAsset(ctx, repo, assetPath)
	mustOperations(t, err)
	data, err := io.ReadAll(body)
	mustOperations(t, body.Close())
	mustOperations(t, err)
	if string(data) != part+tail {
		t.Fatal("committed upload contents differ")
	}
	bs, err := f.kernel.ResolveBlobStore(ctx, id)
	mustOperations(t, err)
	signed, err := bs.(spi.PresignableBlobStore).PresignGet(ctx, asset.ObjectKey(), time.Minute)
	mustOperations(t, err)
	if !strings.HasPrefix(signed, publicEndpoint+"/"+bucket+"/"+prefix+"/blobs/") {
		t.Fatal("presigning did not use the updated public endpoint")
	}
	if names := backend.Names(bucket); len(names) != 1 || !spi.IsGenerationKey(asset.ObjectKey()) {
		t.Fatalf("commit did not publish a generation and clear parts: %v", names)
	}

	// GC must preserve the tracked generation even after the grace window.
	aged := time.Now().Add(-2 * time.Hour)
	backend.Seed(bucket, backend.Names(bucket)[0], []byte(part+tail), aged)
	orphan := strings.Repeat("b", 96)
	backend.Seed(bucket, prefix+"/blobs/bb/bb/"+orphan, []byte("orphan"), aged)
	res, err := f.retention.RunBlobGC(ctx, actor, false, 100)
	mustOperations(t, err)
	live, err := bs.Exists(ctx, asset.ObjectKey())
	mustOperations(t, err)
	removed, err := bs.Exists(ctx, orphan)
	mustOperations(t, err)
	if res.DeletedBlobs != 1 || !live || removed {
		t.Fatalf("GC did not distinguish the orphan from the tracked generation: %+v", res)
	}

	late, err := f.kernel.StartUpload(ctx, repo, target)
	mustOperations(t, err)
	writeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stall.Store(true)
	result := make(chan error, 1)
	go func() {
		_, err := f.kernel.WriteUpload(writeCtx, repo, target, late.ID, 0, 4, strings.NewReader("late"), "", "")
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("upload failed before reaching GCS: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("late upload request did not end on cancellation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mustOperations(t, f.peerKernel.CancelUpload(ctx, repo, target, late.ID))
	_, err = f.db.Pool().Exec(ctx, "UPDATE upload_sessions SET expires_at=clock_timestamp()-interval '1 second' WHERE id=$1", late.ID)
	mustOperations(t, err)
	clear := func(u domain.UploadSession) error { return bs.(spi.StagingStore).ClearParts(ctx, u.ID) }
	mustOperations(t, f.peer.CleanUpload(ctx, late.ID, clear))
	pending, err := f.peer.PendingUploadCleanup(ctx)
	mustOperations(t, err)
	if slices.ContainsFunc(pending, func(u domain.UploadSession) bool { return u.ID == late.ID }) {
		t.Fatal("expired upload became eligible before the quiet period ended")
	}
	unblock()
	select {
	case <-completed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if len(backend.Names(bucket)) != 2 {
		t.Fatal("late staging object did not commit")
	}
	_, err = f.db.Pool().Exec(ctx, "UPDATE upload_sessions SET updated_at=clock_timestamp()-interval '5 minutes', expires_at=clock_timestamp()-interval '10 minutes' WHERE id=$1", late.ID)
	mustOperations(t, err)
	pending, err = f.peer.PendingUploadCleanup(ctx)
	mustOperations(t, err)
	if !slices.ContainsFunc(pending, func(u domain.UploadSession) bool { return u.ID == late.ID }) {
		t.Fatal("quiet expired upload was not eligible for another sweep")
	}
	mustOperations(t, f.peer.CleanUpload(ctx, late.ID, clear))
	if _, err := f.db.ReadUpload(ctx, late.ID); !domain.IsCode(err, domain.ErrCodeNotFound) || len(backend.Names(bucket)) != 1 {
		t.Fatalf("final sweep left the expired session or its late staging object: %v", err)
	}

	abandoned, err := f.kernel.StartUpload(ctx, repo, target)
	mustOperations(t, err)
	_, err = f.db.Pool().Exec(ctx, "UPDATE upload_sessions SET updated_at=clock_timestamp()-interval '5 minutes', expires_at=clock_timestamp()-interval '10 minutes' WHERE id=$1", abandoned.ID)
	mustOperations(t, err)
	bucketMissing.Store(true)
	mustOperations(t, f.peer.CleanUpload(ctx, abandoned.ID, clear))
	bucketMissing.Store(false)
	if _, err := f.db.ReadUpload(ctx, abandoned.ID); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("expired session survived cleanup of a deleted GCS bucket: %v", err)
	}

	// Completed upload records continue to fence retries until they expire.
	_, err = f.db.Pool().Exec(ctx, "UPDATE upload_sessions SET updated_at=clock_timestamp()-interval '5 minutes', expires_at=clock_timestamp()-interval '10 minutes' WHERE id=$1", upload.ID)
	mustOperations(t, err)
	mustOperations(t, f.peer.CleanUpload(ctx, upload.ID, clear))
	mustOperations(t, f.db.DeleteRepository(ctx, repo.ID))
	res, err = f.retention.RunBlobGC(ctx, actor, false, 100)
	mustOperations(t, err)
	if res.DeletedBlobs != 1 || len(backend.Names(bucket)) != 0 {
		t.Fatalf("GC did not reclaim the deleted repository's blob: %+v", res)
	}
	_, err = f.auth.UpdateStoragePool(ctx, pool.ID, api.UpdateStoragePoolRequest{AuthMode: new("anonymous")})
	mustOperations(t, err)
	if checkPool("anonymous", "") != identity {
		t.Fatal("changing the auth mode changed the backend identity")
	}
	mustOperations(t, f.auth.DeleteStoragePool(ctx, pool.ID))
	if _, err := f.auth.GetStoragePool(ctx, pool.ID); !operationProblem(err, 404, "not_found") {
		t.Fatalf("pool remained after DELETE: %v", err)
	}
}
