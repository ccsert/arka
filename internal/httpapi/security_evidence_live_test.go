package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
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
	"github.com/jackc/pgx/v5"
)

type unavailableAssetEvidenceStore struct{ spi.SecurityStore }

func (unavailableAssetEvidenceStore) ListAssetEvidenceStatuses(context.Context, domain.RepoID, []spi.AssetEvidenceKey) ([]spi.AssetEvidenceStatus, error) {
	return nil, domain.StorageError("evidence unavailable in test", nil)
}

func TestLiveAssetEvidenceMatchesCurrentDigest(t *testing.T) {
	dsn := os.Getenv("ARKA_TEST_USAGE_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("ARKA_E2E_DATABASE_URL")
	}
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
	root, err := pgx.Connect(ctx, dsn)
	must(err)
	defer root.Close(context.Background())
	schema := "asset_evidence_" + strings.ReplaceAll(domain.NewRepoID().String(), "-", "")
	_, err = root.Exec(ctx, "CREATE SCHEMA "+schema)
	must(err)
	defer func() {
		_, err := root.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		must(err)
	}()
	uri, err := url.Parse(dsn)
	must(err)
	params := uri.Query()
	params.Set("search_path", schema)
	uri.RawQuery = params.Encode()
	pg, err := postgres.Open(ctx, uri.String())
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
	sign := func(asset domain.Asset, trustedBy, keyID string) domain.AssetSignature {
		t.Helper()
		sig, err := pg.CreateAssetSignature(ctx, domain.AssetSignature{
			ID: domain.NewAssetSignatureID(), RepoID: asset.RepoID, AssetID: &asset.ID, AssetPath: asset.Path, KeyID: keyID,
			SHA256: asset.SHA256, Scheme: "cosign", Signature: "fixture", Payload: json.RawMessage("{}"), PayloadRaw: []byte("{}"),
			Verified: true, TrustedBy: trustedBy,
		})
		must(err)
		return sig
	}
	includeEvidence := true
	assertStatuses := func(repoID domain.RepoID, want ...api.AssetEvidenceStatus) {
		t.Helper()
		prefix := "visible/"
		tree, err := cli.BrowseRepositoryTree(ctx, repoID.String(), &client.BrowseRepositoryTreeParams{
			Prefix: &prefix, IncludeEvidence: &includeEvidence,
		})
		must(err)
		list, err := cli.ListRepositoryAssets(ctx, repoID.String(), &client.ListRepositoryAssetsParams{
			IncludeEvidence: &includeEvidence,
		})
		must(err)
		if tree.EvidenceUnavailable || list.EvidenceUnavailable {
			t.Fatalf("unexpected evidence failure for %s", repoID)
		}
		for _, evidence := range []*api.AssetEvidenceStatusList{tree.Evidence, list.Evidence} {
			if evidence == nil || evidence.Total != int64(len(want)) || !slices.Equal(evidence.Items, want) {
				t.Fatalf("unexpected evidence: %+v, want %+v", evidence, want)
			}
		}
	}
	const assetPath = "visible/app core #1.txt"
	old := publish(assetPath, "old content")
	sign(old, "trusted fixture", "")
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
	assertStatuses(repo.ID, api.AssetEvidenceStatus{
		Path: old.Path, SHA256: old.SHA256, ScanStatus: "completed", HighCount: 3, VerifiedSignature: true,
	})

	current := publish(assetPath, "new content")
	sign(current, "", "")
	unscanned := api.AssetEvidenceStatus{Path: current.Path, SHA256: current.SHA256, ScanStatus: "unscanned"}
	assertStatuses(repo.ID, unscanned)
	stale, err := pg.ListAssetEvidenceStatuses(ctx, repo.ID, []spi.AssetEvidenceKey{{Path: old.Path, SHA256: old.SHA256}})
	must(err)
	if len(stale) != 0 {
		t.Fatalf("superseded digest returned evidence: %+v", stale)
	}

	sign(current, "trusted fixture", "")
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
	sign(hidden, "trusted fixture", "")
	currentEvidence := api.AssetEvidenceStatus{Path: current.Path, SHA256: current.SHA256, ScanStatus: "failed", VerifiedSignature: verified}
	otherEvidence := api.AssetEvidenceStatus{Path: sameDigestOtherPath.Path, SHA256: sameDigestOtherPath.SHA256, ScanStatus: "unscanned"}
	assertStatuses(repo.ID, currentEvidence, otherEvidence)

	plain, err := cli.ListRepositoryAssets(ctx, repo.ID.String(), nil)
	must(err)
	if plain.Evidence != nil || len(plain.Items) != 2 {
		t.Fatalf("unexpected ordinary asset page: %+v", plain)
	}

	group, err := pg.CreateRepository(ctx, domain.Repository{
		Name: name + "-group", Format: "raw", Type: domain.RepoTypeGroup, PoolID: pool.ID, Online: true, MemberIDs: []domain.RepoID{repo.ID},
	})
	must(err)
	groupAsset := current
	groupAsset.ID, groupAsset.RepoID = domain.NewAssetID(), group.ID
	groupAsset, err = pg.UpsertAsset(ctx, groupAsset)
	must(err)

	faulted := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{
		Kernel: k, Security: unavailableAssetEvidenceStore{pg},
	}).Handler())
	defer faulted.Close()
	faultedClient := client.New(faulted.URL, token)
	assertProblem := func(err error, status int) {
		t.Helper()
		var problem *client.APIError
		if !errors.As(err, &problem) || problem.Status != status || problem.RequestID == "" {
			t.Fatalf("expected HTTP %d problem with request ID, got %v", status, err)
		}
	}
	assertEvidenceAccess := func(cli *client.Client, repoID domain.RepoID, status int) {
		t.Helper()
		_, err := cli.BrowseRepositoryTree(ctx, repoID.String(), &client.BrowseRepositoryTreeParams{IncludeEvidence: &includeEvidence})
		assertProblem(err, status)
		_, err = cli.ListRepositoryAssets(ctx, repoID.String(), &client.ListRepositoryAssetsParams{IncludeEvidence: &includeEvidence})
		assertProblem(err, status)
	}
	assertEvidenceAccess(client.New(faulted.URL, ""), repo.ID, http.StatusUnauthorized)
	assertEvidenceAccess(faultedClient, group.ID, http.StatusForbidden)

	prefix, limit, offset := "visible/", 1, 1
	treeParams := &client.BrowseRepositoryTreeParams{Prefix: &prefix, Limit: &limit}
	plainTree, err := cli.BrowseRepositoryTree(ctx, repo.ID.String(), treeParams)
	must(err)
	treeParams.IncludeEvidence = &includeEvidence
	failedTree, err := faultedClient.BrowseRepositoryTree(ctx, repo.ID.String(), treeParams)
	must(err)
	plainTree.EvidenceUnavailable = true
	if len(plainTree.Files) != limit || !plainTree.HasMore || plainTree.NextCursor == "" || !reflect.DeepEqual(plainTree, failedTree) {
		t.Fatalf("asset tree lost data or pagination on evidence failure: %+v, want %+v", failedTree, plainTree)
	}
	listParams := &client.ListRepositoryAssetsParams{Prefix: &prefix, Limit: &limit, Offset: &offset}
	plainList, err := cli.ListRepositoryAssets(ctx, repo.ID.String(), listParams)
	must(err)
	listParams.IncludeEvidence = &includeEvidence
	failedList, err := faultedClient.ListRepositoryAssets(ctx, repo.ID.String(), listParams)
	must(err)
	plainList.EvidenceUnavailable = true
	if len(plainList.Items) != limit || plainList.Total != 2 || !reflect.DeepEqual(plainList, failedList) {
		t.Fatalf("asset list lost data or pagination on evidence failure: %+v, want %+v", failedList, plainList)
	}

	_, err = pg.UpsertGrant(ctx, domain.Grant{RepoID: group.ID, UserID: &member.ID, Permission: domain.PermRead, PathPrefix: "visible/"})
	must(err)
	assertStatuses(group.ID, unscanned)
	createKey := func(fingerprint string, scope *domain.RepoID, enabled bool) {
		t.Helper()
		_, err := pg.CreateSigningKey(ctx, domain.SigningKey{
			ID: domain.NewSigningKeyID(), Name: fingerprint, RepoID: scope, Algorithm: "rsa-2048",
			Fingerprint: fingerprint, KeyID: fingerprint, Enabled: enabled,
		})
		must(err)
	}
	createKey("repository-key", &repo.ID, true)
	createKey("global-key", nil, true)
	createKey("disabled-key", nil, false)
	sign(groupAsset, "", "repository-key")
	assertStatuses(group.ID, unscanned)
	verifySignature := func(asset domain.Asset, want bool) {
		t.Helper()
		got, err := pg.HasVerifiedSignature(ctx, asset.RepoID, asset.Path, asset.SHA256)
		must(err)
		if got != want {
			t.Fatalf("unexpected download signature status for %s in %s: got %t want %t", asset.Path, asset.RepoID, got, want)
		}
	}
	verifySignature(groupAsset, false)
	for _, tc := range []struct {
		keyID string
		want  bool
	}{{"repository-key", true}, {"global-key", true}, {"disabled-key", false}} {
		sig := sign(sameDigestOtherPath, "", tc.keyID)
		otherEvidence.VerifiedSignature = tc.want
		assertStatuses(repo.ID, currentEvidence, otherEvidence)
		verifySignature(sameDigestOtherPath, tc.want)
		must(pg.DeleteAssetSignature(ctx, repo.ID, sig.ID))
	}
}
