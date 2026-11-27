package httpapi

import "net/url"

// Configured endpoints can contain HTTP userinfo, signed query parameters or
// fragments. Keep them available to the backend without echoing them in views.
func publicConfigURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}
