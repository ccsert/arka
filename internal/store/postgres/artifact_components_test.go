package postgres

import (
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestLiveComponentGroupsAndExactScopedVersions(t *testing.T) {
	s, repo, _ := searchUsageFixture(t)
	ctx := t.Context()
	for _, x := range [][3]string{
		{"@pipeone", "api-client", "2.9.0"}, {"@pipeone", "api-client", "2.10.0"},
		{"@pipeone", "cli", "2.10.0"}, {"@other", "api-client", "9.9.9"},
	} {
		if _, err := s.UpsertArtifact(ctx, domain.Artifact{RepoID: repo.ID, Namespace: x[0], Name: x[1], Version: x[2]}); err != nil {
			t.Fatal(err)
		}
	}
	rows, total, err := s.ListArtifactComponents(ctx, repo.ID, "", 2, 0)
	if err != nil || total != 3 || len(rows) != 2 {
		t.Fatalf("groups: rows=%v total=%d err=%v", rows, total, err)
	}
	rows, total, err = s.ListArtifactComponents(ctx, repo.ID, "@pipeone/api-client", 50, 0)
	if err != nil || total != 1 || len(rows) != 1 || rows[0].Namespace != "@pipeone" || rows[0].Name != "api-client" {
		t.Fatalf("full coordinate search: rows=%v total=%d err=%v", rows, total, err)
	}
	for offset, expected := range []string{"2.10.0", "2.9.0"} {
		rows, total, err = s.ListArtifactVersions(ctx, repo.ID, "@pipeone", "api-client", 1, offset)
		if err != nil || total != 2 || len(rows) != 1 || rows[0].Namespace != "@pipeone" || rows[0].Version != expected {
			t.Fatalf("component version page %d: rows=%v total=%d err=%v", offset, rows, total, err)
		}
	}
}
