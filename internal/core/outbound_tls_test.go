package core

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestCustomOutboundRoots(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	defer origin.Close()
	file := filepath.Join(t.TempDir(), "trust.pem")
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw}))
	t.Setenv(caBundleEnv, file)
	if _, err := LoadOutboundTLS(); err == nil {
		t.Fatal("missing file accepted")
	}
	for _, invalid := range []string{"", "garbage", cert + "junk", "-----BEGIN CERTIFICATE-----\nbroken\n" + cert, strings.ReplaceAll(cert, "CERTIFICATE", "PRIVATE KEY")} {
		if err := os.WriteFile(file, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOutboundTLS(); err == nil {
			t.Fatal("invalid PEM accepted")
		}
	}
	if err := os.WriteFile(file, []byte(cert+"\n"+cert), 0600); err != nil {
		t.Fatal(err)
	}
	roots, err := LoadOutboundTLS()
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
	res, err := client.Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if err := origin.Certificate().VerifyHostname("untrusted-host.test"); err == nil {
		t.Fatal("unexpected hostname match")
	}
}

func TestRedirectHostPatterns(t *testing.T) {
	for _, bad := range []string{"a*.example.com", "*.com", "*.127.0.0.1", "https://cdn.com", "cdn.com:443", "cdn.com/path", ".", "..", "-bad.com"} {
		if validateHostPatterns([]string{bad}, true) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if validateHostPatterns(make([]string, 65), true) == nil {
		t.Fatal("accepted more than 64")
	}
	rules := []string{"*.ExAmple.com.", "other.com"}
	for host, want := range map[string]bool{"a.example.com": true, "deep.a.example.com": true, "example.com": false, "a.evilExample.com": false, "example.com.bad": false, "OTHER.com.": true} {
		if matchesHost(rules, host, true) != want {
			t.Error(host)
		}
	}
	req := httptest.NewRequest("GET", "https://other.example/path", nil)
	for _, tc := range []struct {
		method, target string
		allowed        bool
	}{{"GET", "https://cdn.test", true}, {"HEAD", "https://cdn.test", true}, {"POST", "https://cdn.test", false}, {"GET", "http://cdn.test", false}} {
		original := req.Clone(context.Background())
		original.Method = tc.method
		dst := req.Clone(context.Background())
		dst.URL, _ = url.Parse(tc.target)
		if got := redirectPolicy([]string{"*"}, dst, []*http.Request{original}) == nil; got != tc.allowed {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestRedirectEgressUsesPinnedPublicTargetAndStripsSecrets(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range []string{"Authorization", "Cookie", "X-Api-Key", "Referer"} {
			if r.Header.Get(h) != "" {
				t.Errorf("%s leaked", h)
			}
		}
		io.WriteString(w, "public content")
	}))
	defer target.Close()
	redirect := "https://8.8.8.8/item"
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("origin credential missing")
		}
		http.Redirect(w, r, redirect, 302)
	}))
	defer origin.Close()
	tr := target.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.ServerName = "example.com"
	dial := net.Dialer{}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "8.8.8.8:443" {
			addr = target.Listener.Addr().String()
		}
		return dial.DialContext(ctx, network, addr)
	}
	k := NewKernel(KernelOptions{UpstreamHTTPClient: &http.Client{Transport: tr}})
	defer k.Shutdown(context.Background())
	repo := domain.Repository{Upstream: &domain.UpstreamConfig{URL: origin.URL, BearerToken: "origin-only"}}
	fetch := func() (*spi.UpstreamResponse, error) {
		return k.FetchUpstreamWithOptions(context.Background(), repo, "a", spi.UpstreamFetchOptions{Headers: http.Header{"Cookie": {"secret=value"}, "X-Api-Key": {"secret"}}})
	}
	if _, err := fetch(); err == nil {
		t.Fatal("unlisted redirect accepted")
	}
	k.ConfigureEgress(func(*domain.UpstreamConfig) ProxyPolicy { return ProxyPolicy{AllowedRedirectHosts: []string{"*"}} }, nil)
	resp, err := fetch()
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(body) != "public content" {
		t.Fatal(string(body), err)
	}
	redirect = target.URL
	if _, err := fetch(); err == nil {
		t.Fatal("private target reached")
	}
}

// A fresh process exercises startup validation and the same transport used by the server.
func TestKernelCustomTrust(t *testing.T) {
	if endpoint := os.Getenv("ARKA_TEST_M2_TRUST_ORIGIN"); endpoint != "" {
		k := NewKernel(KernelOptions{})
		defer k.Shutdown(context.Background())
		repo := domain.Repository{Upstream: &domain.UpstreamConfig{URL: endpoint}}
		up, err := k.FetchUpstream(context.Background(), repo, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		up.Body.Close()
		repo.Upstream.URL = strings.Replace(endpoint, "127.0.0.1", "localhost", 1)
		if _, err := k.FetchUpstream(context.Background(), repo, "fixture"); err == nil {
			t.Fatal("wrong TLS hostname was accepted")
		}
		return
	}
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	defer origin.Close()
	dir := t.TempDir()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw})
	bundle := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(bundle, cert, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(file string) ([]byte, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestKernelCustomTrust$")
		cmd.Env = append(os.Environ(), caBundleEnv+"="+file, "ARKA_TEST_M2_TRUST_ORIGIN="+origin.URL)
		return cmd.CombinedOutput()
	}
	if out, err := run(bundle); err != nil {
		t.Fatalf("trusted handshake: %v: %s", err, out)
	}
	if out, err := run(filepath.Join(dir, "missing.pem")); err == nil || !strings.Contains(string(out), caBundleEnv) {
		t.Fatalf("startup accepted missing CA or unclear error: %v: %s", err, out)
	}
}
