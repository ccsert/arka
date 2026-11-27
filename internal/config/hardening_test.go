package config

import (
	"net/netip"
	"testing"
)

func TestHTTPHardeningConfig(t *testing.T) {
	for _, key := range []string{"ARKA_TRUSTED_PROXIES", "ARKA_LOGIN_RATE_LIMIT_PER_MINUTE", "ARKA_HSTS_ENABLED"} {
		t.Setenv(key, "")
	}
	base, err := Load()
	if err != nil || len(base.Hardening.TrustedProxies) != 0 || base.Hardening.HSTSEnabled || base.Hardening.LoginRatePerMinute != 20 {
		t.Fatal("unexpected defaults", err)
	}
	t.Setenv("ARKA_TRUSTED_PROXIES", "192.0.2.2, 10.0.0.0/8, ::1, 2001:db8::/64")
	t.Setenv("ARKA_LOGIN_RATE_LIMIT_PER_MINUTE", "7")
	t.Setenv("ARKA_HSTS_ENABLED", "true")
	cfg, err := Load()
	if err != nil || !cfg.Hardening.HSTSEnabled || cfg.Hardening.LoginRatePerMinute != 7 || len(cfg.Hardening.TrustedProxies) != 4 {
		t.Fatal("missing configured hardening", err)
	}
	for i, s := range []string{"192.0.2.2/32", "10.0.0.0/8", "::1/128", "2001:db8::/64"} {
		if cfg.Hardening.TrustedProxies[i] != netip.MustParsePrefix(s) {
			t.Errorf("unexpected prefix for %s", s)
		}
	}
	for _, tc := range []struct{ k, v string }{
		{"ARKA_TRUSTED_PROXIES", "10.0.0.1,"}, {"ARKA_TRUSTED_PROXIES", "192.0.2.1/33"}, {"ARKA_TRUSTED_PROXIES", "foo.test"}, {"ARKA_TRUSTED_PROXIES", "::1/999"},
		{"ARKA_LOGIN_RATE_LIMIT_PER_MINUTE", "0"}, {"ARKA_LOGIN_RATE_LIMIT_PER_MINUTE", "many"}, {"ARKA_HSTS_ENABLED", "perhaps"},
	} {
		t.Run(tc.k+tc.v, func(t *testing.T) {
			t.Setenv(tc.k, tc.v)
			if _, err := Load(); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}
