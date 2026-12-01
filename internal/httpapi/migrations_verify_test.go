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
	wave1TestStore
	source domain.MigrationSource
}

func (s *migrationVerifyTestStore) GetMigrationSource(_ context.Context, id domain.MigrationSourceID) (domain.MigrationSource, error) {
	if id != s.source.ID {
		return domain.MigrationSource{}, domain.NotFound("migration source not found")
	}
	return s.source, nil
}

func TestMigrationVerifyReportsIncompleteInventoryThroughClient(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/service/rest/v1/repositories":
			_, _ = io.WriteString(w, `[{"name":"legacy","format":"raw","type":"hosted"}]`)
		case "/service/rest/v1/assets":
			switch r.URL.Query().Get("continuationToken") {
			case "":
				_, _ = io.WriteString(w, `{"items":[],"continuationToken":"second"}`)
			case "second":
				_, _ = io.WriteString(w, `{"continuationToken":null}`)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer source.Close()

	admin := domain.User{ID: domain.NewUserID(), Username: "admin", Role: domain.RoleAdmin}
	store := &migrationVerifyTestStore{
		wave1TestStore: wave1TestStore{
			users: map[domain.UserID]domain.User{admin.ID: admin},
			repo:  domain.Repository{ID: domain.NewRepoID(), Name: "target", Format: "raw", Type: domain.RepoTypeHosted, Online: true},
		},
		source: domain.MigrationSource{ID: domain.NewMigrationSourceID(), Name: "source", BaseURL: source.URL, Driver: "nexus3"},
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
	defer apiServer.Close()

	c := client.New(apiServer.URL, token)
	reply, err := c.VerifyMigrationParity(t.Context(), store.source.ID.String(), api.VerifyMigrationRequest{
		SourceRepoName: "legacy", TargetRepoID: store.repo.ID.String(),
	})
	if err != nil || reply.ReadyForCutover || len(reply.Blockers) != 1 || reply.Blockers[0].Code != "source_inventory_incomplete" {
		t.Fatalf("reply = %+v, err = %v", reply, err)
	}
}
