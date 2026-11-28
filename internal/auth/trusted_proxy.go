package auth

import "context"

type trustedProxyKey struct{}

// WithTrustedProxy marks a request whose immediate network peer belongs to
// a configured reverse proxy. Forwarding headers do not establish trust.
func WithTrustedProxy(ctx context.Context) context.Context {
	return context.WithValue(ctx, trustedProxyKey{}, true)
}

func IsTrustedProxy(ctx context.Context) bool {
	trusted, _ := ctx.Value(trustedProxyKey{}).(bool)
	return trusted
}
