package usage

import "context"

type contextSummaryUsageKey struct{}
type ContextSummaryUsage struct {
	Purpose   string `json:"purpose"`
	Funding   string `json:"funding"`
	JobID     string `json:"job_id"`
	AttemptID string `json:"attempt_id"`
}

// WithContextSummary is called only after internal capability verification.
func WithContextSummary(ctx context.Context, jobID, attemptID string) context.Context {
	return context.WithValue(ctx, contextSummaryUsageKey{}, ContextSummaryUsage{Purpose: "advanced_summary", Funding: "platform", JobID: jobID, AttemptID: attemptID})
}
