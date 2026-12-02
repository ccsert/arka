package auth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type oidcTestTransport func(*http.Request) (*http.Response, error)

func (f oidcTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOIDCDiscoveryRejectsNonPublicJWKS(t *testing.T) {
	const issuer = "https://idp.example"
	for _, endpoint := range []string{
		"http://127.0.0.1/keys", "https://127.0.0.2/keys", "https://localhost./keys", "https://[::1]/keys",
		"https://10.0.0.1/keys", "https://169.254.169.254/keys", "https://[fd00::1]/keys", "http://keys.example/keys",
	} {
		t.Run(endpoint, func(t *testing.T) {
			svc := NewOIDCService(nil, nil, nil, nil)
			raw, err := json.Marshal(oidcDiscoveryDoc{
				Issuer: issuer, JWKSURI: endpoint, AuthorizationEndpoint: issuer + "/auth", TokenEndpoint: issuer + "/token",
			})
			if err != nil {
				t.Fatal(err)
			}
			mock := oidcTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != issuer+"/.well-known/openid-configuration" {
					t.Fatal("unexpected outbound request")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
			})
			svc.httpClient.Transport, svc.workloadClient.Transport = mock, mock
			if validBrowserOIDCEndpoint(issuer, endpoint) {
				if _, err := svc.discover(t.Context(), issuer); err != nil {
					t.Fatalf("could not seed browser cache: %v", err)
				}
			}
			_, err = svc.discoverOIDC(t.Context(), discoveryKey{issuer: issuer, workload: true})
			if !domain.IsCode(err, domain.ErrCodeUpstreamError) {
				t.Fatalf("untrusted discovered JWKS was accepted: %v", err)
			}
			_, err = svc.discoverOIDC(t.Context(), discoveryKey{issuer: issuer, jwksURL: endpoint, workload: true})
			if !domain.IsCode(err, domain.ErrCodeInvalidInput) {
				t.Fatalf("untrusted explicit JWKS was accepted: %v", err)
			}
		})
	}
}

func TestOIDCDialChecksAndPinsDNSAnswers(t *testing.T) {
	for _, raw := range []string{
		"0.0.0.0", "127.0.0.1", "::1", "10.0.0.1", "172.16.0.1", "192.168.0.1", "100.100.100.200",
		"169.254.169.254", "168.63.129.16", "fe80::1", "fd00::1", "224.0.0.1", "::", "ff02::1", "::ffff:127.0.0.1",
	} {
		t.Run(raw, func(t *testing.T) {
			lookup := func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr(raw)}, nil
			}
			dial := func(context.Context, string, string) (net.Conn, error) {
				t.Fatal("a mixed public/private DNS result reached the dialer")
				return nil, nil
			}
			_, err := dialOIDCTarget(t.Context(), "tcp", "idp.example:443", true, lookup, dial)
			if err == nil {
				t.Fatal("unsafe DNS answer was accepted")
			}
		})
	}
	var target string
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	dial := func(_ context.Context, _ string, addr string) (net.Conn, error) {
		target = addr
		return nil, errors.New("simulated dial")
	}
	_, _ = dialOIDCTarget(t.Context(), "tcp", "idp.example:443", false, lookup, dial)
	if target != "8.8.8.8:443" {
		t.Fatalf("expected a pinned numeric address, got %q", target)
	}
	target = ""
	_, _ = dialOIDCTarget(t.Context(), "tcp", "127.0.0.1:443", false, lookup, dial)
	if target != "" {
		t.Fatal("the public transport reached a loopback dial")
	}
	_, _ = dialOIDCTarget(t.Context(), "tcp", "127.0.0.1:443", true, lookup, dial)
	if target != "127.0.0.1:443" {
		t.Fatal("the explicit loopback transport rejected a loopback dial")
	}
}

func TestOIDCDiscoveryCoalescesColdAndExpiredRequests(t *testing.T) {
	var reads atomic.Int32
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		time.Sleep(30 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(oidcDiscoveryDoc{Issuer: srv.URL, JWKSURI: srv.URL + "/keys"})
	})
	key := discoveryKey{issuer: srv.URL, workload: true}
	svc := NewOIDCService(nil, nil, nil, srv.Client())
	for want := int32(1); want <= 2; want++ {
		var group sync.WaitGroup
		start := make(chan struct{})
		for range 32 {
			group.Go(func() {
				<-start
				doc, err := svc.discoverOIDC(t.Context(), key)
				if err != nil || doc.keys == nil {
					t.Errorf("discovery failed: %v", err)
				}
			})
		}
		close(start)
		group.Wait()
		if reads.Load() != want {
			t.Fatalf("got %d discovery fetches, want %d", reads.Load(), want)
		}
		svc.mu.Lock()
		cached := svc.discCache[key]
		cached.expiresAt = time.Now().Add(-time.Second)
		svc.discCache[key] = cached
		svc.mu.Unlock()
	}
}

func TestOIDCJWKSSameKeyIDRotationAndCooldown(t *testing.T) {
	first, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var key atomic.Pointer[ecdsa.PrivateKey]
	key.Store(first)
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		_ = json.NewEncoder(w).Encode(testKeySet(key.Load(), "stable"))
	}))
	defer srv.Close()
	svc := NewOIDCService(nil, nil, nil, srv.Client())
	doc := oidcDiscoveryDoc{Issuer: srv.URL, JWKSURI: srv.URL, workload: true, keys: &keySet{}}
	verify := func(signer *ecdsa.PrivateKey) error {
		jwt := signedIDToken(t, signer, "ES256", "stable", validTestClaims(srv.URL, "arka", ""))
		_, err := svc.verifyOIDCJWT(t.Context(), jwt, doc, "ES256")
		return err
	}
	if err := verify(first); err != nil {
		t.Fatal(err)
	}
	key.Store(second)
	if err := verify(second); err != nil {
		t.Fatalf("same-kid rotation did not refresh: %v", err)
	}
	for range 3 {
		if err := verify(first); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
			t.Fatalf("stale signature result: %v", err)
		}
	}
	if reads.Load() != 2 {
		t.Fatalf("wrong number of JWKS fetches during cooldown: %d", reads.Load())
	}
}

func TestBrowserOIDCPreservesConfiguredIntranetTransport(t *testing.T) {
	const issuer = "https://10.0.0.25/realms/team"
	const audience = "arka-web"
	const providerName = "intranet"
	keys, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	doc := oidcDiscoveryDoc{
		Issuer: issuer, JWKSURI: issuer + "/keys", AuthorizationEndpoint: issuer + "/authorize",
		TokenEndpoint: issuer + "/token", UserInfoEndpoint: issuer + "/userinfo",
	}
	var nonce string
	var calls []string
	configured := &http.Client{Transport: oidcTestTransport(func(r *http.Request) (*http.Response, error) {
		target := r.URL.String()
		calls = append(calls, target)
		var body any
		switch target {
		case issuer + "/.well-known/openid-configuration":
			body = doc
		case doc.TokenEndpoint:
			claims := validTestClaims(issuer, audience, nonce)
			claims["preferred_username"] = "intranet-user"
			body = oidcTokenResponse{IDToken: signedIDToken(t, keys, "ES256", "browser", claims), AccessToken: "userinfo-access"}
		case doc.JWKSURI:
			body = testKeySet(keys, "browser")
		case doc.UserInfoEndpoint:
			body = oidcClaims{Subject: "subject", PreferredUsername: "intranet-user"}
		default:
			t.Fatalf("unexpected browser OIDC request to %s", target)
		}
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(raw))}, nil
	})}
	ids, providers := newMemIdentityStore(), newMemOIDCStore()
	_, err = providers.UpsertOIDCProvider(t.Context(), domain.OIDCProvider{
		Name: providerName, Enabled: true, IssuerURL: issuer, ClientID: audience,
		RedirectURL: "https://arka.example/callback", DefaultRole: domain.RoleMember,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewOIDCService(NewService(ids, "test-signing-key", time.Hour), providers, ids, configured)
	authURL, state, err := svc.StartLogin(t.Context(), providerName)
	if err != nil {
		t.Fatalf("browser discovery failed: %v", err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	nonce = parsed.Query().Get("nonce")
	user, token, _, err := svc.CompleteCallback(t.Context(), providerName, "code", state)
	if err != nil || user.Username != "intranet-user" || token == "" {
		t.Fatalf("browser login through configured transport failed: %v", err)
	}
	if !slices.Equal(calls, []string{issuer + "/.well-known/openid-configuration", doc.TokenEndpoint, doc.JWKSURI, doc.UserInfoEndpoint}) {
		t.Fatalf("unexpected browser request sequence: %v", calls)
	}
	for _, blocked := range []string{issuer, "https://169.254.169.254", "https://[fe80::1]"} {
		_, err := svc.discoverOIDC(t.Context(), discoveryKey{issuer: blocked, workload: true})
		if !domain.IsCode(err, domain.ErrCodeInvalidInput) {
			t.Fatalf("workload accepted private issuer %s: %v", blocked, err)
		}
	}
	if len(calls) != 4 {
		t.Fatal("workload discovery reached the browser transport")
	}
}

func TestBrowserOIDCRetainsProxyAndBlocksRedirects(t *testing.T) {
	var proxyCalled atomic.Bool
	proxyErr := errors.New("test proxy hook")
	transport := &http.Transport{Proxy: func(*http.Request) (*url.URL, error) {
		proxyCalled.Store(true)
		return nil, proxyErr
	}}
	svc := NewOIDCService(nil, nil, nil, &http.Client{Transport: transport})
	_, err := svc.discover(t.Context(), "https://10.0.0.25")
	if !errors.Is(err, proxyErr) || !proxyCalled.Load() {
		t.Fatalf("browser discovery bypassed its configured proxy: %v", err)
	}
	if svc.workloadClient.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("workload transport retained the browser proxy")
	}
	var redirected atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			redirected.Store(true)
		}
		http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	svc = NewOIDCService(nil, nil, nil, srv.Client())
	_, err = svc.discover(t.Context(), srv.URL)
	if !domain.IsCode(err, domain.ErrCodeUpstreamError) || redirected.Load() {
		t.Fatalf("browser discovery followed a redirect: %v", err)
	}
	_, err = svc.discover(t.Context(), "http://10.0.0.25")
	if !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("browser discovery accepted non-loopback HTTP: %v", err)
	}
}

func TestBrowserOIDCRejectsLoopbackHTTPEndpointsForNonLoopbackIssuer(t *testing.T) {
	const issuer = "https://idp.internal.example"
	cases := []struct {
		name string
		doc  oidcDiscoveryDoc
	}{
		{
			name: "jwks_uri",
			doc: oidcDiscoveryDoc{
				Issuer:                issuer,
				JWKSURI:               "http://127.0.0.1:8080/jwks",
				AuthorizationEndpoint: issuer + "/authorize",
				TokenEndpoint:         issuer + "/token",
			},
		},
		{
			name: "authorization_endpoint",
			doc: oidcDiscoveryDoc{
				Issuer:                issuer,
				JWKSURI:               issuer + "/jwks",
				AuthorizationEndpoint: "http://127.0.0.1:8080/authorize",
				TokenEndpoint:         issuer + "/token",
			},
		},
		{
			name: "token_endpoint",
			doc: oidcDiscoveryDoc{
				Issuer:                issuer,
				JWKSURI:               issuer + "/jwks",
				AuthorizationEndpoint: issuer + "/authorize",
				TokenEndpoint:         "http://localhost:8080/token",
			},
		},
		{
			name: "userinfo_endpoint",
			doc: oidcDiscoveryDoc{
				Issuer:                issuer,
				JWKSURI:               issuer + "/jwks",
				AuthorizationEndpoint: issuer + "/authorize",
				TokenEndpoint:         issuer + "/token",
				UserInfoEndpoint:      "http://127.0.0.1:8080/userinfo",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(tc.doc)
			if err != nil {
				t.Fatalf("marshal discovery doc: %v", err)
			}
			client := &http.Client{
				Transport: oidcTestTransport(func(req *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(string(payload))),
						Request:    req,
					}, nil
				}),
			}
			svc := NewOIDCService(nil, nil, nil, client)
			if _, err := svc.discover(t.Context(), issuer); !domain.IsCode(err, domain.ErrCodeUpstreamError) {
				t.Fatalf("expected non-loopback browser discovery to reject loopback HTTP %s, got %v", tc.name, err)
			}
		})
	}
}
