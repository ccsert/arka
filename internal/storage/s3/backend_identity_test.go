package s3

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestBackendIdentityCanonicalAWS(t *testing.T) {
	for _, tc := range []struct {
		name     string
		path     Config
		virtual  Config
		wantSame bool
	}{
		{"regional", Config{Endpoint: "https://s3.us-west-2.amazonaws.com", Bucket: "assets", PathStyle: true},
			Config{Endpoint: "https://s3-us-west-2.amazonaws.com:443/", Bucket: "assets"}, true},
		{"dotted dualstack", Config{Endpoint: "https://s3.us-west-2.amazonaws.com", Bucket: "assets.old", PathStyle: true},
			Config{Endpoint: "https://s3.dualstack.us-west-2.amazonaws.com", Bucket: "assets.old"}, true},
		{"same actual bucket and prefix", Config{Endpoint: "https://s3.us-west-2.amazonaws.com/assets", Bucket: "archive", PathStyle: true},
			Config{Endpoint: "https://s3.us-west-2.amazonaws.com/archive", Bucket: "assets"}, true},
		{"different actual buckets", Config{Endpoint: "https://s3.us-west-2.amazonaws.com/data", Bucket: "assets", PathStyle: true},
			Config{Endpoint: "https://s3.us-west-2.amazonaws.com/data", Bucket: "assets"}, false},
		{"global and west region", Config{Endpoint: "https://s3.us-west-2.amazonaws.com", Bucket: "assets", PathStyle: true},
			Config{Endpoint: "https://s3.amazonaws.com", Bucket: "assets"}, true},
		{"different prefixes", Config{Endpoint: "https://s3.us-west-2.amazonaws.com/assets", Bucket: "archive", PathStyle: true},
			Config{Endpoint: "https://s3.us-west-2.amazonaws.com/other", Bucket: "assets"}, false},
		{"China", Config{Endpoint: "https://s3.cn-north-1.amazonaws.com.cn", Bucket: "assets.old", PathStyle: true},
			Config{Endpoint: "https://s3.dualstack.cn-north-1.amazonaws.com.cn", Bucket: "assets.old"}, true},
		{"distinct partitions", Config{Endpoint: "https://s3.us-gov-west-1.amazonaws.com", Bucket: "assets", PathStyle: true},
			Config{Endpoint: "https://s3.amazonaws.com", Bucket: "assets"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := identityConfig(t, tc.path), identityConfig(t, tc.virtual)
			first, second := BackendIdentity(a), BackendIdentity(b)
			if first == "" || second == "" || (first == second) != tc.wantSame {
				t.Fatalf("AWS routing equivalence: got %t, want %t", first == second, tc.wantSame)
			}
			if len(BackendAliases(a)) != 0 || len(BackendAliases(b)) != 0 {
				t.Fatal("AWS routes must not use aliases derived from configured bucket and prefix")
			}
		})
	}
}

func TestBackendIdentityUnknownAWSRouteDefers(t *testing.T) {
	for _, cfg := range []Config{
		{Endpoint: "https://s3.us-west-2.amazonaws.com:9443", Bucket: "assets", PathStyle: true},
		{Endpoint: "https://example-123456789012.s3-accesspoint.us-west-2.amazonaws.com", Bucket: "assets", PathStyle: true},
		{Endpoint: "https://s3.us-west-2.amazonaws.com", Bucket: "ap-alias-123456789012-s3alias"},
		{Endpoint: "https://s3.us-west-2.amazonaws.com", Bucket: "ap-alias-123456789012-s3alias", PathStyle: true},
		{Endpoint: "https://s3.us-west-2.amazonaws.com", Bucket: "olap-alias-123456789012--ol-s3"},
	} {
		raw := identityConfig(t, cfg)
		if BackendIdentity(raw) != "" || len(BackendAliases(raw)) != 0 {
			t.Fatalf("unknown or aliased AWS route %+v must remain unidentified", cfg)
		}
	}
}

func TestBackendAliasesCustomEndpoint(t *testing.T) {
	path := Config{Endpoint: "http://example.test:9000/data/", Bucket: "assets.old", PathStyle: true}
	virtual := Config{Endpoint: "http://EXAMPLE.test:9000/data", Bucket: "assets.old"}
	aliases := BackendAliases(identityConfig(t, path))
	if !slices.Contains(BackendAliases(identityConfig(t, virtual)), aliases[len(aliases)-1]) {
		t.Fatal("both addressing styles must protect the configured custom namespace")
	}
	for _, endpoint := range []string{"http://unrelated.example.test:9000/data", "http://example.test:9001/data", "https://example.test:9000/data"} {
		virtual.Endpoint = endpoint
		for _, alias := range BackendAliases(identityConfig(t, virtual)) {
			if slices.Contains(aliases, alias) {
				t.Fatalf("unrelated or ambiguously routed endpoint %q was treated as equivalent", endpoint)
			}
		}
	}
}

func identityConfig(t *testing.T, cfg Config) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
