package s3

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

func TestCachedSessionRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls int
		var fail bool
		source := newSigningCredentials(aws.NewCredentialsCache(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			calls++
			if fail {
				return aws.Credentials{}, errors.New("unavailable")
			}
			return aws.Credentials{AccessKeyID: strconv.Itoa(calls), SecretAccessKey: "secret", SessionToken: "token", CanExpire: true, Expires: time.Now().Add(2 * time.Minute)}, nil
		})))
		s := &Store{credentials: source, baseURL: &url.URL{Scheme: "https", Host: "bucket.test"}, cfg: Config{Region: "us-east-1", Bucket: "test"}}
		digest := strings.Repeat("a", 64)
		check := func(key string, ttl int) {
			t.Helper()
			link, err := s.PresignGet(t.Context(), digest, 10*time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(link)
			if err != nil || !strings.HasPrefix(u.Query().Get("X-Amz-Credential"), key+"/") || u.Query().Get("X-Amz-Expires") != strconv.Itoa(ttl) || u.Query().Get("X-Amz-Security-Token") != "token" {
				t.Fatal("incorrect session or expiry")
			}
		}
		check("1", 90)
		time.Sleep(40 * time.Second)
		check("1", 50)
		time.Sleep(2 * time.Minute)
		check("2", 90)
		time.Sleep(100 * time.Second)
		fail = true
		if link, err := s.PresignGet(t.Context(), digest, time.Minute); err == nil || link != "" || calls != 3 {
			t.Fatal("expected a failed refresh before signing")
		}
	})
}

func TestCredentialRefreshWaitHonorsDeadline(t *testing.T) {
	refreshing := make(chan struct{})
	release, finish := context.WithCancel(t.Context())
	defer finish()
	source := newSigningCredentials(aws.NewCredentialsCache(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		close(refreshing)
		<-release.Done()
		return aws.Credentials{AccessKeyID: "key", SecretAccessKey: "secret"}, nil
	})))
	refreshed := make(chan error, 1)
	go func() {
		_, err := source.snapshot(t.Context())
		refreshed <- err
	}()
	select {
	case <-refreshing:
	case <-time.After(3 * time.Second):
		t.Fatal("credential refresh did not start")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	waited := make(chan error, 1)
	go func() {
		_, err := source.snapshot(ctx)
		waited <- err
	}()
	select {
	case err := <-waited:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("credential wait returned %v, want deadline exceeded", err)
		}
	case <-time.After(time.Second):
		t.Error("credential wait remained blocked on the active refresh past the deadline")
	}

	finish()
	if err := <-refreshed; err != nil {
		t.Fatalf("in-flight refresh failed: %v", err)
	}
	if _, err := source.snapshot(t.Context()); err != nil {
		t.Fatalf("credential snapshot after refresh failed: %v", err)
	}
}

func mockWebIdentitySTS(t *testing.T) *atomic.Int32 {
	t.Helper()
	for _, k := range []string{"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("test-web-identity"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", tokenFile)
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::123456789012:role/test")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	var requests atomic.Int32
	sts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("Action") != "AssumeRoleWithWebIdentity" || r.FormValue("WebIdentityToken") != "test-web-identity" {
			t.Error("unexpected STS exchange")
		}
		n := requests.Add(1)
		lifetime := time.Hour
		if n == 1 {
			lifetime = 5 * time.Second
		}
		fmt.Fprintf(w, `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>test-%d</AccessKeyId><SecretAccessKey>test-secret</SecretAccessKey><SessionToken>test+/token=</SessionToken><Expiration>%s</Expiration></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`, n, time.Now().UTC().Add(lifetime).Format(time.RFC3339))
	}))
	t.Cleanup(sts.Close)
	t.Setenv("AWS_ENDPOINT_URL_STS", sts.URL)
	return &requests
}

func checkSessionSignature(t *testing.T, r *http.Request) {
	t.Helper()
	// Re-sign the exact selected headers with the independent AWS SDK implementation.
	reference, _ := http.NewRequest(r.Method, "http://"+r.Host+r.URL.RequestURI(), nil)
	date, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		t.Error("missing signature date")
	}
	hash := r.Header.Get("X-Amz-Content-Sha256")
	reference.Header.Set("X-Amz-Content-Sha256", hash)
	creds := aws.Credentials{AccessKeyID: "test-2", SecretAccessKey: "test-secret", SessionToken: "test+/token="}
	err = v4.NewSigner().SignHTTP(r.Context(), creds, reference, hash, "s3", "us-east-1", date)
	if err != nil || reference.Header.Get("Authorization") != r.Header.Get("Authorization") || r.Header.Get("X-Amz-Security-Token") != creds.SessionToken {
		t.Error("invalid session signature")
	}
}

func TestDefaultChainWebIdentityAndSessionSignatures(t *testing.T) {
	requests := mockWebIdentitySTS(t)
	probe := new(multipartProbe)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkSessionSignature(t, r)
		if r.Method == http.MethodDelete && !r.URL.Query().Has("uploadId") {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		probe.ServeHTTP(w, r)
	}))
	defer srv.Close()
	cfg := Config{AuthMode: "aws_default", Endpoint: srv.URL, Region: "us-east-1", Bucket: "test", PathStyle: true, MultipartThreshold: 8, PartSize: 4}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := s.Put(t.Context(), strings.NewReader("short"))
	if err != nil {
		t.Fatal(err)
	}
	if body, err := s.Open(t.Context(), digest.SHA256); err != nil {
		t.Fatal(err)
	} else {
		body.Close()
	}
	if err := s.Delete(t.Context(), digest.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(t.Context(), strings.NewReader("multipart test")); err != nil {
		t.Fatal(err)
	}
	probe.fail.Store(-1)
	if _, err := s.Put(t.Context(), strings.NewReader("multipart failure")); err == nil || probe.aborts.Load() != 1 {
		t.Fatal("expected signed abort")
	}
	link, err := s.PresignGet(t.Context(), digest.SHA256, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(link)
	q := u.Query()
	date, _ := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	request, _ := http.NewRequest(http.MethodGet, s.objectURL(blobKey(digest.SHA256)).String()+"?X-Amz-Expires=60", nil)
	creds := aws.Credentials{AccessKeyID: "test-2", SecretAccessKey: "test-secret", SessionToken: "test+/token="}
	signed, _, err := v4.NewSigner().PresignHTTP(t.Context(), creds, request, unsignedPayload, "s3", "us-east-1", date)
	ref, _ := url.Parse(signed)
	if err != nil || q.Get("X-Amz-Security-Token") != creds.SessionToken || q.Get("X-Amz-Signature") != ref.Query().Get("X-Amz-Signature") || requests.Load() != 2 {
		t.Fatal("incorrect presigned session URL or redundant STS exchanges")
	}
}

func TestAuthModeValidation(t *testing.T) {
	for _, cfg := range []Config{{AuthMode: "unknown"}, {AuthMode: "static", AccessKey: "test"}, {AuthMode: "aws_default", SecretKey: "test"}} {
		cfg.Endpoint, cfg.Bucket = "https://s3.test", "test"
		if _, err := New(cfg); err == nil {
			t.Errorf("accepted invalid %q configuration", cfg.AuthMode)
		}
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_SESSION_TOKEN", "ephemeral")
	s, err := New(Config{Endpoint: "https://s3.test", Bucket: "test", AuthMode: "aws_default"})
	if err != nil {
		t.Fatal(err)
	}
	if link, err := s.PresignGet(t.Context(), "aaaa", time.Hour); err == nil || link != "" {
		t.Fatal("unbounded session credential lifetime")
	}
}
