package postgres

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
	"testing"
)

func TestLiveConcurrentGroupCycleAndAncestorDepth(t *testing.T) {
	s, r, _ := usageFixture(t)
	ctx := t.Context()
	makeGroup := func(ids ...domain.RepoID) domain.Repository {
		id := domain.NewRepoID()
		g, err := s.CreateRepository(ctx, domain.Repository{ID: id, Name: id.String(), PoolID: r.PoolID, Format: r.Format, Type: domain.RepoTypeGroup, MemberIDs: ids, Online: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, err := s.pool.Exec(context.Background(), "DELETE FROM group_members WHERE group_id=$1 OR member_id=$1", id)
			if err == nil {
				err = s.DeleteRepository(context.Background(), id)
			}
			if err != nil {
				t.Error(err)
			}
		})
		return g
	}
	a, b := makeGroup(), makeGroup()
	a.MemberIDs = []domain.RepoID{b.ID}
	b.MemberIDs = []domain.RepoID{a.ID}
	done := make(chan error, 2)
	for _, g := range []domain.Repository{a, b} {
		go func() { _, err := s.UpdateRepository(ctx, g); done <- err }()
	}
	first, second := <-done, <-done
	if (first == nil) == (second == nil) {
		t.Fatal(first, second)
	}
	bottom := makeGroup(r.ID)
	top := bottom
	for i := 1; i < domain.MaxGroupDepth; i++ {
		top = makeGroup(top.ID)
	}
	bottom.MemberIDs = []domain.RepoID{makeGroup(r.ID).ID}
	if _, err := s.UpdateRepository(ctx, bottom); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatal(err)
	}
}
