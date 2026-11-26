package security

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/signing"
)

func (s *Service) AttachSignature(ctx context.Context, v domain.AssetSignature) (domain.AssetSignature, error) {
	supplied := strings.TrimSpace(v.PublicKeyPEM)
	keyID := strings.TrimSpace(v.KeyID)
	managed := false
	var expectedFingerprint string
	if id, err := domain.ParseSigningKeyID(keyID); err == nil && !id.IsZero() {
		key, err := s.store.GetSigningKey(ctx, id)
		if err != nil {
			return v, err
		}
		if !key.Enabled || key.RepoID != nil && *key.RepoID != v.RepoID {
			return v, domain.NotFound("signing key not found")
		}
		supplied, expectedFingerprint, managed = key.PublicKeyArmored, key.Fingerprint, true
	}
	if supplied == "" {
		return v, domain.InvalidInput("provide a public key or managed signing key ID")
	}
	// Never persist arbitrary PEM contents supplied by callers as public material.
	keyKind := []byte("-----BEGIN PUBLIC KEY-----")
	if v.Scheme == "pgp" {
		keyKind = []byte("-----BEGIN PGP PUBLIC KEY BLOCK-----")
	}
	public := []byte(strings.TrimSpace(supplied))
	if !bytes.HasPrefix(public, keyKind) && !(v.Scheme != "pgp" && bytes.HasPrefix(public, []byte("-----BEGIN RSA PUBLIC KEY-----"))) {
		return v, domain.InvalidInput("invalid public key encoding")
	}
	if bytes.Contains(public, []byte("PRIVATE KEY")) {
		return v, domain.InvalidInput("expected public key material")
	}
	v.PublicKeyPEM = supplied
	v.PayloadRaw = []byte(v.Payload)
	var fingerprint string
	var err error
	switch v.Scheme {
	case "cosign", "sigstore":
		fingerprint, err = signing.VerifyProvenance(supplied, v.Signature, v.Payload, v.SHA256)
	case "pgp":
		fingerprint, err = s.verifyAssetPGP(ctx, v)
		if de, ok := domain.AsError(err); ok {
			return v, de
		}
	default:
		return v, domain.InvalidInput("unsupported signature scheme")
	}
	if err == nil && expectedFingerprint != "" && fingerprint != expectedFingerprint {
		err = errors.New("public key fingerprint does not match managed key")
	}
	v.KeyID = fingerprint
	if err == nil {
		now := time.Now().UTC()
		v.Verified, v.VerifiedAt = true, &now
		actor := auth.PrincipalFrom(ctx)
		// Repository writers can attach evidence, but they cannot approve a new
		// trust source simply by supplying their own public key.
		if !managed && auth.RequireAdmin(actor) == nil {
			v.TrustedBy = actor.Username
		}
	} else {
		v.VerifyError = "signature verification failed"
	}
	return s.store.CreateAssetSignature(ctx, v)
}

func (s *Service) verifyAssetPGP(ctx context.Context, v domain.AssetSignature) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	repo, err := s.source.GetRepository(ctx, v.RepoID)
	if err != nil {
		return "", err
	}
	bs, err := s.resolve(ctx, repo.PoolID)
	if err != nil {
		return "", err
	}
	body, err := bs.Open(ctx, v.SHA256)
	if err != nil {
		return "", domain.StorageError("open asset for signature verification", err)
	}
	defer body.Close()
	sum := sha256.New()
	fingerprint, err := signing.VerifyDetachedReader([]byte(v.PublicKeyPEM), []byte(v.Signature), io.TeeReader(contextReader{ctx, body}, sum))
	if err == nil && hex.EncodeToString(sum.Sum(nil)) != v.SHA256 {
		return "", domain.ChecksumMismatch("signature input digest does not match asset")
	}
	if ctx.Err() != nil {
		return "", domain.StorageError("verify asset signature", ctx.Err())
	}
	return fingerprint, err
}
