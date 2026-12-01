package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestLiveFailedUploadCleanupDoesNotStarvePendingSessions(t *testing.T) {
	s, repo, _ := publicationFixture(t, "oci")
	ctx := t.Context()
	const batchSize = 100
	badIDs := make(map[domain.UploadID]struct{}, batchSize)
	for range batchSize {
		bad, err := s.CreateUpload(ctx, repo, "bad")
		if err != nil {
			t.Fatal(err)
		}
		badIDs[bad.ID] = struct{}{}
	}
	good, err := s.CreateUpload(ctx, repo, "good")
	if err != nil {
		t.Fatal(err)
	}
	// All 101 sessions are due. The failed sessions originally expired earlier,
	// so the healthy session is just outside the first automatic batch.
	_, err = s.pool.Exec(ctx, `UPDATE upload_sessions SET
		expires_at=now()-CASE WHEN target_key='bad' THEN interval '3 hours' ELSE interval '2 hours' END,
		updated_at=now()-CASE WHEN target_key='bad' THEN interval '90 minutes' ELSE interval '1 hour' END
		WHERE repo_id=$1`, repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	pending := func() []domain.UploadSession {
		t.Helper()
		items, err := s.PendingUploadCleanup(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	batch := pending()
	if len(batch) != batchSize {
		t.Fatalf("first batch size = %d, want %d", len(batch), batchSize)
	}
	offline := errors.New("storage endpoint unavailable")
	for i, entry := range batch {
		if _, ok := badIDs[entry.ID]; !ok {
			t.Fatalf("unexpected upload %s in first batch", entry.ID)
		}
		// Include a callback that exhausts its caller's context budget.
		clearCtx, cancel := context.WithCancel(ctx)
		want := offline
		if i == 0 {
			want = context.Canceled
		}
		err := s.CleanUpload(clearCtx, entry.ID, func(domain.UploadSession) error {
			if i == 0 {
				cancel()
				return clearCtx.Err()
			}
			return offline
		})
		cancel()
		if !errors.Is(err, want) {
			t.Fatalf("clean %s error = %v, want %v", entry.ID, err, want)
		}
	}
	items := pending()
	if len(items) != 1 || items[0].ID != good.ID {
		t.Fatalf("next batch = %+v, want only healthy session %s", items, good.ID)
	}
	calls := 0
	if err := s.CleanUpload(ctx, good.ID, func(domain.UploadSession) error { calls++; return nil }); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM upload_sessions WHERE id=$1", good.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 || calls != 1 {
		t.Fatalf("healthy cleanup: %d callback calls, %d session rows", calls, rows)
	}

	// A failed attempt must leave its session eligible for a later retry.
	retry := batch[0].ID
	if _, err := s.pool.Exec(ctx, "UPDATE upload_sessions SET updated_at=now()-interval '10 minutes' WHERE id=$1", retry); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(pending(), func(item domain.UploadSession) bool { return item.ID == retry && !item.Cleaned }) {
		t.Fatal("failed session was lost instead of being rescheduled")
	}
}
