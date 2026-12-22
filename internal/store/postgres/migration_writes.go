package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

type migrationWrite struct {
	mutable      bool
	ctx          context.Context
	asset, saved domain.Asset
	bytes        int64
	err          error
}

// Importers receive their committed result before continuing with dependent
// protocol metadata. Independent imports queued for the same repository share
// one set-based write. Repeated paths and finite quotas retain per-item order.
func (s *Store) flushMigrationWrites(batch []*migrationWrite) {
	live := make([]*migrationWrite, 0, len(batch))
	singles := false
	seen := make(map[string]bool, len(batch))
	for _, w := range batch {
		if w.err = w.ctx.Err(); w.err != nil {
			continue
		}
		if seen[w.asset.Path] {
			singles = true
		}
		seen[w.asset.Path] = true
		live = append(live, w)
	}
	if len(live) == 0 {
		return
	}
	if len(live) > 1 && !singles {
		retry := s.bulkMigrationWrites(live)
		if !retry {
			return
		}
	}
	for _, w := range live {
		w.saved, w.bytes, w.err = s.upsertAccountedAsset(w.ctx, w.asset, w.mutable, false)
	}
}

func (s *Store) bulkMigrationWrites(batch []*migrationWrite) (retry bool) {
	ctx, cancel := context.WithTimeout(batch[0].ctx, 15*time.Second)
	defer cancel()
	for _, w := range batch[1:] {
		stop := context.AfterFunc(w.ctx, cancel)
		defer stop()
	}
	repo := batch[0].asset.RepoID
	var used int64
	var rowsByPath map[string]domain.Asset
	// Only replay a definitely uncommitted statement. A transport failure during
	// COMMIT has an unknown outcome and must reach the migration's normal retry.
	err := s.withRepositoryWrite(ctx, repo, func(tx pgx.Tx, usage lockedRepositoryUsage) error {
		if usage.quota != 0 || usage.repoType == domain.RepoTypeHosted && usage.policy != domain.WriteAllow {
			retry = true
			return errors.New("per-item quota required")
		}
		rows, err := upsertMigrationRows(ctx, tx, repo, batch)
		if err != nil {
			retry = true
			return err
		}
		rowsByPath = rows
		return tx.QueryRow(ctx, "SELECT used_bytes FROM repositories WHERE id=$1", repo).Scan(&used)
	})
	if !retry {
		for _, w := range batch {
			w.err = err
			if err == nil {
				w.saved = rowsByPath[w.asset.Path]
				w.bytes = used
			}
		}
	}
	return retry
}

func upsertMigrationRows(ctx context.Context, tx pgx.Tx, repo domain.RepoID, batch []*migrationWrite) (map[string]domain.Asset, error) {
	n := len(batch)
	ids := make([]domain.AssetID, n)
	artifacts := make([]*domain.ArtifactID, n)
	blobs := make([]domain.BlobID, n)
	paths, types := make([]string, n), make([]string, n)
	sizes := make([]int64, n)
	sha256, sha1, md5, sha512 := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	etags := make([]string, n)
	cached := make([]*time.Time, n)
	roles, variants := make([]string, n), make([]*string, n)
	users, ips := make([]string, n), make([]string, n)
	for i, w := range batch {
		a := w.asset
		roles[i] = a.RoleOverride
		if len(a.VariantAttributes) > 0 {
			variants[i] = new(string(a.VariantAttributes))
		}
		ids[i] = a.ID
		if ids[i].IsZero() {
			ids[i] = domain.NewAssetID()
		}
		artifacts[i], blobs[i], paths[i], types[i], sizes[i] = a.ArtifactID, a.BlobID, a.Path, a.ContentType, a.SizeBytes
		sha256[i], sha1[i], md5[i], sha512[i] = a.SHA256, a.SHA1, a.MD5, a.SHA512
		etags[i], cached[i], users[i], ips[i] = a.UpstreamETag, a.CachedAt, a.Uploader, a.UploaderIP
	}
	rows, err := tx.Query(ctx, `INSERT INTO assets (repo_id,id,artifact_id,blob_id,path,content_type,size_bytes,sha256,sha1,md5,sha512,upstream_etag,cached_at,uploader,uploader_ip,role_override,variant_attributes,origin)
		SELECT $1,u.*,'migration' FROM unnest($2::uuid[],$3::uuid[],$4::uuid[],$5::text[],$6::text[],$7::bigint[],
			$8::text[],$9::text[],$10::text[],$11::text[],$12::text[],$13::timestamptz[],$14::text[],$15::text[],$16::text[],$17::jsonb[]) u`+assetConflictReturning, repo, ids, artifacts, blobs, paths, types, sizes, sha256, sha1, md5, sha512, etags, cached, users, ips, roles, variants)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]domain.Asset, n)
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		result[a.Path] = a
	}
	return result, rows.Err()
}
