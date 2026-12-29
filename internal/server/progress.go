package server

import "context"

type stepKey struct{}

// WithSteps has a backend call f, from any goroutine, as it reads many
// scenes: how many it has, of how many.
func WithSteps(ctx context.Context, f func(done, total int)) context.Context {
	return context.WithValue(ctx, stepKey{}, f)
}

// Step reports how far a backend is, to whoever asked with WithSteps.
func Step(ctx context.Context, done, total int) {
	if f, ok := ctx.Value(stepKey{}).(func(done, total int)); ok {
		f(done, total)
	}
}
