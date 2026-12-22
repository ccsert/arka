package oci_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
)

func TestLiveUploadAcrossReplicas(t *testing.T) {
	dsn := os.Getenv("ARKA_TEST_USAGE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	for _, backend := range []string{"fs", "s3"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			open := func() *postgres.Store {
				s, err := postgres.Open(ctx, dsn)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(s.Close)
				return s
			}
			s := open()
			if err := s.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			registry := spi.NewBlobStoreRegistry()
			registry.MustRegister("fs", fsstore.Factory)
			registry.MustRegister("s3", s3store.Factory)
			cfg, _ := json.Marshal(fsstore.Config{RootDir: root})
			if backend == "s3" {
				endpoint := os.Getenv("ARKA_TEST_S3_ENDPOINT")
				if endpoint == "" {
					t.Skip("requires test object storage")
				}
				cfg, _ = json.Marshal(s3store.Config{Endpoint: endpoint, Bucket: "arka-m1-staging-tests", Region: "us-east-1", PathStyle: true, AccessKey: os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("ARKA_TEST_S3_SECRET_KEY")})
			}
			p, err := s.CreatePool(ctx, domain.StoragePool{Name: domain.NewPoolID().String(), Driver: backend, Config: cfg})
			if err != nil {
				t.Fatal(err)
			}
			repo, err := s.CreateRepository(ctx, domain.Repository{Name: domain.NewRepoID().String(), PoolID: p.ID, Type: domain.RepoTypeHosted, Format: "oci", Online: true, WritePolicy: domain.WriteOnce})
			if err != nil {
				t.Fatal(err)
			}
			node := func() (*core.Kernel, *oci.Driver) {
				d := oci.New()
				formats := spi.NewFormatRegistry()
				formats.MustRegister(d)
				k := core.NewKernel(core.KernelOptions{Store: open(), BlobStores: registry, Formats: formats})
				t.Cleanup(func() { _ = k.Shutdown(context.Background()) })
				return k, d
			}
			a, da := node()
			b, db := node()
			prefix := "/v2/" + repo.Name + "/"
			// Direct driver calls bypass the router's authentication middleware.
			// Publication of derived manifests also checks the request context.
			actor := domain.Principal{Authenticated: true, Role: domain.RoleAdmin, UserID: domain.NewUserID()}
			call := func(k *core.Kernel, d *oci.Driver, method, path, body string) *httptest.ResponseRecorder {
				req := httptest.NewRequestWithContext(auth.WithPrincipal(ctx, actor), method, path, strings.NewReader(body))
				rr := httptest.NewRecorder()
				d.ServeV2(rr, req, spi.ProtocolRequest{Repository: repo, RelPath: strings.TrimPrefix(req.URL.Path, prefix), Principal: actor}, false, k)
				return rr
			}
			check := func(r *httptest.ResponseRecorder, want int) {
				t.Helper()
				if r.Code != want {
					t.Fatalf("want %d got %d: %s", want, r.Code, r.Body.String())
				}
			}
			start := func() (string, string) {
				res := call(a, da, "POST", prefix+"org/pkg/blobs/uploads/", "")
				check(res, 202)
				return res.Header().Get("Location"), res.Header().Get("Docker-Upload-UUID")
			}
			first, id := start()
			check(call(b, db, "PATCH", strings.Replace(first, "org/pkg", "org/other", 1), "wrong"), 404)
			var race [2]*httptest.ResponseRecorder
			var wg sync.WaitGroup
			for i := range race {
				wg.Go(func() { race[i] = call(b, db, "PATCH", first, fmt.Sprint(i)) })
			}
			wg.Wait()
			winner := 0
			if race[0].Code == 416 {
				winner = 1
			}
			check(race[winner], 202)
			check(race[1-winner], 416)
			until := race[winner].Header().Get("Location")
			check(call(a, da, "GET", until, ""), 204)
			if err := a.Shutdown(ctx); err != nil {
				t.Fatal(err)
			}
			a, da = node()
			updated := call(a, da, "PATCH", until, "-body")
			check(updated, 202)
			complete := updated.Header().Get("Location")
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(winner)+"-body-tail")))
			check(call(a, da, "PUT", complete+"&digest=sha256:"+strings.Repeat("f", 64), "-bad"), 400)
			final := complete + "&digest=" + url.QueryEscape("sha256:"+digest)
			done := call(b, db, "PUT", final, "-tail")
			check(done, 201)
			check(call(a, da, "PUT", final, "-tail"), 201)
			got := call(a, da, "GET", done.Header().Get("Location"), "")
			check(got, 200)
			if got.Body.String() != fmt.Sprint(winner)+"-body-tail" {
				t.Fatal(got.Body.String())
			}
			wrongBody := "bad-monolithic-" + repo.ID.String()
			wrongSha := fmt.Sprintf("%x", sha256.Sum256([]byte(wrongBody)))
			check(call(b, db, "POST", prefix+"org/pkg/blobs/uploads/?digest=sha256:"+strings.Repeat("f", 64), wrongBody), 400)
			probe, err := registry.Build(ctx, backend, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if exists, err := probe.Exists(ctx, wrongSha); err != nil || exists {
				t.Fatal("mismatching upload left a published object", err)
			}
			count, size, err := s.RepositoryStats(ctx, repo.ID)
			if err != nil || count != 1 || size != int64(got.Body.Len()) {
				t.Fatal(count, size, err)
			}
			if backend == "fs" {
				if _, err := os.Stat(filepath.Join(root, "staging", id)); !os.IsNotExist(err) {
					t.Fatal("staging directory remains", err)
				}
			}
			first, id = start()
			patch := call(b, db, "PATCH", first, got.Body.String())
			check(patch, 202)
			check(call(a, da, "DELETE", first, ""), 204)
			check(call(b, db, "DELETE", first, ""), 204)
			check(call(b, db, "GET", done.Header().Get("Location"), ""), 200)
			first, id = start()
			check(call(b, db, "PATCH", first, "expired"), 202)
			if _, err = s.Pool().Exec(ctx, "UPDATE upload_sessions SET expires_at=now()-interval '1 hour' WHERE id=$1", id); err != nil {
				t.Fatal(err)
			}
			check(call(b, db, "PATCH", first, "x"), 404)
			uid, _ := domain.ParseUploadID(id)
			raw, err := registry.Build(ctx, backend, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.CleanUpload(ctx, uid, func(u domain.UploadSession) error { return raw.(spi.StagingStore).ClearParts(ctx, u.ID) }); err != nil {
				t.Fatal(err)
			}
			if backend == "fs" {
				if _, err := os.Stat(filepath.Join(root, "staging", id)); !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}

			// A legacy digest shared with another image must survive the transactional
			// deletion, and a second replica must observe the image-specific result.
			manifest := `{"schemaVersion":2}`
			manifestDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
			manifestRef := "sha256:" + manifestDigest
			_, err = a.PutAsset(ctx, spi.PutAssetRequest{
				Repository: repo, RelPath: "manifests/sha256/" + manifestDigest,
				Body: strings.NewReader(manifest), ExpectedSHA256: manifestDigest,
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"org/pkg/manifests/latest", "org/pkg/manifests/" + manifestRef, "org/other/manifests/stable"} {
				check(call(a, da, "PUT", prefix+name, manifest), 201)
			}
			check(call(a, da, "DELETE", prefix+"org/pkg/manifests/"+manifestRef, ""), 202)
			check(call(b, db, "GET", prefix+"org/pkg/manifests/"+manifestRef, ""), 404)
			check(call(b, db, "GET", prefix+"org/pkg/manifests/latest", ""), 404)
			check(call(b, db, "GET", prefix+"org/other/manifests/"+manifestRef, ""), 200)
			if stored, err := s.GetAssetByPath(ctx, repo.ID, "manifests/sha256/"+manifestDigest); err != nil || stored.SHA256 != manifestDigest {
				t.Fatalf("shared legacy digest: %+v %v", stored, err)
			}
		})
	}
}
