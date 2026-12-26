package ssh

import (
	"context"
	"sync"
)

type answersKey struct{}

// WithAnswers gives a connect a place for what its user has answered already
// (by question): it can need the same thing several times, for a password kept
// behind a VPN and then for the host, and asks once. A ctx that has one keeps
// it.
func WithAnswers(ctx context.Context) context.Context {
	if AnswersOf(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, answersKey{}, &sync.Map{})
}

// SameAnswers has ctx share the answers of the connect from belongs to.
func SameAnswers(ctx, from context.Context) context.Context {
	if m := AnswersOf(from); m != nil {
		return context.WithValue(ctx, answersKey{}, m)
	}
	return ctx
}

// AnswersOf is nil for a ctx that belongs to no connect.
func AnswersOf(ctx context.Context) *sync.Map {
	m, _ := ctx.Value(answersKey{}).(*sync.Map)
	return m
}
