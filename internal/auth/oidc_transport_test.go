package auth

import (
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
			raw, err := json.Marshal(oidcDiscoveryDoc{Issuer: issuer, JWKSURI: endpoint})
			if err != nil {
				t.Fatal(err)
			}
			svc.httpClient.Transport = oidcTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != issuer+"/.well-known/openid-configuration" {
					t.Fatal("unexpected outbound request")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
			})
			_, err = svc.discoverOIDC(t.Context(), discoveryKey{issuer: issuer})
			if !domain.IsCode(err, domain.ErrCodeUpstreamError) {
				t.Fatalf("untrusted discovered JWKS was accepted: %v", err)
			}
			_, err = svc.discoverOIDC(t.Context(), discoveryKey{issuer: issuer, jwksURL: endpoint})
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
	key := discoveryKey{issuer: srv.URL}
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
	doc := oidcDiscoveryDoc{Issuer: srv.URL, JWKSURI: srv.URL, keys: &keySet{}}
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
