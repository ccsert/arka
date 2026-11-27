package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/store/postgres"
)

// Use two independently connected services and a shared signing key, as in a
// non-sticky deployment. All test data lives in a fresh PostgreSQL schema.
func TestLiveOIDCCrossReplicaNonce(t *testing.T) {
	dsn := os.Getenv("ARKA_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ARKA_E2E_DATABASE_URL for cross-replica OIDC")
	}
	ctx := t.Context()
	root, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	schema := fmt.Sprintf("oidc_nonce_%x", time.Now().UnixNano())
	if _, err := root.Pool().Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := root.Pool().Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	a, err := postgres.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := postgres.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var nonce atomic.Value
	var exchanges atomic.Int32
	mux := http.NewServeMux()
	idp := httptest.NewServer(mux)
	defer idp.Close()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(oidcDiscoveryDoc{Issuer: idp.URL, AuthorizationEndpoint: idp.URL + "/auth", TokenEndpoint: idp.URL + "/token", JWKSURI: idp.URL + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(testKeySet(key, "key")) })
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		exchanges.Add(1)
		claims := validTestClaims(idp.URL, "arka", nonce.Load().(string))
		json.NewEncoder(w).Encode(oidcTokenResponse{IDToken: signedIDToken(t, key, "RS256", "key", claims)})
	})
	if _, err := a.UpsertOIDCProvider(ctx, domain.OIDCProvider{Name: "idp", IssuerURL: idp.URL, ClientID: "arka", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	newReplica := func(store *postgres.Store) *OIDCService {
		return NewOIDCService(NewService(store, "shared-signing-key", time.Hour), store, store, idp.Client())
	}
	first, second := newReplica(a), newReplica(b)
	start := func() string {
		t.Helper()
		raw, state, err := first.StartLogin(ctx, "idp")
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		nonce.Store(u.Query().Get("nonce"))
		return state
	}
	state := start()
	user, token, _, err := second.CompleteCallback(ctx, "idp", "code", state)
	if err != nil || user.Username != "subject" || token == "" {
		t.Fatal("cross-replica callback", err)
	}
	if _, _, _, err := newReplica(a).CompleteCallback(ctx, "idp", "code", state); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatal("another replica accepted a consumed nonce", err)
	}
	digest := sha256.Sum256([]byte(nonce.Load().(string)))
	var persisted bool
	if err := a.Pool().QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM oidc_nonces WHERE nonce_digest = $1)", digest[:]).Scan(&persisted); err != nil || !persisted {
		t.Fatal("nonce digest absent", err)
	}

	expired := sha256.Sum256([]byte("expired"))
	if _, err := a.Pool().Exec(ctx, "INSERT INTO oidc_nonces VALUES($1, now() - interval '1 minute')", expired[:]); err != nil {
		t.Fatal(err)
	}
	state = start()
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := range 12 {
		replica := []*OIDCService{first, second}[i%2]
		wg.Go(func() {
			_, token, _, err := replica.CompleteCallback(ctx, "idp", "code", state)
			if err == nil && token != "" {
				successes.Add(1)
			} else if !domain.IsCode(err, domain.ErrCodeUnauthorized) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 || exchanges.Load() != 2 {
		t.Fatalf("concurrent callbacks issued %d sessions; %d total exchanges", successes.Load(), exchanges.Load())
	}
	var count int
	if err := a.Pool().QueryRow(ctx, "SELECT count(*) FROM oidc_nonces").Scan(&count); err != nil || count != 2 {
		t.Fatal("expired nonce survived cleanup", count, err)
	}
	if ok, err := a.ConsumeOIDCNonce(ctx, expired, time.Now().Add(-time.Minute)); err != nil || ok {
		t.Fatal("database admitted expired nonce", err)
	}
}
