package config

import (
	"strings"
	"testing"
)

func TestMetricsRequireAuthRejectsBlankToken(t *testing.T) {
	t.Setenv("ARKA_STORAGE_DRIVER", "fs")
	for _, tc := range []struct{ name, requireAuth, token, wantError string }{
		{"optional", "false", "", ""},
		{"required and missing", "true", "", "ARKA_METRICS_AUTH_TOKEN must be non-empty"},
		{"required and whitespace", "true", " \t\n", "ARKA_METRICS_AUTH_TOKEN must be non-empty"},
		{"required and present", "true", " scrape-token ", ""},
		{"invalid requirement", "invalid", "", "invalid ARKA_METRICS_REQUIRE_AUTH"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ARKA_METRICS_REQUIRE_AUTH", tc.requireAuth)
			t.Setenv("ARKA_METRICS_AUTH_TOKEN", tc.token)
			cfg, err := Load()
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("Load() returned %v, want error containing %q", err, tc.wantError)
				}
				return
			}
			if err != nil || cfg.MetricsAuthToken != strings.TrimSpace(tc.token) {
				t.Fatalf("Load() did not preserve the expected metrics authentication settings: %v", err)
			}
		})
	}
}

func TestWebhookPrivateNetworksRequireExplicitOptIn(t *testing.T) {
	t.Setenv("ARKA_STORAGE_DRIVER", "fs")
	const key = "ARKA_WEBHOOK_ALLOW_PRIVATE_NETWORKS"
	for _, setting := range []string{"", "false", "true"} {
		t.Setenv(key, setting)
		cfg, err := Load()
		if err != nil || cfg.WebhookAllowPrivateNetworks != (setting == "true") {
			t.Fatalf("Load() with %q: allow private networks = %v, error = %v", setting, cfg.WebhookAllowPrivateNetworks, err)
		}
	}
	t.Setenv(key, "yes")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), key) {
		t.Fatalf("expected invalid setting error, got %v", err)
	}
}
