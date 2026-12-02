package httpapi

import (
	"context"
	"encoding/json"
	"github.com/ccsert/arka/internal/domain"
	"github.com/danielgtaylor/huma/v2"
	"strings"
	"testing"
)

func TestCredentialResponsesAndValidationErrorsAreRedacted(t *testing.T) {
	const secret = "sensitive-fixture-only"
	for _, dto := range []any{
		mapRepository("", domain.Repository{Upstream: &domain.UpstreamConfig{URL: "https://user:" + secret + "@example.org", ProxyURL: "http://example.org?token=" + secret, Password: secret, BearerToken: secret, ProxyPassword: secret}}, 0, 0),
		mapLDAPProvider(domain.LDAPProvider{BindPassword: secret}), mapOIDCProvider(domain.OIDCProvider{ClientSecret: secret}),
		mapWebhook(domain.Webhook{Secret: secret, Headers: map[string]string{"Authorization": secret}}), mapMigrationSource(domain.MigrationSource{Password: secret, BearerToken: secret}),
		mapSigningKey(domain.SigningKey{PrivateKeyPEM: secret}),
		huma.NewError(422, "validation failed", &huma.ErrorDetail{Message: "expected string", Location: "body.upstream.password", Value: secret}),
		huma.NewError(422, "validation failed", &huma.ErrorDetail{Message: "invalid object", Location: "body", Value: struct{ Secret string }{secret}}),
		toAPIError(context.Background(), domain.StorageError("load configuration", domain.InvalidInput(secret))),
	} {
		raw, err := json.Marshal(dto)
		if err != nil || strings.Contains(string(raw), secret) {
			t.Fatalf("%T leaked credential or failed serialization", dto)
		}
	}
}
