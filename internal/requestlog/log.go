// Package requestlog propagates a request-correlated logger without message bodies.
package requestlog

import (
	"context"
	"log/slog"
)

type key struct{}

// With attaches a logger to the current request context.
func With(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, key{}, l)
}

// From returns the request logger or the process default.
func From(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(key{}).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}
