package core

import (
	"context"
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

type migrationReorderStore struct {
	*memStore
	afterCreate func(domain.Repository)
	afterLookup func(string)
}

func (s migrationReorderStore) CreateRepository(ctx context.Context, repo domain.Repository) (domain.Repository, error) {
	created, err := s.memStore.CreateRepository(ctx, repo)
	if err == nil && s.afterCreate != nil {
		s.afterCreate(created)
	}
	return created, err
}

func (s migrationReorderStore) GetRepositoryByName(ctx context.Context, name string) (domain.Repository, error) {
	repo, err := s.memStore.GetRepositoryByName(ctx, name)
	if s.afterLookup != nil {
		s.afterLookup(name)
	}
	return repo, err
}

func TestProvisionNestedTopologyDetectsConcurrentReorderAndRetries(t *testing.T) {
	driver := &stubMigrationDriver{repos: []spi.RemoteRepository{
		{Name: "outer", Format: "maven", Type: "group", MemberNames: []string{"inner"}},
		{Name: "inner", Format: "maven", Type: "group", MemberNames: []string{"a", "b"}},
		{Name: "a", Format: "maven", Type: "hosted"},
		{Name: "b", Format: "maven", Type: "hosted"},
	}}
	k, store, admin, source := newWorkflowTestEnv(t, driver)
	ctx := t.Context()
	reorder := func() {
		t.Helper()
		inner, err := store.GetRepositoryByName(ctx, "inner")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			store.mu.Lock()
			slices.Reverse(inner.MemberIDs)
			store.repos[inner.ID] = inner
			store.mu.Unlock()
			close(done)
		}()
		<-done
	}
	wrapped := &migrationReorderStore{memStore: store}
	wrapped.afterCreate = func(repo domain.Repository) {
		if repo.Name == "outer" {
			reorder()
		}
	}
	k.store = wrapped
	input := ProvisionFromSourceInput{SourceID: source.ID, Mode: ProvisionModePreserveTopology}
	run := func() ProvisionFromSourceResult {
		t.Helper()
		got, err := k.ProvisionFromMigrationSource(ctx, admin, input)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := run()
	last := got.Items[len(got.Items)-1]
	if got.Failed != 1 || last.SourceRepoName != "outer" || last.Outcome != "failed" ||
		!strings.Contains(last.Reason, "member order differs") {
		t.Fatalf("concurrent write should block outer: %+v", got)
	}
	reorder()
	wrapped.afterCreate = nil
	got = run()
	if got.Skipped != 4 || got.Failed != 0 {
		t.Fatalf("repaired topology should be reusable: %+v", got)
	}
	wrapped.afterLookup = func(name string) {
		if name == "outer" {
			reorder()
		}
	}
	got = run()
	last = got.Items[len(got.Items)-1]
	if got.Failed != 1 || last.SourceRepoName != "outer" || last.Outcome != "failed" ||
		!strings.Contains(last.Reason, "member order differs") {
		t.Fatalf("concurrent reorder during reuse should block outer: %+v", got)
	}
}
