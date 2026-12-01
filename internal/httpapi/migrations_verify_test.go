package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/migration/nexus3"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

type migrationVerifyTestStore struct {
	spi.MigrationCutoverStore
	report spi.MigrationCutoverState
	wave1TestStore
	source domain.MigrationSource
}

func (s *migrationVerifyTestStore) GetMigrationSource(_ context.Context, id domain.MigrationSourceID) (domain.MigrationSource, error) {
	if id != s.source.ID {
		return domain.MigrationSource{}, domain.NotFound("migration source not found")
	}
	return s.source, nil
}

func (s *migrationVerifyTestStore) MigrationCutoverReport(context.Context, domain.MigrationJobID, spi.MigrationItemFilter) (spi.MigrationCutoverState, error) {
	return s.report, nil
}

func (s *migrationVerifyTestStore) MigrationCutoverReadiness(context.Context, domain.MigrationJobID, bool, spi.MigrationItemFilter) ([]spi.MigrationCutoverState, error) {
	return []spi.MigrationCutoverState{s.report}, nil
}

func TestMigrationVerifyReportsIncompleteInventoryThroughClient(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"missing items", `{"continuationToken":null}`, http.StatusOK},
		{"missing token", `{"items":[]}`, http.StatusOK},
		{"bad JSON", `{"items":[`, http.StatusOK},
		{"page not found", "", http.StatusNotFound},
		{"repeated token", `{"items":[],"continuationToken":"second"}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/service/rest/v1/repositories":
					_, _ = io.WriteString(w, `[{"name":"legacy","format":"raw","type":"hosted"}]`)
				case "/service/rest/v1/assets":
					if r.URL.Query().Get("continuationToken") == "" {
						_, _ = io.WriteString(w, `{"items":[],"continuationToken":"second"}`)
						return
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				default:
					http.NotFound(w, r)
				}
			}))
			defer source.Close()
			c, store := newMigrationVerifyClient(t, source.URL)
			reply, err := c.VerifyMigrationParity(t.Context(), store.source.ID.String(), api.VerifyMigrationRequest{
				SourceRepoName: "legacy", TargetRepoID: store.repo.ID.String(),
			})
			if err != nil || reply.ReadyForCutover || len(reply.Blockers) != 1 || reply.Blockers[0].Code != "source_inventory_incomplete" {
				t.Fatalf("reply = %+v, err = %v", reply, err)
			}
		})
	}
}

func newMigrationVerifyClient(t *testing.T, sourceURL string) (*client.Client, *migrationVerifyTestStore) {
	t.Helper()
	admin := domain.User{ID: domain.NewUserID(), Username: "admin", Role: domain.RoleAdmin}
	store := &migrationVerifyTestStore{
		wave1TestStore: wave1TestStore{
			users: map[domain.UserID]domain.User{admin.ID: admin},
			repo:  domain.Repository{ID: domain.NewRepoID(), Name: "target", Format: "raw", Type: domain.RepoTypeHosted, Online: true},
		},
		source: domain.MigrationSource{ID: domain.NewMigrationSourceID(), Name: "source", BaseURL: sourceURL, Driver: "nexus3"},
	}
	authSvc := auth.NewService(store, "migration-verify-test", time.Hour)
	token, _, err := authSvc.IssueSessionToken(admin)
	if err != nil {
		t.Fatal(err)
	}
	formats := spi.NewFormatRegistry()
	formats.MustRegister(raw.New())
	drivers := spi.NewMigrationSourceRegistry()
	drivers.MustRegister(nexus3.New())
	kernel := core.NewKernel(core.KernelOptions{Store: store, Formats: formats, MigrationDrivers: drivers, Auth: authSvc})
	apiServer := httptest.NewServer(NewServer(ServerOptions{Kernel: kernel}).Handler())
	t.Cleanup(apiServer.Close)
	return client.New(apiServer.URL, token), store
}

func TestCutoverRoutesExposePersistedParityEvidence(t *testing.T) {
	c, store := newMigrationVerifyClient(t, "")
	id := domain.NewMigrationJobID()
	store.report = spi.MigrationCutoverState{
		Job: domain.MigrationJob{ID: id, SourceRepoName: "legacy", TargetRepoID: store.repo.ID, Status: domain.MigrationStatusCompleted},
		Items: []spi.MigrationItem{{
			Kind: spi.MigrationAsset, Key: "artifact.bin", Status: spi.MigrationFailed,
			Reason: `{"migrationParity":1,"reason":"short stream","blockers":[{"code":"byte_read_failed","count":1,"path":"artifact.bin","detail":"short stream"}]}`,
		}, {
			Kind: spi.MigrationRepository, Key: "legacy-reason", Status: spi.MigrationBlocked, Reason: "legacy plain reason",
		}},
		Counts: []spi.MigrationItemCount{{Kind: spi.MigrationAsset, Status: spi.MigrationFailed, Count: 1}},
		Total:  2,
	}
	check := func(reason string, blockers []api.MigrationParityBlocker) {
		t.Helper()
		if reason != "short stream" || len(blockers) != 1 || blockers[0].Code != "byte_read_failed" ||
			blockers[0].Count != 1 || blockers[0].Path != "artifact.bin" {
			t.Fatalf("reason=%q blockers=%+v", reason, blockers)
		}
	}
	report, err := c.GetMigrationReconciliation(t.Context(), id.String(), nil)
	if err != nil || len(report.Items) != 2 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	check(report.Items[0].Reason, report.Items[0].ParityBlockers)
	if report.Items[1].Reason != "legacy plain reason" || len(report.Items[1].ParityBlockers) != 0 {
		t.Fatalf("legacy item = %+v", report.Items[1])
	}
	readiness, err := c.GetMigrationCutoverReadiness(t.Context(), id.String(), nil)
	if err != nil || len(readiness.Items) != 1 || len(readiness.Items[0].Blockers) != 2 {
		t.Fatalf("readiness=%+v err=%v", readiness, err)
	}
	blocker := readiness.Items[0].Blockers[0]
	check(blocker.Reason, blocker.ParityBlockers)
}
