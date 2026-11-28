package signing

import (
	"context"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Service struct{ store spi.SecurityStore }

var _ spi.MetadataSigner = (*Service)(nil)

func NewService(store spi.SecurityStore) *Service { return &Service{store: store} }

func (s *Service) Generate(ctx context.Context, name, algorithm string, repo *domain.RepoID) (domain.SigningKey, error) {
	return s.generate(ctx, name, algorithm, repo, true)
}

func (s *Service) Stage(ctx context.Context, name, algorithm string, repo *domain.RepoID) (domain.SigningKey, error) {
	if repo == nil || repo.IsZero() {
		return domain.SigningKey{}, domain.InvalidInput("staged signing keys require a repository")
	}
	return s.generate(ctx, name, algorithm, repo, false)
}

func (s *Service) generate(ctx context.Context, name, algorithm string, repo *domain.RepoID, enabled bool) (domain.SigningKey, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return domain.SigningKey{}, domain.InvalidInput("invalid signing key name")
	}
	k := domain.SigningKey{ID: domain.NewSigningKeyID(), Name: name, Algorithm: algorithm, RepoID: repo, Enabled: enabled}
	var err error
	switch algorithm {
	case "rsa-2048", "rsa-4096":
		bits := 2048
		if algorithm == "rsa-4096" {
			bits = 4096
		}
		k.PublicKeyArmored, k.PrivateKeyPEM, k.Fingerprint, k.KeyID, err = generateOpenPGP(name, bits, time.Now())
	case "ecdsa-p256":
		k.PublicKeyArmored, k.PrivateKeyPEM, k.Fingerprint, err = GenerateECDSA()
		if err == nil {
			k.KeyID = k.Fingerprint[len(k.Fingerprint)-16:]
		}
	default:
		return k, domain.InvalidInput("unsupported signing key algorithm")
	}
	if err != nil {
		return k, domain.Internal("generate signing key", err)
	}
	return s.store.CreateSigningKey(ctx, k)
}

func (s *Service) Activate(ctx context.Context, id domain.SigningKeyID) (domain.SigningKey, error) {
	store, ok := s.store.(interface {
		ActivateRepositorySigningKey(context.Context, domain.SigningKeyID) (domain.SigningKey, error)
	})
	if !ok {
		return domain.SigningKey{}, domain.StorageError("signing key activation unavailable", nil)
	}
	return store.ActivateRepositorySigningKey(ctx, id)
}

func (s *Service) key(ctx context.Context, repo domain.Repository) (domain.SigningKey, bool, error) {
	key, err := s.store.GetActiveSigningKeyForRepo(ctx, repo.ID)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return key, false, nil
	}
	return key, err == nil && key.Enabled && (key.Algorithm == "rsa-2048" || key.Algorithm == "rsa-4096"), err
}

func (s *Service) sign(ctx context.Context, repo domain.Repository, raw []byte, sign func([]byte, []byte) ([]byte, error)) ([]byte, bool, error) {
	k, ok, err := s.key(ctx, repo)
	if !ok || err != nil {
		return nil, false, err
	}
	out, err := sign([]byte(k.PrivateKeyPEM), raw)
	if err != nil {
		return nil, false, domain.Internal("sign repository metadata", err)
	}
	return out, true, nil
}
func (s *Service) SignClearsign(ctx context.Context, repo domain.Repository, raw []byte) ([]byte, bool, error) {
	return s.sign(ctx, repo, raw, SignClearsign)
}
func (s *Service) SignDetachedASCII(ctx context.Context, repo domain.Repository, raw []byte) ([]byte, bool, error) {
	return s.sign(ctx, repo, raw, SignDetachedASCII)
}
func (s *Service) PublicKeyArmored(ctx context.Context, repo domain.Repository) ([]byte, bool, error) {
	key, ok, err := s.key(ctx, repo)
	return []byte(key.PublicKeyArmored), ok, err
}
