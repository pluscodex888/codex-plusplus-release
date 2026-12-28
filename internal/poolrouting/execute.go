package poolrouting

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/errorregression"
)

var (
	ErrNoStage     = errors.New("pool routing: no available stage")
	ErrIncomplete  = errors.New("pool routing: executor returned without a complete terminal result")
	ErrInvalidPlan = errors.New("pool routing: invalid finite plan")
	ErrBudget      = errors.New("pool routing: request attempt budget exhausted")
)

// Output represents the original executor bytes. Committed must be true for
// text, reasoning and tool output; bootstrap failures are not output events.
// The executor owns its protocol parser and must preserve unknown events.
type Output struct {
	Data      []byte
	Committed bool
}

type Outcome struct {
	Complete  bool
	Committed bool
	Err       error
}

type Attempt struct {
	Index   int    `json:"index"`
	Stage   Stage  `json:"stage"`
	Skipped string `json:"skipped,omitempty"`
	// CrossPoolBypass records an owned request's virtual stage that was
	// deliberately skipped by the admission fence. It is separate from
	// Skipped so operational statistics can distinguish isolation decisions
	// from ordinary channel-health skips.
	CrossPoolBypass bool   `json:"cross_pool_bypass,omitempty"`
	BypassReason    string `json:"bypass_reason,omitempty"`
	Authorized      bool   `json:"authorized"`
	Complete        bool   `json:"complete"`
	Committed       bool   `json:"committed"`
	Failure         string `json:"failure,omitempty"`
}

type Result struct {
	Attempts            []Attempt
	Final               *Stage
	Complete, Committed bool
}

// Hooks are an internal interface, never populated from client JSON or headers.
// Authorize must synchronously refund/replace the preceding billing stage and
// return its stage-bound grant before Execute can send any upstream request.
// Execute invokes a physical leaf, not the public routing entry. Leaf-owned
// admission leases must be released before Execute returns on every path.
type Hooks struct {
	Available func(Stage) bool
	Admission func() (allowed bool, reason string)
	Authorize func(context.Context, Plan, int, Stage) error
	Execute   func(context.Context, Stage, func(Output) error) Outcome
	Finish    func(context.Context, Plan, int, Stage, Outcome) error
	Retryable func(error) bool
	Observe   func(Attempt)
	Now       func() time.Time
}

// Run only moves forward. A disabled ordered chain selects one available
// virtual stage before execution, never a second virtual stage after failure.
// The budget includes the owned stage and every virtual attempt; skipped
// channels do not spend it. Owned internal credential retries share a separate
// caller-owned budget that must also be charged by the physical leaf.
func Run(ctx context.Context, plan Plan, budget int, hooks Hooks, emit func(Output) error) (Result, error) {
	var result Result
	if ctx == nil || hooks.Execute == nil || hooks.Authorize == nil || hooks.Finish == nil || emit == nil || plan.Revision == "" || len(plan.Stages) == 0 || len(plan.Stages) > 17 {
		return result, ErrInvalidPlan
	}
	// Reject duplicates before sending even the first request. A corrupt plan
	// cannot partially execute and discover a cycle only after charging money.
	visited := map[[3]string]bool{}
	ownedCount, virtualCount := 0, 0
	for _, stage := range plan.Stages {
		key := [3]string{string(stage.Pool), stage.ProviderID, stage.UpstreamModel}
		if visited[key] || stage.ProviderID == "" || stage.UpstreamModel == "" || stage.ActualModel == "" || stage.BillingModel == "" {
			return result, ErrInvalidPlan
		}
		visited[key] = true
		switch stage.Pool {
		case Owned:
			ownedCount++
			if plan.RequestedPool != Owned || stage.ProviderID != plan.RequestedProvider || stage.UpstreamModel != plan.RequestedModel {
				return result, ErrInvalidPlan
			}
		case Virtual:
			virtualCount++
		default:
			return result, ErrInvalidPlan
		}
	}
	if ownedCount > 1 || virtualCount > 16 {
		return result, ErrInvalidPlan
	}
	if plan.RequestedModel == "" {
		return result, ErrInvalidPlan
	}
	switch plan.RequestedPool {
	case Virtual:
		if plan.Mode != "direct" || ownedCount != 0 || virtualCount == 0 {
			return result, ErrInvalidPlan
		}
	case Owned:
		if plan.RequestedProvider == "" || ownedCount != 1 {
			return result, ErrInvalidPlan
		}
		switch plan.Mode {
		case "fallback":
			if plan.Stages[0].Pool != Owned {
				return result, ErrInvalidPlan
			}
		case "prepend":
			if plan.Stages[len(plan.Stages)-1].Pool != Owned {
				return result, ErrInvalidPlan
			}
		case "disabled":
			if virtualCount != 0 {
				return result, ErrInvalidPlan
			}
		default:
			return result, ErrInvalidPlan
		}
	default:
		return result, ErrInvalidPlan
	}
	if budget <= 0 {
		return result, ErrBudget
	}
	now := hooks.Now
	if now == nil {
		now = time.Now
	}
	last := ErrNoStage
	usedVirtual := false
	record := func(a Attempt) {
		result.Attempts = append(result.Attempts, a)
		if hooks.Observe != nil {
			hooks.Observe(a)
		}
	}
	for index, stage := range plan.Stages {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		a := Attempt{Index: index, Stage: stage}
		if stage.Pool == Virtual {
			if !plan.Ordered && usedVirtual {
				a.Skipped = "ordered_fallback_disabled"
				record(a)
				continue
			}
			if plan.RequestedPool == Owned {
				allowed, reason := false, "admission_unverified"
				if hooks.Admission != nil {
					allowed, reason = hooks.Admission()
				}
				if !allowed {
					if reason == "" {
						reason = "admission_unverified"
					}
					a.Skipped = reason
					a.CrossPoolBypass = true
					a.BypassReason = reason
					record(a)
					continue
				}
			}
			if !stage.Configured && (stage.ExpiresAt.IsZero() || !stage.ExpiresAt.After(now())) {
				a.Skipped = "evidence_expired"
				record(a)
				continue
			}
		}
		if hooks.Available != nil && !hooks.Available(stage) {
			a.Skipped = "channel_unavailable"
			record(a)
			continue
		}
		if budget == 0 {
			return result, ErrBudget
		}
		budget--
		errorregression.Metadata(ctx, stage.UpstreamModel, stage.ProviderID)
		errorregression.Stage(ctx, "billing", map[string]any{"stage_index": index, "provider": stage.ProviderID, "model": stage.UpstreamModel})
		if err := hooks.Authorize(ctx, plan, index, stage); err != nil {
			errorregression.FailureError(ctx, "billing", 0, billingAuthorizationFailureCode(err), err)
			a.Failure = "billing_authorization_failed"
			record(a)
			return result, err
		}
		a.Authorized = true
		// Billing authorization is an external round trip. Recheck mutable
		// eligibility after it, and always release the granted stage on denial.
		var denied error
		if ctx.Err() != nil {
			denied = ctx.Err()
		} else if stage.Pool == Virtual {
			if !stage.Configured && !stage.ExpiresAt.After(now()) || hooks.Available != nil && !hooks.Available(stage) {
				denied = ErrNoStage
				a.Skipped = "channel_changed_after_authorization"
			} else if plan.RequestedPool == Owned {
				allowed, reason := false, "admission_unverified"
				if hooks.Admission != nil {
					allowed, reason = hooks.Admission()
				}
				if !allowed {
					if reason == "" {
						reason = "admission_unverified"
					}
					denied = ErrNoStage
					a.Skipped = reason
					a.CrossPoolBypass = true
					a.BypassReason = reason
				}
			}
		}
		if denied != nil {
			if err := hooks.Finish(ctx, plan, index, stage, Outcome{Err: denied}); err != nil {
				a.Failure = "billing_finalization_failed"
				record(a)
				// Accounting refusal must not replace cancellation or the
				// post-authorization denial that prevented execution.
				return result, denied
			}
			record(a)
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			continue
		}
		if stage.Pool == Virtual {
			usedVirtual = true
		}
		committed := false
		var deliveryErr error
		outcome := hooks.Execute(ctx, stage, func(output Output) error {
			if deliveryErr != nil {
				return deliveryErr
			}
			if output.Committed {
				committed = true
			}
			deliveryErr = emit(output)
			return deliveryErr
		})
		outcome.Committed = outcome.Committed || committed
		if deliveryErr != nil {
			outcome.Err, outcome.Complete = deliveryErr, false
		}
		if ctx.Err() != nil {
			outcome.Err, outcome.Complete = ctx.Err(), false
		}
		if outcome.Err == nil && !outcome.Complete {
			outcome.Err = ErrIncomplete
		}
		if outcome.Err != nil {
			outcome.Complete = false
		}
		a.Complete, a.Committed = outcome.Complete, outcome.Committed
		if outcome.Err != nil {
			a.Failure = "execution_failed"
			errorregression.FailureError(ctx, "upstream_receive", 0, "execution_failed", outcome.Err)
		}
		finishErr := hooks.Finish(ctx, plan, index, stage, outcome)
		if finishErr != nil {
			a.Failure = "billing_finalization_failed"
			errorregression.FailureError(ctx, "billing", 0, "finalization_failed", finishErr)
		}
		record(a)
		result.Committed = result.Committed || outcome.Committed
		if finishErr != nil {
			// Missing usage after a failed stream is durably pending at the
			// billing authority. Keep the original executor error object so
			// status, structured payload, headers and correlation survive.
			// The failed finalization is retained on the attempt and still
			// stops the chain; this never authorizes replay or unpaid success.
			if outcome.Err != nil {
				return result, outcome.Err
			}
			return result, finishErr
		}
		if outcome.Complete {
			result.Final = &stage
			result.Complete = true
			return result, nil
		}
		last = outcome.Err
		if outcome.Committed || deliveryErr != nil || ctx.Err() != nil || errors.Is(last, context.Canceled) || errors.Is(last, context.DeadlineExceeded) {
			return result, last
		}
		// Failure classification must be supplied by the physical adapter;
		// unknown and malformed client failures cannot become free retries.
		if hooks.Retryable == nil || !hooks.Retryable(last) {
			return result, last
		}
	}
	if last == nil {
		last = fmt.Errorf("%w: exhausted", ErrNoStage)
	}
	return result, last
}
