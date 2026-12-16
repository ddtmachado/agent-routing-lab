// Package requestlog propagates a request-correlated logger without message bodies.
package requestlog

import (
	"context"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

type key struct{}

// With attaches a logger to the current request context.
func With(ctx context.Context, l *zerolog.Logger) context.Context {
	return context.WithValue(ctx, key{}, l)
}

// From returns the request logger or the process default.
func From(ctx context.Context) *zerolog.Logger {
	if l, ok := ctx.Value(key{}).(*zerolog.Logger); ok {
		return l
	}

	return &log.Logger
}
