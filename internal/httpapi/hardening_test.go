package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/domain"
)

func TestProxyChainTrust(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("2001:db8:7::/64")}
	for _, tc := range []struct {
		description, peer string
		headers           []string
		real, want        string
	}{
		{"untrusted peer", "192.0.2.1:80", []string{"198.51.100.1"}, "198.51.100.8", "192.0.2.1"},
		{"multiple proxy headers", "[2001:db8:7::9]:443", []string{"192.0.2.1, [2001:db8:4::2]:33", "10.0.0.2"}, "", "2001:db8:4::2"},
		{"IPv4-mapped IPv6", "[::ffff:10.0.0.7]:80", []string{"203.0.113.2, 10.1.0.1"}, "", "203.0.113.2"},
		{"malformed hop", "10.0.0.2:80", []string{"192.0.2.1, unknown"}, "198.51.100.1", "10.0.0.2"},
		{"single trusted real-IP", "10.0.0.2:80", nil, "198.51.100.1", "198.51.100.1"},
		{"unknown peer", "not-an-address", []string{"192.0.2.1"}, "198.51.100.2", ""},
	} {
		t.Run(tc.description, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tc.peer
			for _, v := range tc.headers {
				r.Header.Add("X-Forwarded-For", v)
			}
			r.Header.Set("X-Real-IP", tc.real)
			if got := clientIP(r, trusted); got != tc.want {
				t.Errorf("client IP %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoginHardening(t *testing.T) {
	cfg := config.HTTPHardening{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, LoginRatePerMinute: 2, HSTSEnabled: true}
	h := withHardening(cfg, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth.RequestIDFrom(r.Context()) == "" || auth.ClientIPFrom(r.Context()) == "" {
			t.Error("missing audit context")
		}
		w.WriteHeader(204)
	}), "")
	req := func(method, path, peer, xff string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = peer
		r.Header.Set("X-Forwarded-For", xff)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, path, w.Code, want)
		}
		for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "strict-origin-when-cross-origin", "Strict-Transport-Security": "max-age=31536000", "Content-Security-Policy": consoleCSP} {
			if w.Header().Get(k) != v {
				t.Errorf("missing %s on %d", k, w.Code)
			}
		}
		return w
	}
	req("POST", "/api/v1/auth/login", "192.0.2.1:123", "1.1.1.1", 204)
	req("GET", "/api/v1/auth/oidc/test/start", "192.0.2.1:124", "8.8.8.8", 204)
	w := req("POST", "/api/v1/auth/oidc/test/callback", "192.0.2.1:125", "192.0.2.9", 429)
	var p problemDetail
	if json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Status != 429 || p.Code != string(domain.ErrCodeQuotaExceeded) || p.RequestID == "" || p.RequestID != w.Header().Get("X-Request-Id") || w.Header().Get("Retry-After") != "60" || w.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatal("invalid 429 response", w.Body.String())
	}
	req("POST", "/api/v1/auth/oidc/exchange", "192.0.2.1:125", "", 429)
	req("GET", "/api/v1/auth/me", "192.0.2.1:125", "", 204)
	req("POST", "/api/v1/auth/oidc/exchange", "192.0.2.2:123", "", 204)
	req("POST", "/api/v1/auth/login", "10.0.0.2:80", "203.0.113.2", 204)
	req("POST", "/api/v1/auth/login", "10.0.0.2:80", "203.0.113.2", 204)
	req("POST", "/api/v1/auth/login", "10.0.0.2:80", "203.0.113.3", 204)
	req("HEAD", "/api/v1/%61uth/oidc/test/start", "10.0.0.2:80", "203.0.113.2", 429)
}

func TestDistributionTokenRouteSharesLoginLimit(t *testing.T) {
	h := withHardening(config.HTTPHardening{LoginRatePerMinute: 1}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loginExchange(r) {
			t.Error("token exchange must authenticate the Basic header")
		}
		w.WriteHeader(http.StatusUnauthorized)
	}), "")
	request := func(method, path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != want {
			t.Errorf("%s %s: got %d want %d", method, path, w.Code, want)
		}
	}
	request(http.MethodGet, "/v2/token", http.StatusUnauthorized)
	request(http.MethodPost, "/v2/token", http.StatusTooManyRequests)
	request(http.MethodPost, "/api/v1/auth/login", http.StatusTooManyRequests)
}

func TestLoginWindowRecovery(t *testing.T) {
	l := loginLimiter{windows: make(map[string]loginWindow), limit: 20}
	start := time.Now()
	var count atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			if l.retryAfter("client", start) == 0 {
				count.Add(1)
			}
		})
	}
	wg.Wait()
	if count.Load() != 20 || l.retryAfter("client", start.Add(59*time.Second)) != time.Second || l.retryAfter("client", start.Add(time.Minute)) != 0 {
		t.Fatal("incorrect budget or recovery")
	}
}

func TestRegisteredSecurityHeadersAndTheme(t *testing.T) {
	html, err := os.ReadFile("../../console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	inline := regexp.MustCompile("(?s)<script>(.*?)</script>").FindSubmatch(html)
	if len(inline) != 2 {
		t.Fatal("missing Console theme initializer")
	}
	sum := sha256.Sum256(inline[1])
	if !strings.Contains(consoleCSP, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
		t.Fatal("Console theme initializer blocked by CSP")
	}
	srv := NewServer(ServerOptions{})
	for _, path := range []string{"/", "/api/v1/openapi.json", "/repository/test/page.html"} {
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("Strict-Transport-Security") != "" {
			t.Fatalf("default headers missing on %s", path)
		}
		if strings.HasPrefix(path, "/repository/") && !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Fatal("repository HTML can execute scripts")
		}
	}
}
