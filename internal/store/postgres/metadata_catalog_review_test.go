package postgres

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/spi"
)

func TestLiveMetadataCatalogBatchAuditWithOneConnection(t *testing.T) {
	writer, repo, dsn := publicationFixture(t, "pypi")
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	params := u.Query()
	params.Set("pool_max_conns", "1")
	u.RawQuery = params.Encode()
	bus := events.NewBus()
	k, reader := catalogKernelWithEvents(t, writer, repo, u.String(), pypi.New(), bus)
	a := catalogPut(t, k, repo, "packages/demo/1/demo.whl", []byte("one"))
	b := catalogPut(t, k, repo, "packages/demo/1/other.whl", []byte("two"))
	catalogPolicy(t, writer, repo, func(p *domain.SecurityPolicy) {
		p.LicensePolicy.Mode = domain.LicenseAudit
		p.LicensePolicy.BlockUnknown = true
	})
	count := 0
	bus.Subscribe(func(ctx context.Context, ev spi.Event) {
		if ev.Action != "asset.download.license_evaluated" {
			return
		}
		if err := reader.InsertAuditEvent(ctx, domain.AuditEvent{Action: ev.Action, ResourceType: ev.ResourceType,
			ResourceID: ev.ResourceID, Actor: ev.Actor, Outcome: ev.Outcome, Detail: ev.Detail}); err != nil {
			t.Errorf("persist license audit in the single-connection pool: %v", err)
			return
		}
		count++
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := k.EvaluateMetadataDownloads(ctx, repo, []domain.Asset{a, b}, func(_ int, err error) error { return err }); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("wrote %d audit events, want 2", count)
	}
}

func TestLiveMetadataCatalogNestedGroupQueryCounts(t *testing.T) {
	for _, tc := range []struct {
		driver spi.FormatDriver
		index  string
		kind   domain.RepoType
	}{
		{pypi.New(), "simple/demo/", domain.RepoTypeHosted},
		{apt.New(), "dists/stable/Release", domain.RepoTypeProxy},
	} {
		t.Run(tc.driver.Descriptor().Name, func(t *testing.T) {
			writer, seed, dsn := publicationFixture(t, tc.driver.Descriptor().Name)
			k, reader := catalogKernel(t, writer, seed, dsn, tc.driver)
			user, err := writer.CreateUser(t.Context(), domain.User{ID: domain.NewUserID(), Username: seed.Name, Role: domain.RoleMember})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = writer.pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user.ID) })
			actor := domain.Principal{UserID: user.ID, Username: user.Username, Role: user.Role, Authenticated: true, AuthMethod: "session"}
			private := func(repo domain.Repository) domain.Repository {
				t.Helper()
				repo.AnonymousRead = false
				saved, err := writer.UpdateRepository(t.Context(), repo)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := writer.UpsertGrant(t.Context(), domain.Grant{RepoID: saved.ID, UserID: &user.ID, Permission: domain.PermRead}); err != nil {
					t.Fatal(err)
				}
				return saved
			}
			var leaves []domain.RepoID
			for i := range 8 {
				leaf := private(catalogRepo(t, writer, seed, tc.kind))
				leaves = append(leaves, leaf.ID)
				name := fmt.Sprintf("item%d", i)
				if tc.kind == domain.RepoTypeHosted {
					catalogPut(t, k, leaf, "packages/demo/1/"+name+".whl", []byte(name))
					continue
				}
				if i == 0 {
					// APT observes the ordinary proxy freshness deadline. A
					// durable cached asset (no cached_at) has no such deadline.
					a := catalogPut(t, k, leaf, tc.index, []byte("Suite: stable\nComponents: main\nArchitectures: amd64\n\n"))
					if _, err := reader.pool.Exec(t.Context(), "UPDATE assets SET cached_at=now() WHERE id=$1", a.ID); err != nil {
						t.Fatal(err)
					}
				} else {
					catalogPut(t, k, leaf, tc.index, []byte("Suite: stable\nComponents: main\nArchitectures: amd64\n\n"))
				}
				catalogPut(t, k, leaf, "dists/stable/main/binary-amd64/Packages", []byte(fmt.Sprintf("Package: %s\nVersion: 1\nArchitecture: amd64\nFilename: pool/%s.deb\n\n", name, name)))
			}
			var firstGET, first304 int
			for _, n := range []int{1, 8} {
				inner := private(catalogRepo(t, writer, seed, domain.RepoTypeGroup, leaves[:n]...))
				outer := private(catalogRepo(t, writer, seed, domain.RepoTypeGroup, inner.ID))
				entry, _ := catalogGET(t, tc.driver, k, k, outer, actor, tc.index, "", 200)
				etag := entry.Header().Get("ETag")
				_, hot := catalogGET(t, tc.driver, k, k, outer, actor, tc.index, "", 200)
				_, conditional := catalogGET(t, tc.driver, k, k, outer, actor, tc.index, etag, 304)
				t.Logf("%d leaves: hot GET %d SQL, conditional GET %d SQL", n, hot, conditional)
				if n == 1 {
					firstGET, first304 = hot, conditional
				} else if hot != firstGET || conditional != first304 {
					t.Fatalf("hot group SQL grew from %d/%d to %d/%d", firstGET, first304, hot, conditional)
				}
			}
		})
	}
}

func TestLiveMetadataCatalogSharedEvidenceScopes(t *testing.T) {
	writer, seed, _ := publicationFixture(t, "pypi")
	ordinary := catalogRepo(t, writer, seed, domain.RepoTypeHosted)
	licensed := catalogRepo(t, writer, seed, domain.RepoTypeHosted)
	group := catalogRepo(t, writer, seed, domain.RepoTypeGroup, ordinary.ID)
	catalogPolicy(t, writer, licensed, func(p *domain.SecurityPolicy) { p.LicensePolicy.Mode = domain.LicenseAudit })
	catalogPolicy(t, writer, group, func(p *domain.SecurityPolicy) {
		p.QuarantineEnabled, p.GroupScanReuse = true, true
	})
	revision := func(repo domain.Repository) string {
		t.Helper()
		value, _, err := writer.ReadMetadataCatalogRevision(t.Context(), repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	generation := func(scope string) int64 {
		t.Helper()
		value, err := writer.PolicyGeneration(t.Context(), scope)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	ordinaryBefore, groupBefore, licensedBefore := revision(ordinary), revision(group), revision(licensed)
	key := fmt.Sprintf("%064x", seed.ID.UUID[:])
	t.Cleanup(func() {
		_, _ = writer.pool.Exec(context.Background(), "DELETE FROM scanner_artifact_evidence WHERE sha256=$1", key)
	})
	const insert = `INSERT INTO scanner_artifact_evidence
		(sha256,input_profile,scanner_engine,engine_version,database_version,database_built_at,findings,cyclonedx,spdx)
		VALUES ($1,'test','trivy','1','1',now(),'[]','{}','{}') ON CONFLICT DO NOTHING`
	if _, err := writer.pool.Exec(t.Context(), insert, key); err != nil {
		t.Fatal(err)
	}
	groupAfter := revision(group)
	if groupAfter == groupBefore || revision(ordinary) != ordinaryBefore || revision(licensed) != licensedBefore {
		t.Fatal("changed findings invalidated an unrelated view or missed the sharing group")
	}
	findings, legacy := generation("metadata-shared-findings"), generation("metadata-shared-evidence")
	if _, err := writer.pool.Exec(t.Context(), insert, key); err != nil {
		t.Fatal(err)
	}
	if generation("metadata-shared-findings") != findings || generation("metadata-shared-evidence") != legacy || revision(group) != groupAfter {
		t.Fatal("conflicting insert advanced the shared revision")
	}
	if _, err := writer.pool.Exec(t.Context(), "UPDATE scanner_artifact_evidence SET findings=findings WHERE sha256=$1", key); err != nil {
		t.Fatal(err)
	}
	if generation("metadata-shared-findings") != findings {
		t.Fatal("no-op update advanced the shared revision")
	}
	if _, err := writer.pool.Exec(t.Context(), `INSERT INTO scanner_asset_licenses
		(sha256,input_profile,engine_version,database_version,evidence) VALUES ($1,'test','1','1','{}')`, key); err != nil {
		t.Fatal(err)
	}
	if revision(licensed) == licensedBefore || revision(ordinary) != ordinaryBefore || revision(group) != groupAfter {
		t.Fatal("changed license evidence invalidated an unrelated view or missed the audited repository")
	}
}

func TestLiveMetadataCatalogRejectsRevokedAuthenticatedToken(t *testing.T) {
	writer, repo, dsn := publicationFixture(t, "pypi")
	repo.AnonymousRead = true
	repo, err := writer.UpdateRepository(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	driver := pypi.New()
	k, reader := catalogKernel(t, writer, repo, dsn, driver)
	catalogPut(t, k, repo, "packages/demo/1/demo.whl", []byte("payload"))
	user, err := writer.CreateUser(t.Context(), domain.User{ID: domain.NewUserID(), Username: repo.Name, Role: domain.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = writer.pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user.ID) })
	raw := "arkat_" + strings.ReplaceAll(repo.Name, "-", "")
	token, err := writer.CreateAPIToken(t.Context(), domain.APIToken{ID: domain.NewTokenID(), UserID: user.ID,
		Name: "catalog test", TokenPrefix: "arkat_test", TokenHash: auth.HashAPIToken(raw), Scopes: []string{"read"}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/repository/"+repo.Name+"/simple/demo/", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	svc := auth.NewService(reader, "catalog-test", time.Hour)
	actor, err := svc.AuthenticateRequest(t.Context(), req)
	if err != nil || actor.APITokenID != token.ID {
		t.Fatalf("authenticated token missing identity: %v", err)
	}
	first, _ := catalogGET(t, driver, k, k, repo, actor, "simple/demo/", "", 200)
	tag := first.Header().Get("ETag")
	catalogGET(t, driver, k, k, repo, actor, "simple/demo/", tag, 304)
	actor, err = svc.AuthenticateRequest(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	// Authentication completed on the reader before the writer revoked the
	// token. The next call starts with that principal and reads its first revision.
	if err := writer.RevokeAPIToken(t.Context(), token.ID); err != nil {
		t.Fatal(err)
	}
	catalogGET(t, driver, k, k, repo, actor, "simple/demo/", "", 401)
	catalogGET(t, driver, k, k, repo, actor, "simple/demo/", tag, 401)
}
