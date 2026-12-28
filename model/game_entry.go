package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// GameEntryVisibility controls discovery in the voucher store. Existing game
// authentication and financial permissions remain independently enforced.
type GameEntryVisibility struct {
	Fishing     bool `json:"fishing"`
	AIChallenge bool `json:"ai_challenge"`
}

func GetGameEntryVisibility(ctx context.Context, userID int, now time.Time) (GameEntryVisibility, error) {
	var result GameEntryVisibility
	member, err := hasActiveWalletMembershipTx(DB.WithContext(ctx), userID, now.Unix())
	if err != nil || !member {
		return result, err
	}
	result.Fishing = true
	var orders []TopUp
	err = DB.WithContext(ctx).Select("id", "status", "payment_provider", "paid_cny_amount", "paid_amount", "paid_currency").
		Where("user_id = ? AND status = ? AND payment_provider IN ?", userID, common.TopUpStatusSuccess, cashTopUpPaymentProviders).
		Find(&orders).Error
	if err != nil {
		return GameEntryVisibility{}, err
	}
	// Use actual paid principal in CNY, as in user-level accounting. Quota,
	// gifts, balance transfers and payments without currency evidence do not count.
	var paid int64
	for _, order := range orders {
		cents, _, err := PaidUserLevelCents(order)
		if err != nil {
			return GameEntryVisibility{}, err
		}
		if cents <= 0 {
			continue
		}
		// Saturate at the threshold to avoid overflow on accumulated payments.
		if cents > 15000-paid {
			result.AIChallenge = true
			break
		}
		paid += cents
	}
	return result, nil
}
