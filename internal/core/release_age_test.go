package core

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"testing"
	"time"
)

type testReleaseStore struct {
	spi.Store
	values map[releaseTimeKey]time.Time
}

func (s *testReleaseStore) GetReleaseTime(_ context.Context, id domain.RepoID, origin, p string) (time.Time, bool, error) {
	v, ok := s.values[releaseTimeKey{id, origin, p}]
	return v, ok, nil
}
func (s *testReleaseStore) PutReleaseTime(_ context.Context, id domain.RepoID, origin, p string, v time.Time) error {
	s.values[releaseTimeKey{id, origin, p}] = v
	return nil
}

func TestVerifiedReleaseTimeSurvivesKernelRestartAndOriginChange(t *testing.T) {
	store := &testReleaseStore{values: make(map[releaseTimeKey]time.Time)}
	repo := domain.Repository{ID: domain.NewRepoID(), Upstream: &domain.UpstreamConfig{URL: "https://first.test"}}
	calls := 0
	lookup := func() (time.Time, error) { calls++; return time.Unix(int64(calls), 0), nil }
	for _, origin := range []string{"https://first.test", "https://first.test", "https://second.test"} {
		k := NewKernel(KernelOptions{Store: store})
		repo.Upstream.URL = origin
		ts, err := k.VerifiedReleaseTime(context.Background(), repo, "a.pom", lookup)
		if err != nil || ts.Unix() != int64(calls) {
			t.Fatal(ts, err)
		}
		_ = k.Shutdown(context.Background())
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestCooldownExactBoundaryAndUnknown(t *testing.T) {
	now := time.Unix(50000, 0)
	age := ReleaseAge{60, now}
	if err := age.Check("a", now.Add(-time.Hour), 403); err != nil {
		t.Fatal(err)
	}
	for _, v := range []time.Time{now.Add(-time.Hour + time.Nanosecond), {}, now.Add(time.Hour)} {
		if err := age.Check("a", v, 403); !domain.IsCode(err, domain.ErrCodeQuarantined) {
			t.Error(v, err)
		}
	}
	if err := (ReleaseAge{}).Check("a", time.Time{}, 403); err != nil {
		t.Fatal(err)
	}
}
