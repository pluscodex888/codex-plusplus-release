package serverweb

import "context"

type progressContextKey struct{}

// ReportProgress emits a public in-progress event for observed upstream activity.
// A Round calls it synchronously while Run owns the response; it must not retain
// the callback or use it after returning. SSE comments do not renew every native
// client's event-level idle deadline.
func ReportProgress(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if report, ok := ctx.Value(progressContextKey{}).(func() error); ok {
		return report()
	}
	return nil
}
