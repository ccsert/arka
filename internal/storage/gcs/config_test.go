package gcs

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestInvalidStorageConfigurations(t *testing.T) {
	for _, name := range []string{"a", "aA-", "123.456.789.12", "goog-abc", "contains-google", "has-g00gle", "under..dot",
		"end-", ".test", strings.Repeat("x", 64), "test." + strings.Repeat("x", 64)} {
		if _, err := New(Config{Bucket: name, Endpoint: "http://localhost:4443", AuthMode: "anonymous"}); err == nil {
			t.Errorf("accepted bucket %q", name)
		}
	}
	for _, prefix := range []string{"../abc", "abc/../def", "a..b", "/leading", "a//b", "a\\b", "/", strings.Repeat("x", 901)} {
		if _, err := New(Config{Bucket: testBucket, Prefix: prefix, Endpoint: "http://localhost:4443", AuthMode: "anonymous"}); err == nil {
			t.Errorf("accepted prefix %q", prefix)
		}
	}
	for _, tc := range []struct{ mode, endpoint string }{
		{"anonymous", ""}, {"anonymous", "https://localhost"}, {"anonymous", "http://localhost.evil.example"},
		{"anonymous", "http://192.168.1.1:4443"}, {"anonymous", "http://metadata.google.internal"},
		{"anonymous", "http://127.0.0.1:4443?"}, {"anonymous", "http://user@localhost"}, {"anonymous", "http://localhost/#"},
		{"anonymous", "http://127.0.0.1:4443/%2E%2E"}, {"adc", "http://storage.googleapis.com"},
		{"service_account_json", "http://example.com"}, {"unexpected", ""},
	} {
		if _, err := New(Config{Bucket: testBucket, Endpoint: tc.endpoint, AuthMode: tc.mode}); err == nil {
			t.Errorf("accepted %q endpoint %q", tc.mode, tc.endpoint)
		}
	}
	for _, endpoint := range []string{"http://localhost:4443", "http://127.0.0.1:4443", "http://[::1]:4443"} {
		if _, err := New(Config{Bucket: testBucket, Endpoint: endpoint, AuthMode: "anonymous"}); err != nil {
			t.Errorf("rejected loopback endpoint %q: %v", endpoint, err)
		}
	}
}

func TestBackendIdentity(t *testing.T) {
	identity := func(cfg Config) string {
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return BackendIdentity(raw)
	}
	base := Config{Bucket: testBucket, Prefix: "my/objects/", AuthMode: "adc"}
	same := Config{Bucket: testBucket, Prefix: "my/objects", Endpoint: "HTTPS://STORAGE.GOOGLEAPIS.COM:443/", AuthMode: "service_account_json", ServiceAccountJSON: "rotated secret"}
	want := identity(base)
	if want == "" || want != identity(same) {
		t.Fatal("equivalent locations do not share an identity")
	}
	for _, other := range []Config{{Bucket: "other-bucket", Prefix: base.Prefix}, {Bucket: base.Bucket, Prefix: "other"}, {Bucket: base.Bucket, Prefix: base.Prefix, Endpoint: "https://other.example"}} {
		if got := identity(other); got == "" || got == want {
			t.Fatalf("distinct location produced identity %q", got)
		}
	}
	if got := identity(Config{Bucket: "bad/bucket"}); got != "" {
		t.Fatal("invalid location has an identity")
	}
}
