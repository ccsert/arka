package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.RecoveryStore = (*Store)(nil)

func (s *Store) SetRecoveryDays(ctx context.Context, id domain.RepoID, expected time.Time, days int) error {
	if days < 0 || days > 30 {
		return domain.InvalidInput("recovery period must be between 0 and 30 days")
	}
	tag, err := s.pool.Exec(ctx, `UPDATE retention_policies SET recovery_days=$3,updated_at=GREATEST(clock_timestamp(),updated_at+interval '1 microsecond')
 WHERE repo_id=$1 AND updated_at=$2 AND shared_schedule IS NULL AND NOT enabled
 AND NOT COALESCE((combined_rules->>'enabled')::boolean,false)`, id, expected, days)
	if err != nil {
		return domain.Internal("update recovery period", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("reload the saved policy and pause automatic cleanup before changing recovery")
	}
	return nil
}

// Capture the metadata and the live blob reference under the same publication
// lock as the deletes. A rollback discards all holds along with the changes.
func (s *Store) HoldRetentionFiles(ctx context.Context, plan domain.RetentionRunPlan, assets []domain.Asset, days int) error {
	ids := make([]domain.AssetID, len(assets))
	for i, a := range assets {
		ids[i] = a.ID
	}
	return s.holdRecoveryIDs(ctx, plan, ids, days)
}

func (s *Store) holdRecoveryIDs(ctx context.Context, plan domain.RetentionRunPlan, ids []domain.AssetID, days int) error {
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.store != s || p.repo != plan.RepoID || days < 1 || days > 30 {
		return domain.InvalidState("recovery requires the cleanup publication")
	}
	tag, err := p.tx.Exec(ctx, `UPDATE retention_run_plans SET recover_until=clock_timestamp()+$3::int*interval '24 hours'
 WHERE id=$1 AND repo_id=$2 AND result IS NULL AND recover_until IS NULL`, plan.ID, plan.RepoID, days)
	if err != nil {
		return domain.Internal("hold retention plan", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("retention receipt changed")
	}
	// Pair with storage pool reconfiguration. Never capture references from a
	// different pool even if a legacy import supplied inconsistent metadata.
	var pool domain.PoolID
	if err := p.tx.QueryRow(ctx, `SELECT sp.id FROM storage_pools sp JOIN repositories r ON r.pool_id=sp.id WHERE r.id=$1 FOR SHARE OF sp`, p.repo).Scan(&pool); err != nil {
		return domain.Internal("lock recovery storage", err)
	}
	// Serialize property updates before reading their snapshot.
	if _, err := p.tx.Exec(ctx, "SELECT id FROM assets WHERE repo_id=$1 AND id=ANY($2::uuid[]) ORDER BY id FOR UPDATE", p.repo, ids); err != nil {
		return domain.Internal("lock recovery files", err)
	}
	tag, err = p.tx.Exec(ctx, `INSERT INTO retention_recovery_files(plan_id,repo_id,blob_id,path,snapshot,properties)
 SELECT $1,a.repo_id,a.blob_id,a.path,to_jsonb(a)||jsonb_build_object('component',
 (SELECT jsonb_build_object('Namespace',c.namespace,'Name',c.name,'Version',c.version,'Attributes',c.attributes)
 FROM artifacts c WHERE c.repo_id=a.repo_id AND c.id=a.artifact_id),'completed_scans',
  COALESCE((SELECT jsonb_agg(to_jsonb(v)) FROM vulnerability_scans v
  WHERE v.repo_id=a.repo_id AND v.asset_path=a.path AND v.asset_id=a.id AND v.sha256=a.sha256 AND v.status='completed'),'[]'::jsonb)),
 COALESCE((SELECT jsonb_object_agg(prop_key,prop_value) FROM asset_properties WHERE asset_id=a.id),'{}'::jsonb)
 FROM assets a JOIN blobs b ON b.id=a.blob_id AND b.pool_id=$4 AND b.sha256=a.sha256 AND b.size_bytes=a.size_bytes
 WHERE a.repo_id=$2 AND a.id=ANY($3::uuid[])`, plan.ID, p.repo, ids, pool)
	if err != nil {
		return domain.Internal("capture recovery files", err)
	}
	if tag.RowsAffected() != int64(len(ids)) {
		return domain.Conflict("recovery snapshot is incomplete")
	}
	return nil
}

// Live GC drops only expired references. A restore takes the same plan row
// lock and rechecks the deadline before committing any catalog changes.
func (s *Store) ReleaseExpiredRecovery(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `WITH expired AS (
 SELECT id FROM retention_run_plans rp WHERE rp.recover_until<=now() AND restored_at IS NULL
 AND EXISTS(SELECT 1 FROM retention_recovery_files f WHERE f.plan_id=rp.id)
 ORDER BY recover_until LIMIT 100 FOR UPDATE SKIP LOCKED)
 DELETE FROM retention_recovery_files f USING expired WHERE f.plan_id=expired.id`)
	if err != nil {
		return domain.Internal("release expired recovery holds", err)
	}
	return nil
}

func (s *Store) PreviewRestore(ctx context.Context, r domain.RestoreRequest) (domain.RestoreSummary, error) {
	var out domain.RestoreSummary
	err := s.withRepositoryWrite(ctx, r.RepoID, func(tx pgx.Tx, usage lockedRepositoryUsage) error {
		if usage.repoType != domain.RepoTypeHosted || usage.policy == domain.WriteDeny {
			return domain.WritesDenied()
		}
		out.UsedBytes, out.QuotaBytes = usage.bytes, usage.quota
		var expected int64
		err := tx.QueryRow(ctx, `SELECT recover_until,(result->>'DeletedAssets')::bigint
 FROM retention_run_plans WHERE id=$1 AND repo_id=$2 AND recorded_at IS NOT NULL AND restored_at IS NULL
 AND recover_until>clock_timestamp() FOR UPDATE`, r.PlanID, r.RepoID).Scan(&out.RecoverUntil, &expected)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Conflict("recovery is unavailable or expired")
		}
		if err != nil {
			return domain.Internal("load recoverable plan", err)
		}
		err = tx.QueryRow(ctx, `SELECT count(*),coalesce(sum(b.size_bytes),0),count(a.id),coalesce(min(a.path),'')
 FROM retention_recovery_files f JOIN blobs b ON f.blob_id=b.id
 LEFT JOIN assets a ON a.repo_id=f.repo_id AND a.path=f.path
 WHERE f.plan_id=$1 AND f.repo_id=$2`, r.PlanID, r.RepoID).Scan(&out.Files, &out.Bytes, &out.Conflicts, &out.FirstConflict)
		if err != nil {
			return domain.Internal("preview recovery", err)
		}
		if expected == 0 || out.Files != expected {
			return domain.Conflict("incomplete recovery snapshot")
		}
		// A later publisher owns any changed index. Never replace it with
		// a stale reconstruction even if all deleted paths are still free.
		var conflicts int64
		var first string
		err = tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE a.sha256 IS DISTINCT FROM m->>'SHA256'),
 coalesce(min(m->>'Path') FILTER (WHERE a.sha256 IS DISTINCT FROM m->>'SHA256'),'')
 FROM retention_run_plans p CROSS JOIN LATERAL jsonb_array_elements(nullif(p.result->'RecoveryMetadata','null'::jsonb)) m
 LEFT JOIN assets a ON a.repo_id=p.repo_id AND a.path=m->>'Path'
 WHERE p.id=$1 AND p.repo_id=$2`, r.PlanID, r.RepoID).Scan(&out.MetadataFiles, &conflicts, &first)
		if err != nil {
			return domain.Internal("check recovery indexes", err)
		}
		out.Conflicts += conflicts
		if out.FirstConflict == "" {
			out.FirstConflict = first
		}
		if out.Conflicts != 0 {
			return loadRecoveryConflicts(ctx, tx, r, &out)
		}
		if usage.quota > 0 && out.Bytes > usage.quota-usage.bytes {
			return nil
		}
		out.Token = domain.NewRetentionPlanID()
		err = tx.QueryRow(ctx, `UPDATE retention_run_plans rp SET restore_token=$3,restore_actor=$4,
 restore_expiry=LEAST(recover_until,clock_timestamp()+interval '15 minutes'),restore_revision=r.retention_revision,
 restore_policy=p.updated_at,restore_repository=r.updated_at
 FROM repositories r JOIN retention_policies p ON p.repo_id=r.id
 WHERE rp.id=$1 AND rp.repo_id=$2 AND rp.repo_id=r.id AND p.id=rp.policy_id AND r.online
 RETURNING restore_expiry`, r.PlanID, r.RepoID, out.Token, r.ActorID).Scan(&out.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Conflict("repository or policy changed")
		}
		if err != nil {
			return domain.Internal("prepare recovery confirmation", err)
		}
		return nil
	})
	return out, err
}

// Confirmation is scoped to the latest preview, its administrator and both
// revisions. Only the exact successful confirmation can replay its receipt.
func (s *Store) recoveryReceipt(ctx context.Context, r domain.RestoreRequest, lock bool) (domain.RestoreSummary, error) {
	var out domain.RestoreSummary
	sql := `SELECT rp.recover_until,rp.restore_expiry,rp.restored_at,(rp.result->>'DeletedAssets')::bigint,(rp.result->>'ReclaimedBytes')::bigint,
 coalesce(jsonb_array_length(nullif(rp.result->'RecoveryMetadata','null'::jsonb)),0)
 FROM retention_run_plans rp JOIN repositories r ON r.id=rp.repo_id JOIN retention_policies p ON p.id=rp.policy_id
 WHERE rp.repo_id=$1 AND rp.id=$2 AND rp.restore_token=$3 AND rp.restore_actor=$4 AND
 (rp.restored_at IS NOT NULL OR (rp.restore_expiry>clock_timestamp() AND rp.recover_until>clock_timestamp() AND r.online
 AND r.retention_revision=rp.restore_revision AND r.updated_at=rp.restore_repository AND p.updated_at=rp.restore_policy))`
	if lock {
		sql += " FOR UPDATE OF p,rp"
	}
	err := s.readQueries(ctx).QueryRow(ctx, sql, r.RepoID, r.PlanID, r.Token, r.ActorID).Scan(&out.RecoverUntil, &out.ExpiresAt, &out.RestoredAt, &out.Files, &out.Bytes, &out.MetadataFiles)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, domain.Conflict("restore preview expired or changed; preview again")
	}
	if err != nil {
		return out, domain.Internal("load restore confirmation", err)
	}
	out.Token = r.Token
	return out, nil
}

func (s *Store) LoadRecoveryBatch(ctx context.Context, r domain.RestoreRequest) (domain.RecoveryBatch, error) {
	var out domain.RecoveryBatch
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		receipt, err := s.recoveryReceipt(ctx, r, false)
		if err != nil {
			return err
		}
		out.Summary = receipt
		if receipt.RestoredAt != nil {
			return nil
		}
		var metadata []byte
		if err := s.readQueries(ctx).QueryRow(ctx, `SELECT result->'RecoveryMetadata' FROM retention_run_plans WHERE id=$1 AND repo_id=$2`, r.PlanID, r.RepoID).Scan(&metadata); err != nil {
			return domain.Internal("read recovery indexes", err)
		}
		if len(metadata) > 0 {
			if err := json.Unmarshal(metadata, &out.Metadata); err != nil {
				return domain.Internal("decode recovery indexes", err)
			}
		}
		rows, err := s.readQueries(ctx).Query(ctx, `SELECT f.path,f.snapshot->>'content_type',coalesce(f.snapshot->'component'='null'::jsonb,false),CASE WHEN art.id IS NULL THEN f.snapshot->'component'
 ELSE jsonb_set(f.snapshot->'component','{Attributes}',(f.snapshot->'component'->'Attributes') || art.attributes) END,b.id,b.pool_id,b.size_bytes,b.sha256,b.sha512,b.sha1,b.md5,coalesce(b.storage_key,'')
 FROM retention_recovery_files f JOIN blobs b ON b.id=f.blob_id
 LEFT JOIN artifacts art ON art.repo_id=f.repo_id AND art.namespace=f.snapshot->'component'->>'Namespace'
 AND art.name=f.snapshot->'component'->>'Name' AND art.version=f.snapshot->'component'->>'Version'
 WHERE f.plan_id=$1 AND f.repo_id=$2 ORDER BY f.path`, r.PlanID, r.RepoID)
		if err != nil {
			return domain.Internal("read recovery files", err)
		}
		out.Files, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.RecoveryFile, error) {
			var file domain.RecoveryFile
			b := &file.Blob
			err := row.Scan(&file.Path, &file.ContentType, &file.Unlinked, &file.Artifact, &b.ID, &b.PoolID, &b.SizeBytes, &b.SHA256, &b.SHA512, &b.SHA1, &b.MD5, &b.StorageKey)
			return file, err
		})
		if err != nil {
			return domain.Internal("decode recovery files", err)
		}
		if receipt.Files == 0 || int64(len(out.Files)) != receipt.Files {
			return domain.Conflict("recovery files unavailable")
		}
		return nil
	})
	return out, err
}

func (s *Store) LockRecoveryBatch(ctx context.Context, r domain.RestoreRequest) (domain.RestoreSummary, error) {
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.store != s || p.repo != r.RepoID {
		return domain.RestoreSummary{}, domain.InvalidState("restore requires publication")
	}
	receipt, err := s.recoveryReceipt(ctx, r, true)
	if err != nil || receipt.RestoredAt != nil {
		return receipt, err
	}
	var count int64
	var conflict bool
	err = p.tx.QueryRow(ctx, `SELECT count(*),count(a.id)>0 FROM retention_recovery_files f LEFT JOIN assets a
 ON a.repo_id=f.repo_id AND a.path=f.path WHERE f.plan_id=$1 AND f.repo_id=$2`, r.PlanID, r.RepoID).Scan(&count, &conflict)
	if err != nil {
		return receipt, domain.Internal("check recovery paths", err)
	}
	if count != receipt.Files || conflict {
		return receipt, domain.Conflict("recovery file set changed or path occupied")
	}
	return receipt, nil
}

func (s *Store) CompleteRestore(ctx context.Context, r domain.RestoreRequest, count int64) (time.Time, error) {
	var now time.Time
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.store != s || p.repo != r.RepoID {
		return now, domain.InvalidState("restore requires publication")
	}
	tag, err := p.tx.Exec(ctx, `UPDATE assets a SET created_at=old.created_at,updated_at=old.updated_at,
 uploader=old.uploader,uploader_ip=old.uploader_ip,origin=old.origin,download_count=old.download_count,last_downloaded_at=old.last_downloaded_at,
 role_override=old.role_override,variant_attributes=old.variant_attributes
 FROM retention_recovery_files f CROSS JOIN LATERAL jsonb_populate_record(NULL::assets,f.snapshot) old
 WHERE f.plan_id=$1 AND f.repo_id=$2 AND a.repo_id=f.repo_id AND a.path=f.path AND a.blob_id=f.blob_id`, r.PlanID, r.RepoID)
	if err != nil {
		return now, domain.Internal("restore asset metadata", err)
	}
	if tag.RowsAffected() != count {
		return now, domain.Conflict("not all recovery paths were restored")
	}
	_, err = p.tx.Exec(ctx, `INSERT INTO asset_properties(asset_id,prop_key,prop_value)
 SELECT a.id,kv.key,kv.value FROM retention_recovery_files f JOIN assets a ON a.repo_id=f.repo_id AND a.path=f.path
 CROSS JOIN LATERAL jsonb_each_text(f.properties) kv WHERE f.plan_id=$1 AND f.repo_id=$2`, r.PlanID, r.RepoID)
	if err != nil {
		return now, domain.Internal("restore file properties", err)
	}
	// Retain completed findings for the identical content, not old policy
	// decisions, active jobs or signature approvals. Publication can rescan.
	_, err = p.tx.Exec(ctx, `INSERT INTO vulnerability_scans
 SELECT (jsonb_populate_record(NULL::vulnerability_scans,scan || jsonb_build_object('asset_id',a.id))).*
 FROM retention_recovery_files f JOIN assets a ON a.repo_id=f.repo_id AND a.path=f.path
 CROSS JOIN LATERAL jsonb_array_elements(f.snapshot->'completed_scans') scan
 WHERE f.plan_id=$1 AND f.repo_id=$2`, r.PlanID, r.RepoID)
	if err != nil {
		return now, domain.Internal("restore completed scan evidence", err)
	}
	// Preserve dormant local settings under shared bindings. Pause any active
	// automation and invalidate previously issued cleanup authorizations.
	_, err = p.tx.Exec(ctx, `UPDATE retention_policies SET
 manual_only=manual_only OR enabled OR COALESCE((combined_rules->>'enabled')::boolean,false), enabled=false,
 combined_rules=CASE WHEN combined_rules IS NOT NULL THEN jsonb_set(combined_rules,'{enabled}','false') END,
 shared_schedule=NULL, shared_job=NULL,updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')
 WHERE repo_id=$1`, r.RepoID)
	if err != nil {
		return now, domain.Internal("pause retention after restore", err)
	}
	_, err = p.tx.Exec(ctx, "DELETE FROM retention_recovery_files WHERE plan_id=$1 AND repo_id=$2", r.PlanID, r.RepoID)
	if err != nil {
		return now, domain.Internal("release restored holds", err)
	}
	var manual bool
	var restoredBytes int64
	err = p.tx.QueryRow(ctx, `UPDATE retention_run_plans SET restored_at=clock_timestamp()
 WHERE id=$1 AND repo_id=$2 AND restore_token=$3 AND restore_actor=$4 AND restored_at IS NULL
 AND restore_expiry>clock_timestamp() AND recover_until>clock_timestamp() RETURNING restored_at,(result->>'ReclaimedBytes')::bigint,manual_target IS NOT NULL`, r.PlanID, r.RepoID, r.Token, r.ActorID).Scan(&now, &restoredBytes, &manual)
	if errors.Is(err, pgx.ErrNoRows) {
		return now, domain.Conflict("restore preview expired")
	}
	if err != nil {
		return now, domain.Internal("record restoration", err)
	}
	if manual {
		return now, nil
	}
	return now, recordRetentionUsage(ctx, p.tx, r.RepoID, now, 0, 0, count, restoredBytes)
}

func loadRecoveryConflicts(ctx context.Context, tx pgx.Tx, r domain.RestoreRequest, out *domain.RestoreSummary) error {
	rows, err := tx.Query(ctx, `SELECT path,kind,saved,current_digest FROM (
 SELECT 0 AS priority,f.path,'occupied' AS kind,b.sha256 AS saved,a.sha256 AS current_digest
 FROM retention_recovery_files f JOIN blobs b ON b.id=f.blob_id
 JOIN assets a ON a.repo_id=f.repo_id AND a.path=f.path
 WHERE f.plan_id=$1 AND f.repo_id=$2
 UNION ALL
 SELECT 1,m->>'Path',CASE WHEN a.id IS NULL THEN 'index_missing' ELSE 'index_changed' END,
 m->>'SHA256',coalesce(a.sha256,'')
 FROM retention_run_plans p CROSS JOIN LATERAL jsonb_array_elements(nullif(p.result->'RecoveryMetadata','null'::jsonb)) m
 LEFT JOIN assets a ON a.repo_id=p.repo_id AND a.path=m->>'Path'
 WHERE p.id=$1 AND p.repo_id=$2 AND a.sha256 IS DISTINCT FROM m->>'SHA256'
 ) conflicts ORDER BY priority,path LIMIT 10`, r.PlanID, r.RepoID)
	if err != nil {
		return domain.Internal("list recovery conflicts", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item domain.RecoveryConflict
		if err := rows.Scan(&item.Path, &item.Kind, &item.SavedSHA256, &item.CurrentSHA256); err != nil {
			return domain.Internal("read recovery conflict", err)
		}
		out.ConflictItems = append(out.ConflictItems, item)
	}
	return rows.Err()
}
