package azure

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
)

func TestAzuriteOCIUploadAcrossReplicas(t *testing.T) {
	endpoint, dsn := os.Getenv("ARKA_TEST_AZURE_ENDPOINT"), os.Getenv("ARKA_TEST_AZURE_DATABASE_URL")
	if endpoint == "" || dsn == "" {
		t.Skip("set ARKA_TEST_AZURE_ENDPOINT (including /arkatest) and ARKA_TEST_AZURE_DATABASE_URL for Azurite and isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg := testConfig(endpoint)
	cfg.Container = "test-" + domain.NewPoolID().String()
	direct, err := New(cfg)
	requireNoError(t, err)
	azure := direct.(*sharedKeyStore)
	_, err = azure.container.Create(ctx, nil)
	requireNoError(t, err)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_, err := azure.container.Delete(cleanup, nil)
		requireNoError(t, err)
	})

	registry := spi.NewBlobStoreRegistry()
	registry.MustRegisterWithIdentity("azure_blob", Factory, BackendIdentity)
	open := func() *postgres.Store {
		db, err := postgres.OpenWithBlobStoreRegistry(ctx, dsn, registry)
		requireNoError(t, err)
		t.Cleanup(db.Close)
		return db
	}
	db, peer := open(), open()
	requireNoError(t, db.Migrate(ctx))
	config, err := json.Marshal(cfg)
	requireNoError(t, err)
	pool, err := db.CreatePool(ctx, domain.StoragePool{Name: cfg.Container, Driver: "azure_blob", Config: config})
	requireNoError(t, err)
	repo, err := db.CreateRepository(ctx, domain.Repository{Name: cfg.Container, PoolID: pool.ID, Format: "oci",
		Type: domain.RepoTypeHosted, Online: true, WritePolicy: domain.WriteOnce})
	requireNoError(t, err)
	node := func(store *postgres.Store) *core.Kernel {
		formats := spi.NewFormatRegistry()
		formats.MustRegister(oci.New())
		k := core.NewKernel(core.KernelOptions{Store: store, BlobStores: registry, Formats: formats,
			Auth: auth.NewService(store, "azurite-test-signing", time.Hour)})
		t.Cleanup(func() { requireNoError(t, k.Shutdown(context.Background())) })
		return k
	}
	a, b := node(db), node(peer)
	driver := oci.New()
	admin := domain.Principal{Authenticated: true, Role: domain.RoleAdmin}
	base := "/v2/" + repo.Name + "/"
	call := func(k *core.Kernel, method, requestPath, data string, status int) http.Header {
		t.Helper()
		body := data
		if method == http.MethodGet {
			body = ""
		}
		req := httptest.NewRequestWithContext(ctx, method, requestPath, strings.NewReader(body))
		rec := httptest.NewRecorder()
		driver.ServeV2(rec, req, spi.ProtocolRequest{Repository: repo, Principal: admin,
			RelPath: strings.TrimPrefix(req.URL.Path, base)}, false, k)
		if rec.Code != status {
			t.Fatalf("%s %s on OCI replica = %d, want %d: %s", method, requestPath, rec.Code, status, rec.Body.String())
		}
		if method == http.MethodGet && status == http.StatusOK && rec.Body.String() != data {
			t.Fatalf("published payload differs (size %d, want %d)", rec.Body.Len(), len(data))
		}
		return rec.Header()
	}
	start := func() (string, domain.UploadID) {
		t.Helper()
		h := call(a, http.MethodPost, base+"org/app/blobs/uploads/", "", http.StatusAccepted)
		id, err := domain.ParseUploadID(h.Get("Docker-Upload-UUID"))
		requireNoError(t, err)
		return h.Get("Location"), id
	}
	checkParts := func(id domain.UploadID, want int) {
		t.Helper()
		prefix := azure.stagingPrefix(id)
		page, err := azure.container.NewListBlobsFlatPager(&container.ListBlobsFlatOptions{Prefix: &prefix}).NextPage(ctx)
		requireNoError(t, err)
		if got := len(page.Segment.BlobItems); got != want {
			t.Fatalf("session %s staging part count = %d, want %d", id, got, want)
		}
	}

	// More than 8 MiB exercises the Azure block-list commit to the generation key.
	first, second, tail := strings.Repeat("a", (4<<20)+1), strings.Repeat("b", 4<<20), "tail"
	upload, id := start()
	upload = call(b, http.MethodPatch, upload, first, http.StatusAccepted).Get("Location")
	if r := call(a, http.MethodGet, upload, "", http.StatusNoContent).Get("Range"); r != "0-4194304" {
		t.Fatalf("resumed range = %q", r)
	}
	upload = call(a, http.MethodPatch, upload, second, http.StatusAccepted).Get("Location")
	checkParts(id, 3)
	payload := first + second + tail
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(payload)))
	final := upload + "&digest=" + url.QueryEscape(digest)
	call(a, http.MethodPut, upload+"&digest=sha256:"+strings.Repeat("f", 64), tail, http.StatusBadRequest)
	checkParts(id, 3)
	published := call(b, http.MethodPut, final, tail, http.StatusCreated).Get("Location")
	call(a, http.MethodPut, final, tail, http.StatusCreated)
	call(a, http.MethodGet, published, payload, http.StatusOK)
	checkParts(id, 0)

	upload, id = start()
	upload = call(b, http.MethodPatch, upload, "cancel me", http.StatusAccepted).Get("Location")
	checkParts(id, 1)
	call(a, http.MethodDelete, upload, "", http.StatusNoContent)
	call(b, http.MethodDelete, upload, "", http.StatusNoContent)
	checkParts(id, 0)

	upload, id = start()
	upload = call(b, http.MethodPatch, upload, "expire me", http.StatusAccepted).Get("Location")
	checkParts(id, 1)
	_, err = db.Pool().Exec(ctx, "UPDATE upload_sessions SET expires_at=clock_timestamp() WHERE id=$1", id)
	requireNoError(t, err)
	call(a, http.MethodPatch, upload, "too late", http.StatusNotFound)
	pending, err := db.PendingUploadCleanup(ctx)
	requireNoError(t, err)
	if !slices.ContainsFunc(pending, func(u domain.UploadSession) bool { return u.ID == id }) {
		t.Fatalf("expired session %s was not scheduled for cleanup", id)
	}
	requireNoError(t, peer.CleanUpload(ctx, id, func(session domain.UploadSession) error {
		return azure.ClearParts(ctx, session.ID)
	}))
	checkParts(id, 0)

	backend, err := a.ResolveBlobStore(ctx, pool.ID)
	requireNoError(t, err)
	var generations []spi.GenerationObject
	requireNoError(t, backend.(spi.GenerationObjectInventory).WalkGenerationObjects(ctx, time.Now().Add(time.Minute), func(obj spi.GenerationObject) error {
		generations = append(generations, obj)
		return nil
	}))
	if len(generations) != 1 || !strings.HasPrefix(generations[0].Key, strings.TrimPrefix(digest, "sha256:")) ||
		generations[0].SizeBytes != int64(len(payload)) {
		t.Fatalf("ordinary Azure generations = %v", generations)
	}

	requireNoError(t, a.BootstrapAdmin(ctx, "admin", "azurite-test-password"))
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/storage-pools/"+pool.ID.String(), nil)
	req.SetBasicAuth("admin", "azurite-test-password")
	rec := httptest.NewRecorder()
	httpapi.NewServer(httpapi.ServerOptions{Kernel: a}).Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("storage pool response = %d: %s", rec.Code, rec.Body.String())
	}
	var view api.StoragePool
	requireNoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	if want := (api.StoragePoolCapabilities{UploadStaging: true, GenerationCleanup: true, PresignedDownload: true}); view.Capabilities != want {
		t.Fatalf("pool capabilities = %+v, want %+v", view.Capabilities, want)
	}
	if strings.Contains(rec.Body.String(), testKey) {
		t.Fatal("pool response exposed the account key")
	}
	t.Run("deleted container allows pool deletion", func(t *testing.T) {
		testAzuriteDeletedContainerCleanup(t, ctx, db, a, cfg, admin)
	})
}

func testAzuriteDeletedContainerCleanup(t *testing.T, ctx context.Context, db *postgres.Store, k *core.Kernel, cfg Config, admin domain.Principal) {
	t.Helper()
	cfg.Container = "test-" + domain.NewPoolID().String()
	rawBackend, err := New(cfg)
	requireNoError(t, err)
	backend := rawBackend.(*sharedKeyStore)
	_, err = backend.container.Create(ctx, nil)
	requireNoError(t, err)
	deleted := false
	t.Cleanup(func() {
		if !deleted {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := backend.container.Delete(cleanup, nil)
			requireNoError(t, err)
		}
	})
	config, err := json.Marshal(cfg)
	requireNoError(t, err)
	pool, err := db.CreatePool(ctx, domain.StoragePool{Name: cfg.Container, Driver: "azure_blob", Config: config})
	requireNoError(t, err)
	repo, err := db.CreateRepository(ctx, domain.Repository{Name: cfg.Container, PoolID: pool.ID, Format: "oci",
		Type: domain.RepoTypeHosted, Online: true, WritePolicy: domain.WriteOnce})
	requireNoError(t, err)
	session, err := k.StartUpload(ctx, repo, "org/deleted")
	requireNoError(t, err)
	_, err = k.WriteUpload(ctx, repo, session.Target, session.ID, 0, 4, strings.NewReader("part"), "", "")
	requireNoError(t, err)
	_, err = backend.container.Delete(ctx, nil)
	requireNoError(t, err)
	deleted = true
	requireNoError(t, db.DeleteRepository(ctx, repo.ID))
	if err := k.DeleteStoragePool(ctx, admin, pool.ID); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("pool deletion with pending upload = %v, want conflict", err)
	}

	_, err = db.Pool().Exec(ctx, "UPDATE upload_sessions SET expires_at=clock_timestamp() WHERE id=$1", session.ID)
	requireNoError(t, err)
	clear := func(u domain.UploadSession) error { return backend.ClearParts(ctx, u.ID) }
	requireNoError(t, db.CleanUpload(ctx, session.ID, clear))
	// The first successful sweep retains the row for the expiry quiet period.
	_, err = db.Pool().Exec(ctx, `UPDATE upload_sessions SET expires_at=now()-interval '1 hour',
		updated_at=now()-interval '10 minutes' WHERE id=$1`, session.ID)
	requireNoError(t, err)
	requireNoError(t, db.CleanUpload(ctx, session.ID, clear))
	requireNoError(t, k.DeleteStoragePool(ctx, admin, pool.ID))
}
