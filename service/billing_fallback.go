package service

import (
	"fmt"

	"github.com/QuantumNous/new-api/model"
)

// CancelForFallback synchronously returns the failed attempt's complete reserve.
// Stage markers are updated only after success, so a failed token adjustment can
// be retried without refunding the wallet/subscription twice. No new generation
// may start until this method succeeds.
func (s *BillingSession) CancelForFallback() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refunding {
		return fmt.Errorf("billing refund is still in progress")
	}
	if s.refunded {
		return nil
	}
	if s.settled || s.fundingSettled {
		return fmt.Errorf("cannot replace a settled generation")
	}
	return s.refundLocked()
}

// refundLocked resumes only unfinished stages after a partial failure. Both the
// ordinary failure cleanup and replacement cancellation use this same state.
func (s *BillingSession) refundLocked() error {
	if !s.fundingRefunded {
		if err := s.funding.Refund(); err != nil {
			return err
		}
		s.fundingRefunded = true
	}
	if s.extraReserved > 0 && s.funding.Source() == BillingSourceSubscription {
		if err := model.PostConsumeUserSubscriptionDelta(s.relayInfo.SubscriptionId, -int64(s.extraReserved)); err != nil {
			return err
		}
		s.extraReserved = 0
	}
	if s.tokenConsumed > 0 && !s.relayInfo.IsPlayground {
		if err := s.refundToken(s.tokenConsumed); err != nil {
			return err
		}
	}
	s.tokenConsumed = 0
	s.extraReserved = 0
	s.preConsumedQuota = 0
	s.relayInfo.FinalPreConsumedQuota = 0
	s.relayInfo.SubscriptionPreConsumed = 0
	s.refunded = true
	return nil
}
