package gcs

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/testutil/gcstest"
)

const tokenResponse = `{"access_token":"gcs-test-token","token_type":"Bearer","expires_in":3600}`

func TestServiceAccountOAuthAndV4Download(t *testing.T) {
	var tokenRequests atomic.Int32
	backend := gcstest.New()
	backend.Token, backend.RequireToken = "gcs-test-token", true
	var public *rsa.PublicKey
	const prefix = "gcs/prefix"
	const data = "private blob"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	signedPath := "/public/" + testBucket + "/" + prefix + "/blobs/" + digest[:2] + "/" + digest[2:4] + "/" + digest
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenRequests.Add(1)
			if !checkJWT(t, r, public) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, tokenResponse)
		case signedPath:
			query := r.URL.Query()
			signature, err := hex.DecodeString(query.Get("X-Goog-Signature"))
			date := query.Get("X-Goog-Date")
			parsedDate, dateErr := time.Parse("20060102T150405Z", date)
			if err != nil || dateErr != nil || time.Since(parsedDate).Abs() > time.Minute {
				t.Error("invalid signature or signing date")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			scope := date[:8] + "/auto/storage/goog4_request"
			if query.Get("X-Goog-Credential") != gcstest.ClientEmail+"/"+scope ||
				query.Get("X-Goog-Algorithm") != "GOOG4-RSA-SHA256" || query.Get("X-Goog-Expires") != "60" ||
				query.Get("X-Goog-SignedHeaders") != "host" || r.Header.Get("Authorization") != "" || r.Method != http.MethodGet {
				t.Error("unexpected signed URL parameters")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			query.Del("X-Goog-Signature")
			canonical := strings.Join([]string{"GET", signedPath, query.Encode(), "host:" + r.Host, "", "host", "UNSIGNED-PAYLOAD"}, "\n")
			hash := sha256.Sum256([]byte(fmt.Sprintf("GOOG4-RSA-SHA256\n%s\n%s\n%x", date, scope, sha256.Sum256([]byte(canonical)))))
			if err := rsa.VerifyPKCS1v15(public, crypto.SHA256, hash[:], signature); err != nil {
				t.Error("invalid V4 RSA signature")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = io.WriteString(w, data)
		default:
			backend.ServeHTTP(w, r)
		}
	}))
	raw, key := gcstest.ServiceAccount(t, "http://"+server.Listener.Addr().String()+"/token")
	public = key
	server.Start()
	defer server.Close()
	publicURL := strings.Replace(server.URL, "127.0.0.1", "localhost", 1) + "/public"
	store, err := New(Config{Bucket: testBucket, Prefix: prefix, Endpoint: server.URL, PublicEndpoint: publicURL,
		AuthMode: "service_account_json", ServiceAccountJSON: raw})
	if err != nil {
		t.Fatal(err)
	}
	var users sync.WaitGroup
	for range 8 {
		users.Go(func() {
			if _, err := store.Exists(t.Context(), digest); err != nil {
				t.Error(err)
			}
		})
	}
	users.Wait()
	if _, err := store.Put(t.Context(), strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if got := tokenRequests.Load(); got != 1 {
		t.Fatalf("minted %d tokens for one store within their lifetime", got)
	}
	presigner := store.(spi.PresignableBlobStore)
	signed, err := presigner.PresignGet(t.Context(), digest, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(signed, publicURL+"/") {
		t.Fatalf("signature targets a different endpoint: %s", signed)
	}
	resp, err := localHTTPClient.Get(signed)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("signed download returned HTTP %d", resp.StatusCode)
	}
	assertBody(t, resp.Body, nil, data)
	for _, ttl := range []time.Duration{0, time.Nanosecond, 7*24*time.Hour + time.Second} {
		if _, err := presigner.PresignGet(t.Context(), digest, ttl); err == nil {
			t.Fatalf("accepted TTL %s", ttl)
		}
	}
}

func checkJWT(t *testing.T, r *http.Request, public *rsa.PublicKey) bool {
	t.Helper()
	if err := r.ParseForm(); err != nil || r.Method != http.MethodPost ||
		r.PostForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		t.Error("invalid OAuth token request")
		return false
	}
	parts := strings.Split(r.PostForm.Get("assertion"), ".")
	if len(parts) != 3 {
		t.Error("expected a JWT")
		return false
	}
	var header struct{ Alg, Typ, Kid string }
	var claims struct {
		Iss, Scope, Aud string
		Iat, Exp        int64
	}
	headerJSON, headerErr := base64.RawURLEncoding.DecodeString(parts[0])
	claimsJSON, claimsErr := base64.RawURLEncoding.DecodeString(parts[1])
	sig, sigErr := base64.RawURLEncoding.DecodeString(parts[2])
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	now := time.Now().Unix()
	if headerErr != nil || claimsErr != nil || sigErr != nil ||
		json.Unmarshal(headerJSON, &header) != nil || json.Unmarshal(claimsJSON, &claims) != nil ||
		rsa.VerifyPKCS1v15(public, crypto.SHA256, hash[:], sig) != nil ||
		header.Alg != "RS256" || header.Typ != "JWT" || header.Kid != "gcs-test-key" ||
		claims.Iss != gcstest.ClientEmail || claims.Aud != "http://"+r.Host+"/token" ||
		claims.Scope != "https://www.googleapis.com/auth/devstorage.read_write" ||
		claims.Iat < now-30 || claims.Iat > now+30 || claims.Exp != claims.Iat+3600 {
		t.Error("invalid OAuth JWT signature, header, or claims")
		return false
	}
	return true
}

func TestADCServiceAccountFile(t *testing.T) {
	backend := gcstest.New()
	backend.Token, backend.RequireToken = "gcs-test-token", true
	previous := storageHTTPClient
	t.Cleanup(func() { storageHTTPClient = previous })
	storageHTTPClient = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch {
		case r.URL.String() == defaultTokenURL:
			_, _ = io.WriteString(w, tokenResponse)
		case r.URL.Scheme == "https" && r.URL.Host == "www.googleapis.com":
			backend.ServeHTTP(w, r)
		default:
			t.Errorf("ADC sent a request to an unexpected authority: %s", r.URL.Host)
			w.WriteHeader(http.StatusBadRequest)
		}
		return w.Result(), nil
	})}
	// An omitted token_uri must use the official default, including for ADC files.
	raw, _ := gcstest.ServiceAccount(t, "")
	file := filepath.Join(t.TempDir(), "test-account.json")
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", file)
	cfg := Config{Bucket: testBucket, Endpoint: "https://www.googleapis.com", AuthMode: "adc"}
	store, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.(spi.PresignableBlobStore); ok {
		t.Fatal("ADC must not expose a presigning interface")
	}
	if err := store.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", file+"-missing")
	if _, err := New(cfg); err == nil || strings.Contains(err.Error(), file) {
		t.Fatalf("invalid ADC path did not fail closed: %v", err)
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestADCMetadata(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	source, err := adcTokenSource()
	if err != nil {
		t.Fatal(err)
	}
	previous := metadataClient
	t.Cleanup(func() { metadataClient = previous })
	flavor := "Google"
	metadataClient = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != metadataTokenURL || r.Method != http.MethodGet || r.Header.Get("Metadata-Flavor") != "Google" {
			t.Error("invalid credential metadata request")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tokenResponse)),
			Header: http.Header{"Metadata-Flavor": {flavor}}}, nil
	})}
	token, err := source(context.Background())
	if err != nil || token.value != "gcs-test-token" || !token.refresh.After(time.Now()) {
		t.Fatalf("metadata token fetch failed: %v", err)
	}
	flavor = ""
	if _, err := source(context.Background()); err == nil {
		t.Fatal("metadata response without Google flavor was accepted")
	}
}

func TestTokenCacheCanceledWaitAndRefresh(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	cache := newTokenCache(func(ctx context.Context) (accessToken, error) {
		close(started)
		select {
		case <-release:
			return accessToken{value: "fresh", refresh: time.Now().Add(time.Hour)}, nil
		case <-ctx.Done():
			return accessToken{}, ctx.Err()
		}
	})
	cache.token = accessToken{value: "stale", refresh: time.Now().Add(-time.Minute)}
	done := make(chan string, 1)
	go func() {
		token, _ := cache.get(t.Context())
		done <- token
	}()
	<-started
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if _, err := cache.get(ctx); err != context.DeadlineExceeded {
		t.Errorf("credential wait failed to honor deadline: %v", err)
	}
	close(release)
	if token := <-done; token != "fresh" {
		t.Fatalf("expired token was not refreshed: %q", token)
	}
}

func TestServiceAccountTokenURIAllowlist(t *testing.T) {
	for _, uri := range []string{"https://attacker.example/token", "https://10.0.0.1/token",
		"http://169.254.169.254/token", "https://oauth2.googleapis.com:444/token",
		"https://oauth2.googleapis.com/token/other", "https://oauth2.googleapis.com/token?extra=yes",
		"http://127.0.0.1:4443/token"} {
		raw, _ := gcstest.ServiceAccount(t, uri)
		_, err := New(Config{Bucket: testBucket, AuthMode: "service_account_json", ServiceAccountJSON: raw})
		if err == nil || !strings.Contains(err.Error(), "token_uri") {
			t.Errorf("unexpected validation result for %s: %v", uri, err)
		}
	}
	for _, uri := range []string{"", defaultTokenURL, "https://www.googleapis.com/oauth2/v4/token",
		"https://accounts.google.com/o/oauth2/token"} {
		raw, _ := gcstest.ServiceAccount(t, uri)
		temp := []byte(raw)
		account, err := parseServiceAccount(temp, false)
		if err != nil {
			t.Errorf("rejected official token URI %q: %v", uri, err)
			continue
		}
		want := uri
		if want == "" {
			want = defaultTokenURL
		}
		if account.tokenURL.String() != want || strings.Trim(string(temp), "\x00") != "" {
			t.Error("token URI or credential buffer is incorrect after parsing")
		}
	}
}

func TestOAuthStatusNeverClassifiedAsAnObjectResponse(t *testing.T) {
	var status atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			t.Errorf("object request issued after failed authentication: %s", r.Method)
		}
		w.WriteHeader(int(status.Load()))
		_, _ = io.WriteString(w, `{"error":{"code":404,"errors":[{"reason":"notFound"}]}}`)
	}))
	defer server.Close()
	raw, _ := gcstest.ServiceAccount(t, server.URL+"/token")
	store, err := New(Config{Bucket: testBucket, Endpoint: server.URL, AuthMode: "service_account_json", ServiceAccountJSON: raw})
	if err != nil {
		t.Fatal(err)
	}
	assertAuthFailure := func(code int, err error) {
		t.Helper()
		var authError tokenStatusError
		if !errors.As(err, &authError) || int(authError) != code || hasStatus(err, code) || confirmedNotFound(err) {
			t.Fatalf("OAuth HTTP %d was not returned as an authentication error: %v", code, err)
		}
	}
	ctx := t.Context()
	key := strings.Repeat("a", 64)
	status.Store(http.StatusPreconditionFailed)
	_, err = store.(spi.KeyedBlobStore).PutWithKey(ctx, strings.NewReader("blob"), func(spi.BlobDigest) (string, error) {
		return key, nil
	})
	assertAuthFailure(http.StatusPreconditionFailed, err)
	status.Store(http.StatusNotFound)
	if exists, err := store.Exists(ctx, key); exists {
		t.Fatal("stat returned true after failed authentication")
	} else {
		assertAuthFailure(http.StatusNotFound, err)
	}
	assertAuthFailure(http.StatusNotFound, store.Delete(ctx, key))
	body, err := store.Open(ctx, key)
	if body != nil {
		body.Close()
		t.Fatal("open returned a body after failed authentication")
	}
	assertAuthFailure(http.StatusNotFound, err)
}

func TestPresignUsesXMLHostForJSONEndpointAlias(t *testing.T) {
	raw, _ := gcstest.ServiceAccount(t, "")
	for _, tc := range []struct{ explicit, want string }{
		{"", "https://storage.googleapis.com"},
		{"https://www.googleapis.com", "https://www.googleapis.com"},
		{"https://downloads.example", "https://downloads.example"},
	} {
		store, err := New(Config{Bucket: testBucket, Endpoint: "https://www.googleapis.com/", PublicEndpoint: tc.explicit,
			AuthMode: "service_account_json", ServiceAccountJSON: raw})
		if err != nil {
			t.Fatal(err)
		}
		if store.(*signedStore).Store.endpoint.Host != "www.googleapis.com" {
			t.Fatal("the JSON API endpoint was changed by signing defaults")
		}
		signed, err := store.(spi.PresignableBlobStore).PresignGet(t.Context(), strings.Repeat("a", 64), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(signed)
		if err != nil || u.Scheme+"://"+u.Host != tc.want || !strings.HasPrefix(u.Path, "/"+testBucket+"/blobs/") {
			t.Fatalf("unexpected signing address for public endpoint %q: %v", tc.explicit, err)
		}
	}
}

func TestServiceAccountDecodesEscapedPEM(t *testing.T) {
	raw, public := gcstest.ServiceAccount(t, "")
	raw = strings.Replace(raw, "-----BEGIN PRIVATE KEY", `\u002d----BEGIN PRIVATE KEY`, 1)
	credential := []byte(raw)
	account, err := parseServiceAccount(credential, false)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(credential, make([]byte, len(credential))) {
		t.Fatal("temporary credential JSON was not cleared")
	}
	const message = "verify key after parsing and clearing PEM and DER"
	signature, err := account.sign(message)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(message))
	if err := rsa.VerifyPKCS1v15(public, crypto.SHA256, hash[:], signature); err != nil {
		t.Fatal(err)
	}
}
