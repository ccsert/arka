package e2e

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

// Fail catalog registration after RustFS has confirmed the staged object.
type interruptedCopyPublication struct {
	*postgres.Store
	digest string
}

func (s interruptedCopyPublication) CommitBlobWrite(ctx context.Context, blob domain.Blob, missing *domain.Blob) (domain.Blob, error) {
	if blob.SHA256 == s.digest {
		return domain.Blob{}, errors.New("fixture interrupted copy before catalog registration")
	}
	return s.Store.CommitBlobWrite(ctx, blob, missing)
}

func TestLiveMigrationVerifiedCopyRejectsReplacementAndResumesOCI(t *testing.T) {
	const destination = "arka-verified-copy-e2e"
	const repoName = "copied-images"
	f := newV10Fixture(t, destination, oci.New())
	cli := f.server(t)
	ctx := f.ctx
	sourceBucket := "arka-copy-source-" + strings.TrimPrefix(f.namespace, "v10_")
	sourceStorage, err := s3store.New(v10S3Config(sourceBucket))
	mustV10(t, err)
	mustV10(t, sourceStorage.EnsureBucket(ctx))
	blob := []byte(`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`)
	bodyHash := sha256Hex(blob)
	blobPath := "v2/acme/demo/blobs/sha256:" + bodyHash
	tagPath := "v2/acme/demo/manifests/stable"
	media := "application/vnd.oci.image.manifest.v1+json"
	manifest := fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","size":%d,"digest":"sha256:%s"},"layers":[]}`, media, len(blob), bodyHash)
	nexus, downloads := serveNexusMigrationMatrix(t, []migrationFormatCase{{
		format: "oci", rawFormat: "docker", assets: []sourceMigrationAsset{{path: blobPath, data: blob}, {path: tagPath, mediaType: media, data: manifest}},
	}})
	source, err := cli.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{Name: "verified-copy-test", Driver: "nexus3", BaseURL: nexus.URL})
	mustV10(t, err)
	repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: repoName, Format: "oci", Type: "hosted", AnonymousRead: true})
	mustV10(t, err)
	_, err = sourceStorage.PutWithKey(ctx, strings.NewReader("replacement"), func(spi.BlobDigest) (string, error) { return bodyHash, nil })
	mustV10(t, err)
	t.Cleanup(func() { mustV10(t, sourceStorage.Delete(ctx, bodyHash)) })
	storageIdentity := v10S3Config(destination).Endpoint + "/" + destination
	quoteETag := fmt.Sprintf(`"%x"`, md5.Sum(blob))
	raw := fmt.Sprintf(`{"sourceId":%q,"targetRepoId":%q,"sourceRepo":"oci","targetIdentity":%q,"sourceBucket":%q,"objects":[{"path":%q,"objectKey":%q,"etag":%q,"sha256":%q,"size":%d}]}`,
		source.ID, repo.ID, storageIdentity, sourceBucket, blobPath, "blobs/"+bodyHash[:2]+"/"+bodyHash[2:4]+"/"+bodyHash, quoteETag, bodyHash, len(blob))
	inv, err := core.LoadMigrationCopyInventory(strings.NewReader(raw))
	mustV10(t, err)
	boot := func(store spi.Store) (v10Fixture, *client.Client) {
		f := newV10KernelWithCopy(t, ctx, f.store, store, v10S3Config(destination), inv, oci.New())
		srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel}).Handler())
		t.Cleanup(srv.Close)
		admin, err := f.store.GetUserByUsername(ctx, "admin")
		mustV10(t, err)
		token, _, err := f.auth.IssueSessionToken(admin)
		mustV10(t, err)
		return f, client.New(srv.URL, token)
	}
	active, c := boot(f.store)
	f.cleanupBlobs(t, blob, manifest)
	job, err := c.StartMigrationJob(ctx, api.StartMigrationJobRequest{SourceID: source.ID, SourceRepoName: "oci", TargetRepoID: repo.ID})
	mustV10(t, err)
	failed := waitForMigrationJob(t, ctx, c, job.ID)
	if failed.Status != "failed" || failed.FailedCount != 1 || downloads.Load() != 0 {
		t.Fatalf("source replacement was not blocked before publication: %+v, HTTP downloads=%d", failed, downloads.Load())
	}
	repoID, err := domain.ParseRepoID(repo.ID)
	mustV10(t, err)
	if _, err := f.store.GetAssetByPath(ctx, repoID, "blobs/"+bodyHash); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("unexpected catalog visibility after copy failure: %v", err)
	}
	mustV10(t, active.kernel.Shutdown(ctx))
	_, err = sourceStorage.PutWithKey(ctx, bytes.NewReader(blob), func(spi.BlobDigest) (string, error) { return bodyHash, nil })
	mustV10(t, err)
	pending, interrupted := boot(interruptedCopyPublication{Store: f.store, digest: bodyHash})
	_, err = interrupted.ResumeMigrationJob(ctx, job.ID)
	mustV10(t, err)
	stagedFailure := waitForMigrationJob(t, ctx, interrupted, job.ID)
	if stagedFailure.Status != "failed" || !strings.Contains(stagedFailure.LastError, "fixture interrupted copy") || downloads.Load() != 0 {
		t.Fatalf("copy did not stop between staged bytes and catalog registration: %+v", stagedFailure)
	}
	var orphanKey string
	err = f.store.Pool().QueryRow(ctx, "SELECT storage_key FROM pending_blob_deletes WHERE sha256=$1 AND NOT write_unconfirmed ORDER BY created_at DESC LIMIT 1", bodyHash).Scan(&orphanKey)
	mustV10(t, err)
	exists, err := pending.blob.Exists(ctx, orphanKey)
	mustV10(t, err)
	if !exists {
		t.Fatal("expected staged object retained for reclamation")
	}
	t.Cleanup(func() { mustV10(t, pending.blob.Delete(ctx, orphanKey)) })
	if _, err := f.store.GetAssetByPath(ctx, repoID, "blobs/"+bodyHash); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("staged generation became visible: %v", err)
	}
	mustV10(t, pending.kernel.Shutdown(ctx))
	_, restarted := boot(f.store)
	_, err = restarted.ResumeMigrationJob(ctx, job.ID)
	mustV10(t, err)
	got := waitForMigrationJob(t, ctx, restarted, job.ID)
	if got.Status != "completed" || got.FailedCount != 0 || downloads.Load() != 1 {
		t.Fatalf("resume did not copy the blob and stream only the tag: %+v, HTTP downloads=%d", got, downloads.Load())
	}
	for _, x := range []struct {
		path string
		data []byte
	}{{"/v2/" + repoName + "/acme/demo/blobs/sha256:" + bodyHash, blob}, {"/v2/" + repoName + "/acme/demo/manifests/stable", manifest}} {
		res, err := http.Get(restarted.BaseURL + x.path)
		mustV10(t, err)
		raw, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		mustV10(t, err)
		if res.StatusCode != 200 || !bytes.Equal(raw, x.data) {
			t.Fatalf("cold read %s: %d %s", x.path, res.StatusCode, raw)
		}
	}
	if oras, err := exec.LookPath("oras"); err == nil {
		ref := strings.TrimPrefix(restarted.BaseURL, "http://") + "/" + repoName + "/acme/demo:stable"
		out, err := exec.CommandContext(ctx, oras, "copy", "--from-plain-http", "--to-oci-layout", ref, t.TempDir()+":stable").CombinedOutput()
		if err != nil {
			t.Fatalf("ORAS cold copy: %v: %s", err, out)
		}
	}
	asset, err := f.store.GetAssetByPath(ctx, repoID, "blobs/"+bodyHash)
	mustV10(t, err)
	if asset.SHA256 != bodyHash {
		t.Fatalf("wrong persisted digest: %s", asset.SHA256)
	}
}
