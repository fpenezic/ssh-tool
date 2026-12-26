package ssh

import (
	"context"
	"time"
)

type askedKey struct{}

// AskedSince marks ctx as part of something the user began at t: an answer
// given after t counts for all of it (a tab's credential and its connect, every
// tab of a workspace, every host of a batch), one from before does not. A ctx
// that is marked keeps its time.
func AskedSince(ctx context.Context, t time.Time) context.Context {
	if _, ok := AskedAt(ctx); ok || t.IsZero() {
		return ctx
	}
	return context.WithValue(ctx, askedKey{}, t)
}

// AskedNow is AskedSince for something that begins here.
func AskedNow(ctx context.Context) context.Context { return AskedSince(ctx, time.Now()) }

// AskedAt is false for a ctx nobody marked.
func AskedAt(ctx context.Context) (time.Time, bool) {
	t, ok := ctx.Value(askedKey{}).(time.Time)
	return t, ok
}
