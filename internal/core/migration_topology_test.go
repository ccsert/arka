package core

import (
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestProvisionMigrationNestedGroupTopology(t *testing.T) {
	ctx := t.Context()
	driver := &stubMigrationDriver{repos: []spi.RemoteRepository{
		{Name: "outer", Format: "maven", Type: "group", MemberNames: []string{"inner", "hosted"}},
		{Name: "inner", Format: "maven", Type: "group", MemberNames: []string{"proxy", "hosted"}},
		{Name: "hosted", Format: "maven", Type: "hosted"},
		{Name: "proxy", Format: "maven", Type: "proxy", UpstreamURL: "https://artifact.example.test"},
	}}
	k, store, admin, source := newWorkflowTestEnv(t, driver)
	input := ProvisionFromSourceInput{SourceID: source.ID, Mode: ProvisionModePreserveTopology, NamePrefix: "new-", DryRun: true}
	provision := func() ProvisionFromSourceResult {
		t.Helper()
		got, err := k.ProvisionFromMigrationSource(ctx, admin, input)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	order := func(result ProvisionFromSourceResult) []string {
		names := make([]string, 0, len(result.Items))
		for _, item := range result.Items {
			names = append(names, item.SourceRepoName)
		}
		return names
	}
	wantOrder := []string{"hosted", "proxy", "inner", "outer"}
	dryRun := provision()
	if dryRun.Planned != 4 || store.repoCount() != 0 || !slices.Equal(order(dryRun), wantOrder) {
		t.Fatalf("dry-run result = %+v", dryRun)
	}
	input.DryRun = false
	created := provision()
	if created.Created != 4 || !slices.Equal(order(created), wantOrder) {
		t.Fatalf("execution result = %+v", created)
	}
	lookup := func(name string) domain.Repository {
		t.Helper()
		repo, err := store.GetRepositoryByName(ctx, "new-"+name)
		if err != nil {
			t.Fatal(err)
		}
		return repo
	}
	hosted, proxy, inner, outer := lookup("hosted"), lookup("proxy"), lookup("inner"), lookup("outer")
	if !slices.Equal(inner.MemberIDs, []domain.RepoID{proxy.ID, hosted.ID}) || !slices.Equal(outer.MemberIDs, []domain.RepoID{inner.ID, hosted.ID}) {
		t.Fatalf("persisted order: inner=%v outer=%v", inner.MemberIDs, outer.MemberIDs)
	}
	if repeated := provision(); repeated.Skipped != 4 || repeated.Failed != 0 {
		t.Fatalf("readback result = %+v", repeated)
	}

	input.RepoNames = []string{"outer"}
	driver.repos[1].MemberNames = []string{"hosted", "proxy"}
	input.DryRun = true
	if drift := provision(); len(drift.Items) != 1 || drift.Failed != 1 || !strings.Contains(drift.Items[0].Reason, "member order differs") {
		t.Fatalf("dependent group drift should block an outer-only dry-run: %+v", drift)
	}
}

func TestProvisionMigrationRejectsInvalidGroupTopology(t *testing.T) {
	const format = "maven"
	for _, test := range []struct {
		name, reason string
		repositories []spi.RemoteRepository
	}{
		{name: "cycle", reason: "group membership cycle", repositories: []spi.RemoteRepository{
			{Name: "inner", Format: format, Type: "group", MemberNames: []string{"outer"}},
		}},
		{name: "missing", reason: "missing from the source inventory"},
		{name: "format mismatch", reason: "does not match group format", repositories: []spi.RemoteRepository{
			{Name: "inner", Format: "raw", Type: "hosted"},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			driver := &stubMigrationDriver{repos: append([]spi.RemoteRepository{
				{Name: "outer", Format: format, Type: "group", MemberNames: []string{"inner"}},
			}, test.repositories...)}
			k, store, admin, source := newWorkflowTestEnv(t, driver)
			for _, dryRun := range []bool{true, false} {
				got, err := k.ProvisionFromMigrationSource(t.Context(), admin, ProvisionFromSourceInput{
					SourceID: source.ID, Mode: ProvisionModePreserveTopology, RepoNames: []string{"outer"}, DryRun: dryRun,
				})
				if err != nil || got.Failed != 1 || len(got.Items) != 1 || !strings.Contains(got.Items[0].Reason, test.reason) ||
					store.repoCount() != 0 {
					t.Fatalf("dryRun=%t, result=%+v, err=%v", dryRun, got, err)
				}
			}
		})
	}
}
