// Package auditctx carries request-scoped metadata (such as X-Request-ID)
// through context.Context for structured audit logging across service layers.
package auditctx

import "context"

type contextKey struct{}

// WithRequestID returns a child context carrying the given request ID.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

// RequestID extracts the request ID stored in ctx, or returns "" if absent.
func RequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(contextKey{}).(string)
	return id
}
