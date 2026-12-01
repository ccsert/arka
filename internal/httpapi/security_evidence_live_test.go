package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveAssetEvidenceMatchesCurrentDigest(t *testing.T) {
	dsn := os.Getenv("ARKA_TEST_USAGE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pg, err := postgres.Open(ctx, dsn)
	must(err)
	defer pg.Close()
	must(pg.Migrate(ctx))

	name := "asset-evidence-" + domain.NewRepoID().String()
	cfg, err := json.Marshal(fsstore.Config{RootDir: t.TempDir()})
	must(err)
	pool, err := pg.CreatePool(ctx, domain.StoragePool{Name: name, Driver: "fs", Config: cfg})
	must(err)
	repo, err := pg.CreateRepository(ctx, domain.Repository{
		Name: name, Format: "raw", Type: domain.RepoTypeHosted, PoolID: pool.ID, Online: true,
	})
	must(err)
	member, err := pg.CreateUser(ctx, domain.User{Username: name, Role: domain.RoleMember})
	must(err)
	_, err = pg.UpsertGrant(ctx, domain.Grant{RepoID: repo.ID, UserID: &member.ID, Permission: domain.PermRead, PathPrefix: "visible/"})
	must(err)

	formats := spi.NewFormatRegistry()
	formats.MustRegister(raw.New())
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("fs", fsstore.Factory)
	authorization := auth.NewService(pg, "asset-evidence-test-signing-key", time.Hour)
	k := core.NewKernel(core.KernelOptions{Store: pg, Auth: authorization, Formats: formats, BlobStores: blobs, Events: events.NewBus()})
	defer k.Shutdown(context.Background())
	srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: k, Security: pg}).Handler())
	defer srv.Close()
	token, _, err := authorization.IssueSessionToken(member)
	must(err)
	cli := client.New(srv.URL, token)
	publish := func(path, content string) domain.Asset {
		t.Helper()
		admin := auth.WithPrincipal(ctx, domain.Principal{Role: domain.RoleAdmin, Authenticated: true})
		asset, err := k.PutAsset(admin, spi.PutAssetRequest{Repository: repo, RelPath: path, Body: strings.NewReader(content)})
		must(err)
		return asset
	}
	sign := func(asset domain.Asset, trustedBy string) {
		t.Helper()
		_, err := pg.CreateAssetSignature(ctx, domain.AssetSignature{
			ID: domain.NewAssetSignatureID(), RepoID: repo.ID, AssetID: &asset.ID, AssetPath: asset.Path,
			SHA256: asset.SHA256, Scheme: "cosign", Signature: "fixture", Payload: json.RawMessage("{}"), PayloadRaw: []byte("{}"),
			Verified: true, TrustedBy: trustedBy,
		})
		must(err)
	}
	includeEvidence := true
	assertStatuses := func(want ...api.AssetEvidenceStatus) {
		t.Helper()
		prefix := "visible/"
		tree, err := cli.BrowseRepositoryTree(ctx, repo.ID.String(), &client.BrowseRepositoryTreeParams{
			Prefix: &prefix, IncludeEvidence: &includeEvidence,
		})
		must(err)
		list, err := cli.ListRepositoryAssets(ctx, repo.ID.String(), &client.ListRepositoryAssetsParams{
			IncludeEvidence: &includeEvidence,
		})
		must(err)
		for _, evidence := range []*api.AssetEvidenceStatusList{tree.Evidence, list.Evidence} {
			if evidence == nil || evidence.Total != int64(len(want)) || !slices.Equal(evidence.Items, want) {
				t.Fatalf("unexpected evidence: %+v, want %+v", evidence, want)
			}
		}
	}
	const assetPath = "visible/app core #1.txt"
	old := publish(assetPath, "old content")
	sign(old, "trusted fixture")
	_, err = pg.Pool().Exec(ctx, `
		INSERT INTO vulnerability_scans (id, repo_id, asset_id, asset_path, sha256, scanner, status, high_count, created_at)
		VALUES ($1, $2, $3, $4, $5, 'builtin', 'completed', 3, NOW() - INTERVAL '1 hour')`,
		domain.NewVulnerabilityScanID(), repo.ID, old.ID, old.Path, old.SHA256)
	must(err)
	_, err = pg.Pool().Exec(ctx, `
		INSERT INTO vulnerability_scans (id, repo_id, asset_path, sha256, scanner, status)
		SELECT gen_random_uuid(), $1, 'other/' || item::text, $2, 'builtin', 'completed'
		FROM generate_series(1, 201) item`, repo.ID, old.SHA256)
	must(err)
	assertStatuses(api.AssetEvidenceStatus{
		Path: old.Path, SHA256: old.SHA256, ScanStatus: "completed", HighCount: 3, VerifiedSignature: true,
	})

	current := publish(assetPath, "new content")
	sign(current, "")
	unscanned := api.AssetEvidenceStatus{Path: current.Path, SHA256: current.SHA256, ScanStatus: "unscanned"}
	assertStatuses(unscanned)
	stale, err := pg.ListAssetEvidenceStatuses(ctx, repo.ID, []spi.AssetEvidenceKey{{Path: old.Path, SHA256: old.SHA256}})
	must(err)
	if len(stale) != 0 {
		t.Fatalf("superseded digest returned evidence: %+v", stale)
	}

	sign(current, "trusted fixture")
	verified, err := pg.HasVerifiedSignature(ctx, repo.ID, current.Path, current.SHA256)
	must(err)
	if !verified {
		t.Fatal("download signature check rejected the trusted fixture")
	}
	_, err = pg.Pool().Exec(ctx, `
		INSERT INTO vulnerability_scans (id, repo_id, asset_id, asset_path, sha256, scanner, status, critical_count, created_at)
		VALUES ($1, $3, $4, $5, $6, 'builtin', 'completed', 1, NOW() - INTERVAL '1 minute'),
		       ($2, $3, $4, $5, $6, 'builtin', 'failed', 0, NOW())`,
		domain.NewVulnerabilityScanID(), domain.NewVulnerabilityScanID(), repo.ID, current.ID, current.Path, current.SHA256)
	must(err)
	sameDigestOtherPath := publish("visible/other.txt", "new content")
	hidden := publish("hidden/private.txt", "new content")
	sign(hidden, "trusted fixture")
	assertStatuses(
		api.AssetEvidenceStatus{Path: current.Path, SHA256: current.SHA256, ScanStatus: "failed", VerifiedSignature: verified},
		api.AssetEvidenceStatus{Path: sameDigestOtherPath.Path, SHA256: sameDigestOtherPath.SHA256, ScanStatus: "unscanned"},
	)

	plain, err := cli.ListRepositoryAssets(ctx, repo.ID.String(), nil)
	must(err)
	if plain.Evidence != nil || len(plain.Items) != 2 {
		t.Fatalf("unexpected ordinary asset page: %+v", plain)
	}
	anonymous := client.New(srv.URL, "")
	_, err = anonymous.ListRepositoryAssets(ctx, repo.ID.String(), &client.ListRepositoryAssetsParams{IncludeEvidence: &includeEvidence})
	var problem *client.APIError
	if !errors.As(err, &problem) || problem.Status != http.StatusUnauthorized || problem.RequestID == "" {
		t.Fatalf("expected unauthorized problem with request ID, got %v", err)
	}
}
