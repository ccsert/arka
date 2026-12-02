package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

const (
	migrationOldPush   = "2026-10-01T00:00:00Z"
	migrationWatermark = "2026-10-02T00:00:00.123456789Z"
)

func TestLivePostgresArtifactoryHarborMigration(t *testing.T) {
	for _, driver := range []string{"artifactory", "harbor"} {
		t.Run(driver, func(t *testing.T) {
			f := newV10Fixture(t, "arka-e2e-migration-v11d-"+driver, raw.New(), oci.New())
			cli := f.server(t)
			var updated, corrupt atomic.Bool
			var handler http.HandlerFunc
			var request api.CreateMigrationSourceRequest
			var initialCount, totalCount int64
			version := "7.119.0"
			if driver == "artifactory" {
				handler = artifactoryMigrationServer(&updated, &corrupt)
				request.Password = "artifactory-api-key"
				initialCount, totalCount = 1, 2
			} else {
				handler = harborMigrationServer(&updated, &corrupt)
				request.Username, request.Password = "robot$project+reader", "robot-secret"
				initialCount, totalCount = 4, 7 // config, layers, digest references and tags
				version = "v2.14.0"
			}
			upstream := httptest.NewServer(handler)
			defer upstream.Close()
			request.Driver, request.Name, request.BaseURL = driver, driver, upstream.URL
			source, err := cli.CreateMigrationSource(f.ctx, request)
			mustV10(t, err)
			if !source.HasPassword || source.Driver != driver {
				t.Fatalf("unexpected source DTO %+v", source)
			}
			var storedPassword string
			mustV10(t, f.store.Pool().QueryRow(f.ctx, "SELECT password FROM migration_sources WHERE id=$1", source.ID).Scan(&storedPassword))
			if !strings.HasPrefix(storedPassword, "enc:v1:") || storedPassword == request.Password {
				t.Fatal("migration credential was not stored encrypted")
			}
			preflight, err := cli.PreflightMigrationSource(f.ctx, source.ID)
			mustV10(t, err)
			if !preflight.Reachable || !preflight.RepositoriesReadable || preflight.Version != version ||
				preflight.SupportedCount != 1 || preflight.HostedCount != 1 {
				t.Fatalf("preflight %+v", preflight)
			}
			discovered, err := cli.DiscoverMigrationSourceRepositories(f.ctx, source.ID)
			mustV10(t, err)
			if discovered.Total != 1 || discovered.Items[0].Public == nil || *discovered.Items[0].Public {
				t.Fatalf("discovery %+v", discovered)
			}
			assertPrivateSourceRejectsPublicTarget(t, f, cli, source, discovered.Items[0].Format)
			_, err = cli.ProvisionFromMigrationSource(f.ctx, source.ID, api.ProvisionFromSourceRequest{AnonymousRead: true})
			expectArkaStatus(t, err, http.StatusConflict)
			provisioned, err := cli.ProvisionFromMigrationSource(f.ctx, source.ID, api.ProvisionFromSourceRequest{})
			mustV10(t, err)
			if provisioned.Created != 1 || provisioned.Failed != 0 {
				t.Fatalf("provision %+v", provisioned)
			}
			repo, err := f.store.GetRepositoryByName(f.ctx, "project")
			mustV10(t, err)
			if repo.Type != domain.RepoTypeHosted || repo.AnonymousRead {
				t.Fatalf("provisioned repository %s type=%s public=%v", repo.Name, repo.Type, repo.AnonymousRead)
			}

			start := api.StartMigrationJobRequest{SourceID: source.ID, SourceRepoName: "project", TargetRepoID: repo.ID.String()}
			if driver == "artifactory" {
				assertPartialFullImportRecovers(t, f, cli, source, start, &updated, &corrupt)
				// The recovery check uses its own target. Begin the baseline
				// and incremental passes against the original empty target.
			}
			job, err := cli.StartMigrationJob(f.ctx, start)
			mustV10(t, err)
			job = waitForMigrationJob(t, f.ctx, cli, job.ID)
			if job.Status != "completed" || job.TotalDiscovered != initialCount || job.ImportedCount != initialCount || job.FailedCount != 0 {
				t.Fatalf("full import %+v", job)
			}
			verify := func(expected int64) {
				t.Helper()
				strict := false
				parity, err := cli.VerifyMigrationParity(f.ctx, source.ID, api.VerifyMigrationRequest{
					SourceRepoName: "project", TargetRepoID: repo.ID.String(), AllowExtraInArka: &strict, ShadowReadSample: 10,
				})
				mustV10(t, err)
				if !parity.ReadyForCutover || parity.TotalRemote != expected || parity.Matched != expected ||
					parity.ShadowReadFailed != 0 || int64(parity.ShadowReadPassed) != expected || parity.ExtraInArkaCount != 0 {
					t.Fatalf("strict parity %+v", parity)
				}
			}
			verify(initialCount)

			updated.Store(true)
			corrupt.Store(true)
			since, err := time.Parse(time.RFC3339Nano, migrationWatermark)
			mustV10(t, err)
			start.Since = &since
			job, err = cli.StartMigrationJob(f.ctx, start)
			mustV10(t, err)
			job = waitForMigrationJob(t, f.ctx, cli, job.ID)
			if job.Status != "failed" || job.FailedCount != 1 || !strings.Contains(strings.ToLower(job.LastError), "checksum") {
				t.Fatalf("corrupt download must fail verification %+v", job)
			}
			parity, err := cli.VerifyMigrationParity(f.ctx, source.ID, api.VerifyMigrationRequest{
				SourceRepoName: start.SourceRepoName, TargetRepoID: start.TargetRepoID,
			})
			mustV10(t, err)
			if parity.ReadyForCutover {
				t.Fatalf("partial incremental import reported clean parity: %+v", parity)
			}
			corrupt.Store(false)
			resumed, err := cli.ResumeMigrationJob(f.ctx, job.ID)
			mustV10(t, err)
			resumed = waitForMigrationJob(t, f.ctx, cli, resumed.ID)
			if resumed.Status != "completed" || resumed.FailedCount != 0 || resumed.ImportedCount != totalCount-initialCount {
				t.Fatalf("incremental import after resume %+v", resumed)
			}
			perPass := totalCount - initialCount
			if driver == "harbor" {
				perPass++ // the existing config is in the new manifest's dependency closure
			}
			if resumed.TotalDiscovered != 2*perPass {
				t.Fatalf("resumed task lost its watermark: %+v", resumed)
			}
			verify(totalCount)
		})
	}
}

func assertPrivateSourceRejectsPublicTarget(t *testing.T, f v10Fixture, cli *client.Client, source api.MigrationSource, format string) {
	t.Helper()
	exposed, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{
		Name: "public-project", Format: format, Type: "hosted", AnonymousRead: true,
	})
	mustV10(t, err)
	_, err = cli.ProvisionFromMigrationSource(f.ctx, source.ID, api.ProvisionFromSourceRequest{NamePrefix: "public-"})
	expectArkaStatus(t, err, http.StatusConflict)
	_, err = cli.StartMigrationJob(f.ctx, api.StartMigrationJobRequest{
		SourceID: source.ID, SourceRepoName: "project", TargetRepoID: exposed.ID,
	})
	expectArkaStatus(t, err, http.StatusConflict)

	sourceID, err := domain.ParseMigrationSourceID(source.ID)
	mustV10(t, err)
	targetID, err := domain.ParseRepoID(exposed.ID)
	mustV10(t, err)
	queued, err := f.store.CreateMigrationJob(f.ctx, domain.MigrationJob{
		SourceID: sourceID, TargetRepoID: targetID, SourceRepoName: "project",
	})
	mustV10(t, err)
	if err := f.kernel.ExecuteMigrationJobByID(f.ctx, queued.ID, "admin"); err == nil {
		t.Fatal("worker accepted a private project and an anonymous target")
	}
	queued, err = f.store.GetMigrationJob(f.ctx, queued.ID)
	mustV10(t, err)
	if queued.Status != domain.MigrationStatusFailed || queued.ImportedCount != 0 ||
		!strings.Contains(queued.LastError, "anonymous read enabled") {
		t.Fatalf("worker did not block the anonymous target: %+v", queued)
	}
}

func assertPartialFullImportRecovers(t *testing.T, f v10Fixture, cli *client.Client, source api.MigrationSource,
	start api.StartMigrationJobRequest, updated, corrupt *atomic.Bool) {
	t.Helper()
	target, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "partial-full-import", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	start.TargetRepoID = target.ID
	updated.Store(true)
	corrupt.Store(true)
	job, err := cli.StartMigrationJob(f.ctx, start)
	mustV10(t, err)
	job = waitForMigrationJob(t, f.ctx, cli, job.ID)
	if job.Status != "failed" || job.ImportedCount != 1 || job.FailedCount != 1 || !strings.Contains(strings.ToLower(job.LastError), "checksum") {
		t.Fatalf("expected one publication and one checksum failure: %+v", job)
	}
	parity, err := cli.VerifyMigrationParity(f.ctx, source.ID, api.VerifyMigrationRequest{
		SourceRepoName: start.SourceRepoName, TargetRepoID: target.ID,
	})
	mustV10(t, err)
	if parity.ReadyForCutover || parity.MissingCount != 1 {
		t.Fatalf("failed full import reported clean parity: %+v", parity)
	}
	corrupt.Store(false)
	// Simulate a job completed by the previous release with failed items.
	_, err = f.store.Pool().Exec(f.ctx, "UPDATE migration_jobs SET status='completed' WHERE id=$1", job.ID)
	mustV10(t, err)
	_, err = cli.ResumeMigrationJob(f.ctx, job.ID)
	mustV10(t, err)
	job = waitForMigrationJob(t, f.ctx, cli, job.ID)
	if job.Status != "completed" || job.FailedCount != 0 || job.ImportedCount != 2 || job.SkippedCount != 1 {
		t.Fatalf("failed full import could not resume: %+v", job)
	}
	updated.Store(false)
}

func artifactoryMigrationServer(updated, corrupt *atomic.Bool) http.HandlerFunc {
	const original, latest = "raw-package-v1", "raw-package-v2"
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-JFrog-Art-Api") != "artifactory-api-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/artifactory/api/system/ping":
			fmt.Fprint(w, "OK")
		case "/artifactory/api/system/version":
			fmt.Fprint(w, `{"version":"7.119.0"}`)
		case "/artifactory/api/repositories":
			fmt.Fprint(w, `[{"key":"project","type":"LOCAL","packageType":"Generic"}]`)
		case "/artifactory/api/storage/project":
			fmt.Fprintf(w, `{"files":[{"uri":"/pkg/old","size":%d,"sha2":%q,"lastModified":%q}`, len(original), sha256Hex([]byte(original)), migrationOldPush)
			if updated.Load() {
				fmt.Fprintf(w, `,{"uri":"/pkg/new","size":%d,"sha2":%q,"lastModified":%q}`, len(latest), sha256Hex([]byte(latest)), migrationWatermark)
			}
			fmt.Fprint(w, "]}")
		case "/artifactory/project/pkg/old":
			fmt.Fprint(w, original)
		case "/artifactory/project/pkg/new":
			if corrupt.Load() {
				fmt.Fprint(w, strings.Repeat("x", len(latest)))
				return
			}
			fmt.Fprint(w, latest)
		default:
			http.NotFound(w, r)
		}
	}
}

func harborMigrationServer(updated, corrupt *atomic.Bool) http.HandlerFunc {
	const config, original, latest = "{}", "old layer", "new layer"
	configDigest := "sha256:" + sha256Hex([]byte(config))
	manifest := func(layer string) (string, string, string) {
		layerDigest := "sha256:" + sha256Hex([]byte(layer))
		body := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",
			"config":{"digest":%q,"size":%d},"layers":[{"digest":%q,"size":%d}]}`,
			configDigest, len(config), layerDigest, len(layer))
		return body, "sha256:" + sha256Hex([]byte(body)), layerDigest
	}
	oldManifest, oldDigest, oldLayer := manifest(original)
	newManifest, newDigest, newLayer := manifest(latest)
	const imagePath = "/v2/project/nested/app/"
	return func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
		basic := ok && user == "robot$project+reader" && pw == "robot-secret"
		if strings.HasPrefix(r.URL.Path, imagePath) {
			if r.Header.Get("Authorization") != "Bearer registry-token" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="/service/token",service="harbor-registry",scope="repository:project/nested/app:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		} else if !basic {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v2.0/health":
			fmt.Fprint(w, `{"status":"healthy"}`)
		case "/api/v2.0/systeminfo":
			fmt.Fprint(w, `{"harbor_version":"v2.14.0"}`)
		case "/api/v2.0/users/current":
			w.WriteHeader(http.StatusPreconditionFailed)
		case "/api/v2.0/projects":
			fmt.Fprint(w, `[{"name":"project","metadata":{"public":"false"}}]`)
		case "/api/v2.0/projects/project/repositories":
			fmt.Fprint(w, `[{"name":"project/nested/app"}]`)
		case "/api/v2.0/projects/project/repositories/nested%2Fapp/artifacts":
			fmt.Fprintf(w, `[{"digest":%q,"push_time":%q,"tags":[{"name":"v1","push_time":%q}]}`, oldDigest, migrationOldPush, migrationOldPush)
			if updated.Load() {
				fmt.Fprintf(w, `,{"digest":%q,"push_time":%q,"tags":[{"name":"v2","push_time":%q}]}`, newDigest, migrationWatermark, migrationWatermark)
			}
			fmt.Fprint(w, "]")
		case "/service/token":
			fmt.Fprint(w, `{"token":"registry-token"}`)
		case imagePath + "manifests/" + oldDigest:
			fmt.Fprint(w, oldManifest)
		case imagePath + "manifests/" + newDigest:
			fmt.Fprint(w, newManifest)
		case imagePath + "blobs/" + configDigest:
			fmt.Fprint(w, config)
		case imagePath + "blobs/" + oldLayer:
			fmt.Fprint(w, original)
		case imagePath + "blobs/" + newLayer:
			if corrupt.Load() {
				fmt.Fprint(w, strings.Repeat("x", len(latest)))
				return
			}
			fmt.Fprint(w, latest)
		default:
			http.NotFound(w, r)
		}
	}
}
