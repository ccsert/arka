package auth

import (
	"context"
	"sync/atomic"
)

type auditTrackerKey struct{}

// WithAuditTracker attaches a request-scoped flag used by the HTTP audit safety net
// to avoid duplicating events that were already persisted with rich domain detail.
func WithAuditTracker(ctx context.Context) context.Context {
	if _, ok := ctx.Value(auditTrackerKey{}).(*atomic.Bool); ok {
		return ctx
	}
	return context.WithValue(ctx, auditTrackerKey{}, &atomic.Bool{})
}

// MarkRequestAudited signals that the current request has already emitted an audit event.
func MarkRequestAudited(ctx context.Context) {
	if flag, ok := ctx.Value(auditTrackerKey{}).(*atomic.Bool); ok {
		flag.Store(true)
	}
}

// IsRequestAudited reports whether an audit event was already recorded for this request.
func IsRequestAudited(ctx context.Context) bool {
	if flag, ok := ctx.Value(auditTrackerKey{}).(*atomic.Bool); ok {
		return flag.Load()
	}
	return false
}
