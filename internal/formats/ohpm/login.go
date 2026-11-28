package ohpm

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"golang.org/x/crypto/ssh"
)

type publisherKey struct {
	PublishID string `json:"publishId"`
	UserID    string `json:"userId"`
	PublicKey string `json:"publicKey"`
}

type config struct {
	Publishers []publisherKey `json:"ohpmPublishKeys"`
}

var (
	validPublishID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	validNonce     = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func readConfig(raw json.RawMessage) (config, error) {
	var c config
	if len(raw) != 0 && json.Unmarshal(raw, &c) != nil || len(c.Publishers) > 64 {
		return c, domain.InvalidInput("invalid OHPM publisher configuration")
	}
	return c, nil
}

func (*Driver) ValidateConfig(raw json.RawMessage) error {
	c, err := readConfig(raw)
	if err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(c.Publishers))
	for _, p := range c.Publishers {
		if _, duplicate := seen[p.PublishID]; duplicate || !validPublishID.MatchString(p.PublishID) {
			return domain.InvalidInput("invalid or duplicate OHPM publishId")
		}
		seen[p.PublishID] = struct{}{}
		id, err := domain.ParseUserID(p.UserID)
		if err != nil || id.IsZero() {
			return domain.InvalidInput("OHPM publisher userId must identify an Arka member")
		}
		if parseRSAKey(p.PublicKey) == nil {
			return domain.InvalidInput("OHPM publishers require an RSA public key of 2048 to 4096 bits")
		}
	}
	return nil
}

func parseRSAKey(raw string) *rsa.PublicKey {
	if len(raw) > 8192 {
		return nil
	}
	var parsed any
	if block, rest := pem.Decode([]byte(raw)); block != nil && len(strings.TrimSpace(string(rest))) == 0 {
		switch block.Type {
		case "PUBLIC KEY":
			parsed, _ = x509.ParsePKIXPublicKey(block.Bytes)
		case "RSA PUBLIC KEY":
			parsed, _ = x509.ParsePKCS1PublicKey(block.Bytes)
		}
	} else {
		key, _, opts, rest, err := ssh.ParseAuthorizedKey([]byte(raw))
		if pub, ok := key.(ssh.CryptoPublicKey); ok && err == nil && len(opts) == 0 && len(strings.TrimSpace(string(rest))) == 0 {
			parsed = pub.CryptoPublicKey()
		}
	}
	rsaKey, ok := parsed.(*rsa.PublicKey)
	if !ok || rsaKey.N.BitLen() < 2048 || rsaKey.N.BitLen() > 4096 || rsaKey.E < 3 {
		return nil
	}
	return rsaKey
}

type loginProof struct {
	PublishID string `json:"publishId"`
	Timestamp int64  `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
	Version   string `json:"version"`
}

func (proof loginProof) verify(c config, now time.Time) (domain.UserID, [32]byte, error) {
	var nonce [32]byte
	denied := domain.Unauthorized("invalid OHPM publication proof")
	if proof.Version != "v1" || !validPublishID.MatchString(proof.PublishID) || !validNonce.MatchString(proof.Nonce) ||
		proof.Timestamp < now.Add(-5*time.Minute).UnixMilli() || proof.Timestamp > now.Add(5*time.Minute).UnixMilli() {
		return domain.UserID{}, nonce, denied
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(proof.Signature)
	if err != nil {
		return domain.UserID{}, nonce, denied
	}
	for _, p := range c.Publishers {
		if p.PublishID != proof.PublishID {
			continue
		}
		key := parseRSAKey(p.PublicKey)
		if key == nil {
			break
		}
		transcript := fmt.Appendf(nil, "v1-%s-%d-%s", proof.PublishID, proof.Timestamp, proof.Nonce)
		hash := sha256.Sum256(transcript)
		if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, hash[:], signature); err != nil {
			break
		}
		id, err := domain.ParseUserID(p.UserID)
		if err != nil || id.IsZero() {
			break
		}
		// The nonce guard is independent of the server replica, user, repository
		// and key serialization. It also rejects nonce reuse with a new timestamp.
		keyBytes := x509.MarshalPKCS1PublicKey(key)
		nonce = sha256.Sum256(append(keyBytes, proof.PublishID+"-"+proof.Nonce...))
		return id, nonce, nil
	}
	return domain.UserID{}, nonce, denied
}

func serveLogin(w http.ResponseWriter, r *http.Request, repo domain.Repository, rt spi.Runtime) error {
	issuer, ok := rt.(spi.RepositoryPublishTokenIssuer)
	if !ok || repo.Type != domain.RepoTypeHosted || !repo.Online {
		return domain.NotFound("OHPM publication login unavailable")
	}
	raw := http.MaxBytesReader(w, r.Body, 4096)
	var proof loginProof
	decoder := json.NewDecoder(raw)
	if err := decoder.Decode(&proof); err != nil {
		return domain.InvalidInput("invalid OHPM login request")
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return domain.InvalidInput("invalid OHPM login request")
	}
	cfg, err := readConfig(repo.FormatConfig)
	if err != nil {
		return err
	}
	user, nonce, err := proof.verify(cfg, time.Now())
	if err != nil {
		return err
	}
	token, err := issuer.IssueRepositoryPublishToken(r.Context(), repo, user, nonce)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Token string `json:"token"`
	}{Token: token})
	return nil
}
