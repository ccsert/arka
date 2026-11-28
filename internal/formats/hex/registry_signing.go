package hex

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const defaultSigningKeyPath = "/run/secrets/arka_hex_signing_key"

type registryConfig struct {
	UpstreamRepository string `json:"upstreamRepository"`
	UpstreamPublicKey  string `json:"upstreamPublicKey"`
}

func (*Driver) ValidateConfig(raw json.RawMessage) error {
	var cfg registryConfig
	if len(raw) > 0 && json.Unmarshal(raw, &cfg) != nil {
		return domain.InvalidInput("invalid Hex format configuration")
	}
	if cfg.UpstreamPublicKey != "" {
		if _, err := parseRegistryPublicKey([]byte(cfg.UpstreamPublicKey)); err != nil {
			return domain.InvalidInput("invalid Hex upstream RSA public key")
		}
	}
	return nil
}

func loadRegistrySigningKey() (*rsa.PrivateKey, error) {
	path := os.Getenv("ARKA_HEX_SIGNING_KEY_FILE")
	if path == "" {
		path = defaultSigningKeyPath
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, domain.InvalidState("Hex registry RSA signing key is not configured")
	}
	if err != nil {
		return nil, domain.Internal("cannot read Hex registry signing key", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 32<<10))
	if err != nil {
		return nil, domain.Internal("cannot read Hex registry signing key", err)
	}
	block, rest := pem.Decode(raw)
	if block == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, domain.InvalidState("invalid Hex registry RSA signing key")
	}
	var key *rsa.PrivateKey
	if block.Type == "RSA PRIVATE KEY" {
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	} else if block.Type == "PRIVATE KEY" {
		var parsed any
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = parsed.(*rsa.PrivateKey)
	}
	if err != nil || key == nil || key.N.BitLen() < 2048 {
		return nil, domain.InvalidState("Hex registry signing requires a valid RSA key of at least 2048 bits")
	}
	return key, nil
}

func parseRegistryPublicKey(raw []byte) (*rsa.PublicKey, error) {
	block, rest := pem.Decode(raw)
	if block == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("invalid public key PEM")
	}
	var key any
	var err error
	switch block.Type {
	case "PUBLIC KEY":
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	case "RSA PUBLIC KEY":
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if err != nil || !ok || rsaKey.N.BitLen() < 2048 {
		return nil, errors.New("invalid RSA public key")
	}
	return rsaKey, nil
}

func signRegistry(payload []byte, key *rsa.PrivateKey) ([]byte, error) {
	digest := sha512.Sum512(payload)
	signature, err := rsa.SignPKCS1v15(nil, key, crypto.SHA512, digest[:])
	if err != nil {
		return nil, err
	}
	msg := appendWireBytes(nil, 1, payload)
	msg = appendWireBytes(msg, 2, signature)
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	if _, err := writer.Write(msg); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func verifyRegistry(raw []byte, key *rsa.PublicKey) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	msg, err := io.ReadAll(io.LimitReader(reader, spi.PackageMetadataLimit+1))
	if err != nil || len(msg) > spi.PackageMetadataLimit {
		return nil, errors.New("invalid or oversized Hex registry resource")
	}
	var payload, signature []byte
	for f, err := range wireFields(msg) {
		if err != nil {
			return nil, err
		}
		switch {
		case f.number == 1 && f.kind == wireBytes:
			payload = f.bytes
		case f.number == 2 && f.kind == wireBytes:
			signature = f.bytes
		}
	}
	digest := sha512.Sum512(payload)
	if payload == nil || rsa.VerifyPKCS1v15(key, crypto.SHA512, digest[:], signature) != nil {
		return nil, errors.New("invalid Hex registry signature")
	}
	return payload, nil
}

func readUpstreamRegistry(ctx context.Context, rt spi.Runtime, repo domain.Repository, path string) ([]byte, string, error) {
	raw, err := spi.ReadPackageMetadata(ctx, rt, repo, path)
	if err != nil {
		return nil, "", err
	}
	var cfg registryConfig
	if len(repo.FormatConfig) > 0 && json.Unmarshal(repo.FormatConfig, &cfg) != nil {
		return nil, "", domain.InvalidState("invalid Hex proxy configuration")
	}
	if raw := os.Getenv("ARKA_HEX_UPSTREAMS_JSON"); raw != "" {
		var configured map[string]registryConfig
		if json.Unmarshal([]byte(raw), &configured) != nil {
			return nil, "", domain.InvalidState("invalid ARKA_HEX_UPSTREAMS_JSON")
		}
		if override, ok := configured[repo.Name]; ok {
			cfg = override
		}
	}
	var origin *url.URL
	if repo.Upstream != nil {
		origin, _ = url.Parse(repo.Upstream.URL)
	}
	if cfg.UpstreamRepository == "" && origin != nil {
		parts := strings.Split(strings.Trim(origin.Path, "/"), "/")
		switch {
		case len(parts) >= 2 && (parts[len(parts)-2] == "repository" || parts[len(parts)-2] == "repos"):
			cfg.UpstreamRepository = parts[len(parts)-1]
		case origin.Hostname() == "repo.hex.pm":
			cfg.UpstreamRepository = "hexpm"
		}
	}
	if cfg.UpstreamRepository == "" {
		return nil, "", domain.InvalidState("Hex proxy requires the upstream registry name")
	}
	publicPEM := []byte(cfg.UpstreamPublicKey)
	if len(publicPEM) == 0 {
		if origin == nil || origin.Scheme != "https" {
			return nil, "", domain.InvalidState("Hex proxy requires a pinned upstream key for non-HTTPS upstreams")
		}
		publicPEM, err = spi.ReadPackageMetadata(ctx, rt, repo, "public_key")
		if err != nil {
			return nil, "", domain.UpstreamError("cannot load Hex upstream registry public key", err)
		}
	}
	key, err := parseRegistryPublicKey(publicPEM)
	if err != nil {
		return nil, "", domain.UpstreamError("invalid Hex upstream registry public key", err)
	}
	payload, err := verifyRegistry(raw, key)
	if err != nil {
		return nil, "", domain.UpstreamError("cannot verify Hex upstream registry", err)
	}
	return payload, cfg.UpstreamRepository, nil
}
