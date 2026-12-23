package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

func validateRetentionCall(id string, body []byte) error {
	if id == "enqueueJob" {
		var job api.EnqueueJobRequest
		if err := json.Unmarshal(body, &job); err != nil {
			return fmt.Errorf("invalid job request: %w", err)
		}
		if job.Kind == "retention_run" && !job.DryRun {
			return errors.New("manual retention jobs require dryRun=true; confirm a reviewed plan with retention run")
		}
		return nil
	}
	var req struct {
		DryRun            *bool           `json:"dryRun"`
		PlanID            string          `json:"planId"`
		Draft             json.RawMessage `json:"draft"`
		ExpectedUpdatedAt json.RawMessage `json:"expectedUpdatedAt"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return fmt.Errorf("invalid retention request: %w", err)
	}
	if req.DryRun == nil {
		return errors.New("retention requests require an explicit dryRun boolean")
	}
	if *req.DryRun && req.PlanID != "" {
		return errors.New("planId requires dryRun=false")
	}
	if !*req.DryRun && (strings.TrimSpace(req.PlanID) == "" || len(req.Draft) > 0 || len(req.ExpectedUpdatedAt) > 0) {
		return errors.New("execution requires the planId from a reviewed saved preview, without draft or expectedUpdatedAt")
	}
	return nil
}

type preflightFinding struct {
	Reason   string    `json:"reason"`
	RepoID   string    `json:"repoId"`
	Actor    string    `json:"actor"`
	Count    int       `json:"count"`
	LastSeen time.Time `json:"lastSeen"`
	AuditID  string    `json:"auditId,omitempty"`
	JobID    string    `json:"jobId,omitempty"`
	Status   string    `json:"status,omitempty"`
}

type preflightReport struct {
	From              time.Time          `json:"from"`
	To                time.Time          `json:"to"`
	AuditsChecked     int                `json:"auditsChecked"`
	ActiveJobsChecked int                `json:"activeJobsChecked"`
	Items             []preflightFinding `json:"items"`
	Total             int                `json:"total"`
}

func (o *options) retentionPreflight() *cobra.Command {
	var days int
	var since string
	var strict bool
	cmd := &cobra.Command{
		Use: "preflight", Short: "Review recent legacy retention calls and active jobs before upgrading (read-only)",
		Long: "Read retention audit records and queued/running jobs. Historical calls can include scheduled runs. Missing or expired records cannot rule out legacy clients. No jobs or policies are changed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if days < 1 || days > 3650 {
				return errors.New("--days must be between 1 and 3650")
			}
			end := time.Now().UTC()
			start := end.AddDate(0, 0, -days)
			if cmd.Flags().Changed("since") {
				cutoff, err := time.Parse(time.RFC3339Nano, since)
				if err != nil || !cutoff.Before(end) || cutoff.Before(end.AddDate(0, 0, -3650)) {
					return errors.New("--since must be an RFC3339 time in the past 3650 days")
				}
				start = cutoff.UTC()
			}
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			report, err := checkRetention(cmd.Context(), c, start, end)
			if err != nil {
				return err
			}
			if o.json {
				err = printJSON(cmd, report)
			} else {
				w := table(cmd)
				fmt.Fprintln(w, "REASON\tREPOSITORY\tACTOR\tCOUNT\tSTATUS\tLAST SEEN (UTC)\tJOB OR LATEST AUDIT")
				for _, f := range report.Items {
					fmt.Fprintf(w, "%s\t%s\t%q\t%d\t%s\t%s\t%s\n", f.Reason, f.RepoID, f.Actor, f.Count, firstNonempty(f.Status, "-"), f.LastSeen.UTC().Format(time.RFC3339), firstNonempty(f.JobID, f.AuditID))
				}
				fmt.Fprintf(w, "\n%d findings from %d audit events since %s and %d active jobs. Also check external callers.\n", report.Total, report.AuditsChecked, report.From.Format(time.RFC3339Nano), report.ActiveJobsChecked)
				err = w.Flush()
			}
			if err == nil && strict && report.Total > 0 {
				return errors.New("retention migration findings require review")
			}
			return err
		},
	}
	cmd.Flags().IntVar(&days, "days", 30, "Audit lookback in 24-hour days (1-3650); active jobs always included")
	cmd.Flags().StringVar(&since, "since", "", "Start audits at an RFC3339 timestamp, e.g. the previous report's to value")
	cmd.MarkFlagsMutuallyExclusive("since", "days")
	cmd.Flags().BoolVar(&strict, "fail-on-findings", false, "Exit nonzero after printing a report with findings")
	return cmd
}

// v1.4 has no scheduled flag or plan ID in retention.run. Report historical
// executions as leads, never assume the actor was an interactive operator.
func auditReason(e api.AuditEvent) string {
	var d struct {
		DryRun    *bool  `json:"dryRun"`
		PlanID    string `json:"planId"`
		Operation string `json:"operation"`
	}
	if e.Action != "retention.run" && e.Action != "retention.run.unconfirmed" {
		return ""
	}
	if json.Unmarshal(e.Detail, &d) != nil {
		return "unknown_audit"
	}
	if e.Action == "retention.run.unconfirmed" {
		switch d.Operation {
		case "run":
			return "rejected_run"
		case "enqueue":
			return "rejected_enqueue"
		}
		return "unknown_audit"
	}
	if e.Outcome != "success" || d.DryRun == nil {
		return "unknown_audit"
	}
	if !*d.DryRun && strings.TrimSpace(d.PlanID) == "" {
		return "legacy_execution"
	}
	return ""
}

func jobReason(j api.AsyncJob) string {
	var payload struct {
		DryRun    bool       `json:"dryRun"`
		Scheduled *time.Time `json:"scheduledPolicyVersion"`
	}
	if j.RepoID == "" || json.Unmarshal(j.Payload, &payload) != nil {
		return "unknown_job"
	}
	if payload.DryRun {
		return ""
	}
	if payload.Scheduled == nil {
		return "unversioned_job"
	}
	if payload.Scheduled.IsZero() || j.CreatedBy != "system" {
		return "unknown_job"
	}
	return ""
}

const preflightPageSize = 200

// Never return a partial report on an interrupted or drifting offset scan.
func walkPreflightPages(fetch func(offset int) (int64, []string, error)) error {
	seen := make(map[string]bool)
	var expected int64 = -1
	for {
		total, ids, err := fetch(len(seen))
		if err != nil {
			return err
		}
		if expected < 0 {
			expected = total
		}
		if total < 0 || total != expected || int64(len(ids)) != min(int64(preflightPageSize), total-int64(len(seen))) {
			return errors.New("incomplete or changed page, rerun after pausing producers")
		}
		for _, id := range ids {
			if id == "" || seen[id] {
				return errors.New("missing or repeated record ID, rerun the check")
			}
			seen[id] = true
		}
		if int64(len(seen)) == total {
			return nil
		}
	}
}

func checkRetention(ctx context.Context, c *client.Client, from, to time.Time) (preflightReport, error) {
	out := preflightReport{From: from, To: to, Items: []preflightFinding{}}
	type key struct{ repo, actor, reason string }
	groups := make(map[key]int)
	err := walkPreflightPages(func(offset int) (int64, []string, error) {
		page, err := c.ListAuditEvents(ctx, &client.ListAuditEventsParams{Action: new("retention.run"), From: new(from.Format(time.RFC3339Nano)), To: new(to.Format(time.RFC3339Nano)), Limit: new(preflightPageSize), Offset: &offset})
		if err != nil {
			return 0, nil, err
		}
		if page.Items == nil {
			return 0, nil, errors.New("missing audit list")
		}
		ids := make([]string, 0, len(page.Items))
		for _, event := range page.Items {
			ids = append(ids, event.ID)
			out.AuditsChecked++
			reason := auditReason(event)
			if reason == "" {
				continue
			}
			k := key{event.ResourceID, event.Actor, reason}
			i, ok := groups[k]
			if !ok {
				i = len(out.Items)
				groups[k] = i
				out.Items = append(out.Items, preflightFinding{Reason: reason, Actor: k.actor, RepoID: k.repo})
			}
			f := &out.Items[i]
			f.Count++
			if f.AuditID == "" || event.CreatedAt.After(f.LastSeen) {
				f.AuditID, f.LastSeen = event.ID, event.CreatedAt
			}
		}
		return page.Total, ids, nil
	})
	if err != nil {
		return preflightReport{}, fmt.Errorf("read retention audits: %w", err)
	}
	active := map[string]bool{}
	for _, status := range []string{"queued", "running"} {
		err = walkPreflightPages(func(offset int) (int64, []string, error) {
			page, err := c.ListJobs(ctx, &client.ListJobsParams{Kind: new("retention_run"), Status: &status, Limit: new(preflightPageSize), Offset: &offset})
			if err != nil {
				return 0, nil, err
			}
			if page.Items == nil {
				return 0, nil, errors.New("missing job list")
			}
			ids := make([]string, 0, len(page.Items))
			for _, job := range page.Items {
				if job.Kind != "retention_run" || job.Status != status || active[job.ID] {
					return 0, nil, errors.New("job set changed, rerun the check")
				}
				active[job.ID] = true
				ids = append(ids, job.ID)
				out.ActiveJobsChecked++
				if reason := jobReason(job); reason != "" {
					out.Items = append(out.Items, preflightFinding{Reason: reason, RepoID: job.RepoID, Actor: job.CreatedBy, JobID: job.ID, Status: status, Count: 1, LastSeen: job.CreatedAt})
				}
			}
			return page.Total, ids, nil
		})
		if err != nil {
			return preflightReport{}, fmt.Errorf("read %s retention jobs: %w", status, err)
		}
	}
	out.Total = len(out.Items)
	return out, nil
}
