package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

const (
	issuerCacheLimit    = 64
	jwksLifetime        = 15 * time.Minute
	jwksRefreshInterval = 30 * time.Second
	tokenClockSkew      = 60 * time.Second
)

type oidcJWK struct {
	Kty, Kid, Use, Alg, Crv, N, E, X, Y string
	KeyOps                              []string `json:"key_ops"`
}

func (j oidcJWK) publicKey(alg string) crypto.PublicKey {
	if j.Use != "" && j.Use != "sig" || j.Alg != "" && j.Alg != alg || j.KeyOps != nil && !slices.Contains(j.KeyOps, "verify") {
		return nil
	}
	dec := base64.RawURLEncoding.Strict()
	switch {
	case (alg == "RS256" || alg == "PS256") && j.Kty == "RSA":
		n, errN := dec.DecodeString(j.N)
		e, errE := dec.DecodeString(j.E)
		if errN != nil || errE != nil || len(n) > 1024 || len(e) > 4 {
			return nil
		}
		modulus := new(big.Int).SetBytes(n)
		exponent := new(big.Int).SetBytes(e).Int64()
		if modulus.BitLen() < 2048 || exponent < 3 || exponent > 1<<31-1 || exponent%2 == 0 {
			return nil
		}
		return &rsa.PublicKey{N: modulus, E: int(exponent)}
	case alg == "EdDSA" && j.Kty == "OKP" && j.Crv == "Ed25519":
		x, err := dec.DecodeString(j.X)
		if err == nil && len(x) == ed25519.PublicKeySize {
			return ed25519.PublicKey(x)
		}
	case alg == "ES256" && j.Kty == "EC" && j.Crv == "P-256":
		x, errX := dec.DecodeString(j.X)
		y, errY := dec.DecodeString(j.Y)
		if errX != nil || errY != nil || len(x) != 32 || len(y) != 32 {
			return nil
		}
		key := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if key.Curve.IsOnCurve(key.X, key.Y) {
			return key
		}
	}
	return nil
}

type keySet struct {
	mu                   sync.Mutex
	keys                 []oidcJWK
	version              uint64
	expires, nextRefresh time.Time
}

func (ks *keySet) selectKey(kid, alg string) crypto.PublicKey {
	var selected crypto.PublicKey
	for _, j := range ks.keys {
		if kid != "" && j.Kid != kid {
			continue
		}
		if key := j.publicKey(alg); key != nil {
			if selected != nil {
				return nil
			}
			selected = key
		}
	}
	return selected
}

// A cached key rejected by signature verification may be refreshed once.
// Sharing the refresh lock and cooldown bounds IdP traffic across unknown kids
// and invalid signatures. A concurrent refresh is reused via the key version.
func (s *OIDCService) verificationKey(ctx context.Context, doc oidcDiscoveryDoc, kid, alg string, rejectedVersion uint64) (crypto.PublicKey, uint64, error) {
	ks := doc.keys
	ks.mu.Lock()
	defer ks.mu.Unlock()
	now := time.Now()
	fresh := now.Before(ks.expires)
	if fresh && ks.version != rejectedVersion {
		if key := ks.selectKey(kid, alg); key != nil {
			return key, ks.version, nil
		}
	}
	if now.Before(ks.nextRefresh) {
		return nil, 0, domain.Unauthorized("unknown or invalid oidc signing key")
	}
	ks.nextRefresh = now.Add(jwksRefreshInterval)
	if err := s.refreshOIDCKeys(ctx, doc, now); err != nil {
		return nil, 0, err
	}
	if key := ks.selectKey(kid, alg); key != nil {
		if !fresh && rejectedVersion == 0 {
			ks.nextRefresh = time.Time{}
		}
		// A key fetched directly for this verification needs no second fetch.
		return key, 0, nil
	}
	return nil, 0, domain.Unauthorized("unknown oidc signing key")
}

func (s *OIDCService) refreshOIDCKeys(ctx context.Context, doc oidcDiscoveryDoc, now time.Time) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, doc.JWKSURI, nil)
	if err != nil {
		return domain.UpstreamError("invalid oidc jwks_uri", err)
	}
	resp, err := s.oidcClient(doc.Issuer, doc.workload).Do(req)
	if err != nil {
		return domain.UpstreamError("fetch oidc signing keys", err)
	}
	defer resp.Body.Close()
	var result struct {
		Keys []oidcJWK `json:"keys"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (256<<10)+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(raw) > 256<<10 || json.Unmarshal(raw, &result) != nil || len(result.Keys) == 0 || len(result.Keys) > 128 {
		return domain.UpstreamError("invalid oidc signing key set", nil)
	}
	doc.keys.keys = result.Keys
	doc.keys.expires = now.Add(jwksLifetime)
	doc.keys.version++
	return nil
}

type idTokenClaims struct {
	oidcClaims
	jwtIdentityClaims
}

type jwtIdentityClaims struct {
	Issuer          string          `json:"iss"`
	Audience        json.RawMessage `json:"aud"`
	AuthorizedParty string          `json:"azp"`
	IssuedAt        int64           `json:"iat"`
	NotBefore       *int64          `json:"nbf"`
	Expires         int64           `json:"exp"`
}

func (c idTokenClaims) valid(provider domain.OIDCProvider, nonce string, now time.Time) bool {
	if nonce == "" || c.Nonce != nonce || !c.jwtIdentityClaims.validIdentity(c.Subject, provider.IssuerURL, provider.ClientID, now) {
		return false
	}
	aud := c.audiences()
	return c.AuthorizedParty == provider.ClientID || (len(aud) == 1 && c.AuthorizedParty == "")
}

func (c jwtIdentityClaims) validIdentity(subject, issuer, audience string, now time.Time) bool {
	if subject == "" || c.Issuer != issuer || audience == "" {
		return false
	}
	latest := now.Add(tokenClockSkew).Unix()
	if c.IssuedAt <= 0 || c.IssuedAt > latest || c.Expires <= c.IssuedAt || c.Expires <= now.Add(-tokenClockSkew).Unix() {
		return false
	}
	if c.NotBefore != nil && (*c.NotBefore > latest || *c.NotBefore >= c.Expires) {
		return false
	}
	aud := c.audiences()
	return !slices.Contains(aud, "") && slices.Contains(aud, audience)
}

func (c jwtIdentityClaims) audiences() []string {
	var aud []string
	if json.Unmarshal(c.Audience, &aud) != nil {
		var single string
		if json.Unmarshal(c.Audience, &single) != nil {
			return nil
		}
		aud = []string{single}
	}
	return aud
}

func (s *OIDCService) verifyIDToken(ctx context.Context, raw string, doc oidcDiscoveryDoc, provider domain.OIDCProvider, nonce string) (oidcClaims, error) {
	payload, err := s.verifyOIDCJWT(ctx, raw, doc, "RS256", "PS256", "ES256")
	if err != nil {
		return oidcClaims{}, err
	}
	var claims idTokenClaims
	if json.Unmarshal(payload, &claims) != nil || !claims.valid(provider, nonce, time.Now()) {
		return oidcClaims{}, domain.Unauthorized("invalid oidc id_token")
	}
	return claims.oidcClaims, nil
}

func (s *OIDCService) verifyOIDCJWT(ctx context.Context, raw string, doc oidcDiscoveryDoc, algorithms ...string) ([]byte, error) {
	invalid := domain.Unauthorized("invalid oidc token")
	parts := strings.SplitN(raw, ".", 4)
	if len(raw) > 64<<10 || len(parts) != 3 {
		return nil, invalid
	}
	dec := base64.RawURLEncoding.Strict()
	hdr, herr := dec.DecodeString(parts[0])
	signature, serr := dec.DecodeString(parts[2])
	var header struct {
		Alg, Kid string
		Crit     []string
		B64      *bool
	}
	if herr != nil || serr != nil || len(signature) == 0 || json.Unmarshal(hdr, &header) != nil {
		return nil, invalid
	}
	if len(header.Crit) != 0 || header.B64 != nil || !slices.Contains(algorithms, header.Alg) {
		return nil, invalid
	}
	key, version, err := s.verificationKey(ctx, doc, header.Kid, header.Alg, 0)
	if err != nil {
		return nil, err
	}
	message := []byte(parts[0] + "." + parts[1])
	if err := verifyIDSignature(key, header.Alg, message, signature); err != nil {
		if version == 0 {
			return nil, invalid
		}
		next, _, err := s.verificationKey(ctx, doc, header.Kid, header.Alg, version)
		if err != nil || verifyIDSignature(next, header.Alg, message, signature) != nil {
			return nil, invalid
		}
	}
	payload, err := dec.DecodeString(parts[1])
	if err != nil {
		return nil, invalid
	}
	return payload, nil
}

func verifyIDSignature(key crypto.PublicKey, alg string, message, sig []byte) error {
	digest := sha256.Sum256(message)
	switch pub := key.(type) {
	case *rsa.PublicKey:
		if alg == "PS256" {
			return rsa.VerifyPSS(pub, crypto.SHA256, digest[:], sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		}
		if alg == "RS256" {
			return rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig)
		}
	case ed25519.PublicKey:
		if alg == "EdDSA" && ed25519.Verify(pub, message, sig) {
			return nil
		}
	case *ecdsa.PublicKey:
		if alg == "ES256" && len(sig) == 64 && ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			return nil
		}
	}
	return errors.New("invalid oidc signature")
}
