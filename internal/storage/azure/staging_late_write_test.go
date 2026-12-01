package azure

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/store/postgres"
)

func TestAzureLateStagedWriteIsReaped(t *testing.T) {
	dsn := os.Getenv("ARKA_TEST_AZURE_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ARKA_TEST_AZURE_DATABASE_URL to run the late-write test against isolated PostgreSQL")
	}
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	mock := &mockAzure{objects: make(map[string]mockBlob), now: time.Now().UTC()}
	received, commit, committed := make(chan string, 1), make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(commit) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			mock.ServeHTTP(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/arkatest/artifacts/")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- name
		// Deliberately outlive the request context as a storage server can.
		<-commit
		mock.mu.Lock()
		mock.objects[name] = mockBlob{body, mock.now}
		mock.mu.Unlock()
		close(committed)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	defer release()

	registry := spi.NewBlobStoreRegistry()
	registry.MustRegisterWithIdentity("azure_blob", Factory, BackendIdentity)
	db, err := postgres.OpenWithBlobStoreRegistry(ctx, dsn, registry)
	requireNoError(t, err)
	defer db.Close()
	requireNoError(t, db.Migrate(ctx))
	raw, err := json.Marshal(testConfig(server.URL + "/arkatest"))
	requireNoError(t, err)
	pool, err := db.CreatePool(ctx, domain.StoragePool{Name: domain.NewPoolID().String(), Driver: "azure_blob", Config: raw})
	requireNoError(t, err)
	repo, err := db.CreateRepository(ctx, domain.Repository{Name: domain.NewRepoID().String(), PoolID: pool.ID,
		Format: "oci", Type: domain.RepoTypeHosted, Online: true, WritePolicy: domain.WriteOnce})
	requireNoError(t, err)
	k := core.NewKernel(core.KernelOptions{Store: db, BlobStores: registry})
	defer func() { requireNoError(t, k.Shutdown(context.Background())) }()
	const target = "org/late"
	session, err := k.StartUpload(ctx, repo, target)
	requireNoError(t, err)

	writeCtx, cancelWrite := context.WithCancel(ctx)
	defer cancelWrite()
	writeResult := make(chan error, 1)
	go func() {
		_, err := k.WriteUpload(writeCtx, repo, target, session.ID, 0, 4, strings.NewReader("late"), "", "")
		writeResult <- err
	}()
	var name string
	select {
	case name = <-received:
	case err := <-writeResult:
		t.Fatalf("write returned before the server received its body: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancelWrite()
	select {
	case err := <-writeResult:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("write error = %v, want cancellation", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	requireNoError(t, k.CancelUpload(ctx, repo, target, session.ID))
	retained, err := db.ReadUpload(ctx, session.ID)
	requireNoError(t, err)
	if !retained.Cancelled || retained.Cleaned {
		t.Fatalf("eager cleanup lost the pending recheck: cancelled=%v cleaned=%v", retained.Cancelled, retained.Cleaned)
	}
	pendingCheck := func() bool {
		t.Helper()
		pending, err := db.PendingUploadCleanup(ctx)
		requireNoError(t, err)
		return slices.ContainsFunc(pending, func(item domain.UploadSession) bool { return item.ID == session.ID })
	}
	if pendingCheck() {
		t.Fatal("reaper must respect the quiet period")
	}

	mock.mu.Lock()
	firstListings := slices.Clone(mock.listResults)
	mock.mu.Unlock()
	if want := []mockListResult{{prefix: testPrefix + "/staging/" + session.ID.String() + "/"}}; !slices.Equal(firstListings, want) {
		t.Fatalf("list responses before releasing the PUT = %+v, want one complete empty response for the session: %+v", firstListings, want)
	}

	release()
	select {
	case <-committed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	checkObject := func(want bool) {
		t.Helper()
		mock.mu.Lock()
		_, exists := mock.objects[name]
		mock.mu.Unlock()
		if exists != want {
			t.Fatalf("late staged blob exists = %v, want %v", exists, want)
		}
	}
	checkObject(true)

	// Advance the durable cleanup timestamps without a real-time sleep.
	_, err = db.Pool().Exec(ctx, "UPDATE upload_sessions SET updated_at=clock_timestamp()-interval '10 minutes' WHERE id=$1", session.ID)
	requireNoError(t, err)
	if !pendingCheck() {
		t.Fatal("cancelled session disappeared from the reaper")
	}
	backend, err := k.ResolveBlobStore(ctx, pool.ID)
	requireNoError(t, err)
	stage := backend.(spi.StagingStore)
	clear := func(session domain.UploadSession) error { return stage.ClearParts(ctx, session.ID) }
	requireNoError(t, db.CleanUpload(ctx, session.ID, clear))
	checkObject(false)
	retained, err = db.ReadUpload(ctx, session.ID)
	requireNoError(t, err)
	if !retained.Cleaned || pendingCheck() {
		t.Fatal("session was not marked clean after the delayed sweep")
	}

	// Expiry starts a fresh quiet period under the row lock, even for an
	// already-cleaned session and even if the nominal expiry was long ago.
	_, err = db.Pool().Exec(ctx, `UPDATE upload_sessions
		SET expires_at=clock_timestamp()-interval '1 hour', updated_at=clock_timestamp()-interval '2 hours' WHERE id=$1`, session.ID)
	requireNoError(t, err)
	if !pendingCheck() {
		t.Fatal("already-cleaned session was not scheduled at expiry")
	}
	requireNoError(t, db.CleanUpload(ctx, session.ID, clear))
	if pendingCheck() {
		t.Fatal("expired session was eligible before the quiet period measured from its first expiry sweep")
	}
	mock.mu.Lock()
	mock.objects[name] = mockBlob{[]byte("late"), mock.now}
	mock.mu.Unlock()
	_, err = db.Pool().Exec(ctx, "UPDATE upload_sessions SET updated_at=clock_timestamp()-interval '10 minutes' WHERE id=$1", session.ID)
	requireNoError(t, err)
	if !pendingCheck() {
		t.Fatal("expired session disappeared from the final reaper")
	}
	requireNoError(t, db.CleanUpload(ctx, session.ID, clear))
	checkObject(false)
	if pendingCheck() {
		t.Fatal("session still pending after the final expiry sweep")
	}
	var retainedRows int
	requireNoError(t, db.Pool().QueryRow(ctx, "SELECT count(*) FROM upload_sessions WHERE id=$1", session.ID).Scan(&retainedRows))
	if retainedRows != 0 {
		t.Fatal("session row survived the final expiry sweep")
	}
}
