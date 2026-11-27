package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
)

func TestLiveReleaseAgeEvidenceSurvivesRestart(t *testing.T) {
	store, repo, _ := usageFixture(t)
	ctx := t.Context()
	const origin, path = "https://origin.example/packages", "org/example/v1"
	repo.Upstream = &domain.UpstreamConfig{URL: origin}
	published := time.Now().UTC().Truncate(time.Second).Add(-48 * time.Hour)
	lookups := 0
	read := func() (time.Time, error) {
		lookups++
		return published, nil
	}

	kernel := core.NewKernel(core.KernelOptions{Store: store})
	got, err := kernel.VerifiedReleaseTime(ctx, repo, path, read)
	if err != nil || !got.Equal(published) {
		t.Fatalf("first observation: %v, %v", got, err)
	}
	if err := kernel.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	peer, err := Open(ctx, os.Getenv("ARKA_TEST_USAGE_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	restarted := core.NewKernel(core.KernelOptions{Store: peer})
	defer restarted.Shutdown(context.Background())
	got, err = restarted.VerifiedReleaseTime(ctx, repo, path, read)
	if err != nil || !got.Equal(published) || lookups != 1 {
		t.Fatalf("after restart: %v, %v, %d lookups", got, err, lookups)
	}
	_, otherRepo, _ := usageFixture(t)
	if _, found, err := peer.GetReleaseTime(ctx, otherRepo.ID, origin, path); found || err != nil {
		t.Fatalf("evidence crossed repository: found=%v, err=%v", found, err)
	}

	repo.Upstream = &domain.UpstreamConfig{URL: "https://different.example/packages"}
	fresh := published.Add(47 * time.Hour)
	got, err = restarted.VerifiedReleaseTime(ctx, repo, path, func() (time.Time, error) { return fresh, nil })
	if err != nil || !got.Equal(fresh) {
		t.Fatalf("evidence crossed upstream: %v, %v", got, err)
	}

	if _, err := store.pool.Exec(ctx, "UPDATE release_age_evidence SET verified_at=statement_timestamp() - interval '6 hours' WHERE repo_id=$1", repo.ID); err != nil {
		t.Fatal(err)
	}
	if _, found, err := peer.GetReleaseTime(ctx, repo.ID, origin, path); found || err != nil {
		t.Fatalf("expired evidence: found=%v, err=%v", found, err)
	}
	got, err = restarted.VerifiedReleaseTime(ctx, repo, path, read)
	if err != nil || !got.Equal(published) || lookups != 2 {
		t.Fatalf("renewed evidence: %v, %v, %d lookups", got, err, lookups)
	}
}
