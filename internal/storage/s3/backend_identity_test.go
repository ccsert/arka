package s3

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestBackendIdentityCanonicalAWS(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, alias, bucket string
	}{
		{"regional", "https://s3.us-west-2.amazonaws.com", "https://s3-us-west-2.amazonaws.com:443/", "assets"},
		{"dualstack", "https://s3.us-west-2.amazonaws.com/data/", "https://s3.dualstack.us-west-2.amazonaws.com/data", "assets.old"},
		{"global", "https://s3.amazonaws.com", "https://s3.us-east-1.amazonaws.com", "assets"},
		{"china", "https://s3.cn-north-1.amazonaws.com.cn", "https://s3.dualstack.cn-north-1.amazonaws.com.cn", "assets.old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := Config{Endpoint: tc.endpoint, Bucket: tc.bucket, PathStyle: true}
			virtual := Config{Endpoint: tc.alias, Bucket: tc.bucket}
			identity := BackendIdentity(identityConfig(t, path))
			if identity == "" || BackendIdentity(identityConfig(t, virtual)) != identity {
				t.Fatal("equivalent AWS routes must have the same fingerprint")
			}
			virtual.Endpoint += "/extra"
			if BackendIdentity(identityConfig(t, virtual)) == identity {
				t.Fatal("distinct object prefixes must remain distinct")
			}
		})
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
