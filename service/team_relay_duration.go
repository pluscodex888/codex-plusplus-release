package service

import "time"

// The caller starts only after durable send admission succeeds. time.Time
// retains Go's monotonic clock, so wall-clock adjustments do not change elapsed
// time. This is an observation interval, not proof of provider completion.
func (o *TeamPlannerRelay) startRelayObservation(now time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.wireObservedStart.IsZero() && !o.wireObservationFinished {
		o.wireObservedStart = now
	}
}

// Freeze even an unknown interval on first finish. Recovery and retrying a
// failed database write cannot extend a call's measured duration.
func (o *TeamPlannerRelay) finishRelayObservation(now time.Time) *int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.wireObservationFinished {
		o.wireObservationFinished = true
		if !o.wireObservedStart.IsZero() && !now.Before(o.wireObservedStart) {
			elapsed := now.Sub(o.wireObservedStart).Milliseconds()
			o.wireObservedDurationMS = &elapsed
		}
	}
	if o.wireObservedDurationMS == nil {
		return nil
	}
	copy := *o.wireObservedDurationMS
	return &copy
}
