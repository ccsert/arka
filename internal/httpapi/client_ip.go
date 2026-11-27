package httpapi

import (
	"net"
	"net/http"
	"strings"
)

func clientIP(r *http.Request) string {
	for _, forwarded := range r.Header.Values("X-Forwarded-For") {
		for _, candidate := range strings.Split(forwarded, ",") {
			if ip := parseClientIP(candidate); ip != "" {
				return ip
			}
		}
	}
	if ip := parseClientIP(r.Header.Get("X-Real-IP")); ip != "" {
		return ip
	}
	return parseClientIP(r.RemoteAddr)
}

func parseClientIP(value string) string {
	value = strings.TrimSpace(value)
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	if ip := net.ParseIP(value); ip != nil {
		return ip.String()
	}
	return ""
}
