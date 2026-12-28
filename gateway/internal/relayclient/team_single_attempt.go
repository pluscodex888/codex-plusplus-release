package relayclient

import "context"

type teamSingleAttemptKey struct{}
type teamModelStepObserverKey struct{}

// WithTeamModelStepObserver carries only a transport fact from a trusted relay
// header. It never confers grant authority and only runs for single-attempt team requests.
func WithTeamModelStepObserver(ctx context.Context, observer func(string)) context.Context {
	return context.WithValue(ctx, teamModelStepObserverKey{}, observer)
}

func observeTeamModelStep(ctx context.Context, id string) {
	if single, _ := ctx.Value(teamSingleAttemptKey{}).(bool); !single || !teamControlID.MatchString(id) {
		return
	}
	if observer, ok := ctx.Value(teamModelStepObserverKey{}).(func(string)); ok {
		observer(id)
	}
}

// WithTeamSingleAttempt is transport policy only. New API still authenticates
// the owner, grant, frozen bundle and model-step idempotency independently.
func WithTeamSingleAttempt(ctx context.Context) context.Context {
	return context.WithValue(ctx, teamSingleAttemptKey{}, true)
}
