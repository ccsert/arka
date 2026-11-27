package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type staticSystem SystemProxy

func (s staticSystem) SystemOutboundProxy(context.Context) (SystemProxy, error) {
	return SystemProxy(s), nil
}

func TestEgressRoute(t *testing.T) {
	pool := outboundProxyPool{system: staticSystem{URL: "http://shared", Bypass: []string{"*.corp.test", "exception.test"}}}
	repo := &domain.UpstreamConfig{ProxyURL: "http://custom"}
	for _, tc := range []struct{ mode, host, want string }{
		{"", "up.test", "http://custom"}, {"repo", "up.test", "http://custom"}, {"direct", "up.test", ""}, {"inherit", "up.test", "http://shared"}, {"inherit", "corp.test", "http://shared"}, {"inherit", "sub.deep.corp.test", ""}, {"inherit", "exception.test", ""}, {"inherit", "evilcorp.test", "http://shared"},
	} {
		got, err := pool.route(context.Background(), repo, ProxyPolicy{OutboundProxyMode: tc.mode}, tc.host)
		if err != nil || got.url != tc.want {
			t.Fatalf("%+v: %+v %v", tc, got, err)
		}
	}
}

func TestOfflineProxyRetainsStaleWithoutNegativeCaching(t *testing.T) {
	k, store, _, repo := newV02Runtime()
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(404) }))
	defer upstream.Close()
	repo.Upstream = &domain.UpstreamConfig{URL: upstream.URL, NegativeCacheTTLSec: 120}
	offline := true
	k.ConfigureEgress(func(*domain.UpstreamConfig) ProxyPolicy { return ProxyPolicy{OutboundBlocked: offline} }, nil)
	old := time.Now().Add(-48 * time.Hour)
	store.assets["stale"] = domain.Asset{Path: "stale", CachedAt: &old}
	ctx := context.Background()
	if _, ok, err := k.ResolveProxyAsset(ctx, repo, "stale", spi.ProxyCacheOptions{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	requireOffline := func(err error) {
		t.Helper()
		de, ok := domain.AsError(err)
		if !ok || de.Status != 503 {
			t.Fatalf("expected offline 503, got %v", err)
		}
	}
	_, _, err := k.ResolveProxyAsset(ctx, repo, "missing", spi.ProxyCacheOptions{})
	requireOffline(err)
	_, err = k.FetchUpstream(ctx, repo, "missing")
	requireOffline(err)
	if calls != 0 {
		t.Fatal("unexpected upstream calls", calls)
	}
	offline = false
	_, ok, err := k.ResolveProxyAsset(ctx, repo, "missing", spi.ProxyCacheOptions{})
	if err != nil || ok || calls != 1 {
		t.Fatal(ok, err, calls)
	}
}
