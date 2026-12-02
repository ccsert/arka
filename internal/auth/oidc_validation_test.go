package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func testKeySet(key crypto.Signer, kid string) any {
	enc := base64.RawURLEncoding.EncodeToString
	j := map[string]string{"kid": kid, "use": "sig"}
	switch k := key.Public().(type) {
	case *rsa.PublicKey:
		j["kty"], j["n"], j["e"] = "RSA", enc(k.N.Bytes()), enc(big.NewInt(int64(k.E)).Bytes())
	case ed25519.PublicKey:
		j["kty"], j["crv"], j["x"] = "OKP", "Ed25519", enc(k)
	case *ecdsa.PublicKey:
		j["kty"], j["crv"], j["x"], j["y"] = "EC", "P-256", enc(k.X.FillBytes(make([]byte, 32))), enc(k.Y.FillBytes(make([]byte, 32)))
	}
	return struct {
		Keys []map[string]string `json:"keys"`
	}{[]map[string]string{j}}
}

func validTestClaims(iss, client, nonce string) map[string]any {
	now := time.Now()
	return map[string]any{"iss": iss, "aud": client, "iat": now.Unix(), "exp": now.Add(time.Minute * 5).Unix(), "sub": "subject", "nonce": nonce}
}

func signedIDToken(t *testing.T, key crypto.Signer, alg, kid string, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid})
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	signed := enc(header) + "." + enc(body)
	sum := sha256.Sum256([]byte(signed))
	var sig []byte
	switch alg {
	case "RS256":
		sig, err = rsa.SignPKCS1v15(rand.Reader, key.(*rsa.PrivateKey), crypto.SHA256, sum[:])
	case "PS256":
		sig, err = rsa.SignPSS(rand.Reader, key.(*rsa.PrivateKey), crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	case "EdDSA":
		sig = ed25519.Sign(key.(ed25519.PrivateKey), []byte(signed))
	case "ES256":
		var r, s *big.Int
		r, s, err = ecdsa.Sign(rand.Reader, key.(*ecdsa.PrivateKey), sum[:])
		if err == nil {
			sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + enc(sig)
}

func TestOIDCVerifiedClaimsAndKeyRotation(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var reads, infoReads atomic.Int32
	var rotated atomic.Bool
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if rotated.Load() {
			json.NewEncoder(w).Encode(testKeySet(ecKey, "new"))
			return
		}
		json.NewEncoder(w).Encode(testKeySet(rsaKey, "old"))
	})
	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		infoReads.Add(1)
		json.NewEncoder(w).Encode(oidcClaims{Subject: "different-user"})
	})
	svc := NewOIDCService(nil, nil, nil, srv.Client())
	doc := oidcDiscoveryDoc{Issuer: srv.URL, JWKSURI: srv.URL + "/keys", keys: &keySet{}}
	provider := domain.OIDCProvider{IssuerURL: srv.URL, ClientID: "client"}
	verify := func(token string) error {
		_, err := svc.resolveClaims(t.Context(), doc, provider, oidcTokenResponse{IDToken: token}, "nonce")
		return err
	}
	good := func() map[string]any { return validTestClaims(srv.URL, "client", "nonce") }
	if err := verify(signedIDToken(t, rsaKey, "RS256", "old", good())); err != nil {
		t.Fatal(err)
	}
	claims := good()
	claims["aud"], claims["azp"] = []string{"additional", "client"}, "client"
	if err := verify(signedIDToken(t, rsaKey, "PS256", "old", claims)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, field string
		value       any
	}{
		{"issuer", "iss", srv.URL + "/"}, {"audience", "aud", "another-client"}, {"missing audience", "aud", nil},
		{"multiple audiences without azp", "aud", []string{"client", "another"}}, {"wrong azp", "azp", "another"},
		{"expired", "exp", time.Now().Add(-2 * time.Minute).Unix()}, {"missing expiry", "exp", nil},
		{"future issued", "iat", time.Now().Add(2 * time.Minute).Unix()}, {"missing issued", "iat", nil},
		{"not yet valid", "nbf", time.Now().Add(2 * time.Minute).Unix()}, {"wrong nonce", "nonce", "wrong"}, {"missing nonce", "nonce", nil}, {"missing subject", "sub", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := good()
			if tc.name == "expired" {
				c["iat"] = time.Now().Add(-time.Hour).Unix()
			}
			if tc.value == nil {
				delete(c, tc.field)
			} else {
				c[tc.field] = tc.value
			}
			if err := verify(signedIDToken(t, rsaKey, "RS256", "old", c)); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
				t.Fatalf("expected rejection, got %v", err)
			}
		})
	}
	for _, raw := range []string{"", signedIDToken(t, rsaKey, "none", "old", good()), signedIDToken(t, other, "RS256", "old", good())} {
		if err := verify(raw); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
			t.Fatal("invalid signature accepted")
		}
	}
	doc.UserInfoEndpoint = srv.URL + "/info"
	_, err = svc.resolveClaims(t.Context(), doc, provider, oidcTokenResponse{IDToken: signedIDToken(t, rsaKey, "RS256", "old", good()), AccessToken: "at"}, "nonce")
	if !domain.IsCode(err, domain.ErrCodeUnauthorized) || infoReads.Load() != 1 {
		t.Fatal("mismatched UserInfo identity accepted")
	}
	_, err = svc.resolveClaims(t.Context(), doc, provider, oidcTokenResponse{AccessToken: "at"}, "nonce")
	if !domain.IsCode(err, domain.ErrCodeUnauthorized) || infoReads.Load() != 1 {
		t.Fatal("UserInfo used without a verified ID token")
	}
	if reads.Load() != 1 {
		t.Fatal("redundant initial JWKS fetch")
	}
	rotated.Store(true)
	if err := verify(signedIDToken(t, ecKey, "ES256", "new", good())); err != nil {
		t.Fatal(err)
	}
	for _, kid := range []string{"unknown1", "unknown2", "old"} {
		if err := verify(signedIDToken(t, rsaKey, "RS256", kid, good())); err == nil {
			t.Fatal("unknown key accepted")
		}
	}
	if reads.Load() != 2 {
		t.Fatal("unknown key refresh not limited")
	}
}

func TestOIDCNonceIsConsumedOnceAcrossConcurrentCallbacks(t *testing.T) {
	var exchanges atomic.Int32
	var issuer string
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	issuer = srv.URL
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(oidcDiscoveryDoc{Issuer: issuer, AuthorizationEndpoint: issuer + "/authorize", TokenEndpoint: issuer + "/token", JWKSURI: issuer + "/keys"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		exchanges.Add(1)
		http.Error(w, "invalid test code", http.StatusBadRequest)
	})
	store := newMemOIDCStore()
	store.UpsertOIDCProvider(t.Context(), domain.OIDCProvider{Name: "test", Enabled: true, IssuerURL: issuer, ClientID: "client"})
	ids := newMemIdentityStore()
	svc := NewOIDCService(NewService(ids, "test-signing-key", time.Hour), store, ids, srv.Client())
	first, state, err := svc.StartLogin(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := svc.StartLogin(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := url.Parse(first)
	b, _ := url.Parse(second)
	if a.Query().Get("nonce") == "" || a.Query().Get("nonce") == b.Query().Get("nonce") {
		t.Fatal("nonce must be fresh per login")
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			_, _, _, err := svc.CompleteCallback(t.Context(), "test", "test-code", state)
			if err == nil {
				t.Error("unexpected session")
			}
		})
	}
	group.Wait()
	if exchanges.Load() != 1 {
		t.Fatalf("same state exchanged %d times", exchanges.Load())
	}
}
