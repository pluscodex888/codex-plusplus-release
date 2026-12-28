package service

import (
	"sync"
	"time"
)

// Common generation is a separate observation from optional LLMLingua scoring:
// a model/ledger failure can occur before the scorer is ever called.
type CommonGenerationAttemptHealth struct {
	State      string `json:"state"`
	Reason     string `json:"reason"`
	ObservedAt int64  `json:"observed_at"`
}

type CommonGenerationHealth struct {
	LastAttempt *CommonGenerationAttemptHealth `json:"last_attempt"`
	LastProblem *CommonGenerationAttemptHealth `json:"last_problem"`
}

// The observer accepts only closed outcomes, never upstream text, request IDs,
// model names or client history. This is process-local operational health,
// not a persisted invocation/usage ledger or a summary quality assessment.
type CommonGenerationOutcome uint8

const (
	CommonGenerationFailed CommonGenerationOutcome = iota
	CommonGenerationUnknown
	CommonGenerationCandidateRejected
	CommonGenerationRecordingFailed
	CommonGenerationPublicationFailed
	CommonGenerationNoReduction
	CommonGenerationReady
)

var commonGenerationHealthRuntime struct {
	sync.RWMutex
	sequence, lastSequence, problemSequence uint64
	last, problem                           *CommonGenerationAttemptHealth
}

// BeginCommonGenerationHealth observes an owned model attempt only; reuse or
// no candidate is not evidence of recovery. Call the returned function once at
// the writer's terminal outcome. No network, database, retry or billing work is
// performed here. Invocation-start order prevents an older in-flight success
// from hiding a more recent failure when completions arrive out of order.
func BeginCommonGenerationHealth() func(CommonGenerationOutcome) {
	commonGenerationHealthRuntime.Lock()
	commonGenerationHealthRuntime.sequence++
	sequence := commonGenerationHealthRuntime.sequence
	commonGenerationHealthRuntime.Unlock()
	var once sync.Once
	return func(outcome CommonGenerationOutcome) {
		once.Do(func() {
			value := CommonGenerationAttemptHealth{State: "failed", Reason: "common_generation_failed"}
			switch outcome {
			case CommonGenerationUnknown:
				value.State, value.Reason = "unknown", "common_generation_unknown"
			case CommonGenerationCandidateRejected:
				value.Reason = "common_candidate_rejected"
			case CommonGenerationRecordingFailed:
				value.Reason = "common_recording_failed"
			case CommonGenerationPublicationFailed:
				value.Reason = "common_publication_failed"
			case CommonGenerationNoReduction:
				value.State, value.Reason = "retained", "no_reduction"
			case CommonGenerationReady:
				value.State, value.Reason = "applied", "common_summary_ready"
			}
			commonGenerationHealthRuntime.Lock()
			defer commonGenerationHealthRuntime.Unlock()
			value.ObservedAt = time.Now().UnixMilli()
			if sequence > commonGenerationHealthRuntime.lastSequence {
				commonGenerationHealthRuntime.lastSequence, commonGenerationHealthRuntime.last = sequence, &value
			}
			if (value.State == "failed" || value.State == "unknown") && sequence > commonGenerationHealthRuntime.problemSequence {
				commonGenerationHealthRuntime.problemSequence, commonGenerationHealthRuntime.problem = sequence, &value
			}
		})
	}
}

func commonGenerationHealthSnapshot() CommonGenerationHealth {
	commonGenerationHealthRuntime.RLock()
	defer commonGenerationHealthRuntime.RUnlock()
	var result CommonGenerationHealth
	if commonGenerationHealthRuntime.last != nil {
		copy := *commonGenerationHealthRuntime.last
		result.LastAttempt = &copy
	}
	if commonGenerationHealthRuntime.problem != nil {
		copy := *commonGenerationHealthRuntime.problem
		result.LastProblem = &copy
	}
	return result
}
