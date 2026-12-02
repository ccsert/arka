package webhooks

import (
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

// ValidateHeaders checks custom headers before they are stored or sent.
func ValidateHeaders(headers map[string]string) error {
	if len(headers) > 20 {
		return domain.InvalidInput("webhook allows at most 20 custom headers")
	}
	seen := make(map[string]bool, len(headers))
	for key, value := range headers {
		canonical := http.CanonicalHeaderKey(key)
		if key == "" || len(key) > 128 || !validHeaderName(key) {
			return domain.InvalidInput("invalid webhook header name")
		}
		if len(value) > 2048 || !validHeaderValue(value) {
			return domain.InvalidInput("invalid webhook header value")
		}
		switch canonical {
		case "Host", "Content-Length", "Transfer-Encoding", "Connection", "Keep-Alive",
			"Proxy-Authorization", "Te", "Trailer", "Upgrade", "Content-Type", "User-Agent":
			return domain.InvalidInput("webhook header is reserved")
		}
		if strings.HasPrefix(canonical, "X-Arka-") {
			return domain.InvalidInput("webhook header is reserved")
		}
		if seen[canonical] {
			return domain.InvalidInput("duplicate webhook header name")
		}
		seen[canonical] = true
	}
	return nil
}

func validHeaderName(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
			strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c))) {
			return false
		}
	}
	return true
}

func validHeaderValue(s string) bool {
	for i := range len(s) {
		if s[i] < ' ' && s[i] != '\t' || s[i] == 0x7f {
			return false
		}
	}
	return true
}
