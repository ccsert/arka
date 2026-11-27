package npm

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type networkRuntime struct {
	*mockRuntime
	network *core.Kernel
}

type networkRoutingStore struct{ spi.Store }

func (networkRoutingStore) RoutingBinding(context.Context, domain.RepoID) (*domain.RoutingRuleID, int64, error) {
	return nil, 0, nil
}
func (networkRoutingStore) ListRoutingRules(context.Context) ([]domain.RoutingRule, error) {
	return nil, nil
}

func (rt *networkRuntime) FetchUpstream(ctx context.Context, repo domain.Repository, p string) (*spi.UpstreamResponse, error) {
	return rt.network.FetchUpstream(ctx, repo, p)
}
func (rt *networkRuntime) FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, p string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	return rt.network.FetchUpstreamWithOptions(ctx, repo, p, opts)
}

func TestScopedColdProxyUsesAdvertisedURLVerbatim(t *testing.T) {
	const expected = "/objects/deep/pkg%2Farchive%20name.tgz?token=a%2Bb&part=2&part=1"
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != expected || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected target request %s", r.URL.RequestURI())
		}
		io.WriteString(w, "archive")
	}))
	defer target.Close()
	tr := target.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: tr.TLSClientConfig.RootCAs, ServerName: "example.com"}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "8.8.8.8:443" {
			addr = target.Listener.Addr().String()
		}
		host, _, err := net.SplitHostPort(addr)
		if err != nil || host != "127.0.0.1" {
			return nil, fmt.Errorf("unexpected address %s", addr)
		}
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, addr)
	}
	k := core.NewKernel(core.KernelOptions{Store: networkRoutingStore{}, UpstreamHTTPClient: &http.Client{Transport: tr}})
	defer k.Shutdown(context.Background())
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/private/@org%2fpkg" || r.Header.Get("Authorization") != "Bearer origin-only" {
			t.Errorf("unexpected metadata path or credentials %s", r.URL.EscapedPath())
			w.WriteHeader(404)
			return
		}
		fmt.Fprintf(w, `{"name":"@org/pkg","versions":{"1.0.0":{"dist":{"tarball":"https://8.8.8.8%s"}}},"dist-tags":{"latest":"1.0.0"}}`, expected)
	}))
	defer origin.Close()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "npm", Type: domain.RepoTypeProxy, Upstream: &domain.UpstreamConfig{URL: origin.URL + "/private", BearerToken: "origin-only"}}
	rt := &networkRuntime{newMockRuntime(), k}
	d := New()
	for _, p := range []string{"@org/pkg/-/pkg-1.0.0.tgz", "@org/pkg/-/@org/pkg-1.0.0.tgz"} {
		w := ageRequest(d, rt, repo, p)
		if w.Code != 200 || w.Body.String() != "archive" {
			t.Fatal(p, w.Code, w.Body.String())
		}
	}
	w := ageRequest(d, rt, repo, "@org%2fpkg")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/@org/pkg/-/pkg-1.0.0.tgz") || strings.Contains(w.Body.String(), "token=") {
		t.Fatal(w.Code, w.Body.String())
	}
}
