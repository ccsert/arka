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
	googleAlias := same
	googleAlias.Endpoint = "https://www.googleapis.com"
	googleAlias.PublicEndpoint = "https://downloads.example"
	if want == "" || want != identity(same) || want != identity(googleAlias) {
		t.Fatal("equivalent locations do not share an identity")
	}
	for _, other := range []Config{{Bucket: "other-bucket", Prefix: base.Prefix}, {Bucket: base.Bucket, Prefix: "other"}, {Bucket: base.Bucket, Prefix: base.Prefix, Endpoint: "http://127.0.0.1:4000"}} {
		if got := identity(other); got == "" || got == want {
			t.Fatalf("distinct location produced identity %q", got)
		}
	}
	loopback := Config{Bucket: testBucket, Endpoint: "http://127.0.0.1:4000/base/"}
	id := identity(loopback)
	for _, host := range []string{"http://localhost:4000/base", "http://127.0.0.1:04000/base", "http://[::ffff:127.0.0.1]:4000/base"} {
		alias := loopback
		alias.Endpoint = host
		if id == "" || id != identity(alias) {
			t.Errorf("loopback alias %q does not share the identity", host)
		}
	}
	for _, gateway := range []string{"https://other.example", "https://storage.googleapis.com:8443",
		"https://www.googleapis.com/gateway"} {
		if got := identity(Config{Bucket: testBucket, Endpoint: gateway}); got != "" {
			t.Errorf("gateway %q should have unknown physical identity", gateway)
		}
	}
	if got := identity(Config{Bucket: "bad/bucket"}); got != "" {
		t.Fatal("invalid location has an identity")
	}
}

func TestADCEndpointAllowlist(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	for _, endpoint := range []string{"", "https://storage.googleapis.com", "https://www.googleapis.com", "https://STORAGE.GOOGLEAPIS.COM:443/"} {
		if _, err := New(Config{Bucket: testBucket, AuthMode: "adc", Endpoint: endpoint}); err != nil {
			t.Errorf("rejected official ADC endpoint %q: %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{"https://attacker.example", "https://storage.googleapis.com.attacker.example",
		"https://storage.googleapis.com:8443", "https://www.googleapis.com/proxy", "http://127.0.0.1:4443"} {
		if _, err := New(Config{Bucket: testBucket, AuthMode: "adc", Endpoint: endpoint}); err == nil {
			t.Errorf("accepted untrusted ADC endpoint %q", endpoint)
		}
	}
}

func TestEndpointHostValidation(t *testing.T) {
	// Punycode is a valid wire and signature authority, while Unicode is not.
	if _, err := storageEndpoint("https://xn--bcher-kva.example"); err != nil {
		t.Fatalf("rejected Punycode: %v", err)
	}
	if _, err := storageEndpoint("https://bücher.example"); err == nil {
		t.Error("accepted a Unicode storage hostname")
	}
	for _, cfg := range []Config{
		{Bucket: testBucket, Endpoint: "http://127.0.0.1:4443", PublicEndpoint: "https://bücher.example", AuthMode: "anonymous"},
	} {
		if _, err := New(cfg); err == nil {
			t.Error("accepted a Unicode hostname")
		}
	}
}
