package e2e

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveJobAcknowledgement(t *testing.T) {
	f := newV10Fixture(t, "arka-r14-jobs")
	ctx := f.ctx
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Operations: f.store}).Handler())
	t.Cleanup(server.Close)
	login := func(name string, role domain.Role) *client.Client {
		user, err := f.store.CreateUser(ctx, domain.User{ID: domain.NewUserID(), Username: name, Role: role})
		mustV10(t, err)
		token, _, err := f.auth.IssueSessionToken(user)
		mustV10(t, err)
		return client.New(server.URL, token)
	}
	admin := login("ops-admin", domain.RoleAdmin)
	member := login("ops-reader", domain.RoleMember)
	job, err := f.store.EnqueueAsyncJob(ctx, domain.AsyncJob{Kind: domain.JobKindBlobGC})
	mustV10(t, err)
	_, err = f.store.Pool().Exec(ctx, `
 UPDATE async_jobs SET status='dead_letter',completed_at=now(),created_at=now()-interval '10 days', attempts=5,last_error='stale npm migration fixture' WHERE id=$1;
 `, job.ID)
	mustV10(t, err)
	_, err = f.store.Pool().Exec(ctx, `INSERT INTO async_jobs (id,kind,status,payload)
     SELECT gen_random_uuid(),'blob_gc','succeeded','{}'::jsonb FROM generate_series(1,220)`)
	mustV10(t, err)
	current, err := admin.GetJob(ctx, job.ID.String())
	mustV10(t, err)
	ack := api.JobAcknowledgementRequest{Acknowledged: true, Reason: "Confirmed snapshot; tracked separately", ExpectedUpdatedAt: current.UpdatedAt}
	summary, err := admin.GetJobSummary(ctx)
	mustV10(t, err)
	if summary.OpenFailures != 1 || summary.AcknowledgedFailures != 0 || summary.Succeeded != 220 {
		t.Fatalf("initial summary: %+v", summary)
	}
	_, err = member.SetJobAcknowledgement(ctx, current.ID, ack)
	expectArkaStatus(t, err, http.StatusForbidden)
	_, err = member.GetJobSummary(ctx)
	expectArkaStatus(t, err, http.StatusForbidden)
	_, err = admin.SetJobAcknowledgement(ctx, current.ID, api.JobAcknowledgementRequest{Acknowledged: true, Reason: "  ", ExpectedUpdatedAt: current.UpdatedAt})
	expectArkaStatus(t, err, http.StatusBadRequest)
	saved, err := admin.SetJobAcknowledgement(ctx, current.ID, ack)
	mustV10(t, err)
	if saved.Status != "dead_letter" || saved.Attempts != 5 || saved.LastError != current.LastError ||
		saved.AcknowledgedAt == nil || saved.AcknowledgedBy != "ops-admin" || saved.AcknowledgementReason != ack.Reason {
		t.Fatalf("archive modified job history: %+v", saved)
	}
	_, err = admin.SetJobAcknowledgement(ctx, current.ID, ack)
	expectArkaStatus(t, err, http.StatusConflict)
	summary, err = admin.GetJobSummary(ctx)
	mustV10(t, err)
	if summary.OpenFailures != 0 || summary.AcknowledgedFailures != 1 || summary.Succeeded != 220 {
		t.Fatalf("archived summary: %+v", summary)
	}
	page, err := admin.ListJobs(ctx, &client.ListJobsParams{Attention: new("acknowledged")})
	mustV10(t, err)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != current.ID {
		t.Fatalf("archived history: %+v", page)
	}
	var auditCount int
	mustV10(t, f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='job.acknowledgement.update' AND resource_id=$1 AND detail->>'reason'=$2`, current.ID, ack.Reason).Scan(&auditCount))
	if auditCount != 1 {
		t.Fatalf("archive reason did not persist in audit: %d", auditCount)
	}
	restored, err := admin.SetJobAcknowledgement(ctx, current.ID, api.JobAcknowledgementRequest{ExpectedUpdatedAt: saved.UpdatedAt})
	mustV10(t, err)
	if restored.AcknowledgedAt != nil || restored.LastError != current.LastError {
		t.Fatalf("reopen: %+v", restored)
	}
	saved, err = admin.SetJobAcknowledgement(ctx, current.ID, api.JobAcknowledgementRequest{Acknowledged: true, Reason: ack.Reason, ExpectedUpdatedAt: restored.UpdatedAt})
	mustV10(t, err)
	// An older binary's retry statement cannot carry acknowledgement into a new run.
	_, err = f.store.Pool().Exec(ctx, `UPDATE async_jobs SET status='queued',run_after=now(),attempts=0,updated_at=now() WHERE id=$1`, job.ID)
	mustV10(t, err)
	claimed, ok, err := f.store.ClaimNextAsyncJob(ctx, "r14-test-worker", time.Minute)
	mustV10(t, err)
	if !ok || claimed.ID != job.ID || claimed.AcknowledgedAt != nil {
		t.Fatalf("retry retained old acknowledgement: %+v", claimed)
	}
	lease := spi.JobLeaseContext(ctx, claimed)
	mustV10(t, f.store.FailAsyncJob(lease, job.ID, "new failure", time.Now(), true))
	_, err = admin.SetJobAcknowledgement(ctx, saved.ID, api.JobAcknowledgementRequest{Acknowledged: true, Reason: "old view", ExpectedUpdatedAt: saved.UpdatedAt})
	expectArkaStatus(t, err, http.StatusConflict)
	summary, err = admin.GetJobSummary(ctx)
	mustV10(t, err)
	if summary.OpenFailures != 1 || summary.AcknowledgedFailures != 0 {
		t.Fatalf("new failure was hidden: %+v", summary)
	}
}
