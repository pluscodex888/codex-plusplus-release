package poolproof

import (
	"context"
	"errors"
	"sync/atomic"
)

var ErrAttemptBudget = errors.New("pool routing: physical generation attempt already spent")

type attemptBudgetKey struct{}
type attemptBudget struct{ used atomic.Bool }

// WithSingleAttempt limits generation sends within one physical leaf. It does
// not affect credential refreshes, model discovery, or ordinary unscoped calls.
func WithSingleAttempt(ctx context.Context) context.Context {
	return context.WithValue(ctx, attemptBudgetKey{}, &attemptBudget{})
}
func SingleAttempt(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	_, ok := ctx.Value(attemptBudgetKey{}).(*attemptBudget)
	return ok
}
func BeginAttempt(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	budget, _ := ctx.Value(attemptBudgetKey{}).(*attemptBudget)
	if budget == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !budget.used.CompareAndSwap(false, true) {
		return ErrAttemptBudget
	}
	return nil
}
