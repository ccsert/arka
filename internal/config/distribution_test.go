package config

import "testing"

func TestDistributionHostRoutes(t *testing.T) {
	t.Setenv("ARKA_OCI_HOST_ROUTES", `[
		{"host":"Registry.Example:5443","readRepository":"pull","writeRepository":"push"},
		{"host":"[2001:db8::1]","readRepository":"single"}
	]`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if route := cfg.DistributionHosts["registry.example"]; route.ReadRepository != "pull" || route.WriteRepository != "push" {
		t.Fatalf("unexpected registry route: %+v", route)
	}
	if route := cfg.DistributionHosts["2001:db8::1"]; route.ReadRepository != "single" || route.WriteRepository != "single" {
		t.Fatalf("unexpected single-repository route: %+v", route)
	}

	for _, bad := range []string{
		`null`, `{}`, `[] false`, `[null]`,
		`[{"host":"host","readRepository":"repo","writeRepo":"typo"}]`,
		`[{"host":"Host","readRepository":"a"},{"host":"host:443","readRepository":"b"}]`,
		`[{"host":"host","readRepository":"../repo"}]`,
		`[{"host":"host","writeRepository":"repo"}]`,
	} {
		if _, err := loadDistributionHostRoutes(bad); err == nil {
			t.Errorf("accepted invalid routes %s", bad)
		}
	}
}

func TestDistributionAuthority(t *testing.T) {
	for _, tc := range []struct{ input, key, authority string }{
		{"Registry.Example.:5443", "registry.example", "registry.example.:5443"},
		{"127.0.0.1", "127.0.0.1", "127.0.0.1"},
		{"[2001:0DB8::1]:443", "2001:db8::1", "[2001:db8::1]:443"},
		{"localhost:8080", "localhost", "localhost:8080"},
	} {
		key, authority, ok := DistributionAuthority(tc.input)
		if !ok || key != tc.key || authority != tc.authority {
			t.Errorf("%q: key=%q authority=%q valid=%v", tc.input, key, authority, ok)
		}
	}
	for _, bad := range []string{"", "a:65536", "a:0", "a:", "a,b", "a/b", "user@a", "a#b", "a?b", "a%2fb", "a..b", "a..", "-a", "a\r\nb", "https://host", "2001:db8::1", "[fe80::1%25eth0]"} {
		if _, _, ok := DistributionAuthority(bad); ok {
			t.Errorf("accepted invalid authority %q", bad)
		}
	}
}
