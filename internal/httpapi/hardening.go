package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/domain"
	"github.com/google/uuid"
)

// Hash of the inline theme initializer in console/index.html (checked in tests).
const themeScriptHash = "'sha256-pTzfishlZ1g0z7nGnnQw7sFLYOfxkUU8u21uTcH+5H8='"
const consoleCSP = "default-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'; script-src 'self' " + themeScriptHash + "; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:"

type loginWindow struct {
	requests int
	until    time.Time
}

type loginLimiter struct {
	mu      sync.Mutex
	windows map[string]loginWindow
	limit   int
	sweepAt time.Time
}

func (l *loginLimiter) retryAfter(ip string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.sweepAt) {
		for k, w := range l.windows {
			if !now.Before(w.until) {
				delete(l.windows, k)
			}
		}
		l.sweepAt = now.Add(time.Minute)
	}
	w, exists := l.windows[ip]
	if !exists && len(l.windows) >= 65536 {
		return l.sweepAt.Sub(now)
	}
	if !now.Before(w.until) {
		w = loginWindow{until: now.Add(time.Minute)}
	}
	if w.requests >= l.limit {
		return w.until.Sub(now)
	}
	w.requests++
	l.windows[ip] = w
	return 0
}

func loginExchange(r *http.Request) bool {
	if r.Method == http.MethodPost && (r.URL.Path == "/api/v1/auth/login" || r.URL.Path == "/api/v1/auth/oidc/exchange") {
		return true
	}
	if !strings.HasPrefix(r.URL.Path, "/api/v1/auth/oidc/") {
		return false
	}
	// Match using the decoded path. A provider path parameter may itself contain an escaped slash.
	return ((r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasSuffix(r.URL.Path, "/start")) ||
		(r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/callback"))
}

func withHardening(cfg config.HTTPHardening, next http.Handler, compatibilityPrefix string) http.Handler {
	if cfg.LoginRatePerMinute == 0 {
		cfg.LoginRatePerMinute = config.DefaultLoginRate
	}
	limiter := loginLimiter{limit: cfg.LoginRatePerMinute, windows: make(map[string]loginWindow)}
	compatibilityLimiter := loginLimiter{limit: 600, windows: make(map[string]loginWindow)}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Content-Security-Policy", consoleCSP)
		if strings.HasPrefix(r.URL.Path, "/repository/") || strings.HasPrefix(r.URL.Path, "/v2/") {
			// Uploaded HTML and SVG are untrusted documents on the registry origin.
			h.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
		}
		if cfg.HSTSEnabled {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = uuid.NewString()
		}
		h.Set("X-Request-Id", reqID)
		ip := clientIP(r, cfg.TrustedProxies)
		ctx := auth.WithClientIP(auth.WithRequestID(r.Context(), reqID), ip)
		if isTrustedProxyPeer(r, cfg.TrustedProxies) {
			ctx = auth.WithTrustedProxy(ctx)
		}
		// The Distribution token exchange still needs Basic authentication in the inner middleware.
		distributionToken := r.URL.Path == "/v2/token" && (r.Method == http.MethodGet || r.Method == http.MethodPost)
		isCompat := compatibilityPrefix != "" && strings.HasPrefix(r.URL.Path, compatibilityPrefix)
		var basicCompat bool
		var retry time.Duration
		message := "too many requests"
		if isCompat {
			_, password, basic := r.BasicAuth()
			basicCompat = basic && !strings.HasPrefix(password, "arkat_")
			retry = compatibilityLimiter.retryAfter(ip, time.Now())
		}
		nativeLogin := r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/repository/") && strings.HasSuffix(r.URL.Path, "/login")
		if retry == 0 && (loginExchange(r) || distributionToken || basicCompat || nativeLogin) {
			retry = limiter.retryAfter(ip, time.Now())
			message = "too many login attempts"
		}
		if retry > 0 {
			h.Set("Retry-After", strconv.Itoa(int((retry+time.Second-1)/time.Second)))
			h.Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusTooManyRequests)
			problem := toAPIError(ctx, &domain.Error{Code: domain.ErrCodeQuotaExceeded, Status: http.StatusTooManyRequests, Message: message})
			_ = json.NewEncoder(w).Encode(problem)
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
