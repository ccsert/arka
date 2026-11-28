package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/google/uuid"
)

func TestLiveAzureBlobPool(t *testing.T) {
	endpoint, key, nextKey := os.Getenv("ARKA_TEST_AZURE_ENDPOINT"), os.Getenv("ARKA_TEST_AZURE_KEY"), os.Getenv("ARKA_TEST_AZURE_ROTATED_KEY")
	if endpoint == "" || key == "" || nextKey == "" {
		t.Skip("set isolated Azure emulator endpoint and both account keys")
	}
	f := newOperationsFixture(t)
	const account = "arkatest"
	name := "arka-" + uuid.NewString()
	cred, err := azblob.NewSharedKeyCredential(account, key)
	mustOperations(t, err)
	service, err := azblob.NewClientWithSharedKeyCredential(endpoint, cred, nil)
	mustOperations(t, err)
	_, err = service.CreateContainer(f.ctx, name, nil)
	mustOperations(t, err)
	t.Cleanup(func() {
		_, err := service.DeleteContainer(f.ctx, name, nil)
		mustOperations(t, err)
	})

	pool, err := f.auth.CreateStoragePool(f.ctx, api.CreateStoragePoolRequest{
		Name: name, Driver: "azure_blob", AccountName: account, Container: name, Endpoint: endpoint, Prefix: "arka/isolated", AccountKey: key,
	})
	mustOperations(t, err)
	t.Cleanup(func() { mustOperations(t, f.auth.DeleteStoragePool(f.ctx, pool.ID)) })
	id, err := domain.ParsePoolID(pool.ID)
	mustOperations(t, err)
	check := func(mode, accountKey, sasToken string) string {
		t.Helper()
		poolView, err := f.auth.GetStoragePool(f.ctx, pool.ID)
		mustOperations(t, err)
		all, err := f.auth.ListStoragePools(f.ctx)
		mustOperations(t, err)
		wire, err := json.Marshal(all)
		mustOperations(t, err)
		if strings.Contains(string(wire), key) || strings.Contains(string(wire), nextKey) || sasToken != "" && strings.Contains(string(wire), sasToken) {
			t.Fatal("Azure credential leaked in pool list")
		}
		if poolView.Config.AuthMode != mode || poolView.Config.HasAccountKey != (accountKey != "") || poolView.Config.HasSASToken != (sasToken != "") {
			t.Fatalf("wrong Azure pool summary: %+v", poolView.Config)
		}
		var sealed string
		mustOperations(t, f.db.Pool().QueryRow(f.ctx, "SELECT config #>> '{}' FROM storage_pools WHERE id=$1", id).Scan(&sealed))
		if !strings.HasPrefix(sealed, "enc:v1:") {
			t.Fatal("expected versioned ciphertext envelope")
		}
		p, err := f.db.GetPool(f.ctx, id)
		mustOperations(t, err)
		var config struct{ AccountKey, SASToken string }
		mustOperations(t, json.Unmarshal(p.Config, &config))
		if config.AccountKey != accountKey || config.SASToken != sasToken {
			t.Fatal("incorrect decrypted Azure credentials")
		}
		probe, err := f.auth.TestStoragePool(f.ctx, pool.ID)
		mustOperations(t, err)
		if !probe.OK {
			t.Fatalf("Azure pool probe failed: %s", probe.Message)
		}
		return sealed
	}
	before := check("shared_key", key, "")
	store, err := f.kernel.ResolveBlobStore(f.ctx, id)
	mustOperations(t, err)
	payload := bytes.Repeat([]byte("aZURE0123456"), 800_000)
	digest, err := store.Put(f.ctx, bytes.NewReader(payload))
	mustOperations(t, err)
	duplicate, err := store.Put(f.ctx, bytes.NewReader(payload))
	mustOperations(t, err)
	if digest != duplicate || digest.SizeBytes != int64(len(payload)) {
		t.Fatal("Azure multipart put was not idempotent")
	}
	exists, err := store.Exists(f.ctx, digest.SHA256)
	mustOperations(t, err)
	if !exists {
		t.Fatal("uploaded Azure blob is absent")
	}
	presigned, err := store.(spi.PresignableBlobStore).PresignGet(f.ctx, digest.SHA256, time.Minute)
	mustOperations(t, err)
	u, err := http.NewRequestWithContext(f.ctx, http.MethodGet, presigned, nil)
	mustOperations(t, err)
	resp, err := http.DefaultClient.Do(u)
	mustOperations(t, err)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("presigned Azure GET: %d", resp.StatusCode)
	}
	checkAzureBody(t, resp.Body, payload)

	_, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{AccountKey: &nextKey})
	mustOperations(t, err)
	if check("shared_key", nextKey, "") == before {
		t.Fatal("replacing Azure key did not replace ciphertext")
	}
	containerClient := service.ServiceClient().NewContainerClient(name)
	signedURL, err := containerClient.GetSASURL(sas.ContainerPermissions{Read: true, Write: true, Create: true, Delete: true}, time.Now().Add(time.Hour), nil)
	mustOperations(t, err)
	_, sasToken, ok := strings.Cut(signedURL, "?")
	if !ok {
		t.Fatal("test container SAS was not generated")
	}
	_, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{AuthMode: new("sas"), SASToken: &sasToken})
	mustOperations(t, err)
	check("sas", "", sasToken)
	store, err = f.kernel.ResolveBlobStore(f.ctx, id)
	mustOperations(t, err)
	if _, ok := store.(spi.PresignableBlobStore); ok {
		t.Fatal("shared container SAS must never be used as a presigned download")
	}
	rc, err := store.Open(f.ctx, digest.SHA256)
	mustOperations(t, err)
	checkAzureBody(t, rc, payload)
	rc, err = store.(spi.RangeBlobStore).OpenRange(f.ctx, digest.SHA256, 3, 47)
	mustOperations(t, err)
	checkAzureBody(t, rc, payload[3:48])
	mustOperations(t, store.Delete(f.ctx, digest.SHA256))
	mustOperations(t, store.Delete(f.ctx, digest.SHA256))
	exists, err = store.Exists(f.ctx, digest.SHA256)
	mustOperations(t, err)
	if exists {
		t.Fatal("deleted Azure blob still exists")
	}
}

func checkAzureBody(t *testing.T, view io.ReadCloser, want []byte) {
	t.Helper()
	defer view.Close()
	data, err := io.ReadAll(view)
	mustOperations(t, err)
	if !bytes.Equal(data, want) {
		t.Fatalf("incorrect Azure response body (%d bytes, want %d)", len(data), len(want))
	}
}
