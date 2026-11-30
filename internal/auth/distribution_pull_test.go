package auth

import (
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func TestDistributionPullTokenIsScopedAndNeverASession(t *testing.T) {
	service := NewService(nil, "distribution-test-key", time.Hour)
	peer := NewService(nil, "distribution-test-key", time.Hour)
	now := time.Now()
	scope := DistributionPullScope{RepositoryID: domain.NewRepoID(), Image: "team/app", Origin: "https://registry.example"}
	token, err := service.IssueDistributionPullToken(scope, now)
	if err != nil {
		t.Fatal(err)
	}
	if !IsDistributionPullToken(token) || !peer.AllowsDistributionPull(token, scope) {
		t.Fatal("replica rejected matching pull token")
	}
	for _, other := range []DistributionPullScope{
		{RepositoryID: domain.NewRepoID(), Image: scope.Image, Origin: scope.Origin},
		{RepositoryID: scope.RepositoryID, Image: "team/other", Origin: scope.Origin},
		{RepositoryID: scope.RepositoryID, Image: scope.Image, Origin: "https://other.example"},
	} {
		if peer.AllowsDistributionPull(token, other) {
			t.Fatalf("accepted token for different scope: %+v", other)
		}
	}
	rotated := NewService(nil, "rotated-key", time.Hour)
	expired, err := service.IssueDistributionPullToken(scope, now.Add(-DistributionPullTokenTTL))
	if err != nil {
		t.Fatal(err)
	}
	if peer.AllowsDistributionPull(token+"x", scope) || rotated.AllowsDistributionPull(token, scope) || peer.AllowsDistributionPull(expired, scope) {
		t.Fatal("accepted a modified, rotated, or expired token")
	}
	if user, err := service.ParseSessionToken(token); err == nil || user.Authenticated {
		t.Fatal("anonymous pull token established a session")
	}
}
