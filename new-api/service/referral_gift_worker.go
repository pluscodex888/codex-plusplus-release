package service

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"sync"
	"time"
)

var referralGiftWorkerOnce sync.Once

func StartReferralGiftWorker() {
	referralGiftWorkerOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		go func() {
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for range ticker.C {
				runReferralGiftsOnce(context.Background())
			}
		}()
	})
}

func runReferralGiftsOnce(ctx context.Context) {
	if !operation_setting.GetPaymentSetting().ReferralGiftEnabled {
		return
	}
	config, enabled, err := agentRedemptionBindingConfigFromEnvironment()
	if err != nil || !enabled {
		return
	}
	var rows []model.ReferralGiftEligibility
	now := time.Now()
	if err := model.DB.Where("status = ? AND next_attempt_at <= ?", "pending", now.Unix()).Order("next_attempt_at ASC, user_id ASC").Limit(10).Find(&rows).Error; err != nil {
		logger.LogError(ctx, "referral gift queue read failed")
		return
	}
	for _, row := range rows {
		// Durable bounded retry claim; final grants have their own transaction locks
		// and idempotency keys, including when a process stops after claiming.
		claimed := model.DB.Model(&model.ReferralGiftEligibility{}).Where("user_id = ? AND status = ? AND next_attempt_at = ?", row.UserID, "pending", row.NextAttemptAt).Update("next_attempt_at", time.Now().Add(time.Minute).Unix())
		if claimed.Error != nil || claimed.RowsAffected != 1 {
			continue
		}
		profile, err := fetchAgentReferralProfile(ctx, config, row.AccountID)
		if err == nil {
			err = model.ApplyReferralGift(row.UserID, profile.ParentAccountID, profile.BindingID, profile.BoundAt, time.Now())
		}
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("referral gift deferred: user=%d (agent lookup or ledger unavailable)", row.UserID))
		}
	}
}
