package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

const allowlistColumns = "id, repo_id, cve_id, asset_path, sha256, reason, created_by, expires_at, created_at"

func readAllowlist(row pgx.Row) (v domain.QuarantineAllowlist, err error) {
	err = row.Scan(&v.ID, &v.RepoID, &v.CVEID, &v.AssetPath, &v.SHA256, &v.Reason, &v.CreatedBy, &v.ExpiresAt, &v.CreatedAt)
	return v, securityRowError("read quarantine allowlist", err)
}

func (s *Store) ListQuarantineAllowlists(ctx context.Context, id domain.RepoID) ([]domain.QuarantineAllowlist, error) {
	if evidence := s.metadataEvidence(ctx); evidence != nil {
		if rules, ok := evidence.allowlists[id]; ok {
			return rules, nil
		}
	}
	rows, err := s.readQueries(ctx).Query(ctx, "SELECT "+allowlistColumns+" FROM quarantine_allowlists WHERE repo_id=$1 ORDER BY created_at DESC,id DESC", id)
	return securityRows(rows, err, readAllowlist)
}

// Mutate the allowlist and its repository revision together. Lock the policy
// first so concurrent policy edits and allowlist mutations have one order.
func (s *Store) CreateQuarantineAllowlist(ctx context.Context, v domain.QuarantineAllowlist) (domain.QuarantineAllowlist, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return v, securityRowError("begin quarantine exception", err)
	}
	defer tx.Rollback(ctx)
	if err := bumpSecurityPolicyRevision(ctx, tx, v.RepoID); err != nil {
		return v, err
	}
	out, err := readAllowlist(tx.QueryRow(ctx, `INSERT INTO quarantine_allowlists
 (id,repo_id,cve_id,asset_path,sha256,reason,created_by,expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+allowlistColumns,
		v.ID, v.RepoID, v.CVEID, v.AssetPath, v.SHA256, v.Reason, v.CreatedBy, v.ExpiresAt))
	if err != nil {
		return v, err
	}
	return out, securityRowError("commit quarantine exception", tx.Commit(ctx))
}

func (s *Store) DeleteQuarantineAllowlist(ctx context.Context, id domain.RepoID, entry domain.QuarantineAllowlistID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return securityRowError("begin quarantine exception deletion", err)
	}
	defer tx.Rollback(ctx)
	if err := bumpSecurityPolicyRevision(ctx, tx, id); err != nil {
		return err
	}
	if err := securityDelete(tx.Exec(ctx, "DELETE FROM quarantine_allowlists WHERE repo_id=$1 AND id=$2", id, entry)); err != nil {
		return err
	}
	return securityRowError("commit quarantine exception deletion", tx.Commit(ctx))
}

func bumpSecurityPolicyRevision(ctx context.Context, tx pgx.Tx, id domain.RepoID) error {
	_, err := tx.Exec(ctx, `INSERT INTO security_policies (id,repo_id,policy_revision) VALUES ($1,$2,1)
 ON CONFLICT (repo_id) DO UPDATE SET policy_revision=security_policies.policy_revision+1,updated_at=NOW()`,
		domain.NewSecurityPolicyID(), id)
	return securityRowError("increment security policy revision", err)
}

const sbomColumns = "id, repo_id, asset_id, asset_path, sha256, sbom_format, spec_version, component_count, document, uploaded_by, created_at, updated_at"

func readAssetSBOM(row pgx.Row) (v domain.AssetSBOM, err error) {
	err = row.Scan(&v.ID, &v.RepoID, &v.AssetID, &v.AssetPath, &v.SHA256, &v.Format, &v.SpecVersion, &v.ComponentCount, &v.Document, &v.UploadedBy, &v.CreatedAt, &v.UpdatedAt)
	return v, securityRowError("read SBOM", err)
}

func (s *Store) ListAssetSBOMs(ctx context.Context, id domain.RepoID, path string) ([]domain.AssetSBOM, error) {
	rows, err := s.readQueries(ctx).Query(ctx, "SELECT "+sbomColumns+" FROM asset_sboms WHERE repo_id=$1 AND ($2='' OR asset_path=$2) ORDER BY created_at DESC,id DESC", id, path)
	return securityRows(rows, err, readAssetSBOM)
}

func (s *Store) UpsertAssetSBOM(ctx context.Context, v domain.AssetSBOM) (domain.AssetSBOM, error) {
	return readAssetSBOM(s.pool.QueryRow(ctx, `INSERT INTO asset_sboms
 (id,repo_id,asset_id,asset_path,sha256,sbom_format,spec_version,component_count,document,uploaded_by)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10 FROM assets
 WHERE id=$3 AND repo_id=$2 AND path=$4 AND sha256=$5 FOR UPDATE
 ON CONFLICT (repo_id,asset_path,sbom_format) DO UPDATE SET asset_id=EXCLUDED.asset_id,
 sha256=EXCLUDED.sha256,spec_version=EXCLUDED.spec_version,component_count=EXCLUDED.component_count,
 document=EXCLUDED.document,uploaded_by=EXCLUDED.uploaded_by,updated_at=NOW() RETURNING `+sbomColumns,
		v.ID, v.RepoID, v.AssetID, v.AssetPath, v.SHA256, v.Format, v.SpecVersion, v.ComponentCount, v.Document, v.UploadedBy))
}

func (s *Store) DeleteAssetSBOM(ctx context.Context, id domain.RepoID, entry domain.SBOMID) error {
	return securityDelete(s.pool.Exec(ctx, "DELETE FROM asset_sboms WHERE repo_id=$1 AND id=$2", id, entry))
}

const signatureColumns = "id, repo_id, asset_id, asset_path, sha256, scheme, key_id, public_key_pem, signature, payload, payload_raw, trusted_by, verified, verified_at, verify_error, created_by, created_at"

func readAssetSignature(row pgx.Row) (v domain.AssetSignature, err error) {
	err = row.Scan(&v.ID, &v.RepoID, &v.AssetID, &v.AssetPath, &v.SHA256, &v.Scheme, &v.KeyID, &v.PublicKeyPEM, &v.Signature, &v.Payload, &v.PayloadRaw, &v.TrustedBy, &v.Verified, &v.VerifiedAt, &v.VerifyError, &v.CreatedBy, &v.CreatedAt)
	return v, securityRowError("read asset signature", err)
}

func (s *Store) ListAssetSignatures(ctx context.Context, id domain.RepoID, path string) ([]domain.AssetSignature, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+signatureColumns+" FROM asset_signatures WHERE repo_id=$1 AND ($2='' OR asset_path=$2) ORDER BY created_at DESC,id DESC", id, path)
	return securityRows(rows, err, readAssetSignature)
}

func (s *Store) CreateAssetSignature(ctx context.Context, v domain.AssetSignature) (domain.AssetSignature, error) {
	return readAssetSignature(s.pool.QueryRow(ctx, `INSERT INTO asset_signatures
 (id,repo_id,asset_id,asset_path,sha256,scheme,key_id,public_key_pem,signature,payload,payload_raw,trusted_by,verified,verified_at,verify_error,created_by)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,$12,$13,$14,$15,$16 FROM assets
 WHERE id=$3 AND repo_id=$2 AND path=$4 AND sha256=$5 FOR UPDATE RETURNING `+signatureColumns,
		v.ID, v.RepoID, v.AssetID, v.AssetPath, v.SHA256, v.Scheme, v.KeyID, v.PublicKeyPEM, v.Signature, v.Payload, v.PayloadRaw, v.TrustedBy, v.Verified, v.VerifiedAt, v.VerifyError, v.CreatedBy))
}

func (s *Store) DeleteAssetSignature(ctx context.Context, id domain.RepoID, entry domain.AssetSignatureID) error {
	return securityDelete(s.pool.Exec(ctx, "DELETE FROM asset_signatures WHERE repo_id=$1 AND id=$2", id, entry))
}

const trustedSignaturesFrom = `FROM asset_signatures sig LEFT JOIN signing_keys key
 ON key.fingerprint=sig.key_id AND key.enabled AND (key.repo_id=sig.repo_id OR key.repo_id IS NULL)
 WHERE sig.verified AND (key.id IS NOT NULL OR sig.trusted_by<>'')`

func (s *Store) HasVerifiedSignature(ctx context.Context, id domain.RepoID, path, sha string) (bool, error) {
	if evidence := s.metadataEvidence(ctx); evidence != nil && evidence.repo == id && evidence.signed != nil {
		return evidence.signed[evidenceAsset{id, path, sha}], nil
	}
	var verified bool
	err := s.readQueries(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 `+trustedSignaturesFrom+`
 AND sig.repo_id=$1 AND sig.asset_path=$2 AND sig.sha256=$3)`, id, path, sha).Scan(&verified)
	return verified, securityRowError("check trusted signature", err)
}

func (s *Store) ListAssetEvidenceStatuses(ctx context.Context, id domain.RepoID, assets []spi.AssetEvidenceKey) ([]spi.AssetEvidenceStatus, error) {
	paths := make([]string, len(assets))
	digests := make([]string, len(assets))
	for i, asset := range assets {
		paths[i], digests[i] = asset.Path, asset.SHA256
	}

	rows, err := s.readQueries(ctx).Query(ctx, `
 SELECT asset.path, asset.sha256, COALESCE(scan.status, 'unscanned'),
   COALESCE(scan.critical_count, 0), COALESCE(scan.high_count, 0),
   EXISTS (SELECT 1 `+trustedSignaturesFrom+`
     AND sig.repo_id=asset.repo_id AND sig.asset_path=asset.path AND sig.sha256=asset.sha256)
 FROM unnest($2::text[], $3::text[]) WITH ORDINALITY AS requested(path, sha256, position)
 JOIN assets asset ON asset.repo_id=$1 AND asset.path=requested.path AND asset.sha256=requested.sha256
 LEFT JOIN LATERAL (
   SELECT status, critical_count, high_count FROM vulnerability_scans
   WHERE repo_id=asset.repo_id AND asset_path=asset.path AND sha256=asset.sha256
   ORDER BY created_at DESC, id DESC LIMIT 1
 ) scan ON TRUE
 ORDER BY requested.position`, id, paths, digests)
	return securityRows(rows, err, func(row pgx.Row) (status spi.AssetEvidenceStatus, err error) {
		err = row.Scan(&status.Path, &status.SHA256, &status.ScanStatus, &status.CriticalCount, &status.HighCount, &status.VerifiedSignature)
		return status, err
	})
}

const keyColumns = "id, name, repo_id, algorithm, fingerprint, key_id, public_key_armored, private_key_pem, enabled, created_at, updated_at"

func readSigningKey(row pgx.Row) (v domain.SigningKey, err error) {
	err = row.Scan(&v.ID, &v.Name, &v.RepoID, &v.Algorithm, &v.Fingerprint, &v.KeyID, &v.PublicKeyArmored, &v.PrivateKeyPEM, &v.Enabled, &v.CreatedAt, &v.UpdatedAt)
	return v, securityRowError("read signing key", err)
}

func (s *Store) ListSigningKeys(ctx context.Context) ([]domain.SigningKey, error) {
	rows, err := s.pool.Query(ctx, `SELECT id,name,repo_id,algorithm,fingerprint,key_id,public_key_armored,
 CASE WHEN private_key_pem='' THEN '' ELSE 'present' END,enabled,created_at,updated_at
 FROM signing_keys ORDER BY name`)
	return securityRows(rows, err, readSigningKey)
}

func (s *Store) CreateSigningKey(ctx context.Context, v domain.SigningKey) (domain.SigningKey, error) {
	return s.readPrivateKey(s.pool.QueryRow(ctx, `INSERT INTO signing_keys
 (id,name,repo_id,algorithm,fingerprint,key_id,public_key_armored,private_key_pem,enabled)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+keyColumns,
		v.ID, v.Name, v.RepoID, v.Algorithm, v.Fingerprint, v.KeyID, v.PublicKeyArmored, s.seal(signingPrivate, v.ID.String(), v.PrivateKeyPEM), v.Enabled))
}

func (s *Store) GetSigningKey(ctx context.Context, id domain.SigningKeyID) (domain.SigningKey, error) {
	return readSigningKey(s.pool.QueryRow(ctx, `SELECT id,name,repo_id,algorithm,fingerprint,key_id,public_key_armored,
 CASE WHEN private_key_pem='' THEN '' ELSE 'present' END,enabled,created_at,updated_at
 FROM signing_keys WHERE id=$1`, id))
}

func (s *Store) readPrivateKey(row pgx.Row) (domain.SigningKey, error) {
	v, err := readSigningKey(row)
	if err == nil {
		err = s.reveal(signingPrivate, v.ID.String(), &v.PrivateKeyPEM)
	}
	return v, err
}
func (s *Store) GetActiveSigningKeyForRepo(ctx context.Context, id domain.RepoID) (domain.SigningKey, error) {
	return s.readPrivateKey(s.pool.QueryRow(ctx, `SELECT `+keyColumns+` FROM signing_keys
 WHERE (repo_id=$1 OR repo_id IS NULL) AND enabled AND algorithm IN ('rsa-2048','rsa-4096')
 ORDER BY repo_id IS NULL, created_at DESC,id DESC LIMIT 1`, id))
}

func (s *Store) DeleteSigningKey(ctx context.Context, id domain.SigningKeyID) error {
	return securityDelete(s.pool.Exec(ctx, "DELETE FROM signing_keys WHERE id=$1", id))
}
